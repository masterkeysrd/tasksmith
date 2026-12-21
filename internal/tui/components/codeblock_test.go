package components_test

import (
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/core/clipboard"
	"github.com/masterkeysrd/kite/core/mouse"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

func TestCodeBlock(t *testing.T) {
	props := components.CodeBlockProps{
		Code: "package main\nfunc main() {}",
		Lang: "go",
	}
	env := testutils.NewEnv(t, 80, 12)
	out := env.Render(components.CodeBlock.Props(props))

	for _, want := range []string{"GO", "READONLY", "package main", "func main() {}"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in rendered code:\n%s", want, out)
		}
	}

	props.ShowLineNumbers = true
	props.StartLine = 10
	out = env.Render(components.CodeBlock.Props(props))

	for _, want := range []string{"10", "11", "│", "package main", "func main() {}"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in numbered code:\n%s", want, out)
		}
	}
}

func TestCodeBlockCopyButtonCopiesCode(t *testing.T) {
	clip := clipboard.NewMemory(clipboard.AllFormats)
	b := headless.New(80, 12)
	app := term.New(b, term.WithClipboard(clip))
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	const src = "func hello() {\n\treturn\n}"
	root.Render(components.CodeBlock.Props(components.CodeBlockProps{
		Code: src,
		Lang: "go",
	}))
	env.Flush()

	copyX, copyY := -1, -1

	for y, line := range strings.Split(env.DumpText(), "\n") {
		if idx := strings.Index(line, "COPY"); idx >= 0 {
			copyX, copyY = idx+1, y
			break
		}
	}

	if copyY < 0 {
		t.Fatalf("missing COPY button in codeblock header:\n%s", env.DumpText())
	}

	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      copyX,
		Y:      copyY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionDown,
	})
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      copyX,
		Y:      copyY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionUp,
	})
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "COPIED") {
		t.Fatalf("expected COPIED state after clicking COPY:\n%s", out)
	}

	if !testutil.WaitUntil(2*time.Second, func() bool {
		env.Flush()
		return len(clip.RawItems()) == 1
	}) {
		t.Fatalf("timed out waiting for clipboard write; items = %v", clip.RawItems())
	}

	items := clip.RawItems()
	if string(items[0]["text/plain"]) != src {
		t.Fatalf("clipboard items = %v, want %q", items, src)
	}
}
