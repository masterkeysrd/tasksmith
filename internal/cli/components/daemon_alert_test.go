package components

import (
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/cli/store"
)

func TestDaemonAlert(t *testing.T) {
	st := testStore(t)

	render := renderComponent(t, st, 100)

	// 1. DaemonConnected -> empty
	st.SetDaemonStatus(store.DaemonConnected)

	if got := render(DaemonAlert()); got != "" {
		t.Fatalf("expected empty alert when connected, got %q", got)
	}

	// 2. DaemonDisconnected -> shows offline message
	st.SetDaemonStatus(store.DaemonDisconnected)

	got := render(DaemonAlert())
	if !strings.Contains(got, "Brain Daemon is offline") {
		t.Fatalf("expected offline alert title, got %q", got)
	}

	if !strings.Contains(got, "Waiting to reconnect automatically, or run /daemon restart") {
		t.Fatalf("expected offline alert help text, got %q", got)
	}

	// 3. DaemonRestarting -> shows restarting message
	st.SetDaemonStatus(store.DaemonRestarting)

	got = render(DaemonAlert())
	if !strings.Contains(got, "Restarting Brain Daemon...") {
		t.Fatalf("expected restarting alert title, got %q", got)
	}

	if !strings.Contains(got, "Spawning background process and syncing session state") {
		t.Fatalf("expected restarting alert help text, got %q", got)
	}

	st.SetDaemonReconnectState(store.DaemonDisconnected, "", 2, time.Now().Add(3*time.Second))

	if out := render(DaemonAlert()); !strings.Contains(out, "Retrying in 3s (attempt 2) · or run /daemon restart") {
		t.Fatalf("missing countdown: %q", out)
	}

	st.SetDaemonReconnectState(store.DaemonDisconnected, "Checking daemon connection...", 3, time.Time{})

	if out := render(DaemonAlert()); !strings.Contains(out, "Checking daemon connection (attempt 3)...") {
		t.Fatalf("missing probe text: %q", out)
	}

	st.SetDaemonReconnectState(store.DaemonRestarting, "Syncing session state...", 0, time.Time{})

	if out := render(DaemonAlert()); !strings.Contains(out, "Syncing session state...") {
		t.Fatalf("missing restart phase: %q", out)
	}

	// 4. Hidden when slot is active
	st.SetDaemonStatus(store.DaemonDisconnected)
	st.EnqueueSlot(store.SlotItem{
		ID:   "test-slot",
		Kind: store.SlotKindPicker,
	})

	if got := render(DaemonAlert()); got != "" {
		t.Fatalf("expected empty alert when slot is active, got %q", got)
	}
}
