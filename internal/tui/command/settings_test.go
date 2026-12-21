package command

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	coretestutils "github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
)

type settingsFixture struct {
	mu       sync.Mutex
	response api.SettingsResponse
	patches  []api.UpdateSettingsRequest
	patchErr string
}

func settingsFixtureResponse() api.SettingsResponse {
	commit := api.DefaultCommitAttribution
	pr := ""
	tips := true
	icons := api.DefaultIconsMode

	return api.SettingsResponse{
		Global: api.Settings{
			Attribution: &api.AttributionSettings{Commit: &commit},
			CLI:         &api.CLISettings{Tips: &tips, Icons: &icons},
		},
		Effective: api.Settings{
			Attribution: &api.AttributionSettings{Commit: &commit, PR: &pr},
			Prompts: &api.PromptSettings{
				Features: map[string]bool{"mermaid": true, "math": true},
				Append:   []string{},
			},
			CLI: &api.CLISettings{Tips: &tips, Icons: &icons},
		},
		Defaults: api.SettingsDefaults{
			CommitAttribution: api.DefaultCommitAttribution,
			PRAttribution:     api.DefaultPRAttribution,
			PromptFeatures: []api.PromptFeatureInfo{
				{Name: "mermaid", DefaultEnabled: true, Description: "Mermaid diagrams"},
				{Name: "math", DefaultEnabled: true, Description: "LaTeX math"},
			},
			TipsDefault:  true,
			IconsDefault: api.DefaultIconsMode,
		},
		Paths: api.SettingsPaths{
			Global:  "~/.config/tasksmith/settings.json",
			Project: "~/.local/share/tasksmith/workspaces/hash/settings.json",
		},
	}
}

