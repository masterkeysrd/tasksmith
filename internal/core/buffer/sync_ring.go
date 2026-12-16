package buffer

import (
	"io"
	"sync"
)

// SyncRing is a concurrency-safe wrapper around [Ring] that retains at most
// maxBytes of the most recent bytes written to it. It is safe for concurrent
// reads and writes across goroutines (for example, capturing subprocess stderr
// via [os/exec.Cmd.Stderr] while inspecting diagnostics from another goroutine).
type SyncRing struct {
	mu   sync.Mutex
	ring Ring
}

// NewSyncRing returns a concurrency-safe [SyncRing] retaining at most maxBytes
// of the most recent bytes written. Non-positive maxBytes yields a no-op buffer.
func NewSyncRing(maxBytes int) *SyncRing {
	return &SyncRing{
		ring: NewRing(maxBytes),
	}
}

// Cap returns the maximum number of bytes retained by s.
func (s *SyncRing) Cap() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.ring.Cap()
}

// Len returns the number of bytes currently retained by s.
func (s *SyncRing) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.ring.Len()
}

// Write appends p to s, overwriting the oldest retained bytes once the buffer
// exceeds Cap(). It always returns len(p), nil.
func (s *SyncRing) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.ring.Write(p)
}

// Bytes returns a contiguous copy of the retained bytes in chronological order.
func (s *SyncRing) Bytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.ring.Bytes()
}

// String returns the retained bytes in chronological order.
func (s *SyncRing) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.ring.String()
}

// WriteTo writes a snapshot of the retained bytes to w in chronological order
// without holding the lock during the write.
func (s *SyncRing) WriteTo(w io.Writer) (int64, error) {
	snapshot := s.Bytes()
	if len(snapshot) == 0 {
		return 0, nil
	}

	n, err := w.Write(snapshot)

	return int64(n), err
}

// Reset clears the buffered content while preserving any allocated backing
// capacity for reuse.
func (s *SyncRing) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.ring.Reset()
}
