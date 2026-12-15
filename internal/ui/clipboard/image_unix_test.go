//go:build unix

package clipboard

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestFIFOImagePathDoesNotBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe.png")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}

	result := make(chan []ImageCandidate, 1)

	go func() { result <- readLocalImageCandidates([]string{path}) }()

	select {
	case got := <-result:
		if len(got) != 0 {
			t.Fatalf("unexpected candidates: %v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("clipboard file read blocked on FIFO without a writer")
	}
}
