package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
)

// Subscribe subscribes an active SSE stream (identified by subscriberID) to additional topics.
func (c *Client) Subscribe(
	ctx context.Context,
	subscriberID, since string,
	topics ...string,
) (*api.SubscriptionResponse, error) {
	subID := strings.TrimSpace(subscriberID)
	if subID == "" {
		return nil, ErrEmptySubscriberID
	}
	headers := http.Header{
		api.HeaderSubscriberID: []string{subID},
	}

	var out api.SubscriptionResponse
	if err := c.doJSONWithHeaders(ctx, http.MethodPost, "/v1/events/subscribe", nil, headers, api.SubscriptionRequest{
		Topics: topics,
		Since:  strings.TrimSpace(since),
	}, &out); err != nil {
		return nil, err
	}

	return &out, nil
}

// Unsubscribe unsubscribes an active SSE stream (identified by subscriberID) from topics.
func (c *Client) Unsubscribe(
	ctx context.Context,
	subscriberID string,
	topics ...string,
) (*api.SubscriptionResponse, error) {
	subID := strings.TrimSpace(subscriberID)
	if subID == "" {
		return nil, ErrEmptySubscriberID
	}
	headers := http.Header{
		api.HeaderSubscriberID: []string{subID},
	}

	var out api.SubscriptionResponse
	if err := c.doJSONWithHeaders(
		ctx,
		http.MethodPost,
		"/v1/events/unsubscribe",
		nil,
		headers,
		api.SubscriptionRequest{Topics: topics},
		&out,
	); err != nil {
		return nil, err
	}

	return &out, nil
}

// Events opens a real-time Server-Sent Events (SSE) stream with optional subscriberID,
// since cursor, and initial topics.
func (c *Client) Events(ctx context.Context, subscriberID, since string, topics ...string) iter.Seq2[api.Event, error] {
	return c.EventsWithReady(ctx, subscriberID, since, nil, topics...)
}

// EventsWithReady opens an SSE stream and invokes ready with the server-assigned (or echoed)
// subscriber ID once connected.
func (c *Client) EventsWithReady(
	ctx context.Context,
	subscriberID, since string,
	ready func(subscriberID string),
	topics ...string,
) iter.Seq2[api.Event, error] {
	return func(yield func(api.Event, error) bool) {
		q := url.Values{}

		for _, t := range topics {
			if trimmed := strings.TrimSpace(t); trimmed != "" {
				q.Add("topic", trimmed)
			}
		}

		if trimmedSince := strings.TrimSpace(since); trimmedSince != "" {
			q.Set("since", trimmedSince)
		}

		u := baseURL + "/v1/events"
		if encoded := q.Encode(); encoded != "" {
			u += "?" + encoded
		}

		reqCtx, watchdog, stop := newSSEIdleWatchdog(ctx, c.sseIdleTimeout)
		defer stop()

		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
		if err != nil {
			yield(api.Event{}, fmt.Errorf("client: build events request: %w", err))
			return
		}
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Cache-Control", "no-cache")

		if subID := strings.TrimSpace(subscriberID); subID != "" {
			req.Header.Set(api.HeaderSubscriberID, subID)
		}

		if c.cwd != "" {
			req.Header.Set(api.HeaderCWD, c.cwd)
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			if watchdog.fired.Load() && ctx.Err() == nil {
				yield(api.Event{}, fmt.Errorf("client: sse stream silent for %s: %w", c.sseIdleTimeout, ErrSSEIdle))
				return
			}
			yield(api.Event{}, err)

			return
		}
		defer func() {
			_ = resp.Body.Close()
		}()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			errResp := decodeErrorResponse(resp)
			if IsNeedSync(errResp) {
				errResp = fmt.Errorf("%w: %w", ErrNeedSync, errResp)
			}
			yield(api.Event{}, errResp)

			return
		}

		if ready != nil {
			ready(strings.TrimSpace(resp.Header.Get(api.HeaderSubscriberID)))
		}

		streamSSE(reqCtx, &sseTouchedReader{Reader: resp.Body, watchdog: watchdog}, yield)

		if watchdog.fired.Load() && ctx.Err() == nil {
			yield(api.Event{}, fmt.Errorf("client: sse stream silent for %s: %w", c.sseIdleTimeout, ErrSSEIdle))
		}
	}
}

// sseIdleWatchdog cancels its context once the stream has delivered no bytes
// for the configured idle interval. The daemon's heartbeat comments reset the
// timer on healthy connections, so firing means the connection is half-open.
type sseIdleWatchdog struct {
	idle  time.Duration
	last  atomic.Int64
	fired atomic.Bool
}

func newSSEIdleWatchdog(
	ctx context.Context,
	idle time.Duration,
) (context.Context, *sseIdleWatchdog, context.CancelFunc) {
	streamCtx, cancel := context.WithCancel(ctx)
	w := &sseIdleWatchdog{idle: idle}
	w.last.Store(time.Now().UnixNano())
	stop := sync.OnceFunc(cancel)

	go func() {
		ticker := time.NewTicker(max(idle/4, 10*time.Millisecond))
		defer ticker.Stop()
		for {
			select {
			case <-streamCtx.Done():
				return
			case <-ticker.C:
				if time.Since(time.Unix(0, w.last.Load())) >= w.idle {
					w.fired.Store(true)
					stop()

					return
				}
			}
		}
	}()

	return streamCtx, w, stop
}

// sseTouchedReader records every successful read as stream activity.
type sseTouchedReader struct {
	io.Reader
	watchdog *sseIdleWatchdog
}

func (r *sseTouchedReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.watchdog.last.Store(time.Now().UnixNano())
	}

	return n, err
}

func streamSSE(ctx context.Context, body io.Reader, yield func(api.Event, error) bool) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), api.MaxExecFrameBytes)

	var dataBuf bytes.Buffer

	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if strings.HasPrefix(line, ":") {
			continue
		}

		if line == "" {
			if dataBuf.Len() == 0 {
				continue
			}

			var ev api.Event
			if err := json.Unmarshal(dataBuf.Bytes(), &ev); err != nil {
				dataBuf.Reset()

				if !yield(api.Event{}, fmt.Errorf("client: decode sse event: %w", err)) {
					return
				}

				continue
			}
			dataBuf.Reset()

			if !yield(ev, nil) {
				return
			}

			continue
		}

		if after, ok := strings.CutPrefix(line, "data:"); ok {
			val := strings.TrimPrefix(after, " ")

			if dataBuf.Len() > 0 {
				dataBuf.WriteByte('\n')
			}
			dataBuf.WriteString(val)
		}
	}

	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		yield(api.Event{}, err)
	}
}
