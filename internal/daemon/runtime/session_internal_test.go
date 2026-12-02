package runtime

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

type deleteTreeGate struct {
	session.Store
	once   sync.Once
	read   chan struct{}
	resume chan struct{}
}

func (g *deleteTreeGate) Get(ctx context.Context, id string) (*session.Session, error) {
	g.once.Do(func() {
		close(g.read)

		select {
		case <-g.resume:
		case <-ctx.Done():
		}
	})

	return g.Store.Get(ctx, id)
}

func TestDeleteSessionTreeDoesNotDeadlockReload(t *testing.T) {
	ctx := t.Context()
	gate := &deleteTreeGate{read: make(chan struct{}), resume: make(chan struct{})}
	pool := gateway.NewPool()
	m := NewManager(ManagerConfig{
		GatewayPool:           pool,
		Logger:                log.Default(),
		Publisher:             broker.New(),
		Metrics:               metrics.NewLive(nil, nil),
		DisableMCPAutoConnect: true,
		NewSessionStore: func(ctx context.Context, db *sql.DB) (session.Store, error) {
			store, err := session.NewStore(ctx, db)
			gate.Store = store

			return gate, err
		},
	})
	t.Cleanup(func() {
		if err := errors.Join(m.Close(), pool.Close()); err != nil {
			t.Error(err)
		}
	})

	rt, err := m.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	parent := &session.Session{ID: uuid.NewString(), WorkDir: rt.Dir()}
	child := &session.Session{
		ID:       uuid.NewString(),
		ParentID: parent.ID,
		WorkDir:  rt.Dir(),
	}

	for _, s := range []*session.Session{parent, child} {
		if err := gate.Save(ctx, s); err != nil {
			t.Fatal(err)
		}
	}

	deleted := make(chan error, 1)
	go func() { deleted <- rt.DeleteSession(ctx, parent.ID) }()

	select {
	case <-gate.read:
	case <-time.After(5 * time.Second):
		t.Fatal("delete did not read the cold parent")
	}

	writer := make(chan error, 1)
	go func() { writer <- rt.ApplyReload(ctx, func(func() error) error { return nil }) }()

	testutil.Eventually(t, 5*time.Second, "reload writer queued", func() error {
		if !rt.reloadMu.TryRLock() {
			return nil
		}
		rt.reloadMu.RUnlock()

		return errors.New("read lock still available")
	})
	close(gate.resume)

	for _, result := range []chan error{writer, deleted} {
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("reload or recursive deletion did not complete")
		}
	}

	if _, err := gate.Get(ctx, child.ID); !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("child was not deleted: %v", err)
	}
}
