package clipboard

import (
	"errors"
	"testing"

	"github.com/masterkeysrd/kite/promise"
	"github.com/masterkeysrd/kite/terminal"
	"github.com/masterkeysrd/kite/testenv"
)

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
	env := testenv.New(t, 40, 4)
	doc := env.Document()
	doc.SetClipboardProvider(nil)

	if WriteText(nil, "hello") != nil || WriteText(doc, "hello") != nil {
		t.Fatal("unexpected clipboard write without a provider")
	}

	stub := &stubTextClipboard{result: promise.Resolved(struct{}{})}
	doc.SetClipboardProvider(stub)

	if WriteText(doc, "   ") != nil || stub.written != "" {
		t.Fatal("unexpected blank write")
	}

	if _, err := WriteText(doc, "hello").Await(t.Context()); err != nil || stub.written != "hello" {
		t.Fatalf("write = %q, error = %v", stub.written, err)
	}

	want := errors.New("write failed")

	stub.result = promise.RejectedPromise[struct{}](want)
	if _, err := WriteText(doc, "retry").Await(t.Context()); !errors.Is(err, want) {
		t.Fatalf("write error = %v, want %v", err, want)
	}
}
