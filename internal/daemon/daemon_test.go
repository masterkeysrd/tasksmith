package daemon_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
)

type closeTestOAuthDriver struct {
	auth.BrowserOAuthDriver
	closeErr error
	closes   int
}

func (d *closeTestOAuthDriver) Close() error {
	d.closes++
	return d.closeErr
}

func TestDaemonCloseAggregatesPoolAndOAuthDriverErrors(t *testing.T) {
	const provider = providers.ClaudeCodeName

	driver := &closeTestOAuthDriver{closeErr: errors.New("browser OAuth driver close failed")}
	dir := t.TempDir()
	t.Cleanup(xdg.ClearCache)
	t.Setenv("XDG_DATA_HOME", dir)
	xdg.ClearCache()

	pool := failingPool{closeErr: errors.New("gateway pool close failed")}

	d, err := daemon.New(daemon.Config{
		AuthConfig:  auth.ManagerConfig{BrowserDrivers: map[string]auth.BrowserOAuthDriver{provider: driver}},
		SocketPath:  filepath.Join(dir, "daemon.sock"),
		LockPath:    filepath.Join(dir, "daemon.lock"),
		GatewayPool: pool,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatal(err)
	}

	err = d.Close(t.Context())
	for _, want := range []error{pool.closeErr, driver.closeErr} {
		if !errors.Is(err, want) {
			t.Errorf("Close() = %v, want it to contain %v", err, want)
		}
	}

	if again := d.Close(t.Context()); again != err {
		t.Errorf("second Close() = %v, want the original result %v", again, err)
	}

	if driver.closes != 1 {
		t.Errorf("driver close count = %d, want 1", driver.closes)
	}
}

func TestConfigValidateAndDefaultPaths(t *testing.T) {
	testutils.SetupXDG(t, "tasksmith-daemon-cfg-test")

	sockPath, err := daemon.DefaultSocketPath()
	if err != nil || sockPath == "" {
		t.Fatalf("daemon.DefaultSocketPath() = (%q, %v)", sockPath, err)
	}

	lockPath, err := daemon.DefaultLockPath()
	if err != nil || lockPath == "" {
		t.Fatalf("daemon.DefaultLockPath() = (%q, %v)", lockPath, err)
	}

	pool := gateway.NewPool()
	logger := log.Default()

	tests := []struct {
		name string
		cfg  daemon.Config
	}{
		{
			name: "negative LockRetryTimeout",
			cfg: daemon.Config{
				SocketPath:       sockPath,
				LockPath:         lockPath,
				GatewayPool:      pool,
				Logger:           logger,
				LockRetryTimeout: -time.Millisecond,
			},
		},
		{
			name: "negative LockRetryInterval",
			cfg: daemon.Config{
				SocketPath:        sockPath,
				LockPath:          lockPath,
				GatewayPool:       pool,
				Logger:            logger,
				LockRetryInterval: -time.Millisecond,
			},
		},
		{
			name: "missing SocketPath",
			cfg: daemon.Config{
				LockPath:    lockPath,
				GatewayPool: pool,
				Logger:      logger,
			},
		},
		{
			name: "missing LockPath",
			cfg: daemon.Config{
				SocketPath:  sockPath,
				GatewayPool: pool,
				Logger:      logger,
			},
		},
		{
			name: "missing Logger",
			cfg: daemon.Config{
				SocketPath:  sockPath,
				LockPath:    lockPath,
				GatewayPool: pool,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); !errors.Is(err, daemon.ErrInvalidConfig) {
				t.Errorf("Validate() error = %v, want %v", err, daemon.ErrInvalidConfig)
			}

			if _, err := daemon.New(tc.cfg); !errors.Is(err, daemon.ErrInvalidConfig) {
				t.Errorf("daemon.New() error = %v, want %v", err, daemon.ErrInvalidConfig)
			}
		})
	}
}

func TestLockPathForSocket(t *testing.T) {
	testutils.SetupXDG(t, "tasksmith-lock-test")

	tests := []struct {
		socket string
		want   string
	}{
		{"/run/tasksmith/brain.sock", filepath.FromSlash("/run/tasksmith/brain.lock")},
		{"relative/brain.sock", filepath.FromSlash("relative/brain.lock")},
		{"/run/tasksmith/custom.sock", filepath.FromSlash("/run/tasksmith/custom.lock")},
		{"/run/tasksmith/odd", filepath.FromSlash("/run/tasksmith/odd.lock")},
		{`C:\Users\alice\brain.sock`, `C:\Users\alice\brain.lock`},
	}
	for _, tt := range tests {
		if got := daemon.LockPathForSocket(tt.socket); got != tt.want {
			t.Errorf("daemon.LockPathForSocket(%q) = %q, want %q", tt.socket, got, tt.want)
		}
	}

	pipeLock := daemon.LockPathForSocket(`\\.\pipe\tasksmith-dev`)
	if filepath.Base(pipeLock) != "tasksmith-dev.lock" {
		t.Errorf("daemon.LockPathForSocket(pipe) = %q, want base tasksmith-dev.lock", pipeLock)
	}

	if filepath.Dir(pipeLock) == `\\.\pipe` {
		t.Errorf("daemon.LockPathForSocket(pipe) returned invalid pipe filesystem path %q", pipeLock)
	}
}

