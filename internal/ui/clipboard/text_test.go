package clipboard_test

import (
	"errors"
	"testing"
	"time"

	kiteclipboard "github.com/masterkeysrd/kite/core/clipboard"
	"github.com/masterkeysrd/kite/core/promise"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/tasksmith/internal/ui/clipboard"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

type stubTerminal struct {
	term.Terminal
	cb term.Clipboard
}

func (s stubTerminal) Clipboard() term.Clipboard { return s.cb }

func awaitVoid(t *testing.T, env *termtest.Environment, p *promise.Void) error {
	t.Helper()

	var (
		done bool
		got  error
	)

	p.Then(
		func(promise.None) { done = true },
		func(err error) { done, got = true, err },
	)

	if !testutil.WaitUntil(2*time.Second, func() bool {
		env.Flush()
		return done
	}) {
		t.Fatal("timed out waiting for clipboard write")
	}

	return got
}

func TestWriteText(t *testing.T) {
	ctx := t.Context()

	if clipboard.WriteText(ctx, nil, "hello") != nil ||
		clipboard.WriteText(ctx, stubTerminal{}, "hello") != nil {
		t.Fatal("unexpected clipboard write without a provider")
	}

	mem := kiteclipboard.NewMemory(kiteclipboard.AllFormats)
	b := headless.New(10, 5)
	app := term.New(b, term.WithOptions(term.Options{Clipboard: mem}))
	env := termtest.Bind(t, app, b)

	if clipboard.WriteText(ctx, app, "   ") != nil || len(mem.RawItems()) != 0 {
		t.Fatal("unexpected blank write")
	}

	if err := awaitVoid(t, env, clipboard.WriteText(ctx, app, " hello ")); err != nil {
		t.Fatalf("write error = %v", err)
	}

	items := mem.RawItems()
	if len(items) != 1 || string(items[0]["text/plain"]) != " hello " {
		t.Fatalf("items = %v, want \" hello \"", items)
	}

	want := errors.New("write failed")
	mem.Fail(kiteclipboard.OpWrite, "", want)

	if err := awaitVoid(t, env, clipboard.WriteText(ctx, app, "retry")); !errors.Is(err, want) {
		t.Fatalf("write error = %v, want %v", err, want)
	}
}
