package command

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	coretestutils "github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

type sandboxFixture struct {
	mu       sync.Mutex
	response api.SandboxResponse
}

func sandboxResponse() api.SandboxResponse {
	tr := true
	fa := false

	return api.SandboxResponse{
		Project: api.SandboxSettings{
			Mode:              api.SandboxNative,
			FailIfUnavailable: &fa,
			ExcludedCommands:  []string{"git commit *"},
		},
		Global: api.SandboxSettings{AllowUnsandboxed: &tr},
		Effective: api.SandboxSettings{
			Mode:              api.SandboxNative,
			FailIfUnavailable: &fa,
			AllowUnsandboxed:  &tr,
			AutoAllowBash:     &fa,
		},
		Availability: api.SandboxAvailability{
			Available: true,
			Backend:   "seatbelt",
		},
		ResolvedPaths: api.SandboxResolvedPaths{
			WorkDir:    "/repo",
			AllowWrite: []string{"/repo"},
		},
	}
}

func newSandboxFixture(t *testing.T, st *controller.Controller) *sandboxFixture {
	t.Helper()
	f := &sandboxFixture{response: sandboxResponse()}

	c, err := client.New(
		"/tmp/sandbox-test.sock",
		client.WithCWD("/test-workspace"),
		client.WithHTTPClient(&http.Client{Transport: f}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}
	st.InitSession(context.Background(), c, controller.InitSessionOptions{})

	return f
}

func (f *sandboxFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodGet && req.URL.Path == "/v1/events" {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}

	if req.Method == http.MethodGet && req.URL.Path == "/v1/sandbox" {
		f.mu.Lock()
		resp := f.response
		f.mu.Unlock()

		return sandboxJSONResponse(http.StatusOK, resp)
	}

	return sandboxJSONResponse(http.StatusNotFound, map[string]string{"error": "not found"})
}

func (f *sandboxFixture) setResponse(resp api.SandboxResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.response = resp
}

func sandboxJSONResponse(status int, v any) (*http.Response, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}

	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(string(raw))),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}, nil
}

func TestSandboxCommandArgsValidation(t *testing.T) {
	st := testStore(t)

	reg := NewRegistry(st)

	if err := reg.Execute("/sandbox extra"); err == nil {
		t.Fatal("expected error when running /sandbox with args, got nil")
	} else if !strings.Contains(err.Error(), "does not accept arguments") {
		t.Fatalf("unexpected error message: %v", err)
	}

	cmd, ok := reg.Lookup("sandbox")
	if !ok || cmd.Name != "sandbox" {
		t.Fatalf("expected /sandbox to be registered, ok=%v", ok)
	}

	if cmd.Usage != "/sandbox" || cmd.Description == "" {
		t.Errorf("unexpected usage/description: %q / %q", cmd.Usage, cmd.Description)
	}
}

func TestSandboxCommandEnqueuesSlot(t *testing.T) {
	uiStore := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	newSandboxFixture(t, uiStore)

	reg := NewRegistry(uiStore)
	if err := reg.Execute("/sandbox"); err != nil {
		t.Fatalf("Execute /sandbox: %v", err)
	}

	st := uiStore.Slot.Get()
	if st.Active == nil || st.Active.Kind != state.SlotKindPicker {
		t.Fatalf("expected picker slot to be enqueued, got %+v", st.Active)
	}
}

