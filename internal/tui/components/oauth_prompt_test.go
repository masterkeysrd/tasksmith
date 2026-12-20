package components_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/core/clipboard"
	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

func TestOAuthPromptCopySubmitAndClose(t *testing.T) {
	clip := clipboard.NewMemory(clipboard.AllFormats)
	env := testutils.NewEnv(t, 100, 30, testutils.WithClipboard(clip))
	var copies, closes int
	var submissions []string
	props := components.OAuthPromptProps{
		Title: "Sign in", Status: "Waiting", AuthURL: "https://example.com/authorize",
		OnCopy:   func() { copies++ },
		OnSubmit: func(url string) { submissions = append(submissions, url) },
		OnClose:  func() { closes++ },
	}

	out := env.Render(components.OAuthPrompt.Props(props))
	for _, want := range []string{props.Title, props.Status, props.AuthURL, "ctrl+y", "Copy URL", "Back"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}

	env.Press(key.Key{Code: 'y', Mod: key.ModCtrl})

	if !testutil.WaitUntil(2*time.Second, func() bool {
		env.Flush()
		out = env.DumpText()

		return strings.Contains(out, "Copied authorization URL")
	}) {
		t.Fatalf("copy confirmation never rendered:\n%s", out)
	}

	items := clip.RawItems()
	if copies != 1 ||
		len(items) != 1 ||
		string(items[0]["text/plain"]) != props.AuthURL {
		t.Fatalf("copy hook=%d items=%v:\n%s", copies, items, out)
	}
	props.Status = "Retry the callback"

	out = env.Render(components.OAuthPrompt.Props(props))
	if strings.Contains(out, "Copied authorization URL") || !strings.Contains(out, props.Status) {
		t.Fatalf("status did not refresh:\n%s", out)
	}
	clip.Fail(clipboard.OpWrite, "", errors.New("clipboard offline"))
	env.Press(key.Key{Code: 'y', Mod: key.ModCtrl})

	if !testutil.WaitUntil(2*time.Second, func() bool {
		env.Flush()
		out = env.DumpText()

		return strings.Contains(out, "Failed to copy authorization URL: clipboard offline")
	}) {
		t.Fatalf("copy failure never rendered:\n%s", out)
	}

	env.ExpectScreen().ToNotContainText("Copied authorization URL")

	if copies != 1 {
		t.Fatalf("rejected copy invoked success hook: %d calls", copies)
	}

	const callback = "http://localhost/callback?code=abc"
	env.Type("  " + callback + " ")
	env.Press(key.Key{Code: key.KeyEnter})
	env.Press(key.Key{Code: key.KeyEnter})

	if !slices.Equal(submissions, []string{callback}) {
		t.Fatalf("submissions = %q", submissions)
	}
	env.Press(key.Key{Code: key.KeyEscape})

	if closes != 1 {
		t.Fatalf("close calls = %d", closes)
	}
}

func TestOAuthPromptBrowserOnly(t *testing.T) {
	clip := clipboard.NewMemory(clipboard.AllFormats)
	env := testutils.NewEnv(t, 100, 30, testutils.WithClipboard(clip))
	closed := false
	props := components.OAuthPromptProps{
		BrowserOnly: true, AuthURL: "https://example.com/authorize", EscLabel: "Close",
		Status:   "Continue in your browser",
		OnSubmit: func(string) { t.Error("unexpected callback") },
		OnClose:  func() { closed = true },
	}

	out := env.Render(components.OAuthPrompt.Props(props))
	for _, hidden := range []string{props.AuthURL, "Copy URL", "Submit pasted URL", "URL >"} {
		if strings.Contains(out, hidden) {
			t.Fatalf("browser-only screen shows %q:\n%s", hidden, out)
		}
	}

	if !strings.Contains(out, props.Status) || !strings.Contains(out, "Close") {
		t.Fatal(out)
	}
	env.Press(key.Key{Code: 'y', Mod: key.ModCtrl})
	env.Type("abc")
	env.Press(key.Key{Code: key.KeyEnter})
	env.Press(key.Key{Code: key.KeyEscape})

	if len(clip.RawItems()) != 0 || !closed {
		t.Fatalf("items=%v closed=%t", clip.RawItems(), closed)
	}
}
