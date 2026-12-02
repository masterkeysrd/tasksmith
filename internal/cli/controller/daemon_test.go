package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/client"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
)

func TestDaemonStatusDefaultsAndSetters(t *testing.T) {
	st := testStore(t)

	if status := st.App.Get().DaemonStatus; status != uistate.DaemonConnected {
		t.Fatalf("expected default status %q, got %q", uistate.DaemonConnected, status)
	}

	st.App.Update(kites.Bind((*uistate.AppState).SetDaemonStatus, uistate.DaemonDisconnected))

	if status := st.App.Get().DaemonStatus; status != uistate.DaemonDisconnected {
		t.Fatalf("expected status %q, got %q", uistate.DaemonDisconnected, status)
	}

	st.App.Update(kites.Bind((*uistate.AppState).SetDaemonStatus, uistate.DaemonRestarting))

	if status := st.App.Get().DaemonStatus; status != uistate.DaemonRestarting {
		t.Fatalf("expected status %q, got %q", uistate.DaemonRestarting, status)
	}

	st.App.Update((*uistate.AppState).ResetApp)

	if status := st.App.Get().DaemonStatus; status != uistate.DaemonConnected {
		t.Fatalf("expected ResetApp to restore status %q, got %q", uistate.DaemonConnected, status)
	}
}

func TestDaemonReconnectTransitions(t *testing.T) {
	s := New()
	next := time.Now().Add(time.Second)
	s.App.Update(kites.Bind((*uistate.AppState).SetDaemonReconnectState, uistate.DaemonConnectionState{
		Status:    uistate.DaemonDisconnected,
		Attempt:   2,
		NextRetry: next,
	}))

	state := s.App.Get()
	if state.DaemonRetryAttempt != 2 || state.DaemonNextRetry != next {
		t.Fatalf("retry not scheduled: %+v", state)
	}

	s.App.Update(kites.Bind((*uistate.AppState).SetDaemonReconnectState, uistate.DaemonConnectionState{
		Status:  uistate.DaemonDisconnected,
		Detail:  "Checking daemon connection...",
		Attempt: 2,
	}))

	state = s.App.Get()
	if state.DaemonStatusDetail != "Checking daemon connection..." || !state.DaemonNextRetry.IsZero() {
		t.Fatalf("expected active probe: %+v", state)
	}

	s.App.Update(kites.Bind((*uistate.AppState).SetDaemonStatus, uistate.DaemonConnected))

	state = s.App.Get()
	if state.DaemonStatusDetail != "" || state.DaemonRetryAttempt != 0 || !state.DaemonNextRetry.IsZero() {
		t.Fatalf("stale reconnect metadata: %+v", state)
	}
}

func TestFailFastWhenOffline(t *testing.T) {
	st := testStore(t)

	st.App.Update(kites.Bind((*uistate.AppState).SetDaemonStatus, uistate.DaemonDisconnected))

	// Send should fail fast without sending to client
	st.Send("hello world")

	if st.conversation.status != uistate.StreamFailed {
		t.Fatalf("expected StreamFailed when disconnected, got %v", st.conversation.status)
	}

	if st.conversation.err == nil ||
		!strings.Contains(st.conversation.err.Error(), "daemon is not running") {
		t.Fatalf("expected 'daemon is not running' error, got %v", st.conversation.err)
	}

	// SendCommand should fail fast without sending
	st.ResetStream()
	st.SendCommand("ls -la")

	if st.conversation.status != uistate.StreamFailed {
		t.Fatalf("expected StreamFailed when disconnected, got %v", st.conversation.status)
	}

	if st.conversation.err == nil ||
		!strings.Contains(st.conversation.err.Error(), "daemon is not running") {
		t.Fatalf("expected 'daemon is not running' error, got %v", st.conversation.err)
	}

	// SendCompact should fail fast
	st.Transcript.Reset()
	st.SendCompact("focus instructions")

	items := st.Transcript.Get().Items
	if len(items) == 0 {
		t.Fatal("expected transcript error item after SendCompact when offline")
	}

	last := items[len(items)-1]
	if last.Kind != uistate.TranscriptKindError {
		t.Fatalf("expected TranscriptKindError, got %v", last.Kind)
	}
}

func TestStartStopRestartDaemonWithMockStarter(t *testing.T) {
	synctest.Test(t, testStartStopRestartDaemonWithMockStarter)
}

