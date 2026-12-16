package buffer_test

import (
	"bytes"
	"sync"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/buffer"
)

func TestSyncRingBasicsAndWrap(t *testing.T) {
	s := buffer.NewSyncRing(8)
	if s.Cap() != 8 || s.Len() != 0 || s.String() != "" || s.Bytes() != nil {
		t.Fatalf("unexpected initial state: cap=%d len=%d str=%q", s.Cap(), s.Len(), s.String())
	}

	if n, err := s.Write([]byte("abcd")); err != nil || n != 4 {
		t.Fatalf("Write(abcd) = %d, %v", n, err)
	}

	if got := s.String(); got != "abcd" {
		t.Fatalf("String() = %q, want %q", got, "abcd")
	}

	if n, err := s.Write([]byte("efghij")); err != nil || n != 6 {
		t.Fatalf("Write(efghij) = %d, %v", n, err)
	}

	if got := s.String(); got != "cdefghij" {
		t.Fatalf("wrapped String() = %q, want %q", got, "cdefghij")
	}

	var dst bytes.Buffer
	if n, err := s.WriteTo(&dst); err != nil || n != 8 || dst.String() != "cdefghij" {
		t.Fatalf("WriteTo = %d, %v, %q", n, err, dst.String())
	}

	s.Reset()

	if s.Len() != 0 || s.String() != "" {
		t.Fatalf("after Reset: len=%d str=%q", s.Len(), s.String())
	}
}

func TestSyncRingConcurrentReadWrite(t *testing.T) {
	s := buffer.NewSyncRing(64)

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() {
			for range 200 {
				_, _ = s.Write([]byte("stderr-line\n"))
			}
		})
	}

	for range 4 {
		wg.Go(func() {
			for range 200 {
				_ = s.String()
				_ = s.Bytes()
				_ = s.Len()
			}
		})
	}

	wg.Wait()

	if s.Len() != 64 {
		t.Fatalf("Len() = %d, want 64", s.Len())
	}
}