func newSettingsFixture(t *testing.T, st *controller.Controller) *settingsFixture {
	t.Helper()
	f := &settingsFixture{response: settingsFixtureResponse()}

	c, err := client.New(
		"/tmp/settings-test.sock",
		client.WithCWD("/test-workspace"),
		client.WithHTTPClient(&http.Client{Transport: f}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	st.InitSession(context.Background(), c, controller.InitSessionOptions{})

	return f
}

func (f *settingsFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodGet && req.URL.Path == "/v1/events" {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}

	if req.Method == http.MethodGet && req.URL.Path == "/v1/settings" {
		f.mu.Lock()
		resp := f.response.Clone()
		f.mu.Unlock()

		return sandboxJSONResponse(http.StatusOK, resp)
	}

	if req.Method == http.MethodPatch && req.URL.Path == "/v1/settings" {
		var patch api.UpdateSettingsRequest
		if err := json.NewDecoder(req.Body).Decode(&patch); err != nil {
			return sandboxJSONResponse(http.StatusBadRequest, api.Error{
				Kind:    api.ErrKindInvalid,
				Code:    api.ErrCodeBadRequest,
				Message: err.Error(),
			})
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		if f.patchErr != "" {
			return sandboxJSONResponse(http.StatusBadRequest, api.Error{
				Kind:    api.ErrKindInvalid,
				Code:    api.ErrCodeBadRequest,
				Message: f.patchErr,
			})
		}

		f.patches = append(f.patches, patch)

		if patch.CLI != nil {
			if patch.CLI.Tips.Set {
				var next bool
				if patch.CLI.Tips.Value != nil {
					next = *patch.CLI.Tips.Value
				} else {
					next = f.response.Defaults.TipsDefault
				}

				if f.response.Global.CLI == nil {
					f.response.Global.CLI = &api.CLISettings{}
				}

				if f.response.Effective.CLI == nil {
					f.response.Effective.CLI = &api.CLISettings{}
				}

				f.response.Global.CLI.Tips = &next
				f.response.Effective.CLI.Tips = &next
			}

			if patch.CLI.Icons.Set {
				var next string
				if patch.CLI.Icons.Value != nil {
					next = *patch.CLI.Icons.Value
				} else {
					next = f.response.Defaults.IconsDefault
				}

				if f.response.Global.CLI == nil {
					f.response.Global.CLI = &api.CLISettings{}
				}

				if f.response.Effective.CLI == nil {
					f.response.Effective.CLI = &api.CLISettings{}
				}

				f.response.Global.CLI.Icons = &next
				f.response.Effective.CLI.Icons = &next
			}
		}

		return sandboxJSONResponse(http.StatusOK, f.response.Clone())
	}

	return &http.Response{
		StatusCode: http.StatusNotFound,
		Body:       io.NopCloser(strings.NewReader(`{"error":"not found"}`)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}, nil
}

func TestSettingsCommandArgsAndRegistration(t *testing.T) {
	st := testStore(t)
	reg := NewRegistry(st)

	if err := reg.Execute("/settings extra"); err == nil {
		t.Fatal("expected error when running /settings with args, got nil")
	} else if !strings.Contains(err.Error(), "does not accept arguments") {
		t.Fatalf("unexpected error message: %v", err)
	}

	cmd, ok := reg.Lookup("settings")
	if !ok || cmd.Name != "settings" {
		t.Fatalf("expected /settings registered, ok=%v", ok)
	}

	aliasCmd, ok := reg.Lookup("config")
	if !ok || aliasCmd.Name != "settings" {
		t.Fatalf("expected /config alias to resolve to settings, ok=%v", ok)
	}
}

func TestSettingsCommandEnqueuesSlot(t *testing.T) {
	uiStore := testStore(t)
	coretestutils.SetupXDG(t, "settings-enqueue")
	newSettingsFixture(t, uiStore)

	reg := NewRegistry(uiStore)
	if err := reg.Execute("/settings"); err != nil {
		t.Fatalf("Execute /settings: %v", err)
	}

	slot := uiStore.Slot.Get()
	if slot.Active == nil || slot.Active.Kind != state.SlotKindPicker {
		t.Fatalf("expected picker slot enqueued, got %+v", slot.Active)
	}
}

func TestSettingsBrowserSyncsTipsAndHandlesErrorsAndClose(t *testing.T) {
	st := testStore(t)
	coretestutils.SetupXDG(t, "settings-browser")
	f := newSettingsFixture(t, st)

	view := controller.Provider(st, SettingsBrowser.Props(SlotProps{SlotID: "slot-settings"}))
	app := testutils.StartApp(t, view, 100, 30)
	t.Cleanup(app.Stop)

	app.WaitFor(func(txt string) bool {
		return strings.Contains(txt, "Settings") &&
			strings.Contains(txt, "Commit attribution") &&
			strings.Contains(txt, "s Scope")
	})

	// Switch to Global scope, navigate to Interactive CLI tips, and toggle off.
	app.Press(key.Key{Code: 's', Text: "s"})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "scope: Project · [Global]") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: attribution.pr") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.tips") })
	app.Press(key.Key{Code: 't', Text: "t"})

	app.WaitFor(func(_ string) bool {
		return !st.App.Get().TipsEnabled
	})

	// Surface server validation errors inside the editor instead of crashing.
	f.mu.Lock()
	f.patchErr = "invalid setting value"
	f.mu.Unlock()

	app.Press(key.Key{Code: 't', Text: "t"})
	app.WaitFor(func(txt string) bool {
		return strings.Contains(txt, "invalid setting value")
	})

	// Esc dismisses and records transcript command output.
	app.Press(key.Key{Code: key.KeyEscape})
	app.WaitFor(func(_ string) bool {
		return len(st.Transcript.Get().Items) > 0
	})
}

func TestSettingsBrowserSyncsIconsModeLive(t *testing.T) {
	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })
	t.Setenv("SSH_CONNECTION", "10.0.0.1 22 10.0.0.2 22")

	st := testStore(t)
	coretestutils.SetupXDG(t, "settings-browser-icons")
	newSettingsFixture(t, st)

	view := controller.Provider(st, SettingsBrowser.Props(SlotProps{SlotID: "slot-settings-icons"}))
	app := testutils.StartApp(t, view, 100, 30)
	t.Cleanup(app.Stop)

	app.WaitFor(func(txt string) bool {
		return strings.Contains(txt, "Settings") && strings.Contains(txt, "Icons")
	})

	app.WaitFor(func(_ string) bool {
		return st.App.Get().UsingIconFallback && icon.ResolvedMode() == icon.ModeUnicode
	})

	// Switch to Global, move to Icons, cycle auto -> nerd.
	app.Press(key.Key{Code: 's', Text: "s"})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "scope: Project · [Global]") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: attribution.pr") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.tips") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.copy_on_select") })
	app.Press(key.Key{Code: key.KeyDown})
	app.WaitFor(func(txt string) bool { return strings.Contains(txt, "key: cli.icons") })
	app.Press(key.Key{Code: ' ', Text: " "})

	app.WaitFor(func(_ string) bool {
		return icon.ResolvedMode() == icon.ModeNerd && !st.App.Get().UsingIconFallback
	})
}
