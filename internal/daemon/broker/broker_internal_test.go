package broker

import (
	"strings"
	"testing"
)

func TestCloseRemovesEmptyTopicIndex(t *testing.T) {
	b := New()

	sub := NewSubscriber("subscriber")
	if err := b.Add(sub); err != nil {
		t.Fatal(err)
	}

	if _, err := sub.Subscribe("a.b"); err != nil {
		t.Fatal(err)
	}

	sub.Close()

	if len(b.topics) != 0 {
		t.Fatalf("broker kept %d topic entries after close", len(b.topics))
	}
}

func TestCursorAfterClockRollback(t *testing.T) {
	b := New()
	b.lastID = "ffffffff-ff00-7fff-8000-000000000000"

	if next := b.nextIDLocked(); !strings.HasPrefix(next, "ffffffff-ff01-7000-") {
		t.Fatalf("expected next millisecond after sequence overflow, got %s", next)
	}
}
