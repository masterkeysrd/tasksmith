package runtime

import (
	"errors"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
)

func TestSweepIdleShrinksMemoryWhenWorkspaceBecomesEmpty(t *testing.T) {
	ctx := t.Context()
	workDir := t.TempDir()
	pool := gateway.NewPool()
	m := NewManager(ManagerConfig{
		GatewayPool:           pool,
		Logger:                log.Default(),
		Publisher:             broker.New(),
		Metrics:               metrics.NewLive(nil, nil),
		DisableMCPAutoConnect: true,
	})
	t.Cleanup(func() {
		if err := errors.Join(m.Close(), pool.Close()); err != nil {
			t.Error(err)
		}
	})

	rt, err := m.Open(ctx, workDir)
	if err != nil {
		t.Fatal(err)
	}

	if rt.db == nil {
		t.Fatal("expected workspace sqlite DB to be initialized")
	}

	active, created, err := rt.CreateSession(ctx, api.CreateSessionRequest{Title: "active"})
	if err != nil || !created {
		t.Fatalf("create active session: created=%t, err=%v", created, err)
	}

	active.Lock()
	active.UpdatedAt = time.Now().Add(time.Hour)
	active.Unlock()

	idle, created, err := rt.CreateSession(ctx, api.CreateSessionRequest{Title: "idle"})
	if err != nil || !created {
		t.Fatalf("create idle session: created=%t, err=%v", created, err)
	}

	// Evict only the idle session while a live session remains; shrink_memory should be skipped.
	rt.sweepIdle(time.Now().Add(time.Minute))

	if !idle.IsClosing() {
		t.Fatal("expected idle session to be closed after sweep")
	}

	if active.IsClosing() {
		t.Fatal("expected active session to remain open after partial sweep")
	}

	if got := rt.sessions.Snapshot().Len(); got != 1 {
		t.Fatalf("live session count = %d, want 1", got)
	}

	// Evict the remaining session so the workspace reaches zero live sessions and runs PRAGMA shrink_memory.
	rt.sweepIdle(time.Now().Add(2 * time.Hour))

	if !active.IsClosing() {
		t.Fatal("expected remaining session to be closed after sweep")
	}

	if got := rt.sessions.Snapshot().Len(); got != 0 {
		t.Fatalf("live session count = %d, want 0", got)
	}

	// Sweeping an already-empty workspace should also be a clean no-op.
	rt.sweepIdle(time.Now().Add(3 * time.Hour))

	if err := rt.db.PingContext(ctx); err != nil {
		t.Fatalf("sqlite DB ping after shrink_memory: %v", err)
	}

	restored, err := rt.GetSession(ctx, idle.ID)
	if err != nil {
		t.Fatalf("restore evicted session after shrink_memory: %v", err)
	}

	if restored.ID != idle.ID {
		t.Fatalf("restored session ID = %q, want %q", restored.ID, idle.ID)
	}
}
