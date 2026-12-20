package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
)

// PreviewSession resolves a proposed draft session configuration without creating it.
func (c *Client) PreviewSession(ctx context.Context, req api.PreviewSessionRequest) (*api.SessionPreview, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}

	var out api.SessionPreview
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/preview", nil, req, &out); err != nil {
		return nil, err
	}

	return &out, nil
}

// CreateSession creates a new session in workspace.
func (c *Client) CreateSession(ctx context.Context, req api.CreateSessionRequest) (*api.Session, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}

	var out api.Session
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions", nil, req, &out); err != nil {
		return nil, err
	}

	return &out, nil
}

// ListSessions lists all sessions in workspace ordered by most recently updated.
func (c *Client) ListSessions(ctx context.Context) ([]api.Session, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}

	var out []api.Session
	if err := c.doJSON(ctx, http.MethodGet, "/v1/sessions", nil, nil, &out); err != nil {
		return nil, err
	}

	return out, nil
}

// GetSession retrieves session metadata and live status by ID.
func (c *Client) GetSession(ctx context.Context, sessionID string) (*api.Session, error) {
	path, err := c.sessionEndpoint(sessionID, "")
	if err != nil {
		return nil, err
	}

	var out api.Session
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}

	return &out, nil
}

// UpdateSession modifies session metadata (title, agent, model) on an existing session.
func (c *Client) UpdateSession(
	ctx context.Context,
	sessionID string,
	req api.UpdateSessionRequest,
) (*api.Session, error) {
	path, err := c.sessionEndpoint(sessionID, "")
	if err != nil {
		return nil, err
	}

	var out api.Session
	if err := c.doJSON(ctx, http.MethodPatch, path, nil, req, &out); err != nil {
		return nil, err
	}

	return &out, nil
}

// DeleteSession deletes a session and its associated history and change journals.
func (c *Client) DeleteSession(ctx context.Context, sessionID string) error {
	path, err := c.sessionEndpoint(sessionID, "")
	if err != nil {
		return err
	}

	return c.doJSON(ctx, http.MethodDelete, path, nil, nil, nil)
}

// ForkSession branches an existing session into a new top-level session that
// starts from the source's full conversation. An empty title derives one from
// the source session's title.
func (c *Client) ForkSession(ctx context.Context, sessionID string, req api.ForkSessionRequest) (*api.Session, error) {
	path, err := c.sessionEndpoint(sessionID, "/fork")
	if err != nil {
		return nil, err
	}

	var out api.Session
	if err := c.doJSON(ctx, http.MethodPost, path, nil, req, &out); err != nil {
		return nil, err
	}

	return &out, nil
}

// LatestSession returns the workspace's most recently updated top-level
// session without hydrating any session runtime, backing quick resume
// (`-c` / `--continue`). It returns (nil, nil) when the workspace has no
// sessions.
func (c *Client) LatestSession(ctx context.Context) (*api.Session, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}

	var out api.Session
	if err := c.doJSON(ctx, http.MethodGet, "/v1/sessions/latest", nil, nil, &out); err != nil {
		var apiErr *api.Error
		if errors.As(err, &apiErr) && apiErr.Kind == api.ErrKindNotFound {
			return nil, nil
		}

		return nil, err
	}

	if strings.TrimSpace(out.ID) == "" {
		return nil, nil
	}

	return &out, nil
}

// Timeline returns the chronological session timeline for a session.
func (c *Client) Timeline(ctx context.Context, sessionID string) ([]api.TimelineEntry, error) {
	path, err := c.sessionEndpoint(sessionID, "/timeline")
	if err != nil {
		return nil, err
	}

	var out []api.TimelineEntry
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}

	return out, nil
}

// Send submits a user message to a session and triggers a conversational turn
// in the daemon's background runtime.
func (c *Client) Send(ctx context.Context, sessionID string, req api.SendRequest) error {
	path, err := c.sessionEndpoint(sessionID, "/send")
	if err != nil {
		return err
	}

	return c.doJSON(ctx, http.MethodPost, path, nil, req, nil)
}

