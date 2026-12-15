package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/mentions"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
)

const baseURL = "http://unix"

// defaultSSEIdleTimeout bounds how long an SSE connection may deliver no
// bytes at all before the client tears it down so the caller reconnects. The
// daemon writes a heartbeat comment every 15 seconds, so four missed
// intervals mean the connection is half-open and would otherwise leave the
// session frozen mid-turn forever.
const defaultSSEIdleTimeout = 60 * time.Second

// Sentinel errors returned by the client package.
var (
	ErrInvalidSocketPath = errors.New("client: socket path must not be empty")
	ErrEmptyWorkspace    = errors.New("client: workspace path must not be empty")
	ErrEmptyCWD          = ErrEmptyWorkspace
	ErrEmptySessionID    = errors.New("client: session ID must not be empty")
	ErrEmptySubscriberID = errors.New("client: subscriber ID must not be empty")
	ErrNeedSync          = errors.New("client: stream out of sync")
	ErrSSEIdle           = errors.New("client: sse stream idle")
)

// IsNeedSync reports whether err represents a stream cursor desync requiring a full snapshot reload.
func IsNeedSync(err error) bool {
	if err == nil {
		return false
	}

	if errors.Is(err, ErrNeedSync) {
		return true
	}
	var apiErr *api.Error

	return errors.As(err, &apiErr) && apiErr != nil && apiErr.Code == api.ErrCodeNeedSync
}

// IsCapabilityMismatch reports whether err is a structured capability-mismatch
// error returned when switching models drops active session modalities.
func IsCapabilityMismatch(err error) (*api.Error, bool) {
	var apiErr *api.Error
	if errors.As(err, &apiErr) && apiErr != nil && apiErr.Code == api.ErrCodeCapabilityMismatch {
		return apiErr, true
	}

	return nil, false
}

// NewCursor returns a fresh canonical UUIDv7 string cursor for event streaming.
func NewCursor() string {
	return uuid.NewString()
}

// Option configures a [Client].
type Option func(*Client)

// WithHTTPClient overrides the underlying [*http.Client] used by the client.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithCWD configures the default client working directory sent via [api.HeaderCWD].
func WithCWD(cwd string) Option {
	return func(c *Client) {
		c.cwd = strings.TrimSpace(cwd)
	}
}

// WithSSEIdleTimeout overrides how long an SSE stream may stay silent before
// the client treats the connection as dead and fails the stream so callers
// reconnect. The daemon emits heartbeat comments every 15 seconds, so the
// default (4x that interval) only trips on genuinely half-open connections.
func WithSSEIdleTimeout(d time.Duration) Option {
	return func(c *Client) {
		if d > 0 {
			c.sseIdleTimeout = d
		}
	}
}

// Client communicates with the TaskSmith Brain Daemon over a Unix domain socket.
type Client struct {
	socketPath string
	cwd        string
	httpClient *http.Client
	mux        *eventMux

	// sseIdleTimeout bounds how long an SSE connection may deliver no bytes
	// before it is torn down for reconnect.
	sseIdleTimeout time.Duration
}

func (c *Client) CloseIdleConnections() { c.httpClient.CloseIdleConnections() }

// New constructs a new [Client] connected to socketPath.
func New(socketPath string, opts ...Option) (*Client, error) {
	socketPath = strings.TrimSpace(socketPath)
	if socketPath == "" {
		return nil, ErrInvalidSocketPath
	}

	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return sys.DialIPC(ctx, socketPath)
		},
	}

	c := &Client{
		socketPath:     socketPath,
		httpClient:     &http.Client{Transport: transport},
		mux:            newEventMux(),
		sseIdleTimeout: defaultSSEIdleTimeout,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}

	return c, nil
}

// SocketPath returns the Unix domain socket path configured on the client.
func (c *Client) SocketPath() string {
	return c.socketPath
}

// CWD returns the configured client working directory.
func (c *Client) CWD() string {
	return c.cwd
}

// WithCWD returns a shallow copy of [Client] with its working directory set to cwd.
func (c *Client) WithCWD(cwd string) *Client {
	cp := *c
	cp.cwd = strings.TrimSpace(cwd)

	return &cp
}

