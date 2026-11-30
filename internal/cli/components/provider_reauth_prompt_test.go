package components

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestProviderReauthPromptViaSlot(t *testing.T) {
	st := testStore(t)

	var launched string
	st.SetProviderAuthLauncher(func(provider string) {
		launched = provider
	})

	req := state.ProviderReauthRequest{
		Provider: "codex",
		Message:  `Authentication for provider "codex" has expired. Run /login codex to sign in again.`,
	}
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		ID:   "reauth-codex",
		Kind: state.SlotKindProviderReauth,
		Data: req,
	}))

	app := testutils.NewApp(t, controller.Provider(st, Slot()), 100, 24)

	out := app.WaitFor(func(s string) bool {
		return strings.Contains(s, "Codex sign-in required") &&
			strings.Contains(s, "Sign in to Codex now") &&
			strings.Contains(s, "Dismiss")
	})
	if !strings.Contains(out, `Authentication for provider "codex" has expired`) {
		t.Fatalf("expected expired message in prompt output:\n%s", out)
	}

	app.Press(key.Key{Code: key.KeyEnter})

	if launched != "codex" {
		t.Fatalf("LaunchProviderAuth called with %q, want codex", launched)
	}

	if st.Slot.Get().Active != nil {
		t.Fatalf("expected slot removed after Enter, got %+v", st.Slot.Get().Active)
	}

	// Re-enqueue and verify Esc dismisses without launching sign-in.
	launched = ""
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		ID:   "reauth-codex",
		Kind: state.SlotKindProviderReauth,
		Data: req,
	}))
	app.WaitFor(func(s string) bool { return strings.Contains(s, "Sign in to Codex now") })
	app.Press(key.Key{Code: key.KeyEscape})

	if launched != "" {
		t.Fatalf("Esc should not launch sign-in, got %q", launched)
	}

	if st.Slot.Get().Active != nil {
		t.Fatalf("expected slot removed after Esc, got %+v", st.Slot.Get().Active)
	}
}

func TestWarningPreviewProviderRuntimeAuth(t *testing.T) {
	title, body, fix := warningPreview(state.WarningItem{
		Source:  "Workspace",
		Message: `provider "codex": authentication session expired — run /login codex to re-authenticate`,
	})
	if title != `provider "codex"` || body != "authentication session expired" ||
		fix != "/login codex to re-authenticate" {
		t.Fatalf("warningPreview(expired) = (%q, %q, %q)", title, body, fix)
	}

	title, body, fix = warningPreview(state.WarningItem{
		Source:  "Workspace",
		Message: `provider "openai": API credential rejected (401 Unauthorized) — update your key or check /providers`,
	})
	if title != `provider "openai"` || body != "API credential rejected (401 Unauthorized)" ||
		fix != "update your key or check /providers" {
		t.Fatalf("warningPreview(invalid) = (%q, %q, %q)", title, body, fix)
	}
}
