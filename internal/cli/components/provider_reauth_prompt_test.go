package components_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestProviderReauthPromptViaSlot(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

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

	app := testutils.NewApp(t, controller.Provider(st, components.Slot()), 100, 24)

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
	tests := []struct {
		name  string
		auth  gateway.ProviderAuthError
		title string
		body  string
		fix   string
	}{
		{
			name:  "expired OAuth",
			auth:  gateway.ProviderAuthError{Provider: "codex", OAuth: true},
			title: "Provider sign-in",
			body:  `Authentication for provider "codex" has expired.`,
			fix:   "Run /login codex (or `tasksmith auth login codex`) to sign in again.",
		},
		{
			name:  "rejected API key",
			auth:  gateway.ProviderAuthError{Provider: "openai"},
			title: "Provider API credential",
			body:  `Authentication failed for provider "openai" (401 Unauthorized).`,
			fix:   "Check its API key or run /providers.",
		},
		{
			name: "missing OAuth",
			auth: gateway.ProviderAuthError{
				Provider: "codex",
				OAuth:    true,
				Cause:    gateway.ErrMissingCredential,
			},
			title: "Provider sign-in",
			body:  `Provider "codex" requires sign-in.`,
			fix:   "Run /login codex (or `tasksmith auth login codex`) to authenticate.",
		},
		{
			name:  "missing API key",
			auth:  gateway.ProviderAuthError{Provider: "openai", Cause: gateway.ErrMissingCredential},
			title: "Provider API credential",
			body:  `Provider "openai" is missing its API credential.`,
			fix:   "Check its API key or run /providers.",
		},
		{
			name: "missing API key with detail",
			auth: gateway.ProviderAuthError{
				Provider: "genai",
				Cause:    fmt.Errorf(`%w: provider "genai" requires an API key`, gateway.ErrMissingCredential),
			},
			title: "Provider API credential",
			body:  `gateway: missing required authentication credential: provider "genai" requires an API key.`,
			fix:   "Update its credential or run /providers.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := controller.New()
			t.Cleanup(st.Close)
			st.Workspace.Update(kites.Bind((*state.WorkspaceState).SetWarnings, state.WorkspaceWarnings{
				Warnings: []string{tt.auth.UserMessage()},
			}))
			components.OpenWarnings(st)

			app := testutils.NewApp(t, controller.Provider(st, components.Slot()), 100, 24)
			out := strings.Join(testutils.TrimmedLines(testutils.SurfaceTextKeepBlanks(app.Backend)), "\n")

			want := tt.title + "\n    " + tt.body + "\n    Fix: " + tt.fix
			if !strings.Contains(out, want) {
				t.Fatalf("warning preview missing %q:\n%s", want, out)
			}
		})
	}
}
