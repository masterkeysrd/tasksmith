package runtime

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
)

func TestManagerSnapshotsAndClose(t *testing.T) {
	testutils.SetupXDG(t, "manager-snapshot")
	m := testManager(t, gateway.NewPool())

	ctx := t.Context()
	if _, err := m.Open(ctx, " "); !errors.Is(err, ErrEmptyWorkspace) || !errs.IsKind(err, errs.Invalid) {
		t.Fatalf("empty workspace: %v", err)
	}

	rt, err := m.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := rt.Workspace().RootDir()
	names := make(chan []string, 1)
	m.mu.Lock()
	go func() { names <- m.Names() }()

	select {
	case snapshot := <-names:
		m.mu.Unlock()

		if !slices.Equal(snapshot, []string{root}) {
			t.Fatalf("unexpected snapshot: %v", snapshot)
		}
		snapshot[0] = "changed"
	case <-time.After(5 * time.Second):
		m.mu.Unlock()
		t.Fatal("Names blocked on the manager mutex")
	}

	if !slices.Equal(m.Names(), []string{root}) || !slices.Equal(m.all(), []*Workspace{rt}) {
		t.Fatal("manager did not retain the published workspace")
	}

	if err := m.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Open(ctx, root); !errors.Is(err, ErrClosed) || !errs.IsKind(err, errs.Internal) {
		t.Fatalf("open after close: %v", err)
	}

	if len(m.all()) != 0 || len(m.Names()) != 0 {
		t.Fatal("closed manager retained resident workspaces")
	}
}