type failingPool struct {
	gateway.Pool
	closeErr error
}

func (p failingPool) Close() error { return p.closeErr }

func TestFormatEventDiagnostics(t *testing.T) {
	sess := &session.Session{
		ID:    "test",
		State: session.NewState(),
		Diagnostics: []api.SessionDiagnostic{
			{
				Code:    "temperature_unsupported",
				Setting: "temperature",
				Message: "omitted",
			},
		},
	}
	want := api.SessionDiagnostic{Code: "temperature_unsupported", Setting: "temperature", Message: "omitted"}

	d := &daemon.Daemon{}

	event, err := d.FormatEvent(broker.Message{
		Topic: api.TopicSessions,
		Event: api.SessionUpdatedEvent{Session: session.ToAPISession(sess)},
	})
	if err != nil {
		t.Fatal(err)
	}

	payload, ok := event.Payload.(api.SessionUpdatedEvent)
	if !ok || len(payload.Session.Diagnostics) != 1 || payload.Session.Diagnostics[0] != want {
		t.Fatalf("event diagnostics: %+v", event.Payload)
	}
}

func TestToAPIEventTaskUpdated(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	rawMsg := broker.Message{
		ID:    "evt-1",
		Topic: api.SessionStreamTopic("sess-1"),
		Event: api.TaskUpdatedEvent{
			SessionID: "sess-1",
			Task: api.Task{
				ID:           "task-2",
				Kind:         "download",
				Title:        "fetch data",
				Status:       api.TaskStatusCompleted,
				ExitCode:     0,
				LogPath:      "/tmp/task-2.log",
				StartedAt:    now,
				FinishedAt:   now.Add(time.Second),
				DurationMs:   1000,
				Backgrounded: true,
			},
		},
	}

	d := &daemon.Daemon{}

	apiEv, err := d.FormatEvent(rawMsg)
	if err != nil {
		t.Fatalf("toAPIEvent error: %v", err)
	}

	if apiEv.Type != api.EventTaskUpdated {
		t.Fatalf("apiEv.Type = %q, want %q", apiEv.Type, api.EventTaskUpdated)
	}

	payload, ok := apiEv.Payload.(api.TaskUpdatedEvent)
	if !ok {
		t.Fatalf("expected api.TaskUpdatedEvent payload, got %T", apiEv.Payload)
	}

	if payload.SessionID != "sess-1" || payload.Task.ID != "task-2" || payload.Task.Status != api.TaskStatusCompleted {
		t.Fatalf("unexpected TaskUpdatedEvent payload: %+v", payload)
	}
}

func TestToAPIEventStatusChanged(t *testing.T) {
	rawMsg := broker.Message{
		ID:    "evt-status-1",
		Topic: api.SessionStreamTopic("sess-1"),
		Event: api.StatusChangedEvent{
			SessionID: "sess-1",
			Status:    api.StatusExecuting,
		},
	}

	d := &daemon.Daemon{}

	apiEv, err := d.FormatEvent(rawMsg)
	if err != nil {
		t.Fatalf("FormatEvent error: %v", err)
	}

	if apiEv.Type != api.EventStatusChanged {
		t.Fatalf("apiEv.Type = %q, want %q", apiEv.Type, api.EventStatusChanged)
	}

	payload, ok := apiEv.Payload.(api.StatusChangedEvent)
	if !ok {
		t.Fatalf("expected api.StatusChangedEvent payload, got %T", apiEv.Payload)
	}

	if payload.SessionID != "sess-1" || payload.Status != api.StatusExecuting {
		t.Fatalf("unexpected StatusChangedEvent payload: %+v", payload)
	}
}

func TestToAPIEventTodosUpdated(t *testing.T) {
	rawMsg := broker.Message{
		ID:    "evt-todos-1",
		Topic: api.SessionStreamTopic("sess-todos"),
		Event: api.TodosUpdatedEvent{
			SessionID: "sess-todos",
			Todos: []api.TodoItem{
				{
					Content:    "Deploy",
					ActiveText: "Deploying",
					Status:     "completed",
				},
			},
		},
	}

	d := &daemon.Daemon{}

	apiEv, err := d.FormatEvent(rawMsg)
	if err != nil {
		t.Fatalf("FormatEvent error: %v", err)
	}

	if apiEv.Type != api.EventTodosUpdated {
		t.Fatalf("apiEv.Type = %q, want %q", apiEv.Type, api.EventTodosUpdated)
	}

	payload, ok := apiEv.Payload.(api.TodosUpdatedEvent)
	if !ok {
		t.Fatalf("expected api.TodosUpdatedEvent payload, got %T", apiEv.Payload)
	}

	if payload.SessionID != "sess-todos" || len(payload.Todos) != 1 || payload.Todos[0].Status != "completed" {
		t.Fatalf("unexpected TodosUpdatedEvent payload: %+v", payload)
	}
}

func newTestDaemon(t *testing.T) *daemon.Daemon {
	t.Helper()
	dir := t.TempDir()

	d, err := daemon.New(daemon.Config{
		SocketPath:            filepath.Join(dir, "brain.sock"),
		LockPath:              filepath.Join(dir, "brain.lock"),
		Logger:                log.Default(),
		DisableMCPAutoConnect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})

	return d
}
