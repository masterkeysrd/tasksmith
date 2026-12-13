package tui_test

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/command"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/test/integration/driver"
)

func TestSandboxBrowserView(t *testing.T) {
	var writes atomic.Int32
	d := driver.New(t, testEnv, driver.WithRequestObserver(func(req *http.Request) {
		if req.Method == http.MethodPut && req.URL.Path == "/v1/sandbox" {
			writes.Add(1)
		}
	}))
	c := d.Daemon().Client()

	seeded, err := c.UpdateSandbox(t.Context(), api.UpdateSandboxRequest{
		Scope: api.ScopeProject,
		Settings: api.SandboxSettings{
			Mode:              api.SandboxNative,
			FailIfUnavailable: new(false),
			ExcludedCommands:  []string{"git commit *"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	writes.Store(0)

	backendStatus := "✔ " + seeded.Availability.Backend + " available"
	if !seeded.Availability.Available {
		backendStatus = "⚠ " + seeded.Availability.Backend + " unavailable"
	}
	getSettings := func() *api.SandboxResponse {
		t.Helper()

		resp, err := c.GetSandbox(t.Context())
		if err != nil {
			t.Fatal(err)
		}

		return resp
	}

	app, st := d.TUI().Start(t, components.Slot(), 100, 30)
	if err := command.NewRegistry(st).Execute("/sandbox"); err != nil {
		t.Fatal(err)
	}

	text := app.WaitFor(func(s string) bool { return strings.Contains(s, "scope: [Project] · Global") })
	for _, want := range []string{"Host backend:      " + backendStatus, "● native", "Fail if unavailable"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q in view:\n%s", want, text)
		}
	}

	// Enter on the mode row switches native -> local, which must PUT the
	// merged project settings to the daemon.
	app.Press(key.Key{Code: key.KeyEnter})
	app.WaitFor(func(s string) bool { return writes.Load() == 1 && strings.Contains(s, "● local") })

	settings := getSettings()
	if settings.Project.Mode != api.SandboxLocal {
		t.Fatalf(
			"expected project-scope local mode PUT, got settings=%+v",
			settings,
		)
	}

	if settings.Project.FailIfUnavailable == nil || *settings.Project.FailIfUnavailable {
		t.Fatal("expected PUT to preserve existing failIfUnavailable=false")
	}

	// Tab to the excluded-commands tab, add a pattern, and check the second
	// PUT carries the merged exclusion list.
	app.Press(key.Key{Code: key.KeyTab})
	app.WaitFor(func(s string) bool {
		return strings.Contains(s, "Excluded commands") && strings.Contains(s, "a Add")
	})
	app.Press(key.Key{Code: 'a', Text: "a"})
	app.WaitFor(func(s string) bool { return strings.Contains(s, "Examples: git commit *") })
	app.Type("docker *")
	app.Press(key.Key{Code: key.KeyEnter})
	app.WaitFor(func(s string) bool {
		return writes.Load() == 2 &&
			strings.Contains(s, "docker *") &&
			strings.Contains(s, "e Edit")
	})
	settings = getSettings()

	joined := strings.Join(settings.Project.ExcludedCommands, ",")
	if !strings.Contains(joined, "git commit *") || !strings.Contains(joined, "docker *") {
		t.Fatalf("expected PUT to keep existing and new exclusions, got %q", joined)
	}

	// e edits the selected pattern in place: the PUT must replace it rather
	// than append.
	app.Press(key.Key{Code: 'e', Text: "e"})
	app.WaitFor(func(s string) bool { return strings.Contains(s, "Edit excluded command pattern (Project):") })
	app.Type("x")
	app.Press(key.Key{Code: key.KeyEnter})
	app.WaitFor(func(s string) bool {
		return writes.Load() == 3 &&
			strings.Contains(s, "git commit *x") &&
			strings.Contains(s, "esc Close")
	})
	settings = getSettings()

	joined = strings.Join(settings.Project.ExcludedCommands, ",")
	if joined != "git commit *x,docker *" {
		t.Fatalf("expected in-place edit PUT with the replacement and the unchanged pattern, got %q", joined)
	}

	// Escape dismisses the slot and leaves a transcript line behind.
	app.Press(key.Key{Code: key.KeyEscape})
	app.WaitFor(func(string) bool { return st.Slot.Get().Active == nil })

	items := st.Transcript.Get().Items
	if len(items) == 0 {
		t.Fatal("expected transcript output after exiting /sandbox")
	}
}
