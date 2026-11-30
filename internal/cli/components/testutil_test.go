package components

import (
	"testing"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

// renderComponent renders nodes in a fixed-height terminal of the given width,
// re-rendering the same container so assertions can compare states.
func renderComponent(t *testing.T, st *store.Store, width int) func(kitex.Node) string {
	t.Helper()
	env := testutils.NewEnv(t, width, 24)

	return func(node kitex.Node) string { return env.Render(store.Provider(st, node)) }
}

func testStore(t testing.TB) *store.Store {
	t.Helper()
	st := store.New()
	t.Cleanup(st.Close)

	return st
}
