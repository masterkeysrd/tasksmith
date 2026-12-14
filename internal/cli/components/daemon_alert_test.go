package components

import (
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func TestDaemonAlert(t *testing.T) {
	st := testStore(t)

	render := renderComponent(t, st, 100)

	// 1. DaemonConnected -> empty
	st.App.Update(kites.Bind((*state.AppState).SetDaemonStatus, state.DaemonConnected))

	if got := render(DaemonAlert()); got != "" {
		t.Fatalf("expected empty alert when connected, got %q", got)
	}

	// 2. DaemonDisconnected -> shows offline message
	st.App.Update(kites.Bind((*state.AppState).SetDaemonStatus, state.DaemonDisconnected))

	got := render(DaemonAlert())
	if !strings.Contains(got, "┃ ⚠ Brain Daemon is offline") {
		t.Fatalf("expected offline alert title with thick left border, got %q", got)
	}

	if !strings.Contains(got, "┃ Waiting to reconnect automatically, or run /daemon restart") {
		t.Fatalf("expected offline alert help text with thick left border, got %q", got)
	}

	// 3. DaemonRestarting -> shows restarting message
	st.App.Update(kites.Bind((*state.AppState).SetDaemonStatus, state.DaemonRestarting))

	got = render(DaemonAlert())
	if !strings.Contains(got, "┃ ↻ Restarting Brain Daemon...") {
		t.Fatalf("expected restarting alert title with thick left border, got %q", got)
	}

	if !strings.Contains(got, "┃ Spawning background process and syncing session state") {
		t.Fatalf("expected restarting alert help text with thick left border, got %q", got)
	}

	st.App.Update(kites.Bind((*state.AppState).SetDaemonReconnectState, state.DaemonConnectionState{
		Status:    state.DaemonDisconnected,
		Attempt:   2,
		NextRetry: time.Now().Add(3 * time.Second),
	}))

	if out := render(DaemonAlert()); !strings.Contains(out, "Retrying in 3s (attempt 2) · or run /daemon restart") {
		t.Fatalf("missing countdown: %q", out)
	}

	st.App.Update(kites.Bind((*state.AppState).SetDaemonReconnectState, state.DaemonConnectionState{
		Status:  state.DaemonDisconnected,
		Detail:  "Checking daemon connection...",
		Attempt: 3,
	}))

	if out := render(DaemonAlert()); !strings.Contains(out, "Checking daemon connection (attempt 3)...") {
		t.Fatalf("missing probe text: %q", out)
	}

	st.App.Update(kites.Bind((*state.AppState).SetDaemonReconnectState, state.DaemonConnectionState{
		Status: state.DaemonRestarting,
		Detail: "Syncing session state...",
	}))

	if out := render(DaemonAlert()); !strings.Contains(out, "Syncing session state...") {
		t.Fatalf("missing restart phase: %q", out)
	}

	// 4. Hidden when slot is active
	st.App.Update(kites.Bind((*state.AppState).SetDaemonStatus, state.DaemonDisconnected))
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		ID:   "test-slot",
		Kind: state.SlotKindPicker,
	}))

	if got := render(DaemonAlert()); got != "" {
		t.Fatalf("expected empty alert when slot is active, got %q", got)
	}
}
