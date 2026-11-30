package store

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/client"
)

func TestDaemonStatusDefaultsAndSetters(t *testing.T) {
	ResetApp()
	defer ResetApp()

	if status := GetApp().DaemonStatus; status != DaemonConnected {
		t.Fatalf("expected default status %q, got %q", DaemonConnected, status)
	}

	SetDaemonStatus(DaemonDisconnected)

	if status := GetApp().DaemonStatus; status != DaemonDisconnected {
		t.Fatalf("expected status %q, got %q", DaemonDisconnected, status)
	}

	SetDaemonStatus(DaemonRestarting)

	if status := GetApp().DaemonStatus; status != DaemonRestarting {
		t.Fatalf("expected status %q, got %q", DaemonRestarting, status)
	}

	ResetApp()

	if status := GetApp().DaemonStatus; status != DaemonConnected {
		t.Fatalf("expected ResetApp to restore status %q, got %q", DaemonConnected, status)
	}
}

func TestDaemonReconnectTransitions(t *testing.T) {
	s := New()
	next := time.Now().Add(time.Second)
	s.SetDaemonReconnectState(DaemonDisconnected, "", 2, next)

	state := s.GetApp()
	if state.DaemonRetryAttempt != 2 || state.DaemonNextRetry != next {
		t.Fatalf("retry not scheduled: %+v", state)
	}

	s.SetDaemonReconnectState(DaemonDisconnected, "Checking daemon connection...", 2, time.Time{})

	state = s.GetApp()
	if state.DaemonStatusDetail != "Checking daemon connection..." || !state.DaemonNextRetry.IsZero() {
		t.Fatalf("expected active probe: %+v", state)
	}

	s.SetDaemonStatus(DaemonConnected)

	state = s.GetApp()
	if state.DaemonStatusDetail != "" || state.DaemonRetryAttempt != 0 || !state.DaemonNextRetry.IsZero() {
		t.Fatalf("stale reconnect metadata: %+v", state)
	}
}

func TestFailFastWhenOffline(t *testing.T) {
	ResetApp()
	ResetSession()
	ClearTranscript()
	ResetStream()

	defer ResetApp()
	defer ResetSession()
	defer ClearTranscript()
	defer ResetStream()

	SetDaemonStatus(DaemonDisconnected)

	// Send should fail fast without sending to client
	Send("hello world")

	if defaultStore.conversation.status != StreamFailed {
		t.Fatalf("expected StreamFailed when disconnected, got %v", defaultStore.conversation.status)
	}

	if defaultStore.conversation.err == nil ||
		!strings.Contains(defaultStore.conversation.err.Error(), "daemon is not running") {
		t.Fatalf("expected 'daemon is not running' error, got %v", defaultStore.conversation.err)
	}

	// SendCommand should fail fast without sending
	ResetStream()
	SendCommand("ls -la")

	if defaultStore.conversation.status != StreamFailed {
		t.Fatalf("expected StreamFailed when disconnected, got %v", defaultStore.conversation.status)
	}

	if defaultStore.conversation.err == nil ||
		!strings.Contains(defaultStore.conversation.err.Error(), "daemon is not running") {
		t.Fatalf("expected 'daemon is not running' error, got %v", defaultStore.conversation.err)
	}

	// SendCompact should fail fast
	ClearTranscript()
	SendCompact("focus instructions")

	items := GetTranscript().Items
	if items == nil || len(*items) == 0 {
		t.Fatal("expected transcript error item after SendCompact when offline")
	}

	last := (*items)[len(*items)-1]
	if last.Kind != TranscriptKindError {
		t.Fatalf("expected TranscriptKindError, got %v", last.Kind)
	}
}