// UploadMedia stores raw media bytes in the session's content-addressed
// <session-dir>/media/<sha256> store and returns a lightweight descriptor.
func (c *Client) UploadMedia(
	ctx context.Context,
	sessionID string,
	data []byte,
	mimeType, filename string,
) (*api.Media, error) {
	path, err := c.sessionEndpoint(sessionID, "/media")
	if err != nil {
		return nil, err
	}
	u := baseURL + path

	q := url.Values{}
	if strings.TrimSpace(filename) != "" {
		q.Set("filename", strings.TrimSpace(filename))
	}

	if len(q) > 0 {
		u += "?" + q.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("client: build request POST %s: %w", path, err)
	}
	req.Header.Set("Accept", "application/json")

	if c.cwd != "" {
		req.Header.Set(api.HeaderCWD, c.cwd)
	}

	if strings.TrimSpace(mimeType) == "" {
		mimeType = "application/octet-stream"
	}
	req.Header.Set("Content-Type", mimeType)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, decodeErrorResponse(resp)
	}

	var out api.Media
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("client: decode response POST %s: %w", path, err)
	}

	return &out, nil
}

// ListMedia returns a page of the files in a session's media store, newest
// first. Pass the NextCursor of one page as the Cursor of the next.
func (c *Client) ListMedia(ctx context.Context, sessionID string, opts api.MediaListOptions) (*api.MediaList, error) {
	path, err := c.sessionEndpoint(sessionID, "/media")
	if err != nil {
		return nil, err
	}

	q := url.Values{}
	if opts.Source != "" {
		q.Set("source", opts.Source)
	}

	if opts.Type != "" {
		q.Set("type", string(opts.Type))
	}

	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}

	if opts.Cursor != "" {
		q.Set("cursor", opts.Cursor)
	}

	var out api.MediaList
	if err := c.doJSON(ctx, http.MethodGet, path, q, nil, &out); err != nil {
		return nil, err
	}

	return &out, nil
}

// MediaFile is a media file downloaded from a session's media store.
type MediaFile struct {
	// Name is the file's name in the session's media directory.
	Name     string
	MIMEType string
	Data     []byte
}

// DownloadMedia fetches the file with the given content hash from a session's
// media store. The daemon verifies the bytes against the hash before sending.
func (c *Client) DownloadMedia(ctx context.Context, sessionID, sha256 string) (*MediaFile, error) {
	path, err := c.sessionEndpoint(sessionID, "/media/"+url.PathEscape(strings.TrimSpace(sha256)))
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("client: build request GET %s: %w", path, err)
	}

	if c.cwd != "" {
		req.Header.Set(api.HeaderCWD, c.cwd)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}

	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, decodeErrorResponse(resp)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("client: read response GET %s: %w", path, err)
	}

	file := &MediaFile{MIMEType: resp.Header.Get("Content-Type"), Data: data}
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil {
		file.Name = params["filename"]
	}

	return file, nil
}

// Cancel aborts an in-progress conversational turn on a session.
func (c *Client) Cancel(ctx context.Context, sessionID string) error {
	path, err := c.sessionEndpoint(sessionID, "/cancel")
	if err != nil {
		return err
	}

	return c.doJSON(ctx, http.MethodPost, path, nil, nil, nil)
}

// PopQueue atomically pops the trailing queued user command or contiguous user
// messages from a session's execution queue in FIFO order.
func (c *Client) PopQueue(ctx context.Context, sessionID string) ([]api.QueueItem, error) {
	path, err := c.sessionEndpoint(sessionID, "/queue/pop")
	if err != nil {
		return nil, err
	}

	var out api.PopQueueResponse
	if err := c.doJSON(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return nil, err
	}

	return out.Items, nil
}

// Changes returns all recorded file mutation entries for a session.
func (c *Client) Changes(ctx context.Context, sessionID string) ([]api.FileChange, error) {
	path, err := c.sessionEndpoint(sessionID, "/changes")
	if err != nil {
		return nil, err
	}

	var out []api.FileChange
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}

	return out, nil
}

// DiffChange computes the unified diff for a specific journal entry on a path.
func (c *Client) DiffChange(ctx context.Context, sessionID, filePath, entryID string) (string, error) {
	path, err := c.sessionEndpoint(sessionID, "/diff")
	if err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("path", filePath)
	q.Set("entry_id", entryID)

	var out api.DiffResponse
	if err := c.doJSON(ctx, http.MethodGet, path, q, nil, &out); err != nil {
		return "", err
	}

	return out.Diff, nil
}

