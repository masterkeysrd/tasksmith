package clipboard_test

import (
	"errors"
	"testing"

	"github.com/masterkeysrd/kite/promise"
	"github.com/masterkeysrd/kite/terminal"
	"github.com/masterkeysrd/tasksmith/internal/ui/clipboard"
)

type stubTerminal struct {
	terminal.Terminal
	cb terminal.Clipboard
}

func (s stubTerminal) Clipboard() terminal.Clipboard { return s.cb }

type stubTextClipboard struct {
	terminal.Clipboard
	written string
	result  *promise.Promise[struct{}]
}

func (s *stubTextClipboard) WriteText(text string) *promise.Promise[struct{}] {
	s.written = text
	return s.result
}

func TestWriteText(t *testing.T) {
	if clipboard.WriteText(nil, "hello") != nil || clipboard.WriteText(stubTerminal{}, "hello") != nil {
		t.Fatal("unexpected clipboard write without a provider")
	}

	stub := &stubTextClipboard{result: promise.Resolved(struct{}{})}
	term := stubTerminal{cb: stub}

	if clipboard.WriteText(term, "   ") != nil || stub.written != "" {
		t.Fatal("unexpected blank write")
	}

	if _, err := clipboard.WriteText(term, " hello ").Await(t.Context()); err != nil || stub.written != " hello " {
		t.Fatalf("write = %q, error = %v", stub.written, err)
	}

	want := errors.New("write failed")

	stub.result = promise.RejectedPromise[struct{}](want)
	if _, err := clipboard.WriteText(term, "retry").Await(t.Context()); !errors.Is(err, want) {
		t.Fatalf("write error = %v, want %v", err, want)
	}
}