func (c *Client) requireCWD() error {
	if strings.TrimSpace(c.cwd) == "" {
		return ErrEmptyWorkspace
	}

	return nil
}

// Health queries the daemon's `/v1/health` endpoint.
func (c *Client) Health(ctx context.Context) (*api.HealthResponse, error) {
	var out api.HealthResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/health", nil, nil, &out); err != nil {
		return nil, err
	}

	return &out, nil
}

// Shutdown requests a graceful daemon shutdown via `POST /v1/shutdown`.
func (c *Client) Shutdown(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/shutdown", nil, nil, nil)
}

// ResolveMentions parses inline @file:, @rule:, @skill:, @mcp:, and bare
// @<path> tokens in text, resolving bare workspace file candidates through
// ListWorkspaceFiles when the client is non-nil.
func (c *Client) ResolveMentions(
	ctx context.Context,
	sessionID, text string,
	tracked []api.Attachment,
) []api.Attachment {
	if c == nil {
		return mentions.Resolve(text, tracked, nil)
	}

	return mentions.Resolve(text, tracked, func(candidate string) (string, bool) {
		query := strings.TrimSuffix(candidate, "/")

		files, err := c.ListWorkspaceFiles(ctx, api.ListFilesRequest{
			Query:     query,
			SessionID: sessionID,
			Limit:     50,
		})
		if err != nil {
			return "", false
		}

		var target string

		for _, file := range files {
			if file.ShortPath != candidate && file.Path != query {
				continue
			}

			if target != "" {
				return "", false
			}

			target = file.Path
			if file.IsDir {
				target = strings.TrimSuffix(target, "/") + "/"
			}
		}

		return target, target != ""
	})
}

func escapeSegments(id string) string {
	parts := strings.Split(id, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}

	return strings.Join(parts, "/")
}

func (c *Client) doJSON(ctx context.Context, method, path string, query url.Values, reqBody any, respBody any) error {
	return c.doJSONWithHeaders(ctx, method, path, query, nil, reqBody, respBody)
}

func (c *Client) doJSONWithHeaders(
	ctx context.Context,
	method, path string,
	query url.Values,
	headers http.Header,
	reqBody any,
	respBody any,
) error {
	u := baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	var bodyReader io.Reader

	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("client: marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, u, bodyReader)
	if err != nil {
		return fmt.Errorf("client: build request %s %s: %w", method, path, err)
	}
	req.Header.Set("Accept", "application/json")

	if c.cwd != "" {
		req.Header.Set(api.HeaderCWD, c.cwd)
	}

	for k, vs := range headers {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}

	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeErrorResponse(resp)
	}

	if respBody == nil || resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}

	if err := json.NewDecoder(resp.Body).Decode(respBody); err != nil {
		return fmt.Errorf("client: decode response %s %s: %w", method, path, err)
	}

	return nil
}

func decodeErrorResponse(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	var apiErr api.Error
	if json.Unmarshal(raw, &apiErr) == nil && (apiErr.Code != "" || apiErr.Message != "" || apiErr.Kind != "") {
		if apiErr.Kind == "" {
			apiErr.Kind = kindFromHTTPStatus(resp.StatusCode)
		}

		return &apiErr
	}

	msg := strings.TrimSpace(string(raw))
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}

	return &api.Error{
		Kind:    kindFromHTTPStatus(resp.StatusCode),
		Message: msg,
	}
}

func kindFromHTTPStatus(status int) api.ErrorKind {
	switch status {
	case http.StatusBadRequest:
		return api.ErrKindInvalid
	case http.StatusNotFound:
		return api.ErrKindNotFound
	case http.StatusConflict:
		return api.ErrKindConflict
	case http.StatusForbidden:
		return api.ErrKindPermission
	case http.StatusUnauthorized:
		return api.ErrKindUnauthorized
	case http.StatusRequestEntityTooLarge:
		return api.ErrKindTooLarge
	case http.StatusServiceUnavailable, http.StatusBadGateway:
		return api.ErrKindUnavailable
	default:
		return api.ErrKindInternal
	}
}
