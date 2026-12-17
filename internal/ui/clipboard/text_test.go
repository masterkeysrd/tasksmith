package clipboard_test

import (
	"context"
	"errors"
	"testing"

	"github.com/masterkeysrd/kite/core/promise"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/tasksmith/internal/ui/clipboard"
)

type stubTerminal struct {
	term.Terminal
	cb term.Clipboard
}

func (s stubTerminal) Clipboard() term.Clipboard { return s.cb }

type stubTextClipboard struct {
	term.Clipboard
	written string
	result  *promise.Void
}

func (s *stubTextClipboard) WriteText(_ context.Context, text string) *promise.Void {
	s.written = text
	return s.result
}

func TestWriteText(t *testing.T) {
	ctx := t.Context()
	if clipboard.WriteText(ctx, nil, "hello") != nil ||
		clipboard.WriteText(ctx, stubTerminal{}, "hello") != nil {
		t.Fatal("unexpected clipboard write without a provider")
	}

	stub := &stubTextClipboard{result: promise.Resolved(promise.None{})}
	term := stubTerminal{cb: stub}

	if clipboard.WriteText(ctx, term, "   ") != nil || stub.written != "" {
		t.Fatal("unexpected blank write")
	}

	if _, err := clipboard.WriteText(ctx, term, " hello ").Await(ctx); err != nil || stub.written != " hello " {
		t.Fatalf("write = %q, error = %v", stub.written, err)
	}

	want := errors.New("write failed")

	stub.result = promise.RejectedPromise[promise.None](want)
	if _, err := clipboard.WriteText(ctx, term, "retry").Await(ctx); !errors.Is(err, want) {
		t.Fatalf("write error = %v, want %v", err, want)
	}
}