// Revert reverts a single journal entry, a single file to baseline, or all
// tracked files in the session.
func (c *Client) Revert(ctx context.Context, sessionID string, req api.RevertRequest) error {
	path, err := c.sessionEndpoint(sessionID, "/revert")
	if err != nil {
		return err
	}

	return c.doJSON(ctx, http.MethodPost, path, nil, req, nil)
}

// Tasks returns all background tasks for a session.
func (c *Client) Tasks(ctx context.Context, sessionID string) ([]api.Task, error) {
	path, err := c.sessionEndpoint(sessionID, "/tasks")
	if err != nil {
		return nil, err
	}

	var out api.TasksResponse
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}

	return out.Tasks, nil
}

// KillTask requests termination of an active background task.
func (c *Client) KillTask(ctx context.Context, sessionID, taskID string) error {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return errors.New("client: task ID must not be empty")
	}

	path, err := c.sessionEndpoint(sessionID, "/tasks/"+url.PathEscape(taskID)+"/kill")
	if err != nil {
		return err
	}

	return c.doJSON(ctx, http.MethodPost, path, nil, nil, nil)
}

// StreamTaskOutput streams live task output (both backlog and live updates) for a task.
func (c *Client) StreamTaskOutput(ctx context.Context, sessionID, taskID string) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		taskID = strings.TrimSpace(taskID)
		if taskID == "" {
			yield("", errors.New("client: task ID must not be empty"))
			return
		}

		path, err := c.sessionEndpoint(sessionID, "/tasks/"+url.PathEscape(taskID)+"/output")
		if err != nil {
			yield("", err)
			return
		}

		u := baseURL + path

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			yield("", fmt.Errorf("client: build request: %w", err))
			return
		}
		req.Header.Set("Accept", "text/plain")

		if c.cwd != "" {
			req.Header.Set(api.HeaderCWD, c.cwd)
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			yield("", err)
			return
		}
		defer func() {
			_ = resp.Body.Close()
		}()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			yield("", decodeErrorResponse(resp))
			return
		}

		buf := make([]byte, 4096)
		for {
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
				if !yield(string(buf[:n]), nil) {
					return
				}
			}

			if readErr != nil {
				if errors.Is(readErr, io.EOF) {
					return
				}

				if ctx.Err() != nil {
					return
				}
				yield("", readErr)

				return
			}
		}
	}
}

func (c *Client) sessionEndpoint(sessionID, suffix string) (string, error) {
	if err := c.requireCWD(); err != nil {
		return "", err
	}

	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return "", ErrEmptySessionID
	}
	path := "/v1/sessions/" + url.PathEscape(sid) + suffix

	return path, nil
}

// SessionUsage returns the token, cost and tool usage of a session.
func (c *Client) SessionUsage(ctx context.Context, sessionID string) (api.SessionUsage, error) {
	path, err := c.sessionEndpoint(sessionID, "/usage")
	if err != nil {
		return api.SessionUsage{}, err
	}

	var out api.SessionUsage
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return api.SessionUsage{}, err
	}

	return out, nil
}

// Usage returns the usage summary of the workspace or of all workspaces.
func (c *Client) Usage(ctx context.Context, req api.UsageRequest) (api.UsageSummary, error) {
	if err := c.requireCWD(); err != nil {
		return api.UsageSummary{}, err
	}

	query := url.Values{}
	if req.Scope != "" {
		query.Set("scope", string(req.Scope))
	}

	if req.GroupBy != "" {
		query.Set("group_by", string(req.GroupBy))
	}

	if !req.Since.IsZero() {
		query.Set("since", req.Since.UTC().Format(time.RFC3339))
	}

	if !req.Until.IsZero() {
		query.Set("until", req.Until.UTC().Format(time.RFC3339))
	}

	var out api.UsageSummary
	if err := c.doJSON(ctx, http.MethodGet, "/v1/usage", query, nil, &out); err != nil {
		return api.UsageSummary{}, err
	}

	return out, nil
}

// QueryMetrics runs a generic metrics query.
func (c *Client) QueryMetrics(ctx context.Context, q api.MetricsQuery) (api.MetricsResult, error) {
	if err := c.requireCWD(); err != nil {
		return api.MetricsResult{}, err
	}

	var out api.MetricsResult
	if err := c.doJSON(ctx, http.MethodPost, "/v1/metrics/query", nil, q, &out); err != nil {
		return api.MetricsResult{}, err
	}

	return out, nil
}