func TestSandboxLockedKnobs(t *testing.T) {
	tr := true
	fa := false

	// A global failIfUnavailable=true locks Project only; Global stays
	// editable so the lock can always be undone where it was written.
	resp := sandboxResponse()
	resp.Global.FailIfUnavailable = &tr

	locked := sandboxLockedKnobs(resp)
	if reason := locked[api.ScopeProject][components.KnobFailIfUnavailable]; !strings.Contains(
		reason,
		"global scope pins it on",
	) {
		t.Fatalf("expected failIfUnavailable locked for project scope, got %q", reason)
	}

	if _, ok := locked[api.ScopeGlobal][components.KnobFailIfUnavailable]; ok {
		t.Fatal("global scope must never be locked")
	}

	// A project-pinned value never locks the Project scope itself: the scope
	// that wrote the setting must always be able to undo it.
	resp = sandboxResponse()

	resp.Project.FailIfUnavailable = &tr
	if _, ok := sandboxLockedKnobs(resp)[api.ScopeProject][components.KnobFailIfUnavailable]; ok {
		t.Fatal("project scope must not lock itself")
	}

	if _, ok := sandboxLockedKnobs(resp)[api.ScopeGlobal][components.KnobFailIfUnavailable]; ok {
		t.Fatal("a project lock must not lock global scope")
	}

	// Nothing pinned: nothing locked.
	resp = sandboxResponse()
	for scope, knobs := range sandboxLockedKnobs(resp) {
		if len(knobs) != 0 {
			t.Fatalf("expected no locks for scope %q, got %+v", scope, knobs)
		}
	}

	// A global allowUnsandboxed=false locks Project only.
	resp = sandboxResponse()
	resp.Global.AllowUnsandboxed = &fa

	locked = sandboxLockedKnobs(resp)
	if reason := locked[api.ScopeProject][components.KnobAllowUnsandboxed]; !strings.Contains(
		reason,
		"global scope pins it off",
	) {
		t.Fatalf("expected allowUnsandboxed locked for project scope, got %q", reason)
	}

	if _, ok := locked[api.ScopeGlobal][components.KnobAllowUnsandboxed]; ok {
		t.Fatal("global scope must never be locked")
	}

	// A restricted workspace forces allowUnsandboxed off for Project even
	// when no scope pinned it explicitly, and the reason names the posture.
	resp = sandboxResponse()
	resp.Restricted = true

	locked = sandboxLockedKnobs(resp)
	if reason := locked[api.ScopeProject][components.KnobAllowUnsandboxed]; !strings.Contains(
		reason,
		"workspace trust posture",
	) {
		t.Fatalf("expected allowUnsandboxed forced off by trust posture, got %q", reason)
	}

	if _, ok := locked[api.ScopeGlobal][components.KnobAllowUnsandboxed]; ok {
		t.Fatal("restricted posture must not lock global scope edits")
	}

	// Restricted posture plus a project-pinned false still reports the trust
	// floor rather than misattributing the lock to the project scope.
	resp = sandboxResponse()
	resp.Restricted = true

	resp.Project.AllowUnsandboxed = &fa
	if reason := sandboxLockedKnobs(resp)[api.ScopeProject][components.KnobAllowUnsandboxed]; !strings.Contains(
		reason,
		"workspace trust posture",
	) {
		t.Fatalf("expected trust-posture reason over project attribution, got %q", reason)
	}
}

func TestSandboxBrowserViewUnavailable(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	f := newSandboxFixture(t, st)
	resp := sandboxResponse()
	resp.Availability = api.SandboxAvailability{
		Available:   false,
		Backend:     "bubblewrap",
		Error:       "bwrap: setting up uid map: Permission denied",
		Remediation: "on Ubuntu 24.04 run: sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0",
	}
	f.setResponse(resp)

	env := testutils.NewEnv(t, 100, 30)
	env.Render(controller.Provider(st, SandboxBrowser.Props(SlotProps{SlotID: "slot-sandbox-ua"})))

	text, ok := waitForRender(t, env.Environment, "bubblewrap unavailable")
	if !ok {
		t.Fatalf("missing unavailable backend:\n%s", text)
	}

	wrapped := strings.Join(testutils.TrimmedLines(text), " ")
	if !strings.Contains(wrapped, "Fix: on Ubuntu 24.04 run: sudo sysctl") {
		t.Fatalf("expected remediation line in unavailable-state view:\n%s", text)
	}
}