func testStartStopRestartDaemonWithMockStarter(t *testing.T) {
	st := testStore(t)

	var healthy atomic.Bool
	healthy.Store(true)

	var spawnCalls atomic.Int32
	var shutdownCalls atomic.Int32

	rt := &mockSessionRoundTripper{
		handler: func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/v1/health":
				if !healthy.Load() {
					return nil, errors.New("connection refused")
				}
				resp := `{"pid":12345,"started_at":"2026-01-01T00:00:00Z","workspaces":["/workspace"]}`

				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(resp)),
					Header:     make(http.Header),
				}, nil
			case "/v1/shutdown":
				shutdownCalls.Add(1)
				healthy.Store(false)

				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{}`)),
					Header:     make(http.Header),
				}, nil
			case "/v1/workspace":
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"workspace":{"root":"/workspace"}}`)),
					Header:     make(http.Header),
				}, nil
			case "/v1/commands":
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`[]`)),
					Header:     make(http.Header),
				}, nil
			case "/v1/skills":
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`[]`)),
					Header:     make(http.Header),
				}, nil
			case "/v1/agents":
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`[]`)),
					Header:     make(http.Header),
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{}`)),
					Header:     make(http.Header),
				}, nil
			}
		},
	}

	c, err := client.New(
		"/tmp/test-daemon.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	starter := func(ctx context.Context, socketPath string) error {
		spawnCalls.Add(1)
		healthy.Store(true)

		return nil
	}

	st.InitSession(context.Background(), c, InitSessionOptions{
		StartDaemon: starter,
	})

	// 1. StartDaemon when already running
	h, err := st.StartDaemon(context.Background())
	if err != nil {
		t.Fatalf("StartDaemon when healthy: %v", err)
	}

	if h.PID != 12345 {
		t.Fatalf("expected PID 12345, got %d", h.PID)
	}

	if spawnCalls.Load() != 0 {
		t.Fatalf("expected no spawn calls when already healthy, got %d", spawnCalls.Load())
	}

	if st.App.Get().DaemonStatus != uistate.DaemonConnected {
		t.Fatalf("expected DaemonConnected, got %v", st.App.Get().DaemonStatus)
	}

	// 2. StopDaemon
	if err := st.StopDaemon(context.Background()); err != nil {
		t.Fatalf("StopDaemon: %v", err)
	}

	if shutdownCalls.Load() != 1 {
		t.Fatalf("expected 1 shutdown call, got %d", shutdownCalls.Load())
	}

	if st.App.Get().DaemonStatus != uistate.DaemonDisconnected {
		t.Fatalf("expected DaemonDisconnected after stop, got %v", st.App.Get().DaemonStatus)
	}

	// 3. StartDaemon when offline
	h, err = st.StartDaemon(context.Background())
	if err != nil {
		t.Fatalf("StartDaemon when offline: %v", err)
	}

	if h.PID != 12345 {
		t.Fatalf("expected PID 12345, got %d", h.PID)
	}

	if spawnCalls.Load() != 1 {
		t.Fatalf("expected 1 spawn call after start, got %d", spawnCalls.Load())
	}

	if st.App.Get().DaemonStatus != uistate.DaemonConnected {
		t.Fatalf("expected DaemonConnected after start, got %v", st.App.Get().DaemonStatus)
	}

	// 4. RestartDaemon
	h, err = st.RestartDaemon(context.Background())
	if err != nil {
		t.Fatalf("RestartDaemon: %v", err)
	}

	if h.PID != 12345 {
		t.Fatalf("expected PID 12345, got %d", h.PID)
	}

	if shutdownCalls.Load() != 2 {
		t.Fatalf("expected 2 shutdown calls after restart, got %d", shutdownCalls.Load())
	}

	if spawnCalls.Load() != 2 {
		t.Fatalf("expected 2 spawn calls after restart, got %d", spawnCalls.Load())
	}

	if st.App.Get().DaemonStatus != uistate.DaemonConnected {
		t.Fatalf("expected DaemonConnected after restart, got %v", st.App.Get().DaemonStatus)
	}
}

func TestStartDaemonReportsLockRecoveryHint(t *testing.T) {
	tests := []struct {
		name    string
		timeout time.Duration
	}{
		{name: "expired caller deadline", timeout: -time.Second},
		{name: "caller deadline while waiting", timeout: time.Second},
		{name: "internal wait deadline", timeout: 20 * time.Second},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := testStore(t)
				socket := filepath.Join(t.TempDir(), "brain.sock")
				lockPath := client.LockPathForSocket(socket)

				held, err := sys.AcquireLock(lockPath)
				if err != nil {
					t.Fatal(err)
				}

				t.Cleanup(func() { _ = sys.ReleaseLock(held) })

				rt := &mockSessionRoundTripper{
					handler: func(req *http.Request) (*http.Response, error) {
						if req.URL.Path == "/v1/events" {
							<-req.Context().Done()

							return nil, req.Context().Err()
						}

						return nil, errors.New("connection refused")
					},
				}

				c, err := client.New(socket, client.WithHTTPClient(&http.Client{Transport: rt}))
				if err != nil {
					t.Fatal(err)
				}

				st.InitSession(t.Context(), c, InitSessionOptions{})

				ctx, cancel := context.WithTimeout(t.Context(), tc.timeout)
				defer cancel()

				_, err = st.StartDaemon(ctx)
				if !errors.Is(err, context.DeadlineExceeded) ||
					!strings.Contains(err.Error(), sys.LockRecoveryHint(lockPath)) {
					t.Fatalf("StartDaemon error = %v, want deadline exceeded with lock recovery hint", err)
				}
			})
		})
	}
}

func TestDisconnectDetectionInSessionsWatcher(t *testing.T) {
	synctest.Test(t, testDisconnectDetectionInSessionsWatcher)
}

func testDisconnectDetectionInSessionsWatcher(t *testing.T) {
	st := testStore(t)

	var healthy atomic.Bool
	healthy.Store(true)

	rt := &mockSessionRoundTripper{
		handler: func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/v1/events":
				if !healthy.Load() {
					return nil, errors.New("connection broken")
				}
				// Return empty SSE stream that immediately closes to simulate disconnect
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				}, nil
			case "/v1/health":
				if !healthy.Load() {
					return nil, errors.New("connection refused")
				}
				resp := `{"pid":54321,"started_at":"2026-01-01T00:00:00Z","workspaces":["/workspace"]}`

				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(resp)),
					Header:     make(http.Header),
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{}`)),
					Header:     make(http.Header),
				}, nil
			}
		},
	}

	c, err := client.New(
		"/tmp/test-watcher.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	ctx := t.Context()

	st.InitSession(ctx, c, InitSessionOptions{})

	// Daemon is connected initially
	st.App.Update(kites.Bind((*uistate.AppState).SetDaemonStatus, uistate.DaemonConnected))

	synctest.Wait()
	healthy.Store(false)
	synctest.Sleep(100 * time.Millisecond)

	state := st.App.Get()
	if state.DaemonStatus != uistate.DaemonDisconnected ||
		state.DaemonRetryAttempt != 1 ||
		state.DaemonNextRetry.IsZero() ||
		state.DaemonStatusDetail != "" {
		t.Fatalf("unexpected disconnect state: %+v", state)
	}

	healthy.Store(true)
	synctest.Sleep(time.Until(state.DaemonNextRetry))

	if st.App.Get().DaemonStatus != uistate.DaemonConnected {
		t.Fatalf(
			"expected watcher to passively reconnect and set DaemonConnected, got %v",
			st.App.Get().DaemonStatus,
		)
	}
}