func TestStartStopRestartDaemonWithMockStarter(t *testing.T) {
	ResetApp()
	ResetSession()
	ClearTranscript()

	defer ResetApp()
	defer ResetSession()
	defer ClearTranscript()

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

	InitSession(context.Background(), c, InitSessionOptions{
		StartDaemon: starter,
	})

	// 1. StartDaemon when already running
	h, err := StartDaemon(context.Background())
	if err != nil {
		t.Fatalf("StartDaemon when healthy: %v", err)
	}

	if h.PID != 12345 {
		t.Fatalf("expected PID 12345, got %d", h.PID)
	}

	if spawnCalls.Load() != 0 {
		t.Fatalf("expected no spawn calls when already healthy, got %d", spawnCalls.Load())
	}

	if GetApp().DaemonStatus != DaemonConnected {
		t.Fatalf("expected DaemonConnected, got %v", GetApp().DaemonStatus)
	}

	// 2. StopDaemon
	if err := StopDaemon(context.Background()); err != nil {
		t.Fatalf("StopDaemon: %v", err)
	}

	if shutdownCalls.Load() != 1 {
		t.Fatalf("expected 1 shutdown call, got %d", shutdownCalls.Load())
	}

	if GetApp().DaemonStatus != DaemonDisconnected {
		t.Fatalf("expected DaemonDisconnected after stop, got %v", GetApp().DaemonStatus)
	}

	// 3. StartDaemon when offline
	h, err = StartDaemon(context.Background())
	if err != nil {
		t.Fatalf("StartDaemon when offline: %v", err)
	}

	if h.PID != 12345 {
		t.Fatalf("expected PID 12345, got %d", h.PID)
	}

	if spawnCalls.Load() != 1 {
		t.Fatalf("expected 1 spawn call after start, got %d", spawnCalls.Load())
	}

	if GetApp().DaemonStatus != DaemonConnected {
		t.Fatalf("expected DaemonConnected after start, got %v", GetApp().DaemonStatus)
	}

	// 4. RestartDaemon
	h, err = RestartDaemon(context.Background())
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

	if GetApp().DaemonStatus != DaemonConnected {
		t.Fatalf("expected DaemonConnected after restart, got %v", GetApp().DaemonStatus)
	}
}

func TestDisconnectDetectionInSessionsWatcher(t *testing.T) {
	ResetApp()
	ResetSession()

	defer ResetApp()
	defer ResetSession()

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

	InitSession(ctx, c, InitSessionOptions{})

	// Daemon is connected initially
	SetDaemonStatus(DaemonConnected)

	// Make daemon unhealthy
	healthy.Store(false)

	// Wait for watcher to detect disconnect
	deadline := time.Now().Add(2 * time.Second)
	disconnected := false
	for time.Now().Before(deadline) {
		if state := GetApp(); state.DaemonStatus == DaemonDisconnected && state.DaemonRetryAttempt == 1 &&
			!state.DaemonNextRetry.IsZero() && state.DaemonStatusDetail == "" {
			disconnected = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if !disconnected {
		t.Fatalf("expected watcher to detect disconnect and set DaemonDisconnected, got %v", GetApp().DaemonStatus)
	}

	// Now make daemon healthy again
	healthy.Store(true)

	// Wait for passive reconnection
	deadline = time.Now().Add(2 * time.Second)
	reconnected := false
	for time.Now().Before(deadline) {
		if GetApp().DaemonStatus == DaemonConnected {
			reconnected = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if !reconnected {
		t.Fatalf("expected watcher to passively reconnect and set DaemonConnected, got %v", GetApp().DaemonStatus)
	}
}

func TestResetSessionWaitsForDaemonWatcherAndBlocksStaleDisconnect(t *testing.T) {
	ResetApp()
	ResetSession()

	defer ResetApp()
	defer ResetSession()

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

	InitSession(context.Background(), c, InitSessionOptions{})
	SetDaemonStatus(DaemonConnected)

	select {
	case <-healthStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for daemon health check to start")
	}

	ResetSession()

	select {
	case <-healthFinished:
	default:
		t.Fatal("ResetSession returned while daemon health watcher was still running")
	}

	ResetApp()

	if got := GetApp().DaemonStatus; got != DaemonConnected {
		t.Fatalf("DaemonStatus after ResetSession+ResetApp = %q, want %q", got, DaemonConnected)
	}
}
