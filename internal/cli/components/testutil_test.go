package components

import (
	"testing"

	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

// renderComponent renders nodes in a fixed-height terminal of the given width,
// re-rendering the same container so assertions can compare states.
func renderComponent(t *testing.T, st *controller.Controller, width int) func(kx.Node) string {
	t.Helper()
	env := testutils.NewEnv(t, width, 24)

	return func(node kx.Node) string { return env.Render(controller.Provider(st, node)) }
}

func testStore(t testing.TB) *controller.Controller {
	t.Helper()
	st := controller.New()
	t.Cleanup(st.Close)

	return st
}