func TestResetSessionWaitsForDaemonWatcherAndBlocksStaleDisconnect(t *testing.T) {
	st := testStore(t)

	healthStarted := make(chan struct{})
	var healthStartedOnce atomic.Bool
	healthFinished := make(chan struct{})
	var healthFinishedOnce atomic.Bool

	rt := &mockSessionRoundTripper{
		handler: func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/v1/events":
				return nil, errors.New("connection broken")
			case "/v1/health":
				if healthStartedOnce.CompareAndSwap(false, true) {
					close(healthStarted)
				}
				<-req.Context().Done()

				if healthFinishedOnce.CompareAndSwap(false, true) {
					close(healthFinished)
				}

				return nil, req.Context().Err()
			default:
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{}`)),
					Header:     make(http.Header),
				}, nil
			}
		},
	}

	c, err := client.New(
		"/tmp/test-reset-wait.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	st.InitSession(context.Background(), c, InitSessionOptions{})
	st.App.Update(kites.Bind((*uistate.AppState).SetDaemonStatus, uistate.DaemonConnected))

	select {
	case <-healthStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for daemon health check to start")
	}

	st.ResetSession()

	select {
	case <-healthFinished:
	default:
		t.Fatal("ResetSession returned while daemon health watcher was still running")
	}

	st.App.Update((*uistate.AppState).ResetApp)

	if got := st.App.Get().DaemonStatus; got != uistate.DaemonConnected {
		t.Fatalf("DaemonStatus after ResetSession+ResetApp = %q, want %q", got, uistate.DaemonConnected)
	}
}
