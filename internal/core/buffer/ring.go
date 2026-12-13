package buffer

import (
	"io"
	"slices"
	"strings"
)

// Ring retains at most maxBytes of the most recent bytes written to it.
// It grows lazily for small writes and switches to an in-place circular buffer
// once full so steady-state writes perform zero heap allocations.
//
// A zero-value Ring (Cap() == 0) discards all writes. Ring is not safe for
// concurrent use without external synchronization.
type Ring struct {
	max     int
	data    []byte
	start   int
	wrapped bool
}

// NewRing returns a [Ring] retaining at most maxBytes of the most recent bytes
// written. Non-positive maxBytes yields a no-op Ring.
func NewRing(maxBytes int) Ring {
	if maxBytes <= 0 {
		return Ring{}
	}

	return Ring{max: maxBytes}
}

// Cap returns the maximum number of bytes retained by r.
func (r *Ring) Cap() int {
	return r.max
}

// Len returns the number of bytes currently retained by r.
func (r *Ring) Len() int {
	return len(r.data)
}

// Write appends p to r, overwriting the oldest retained bytes once the buffer
// exceeds Cap(). It always returns len(p), nil.
func (r *Ring) Write(p []byte) (int, error) {
	if len(p) == 0 || r.max <= 0 {
		return len(p), nil
	}

	if len(p) >= r.max {
		if cap(r.data) < r.max {
			r.data = make([]byte, r.max)
		} else {
			r.data = r.data[:r.max]
		}

		copy(r.data, p[len(p)-r.max:])
		r.start = 0
		r.wrapped = true

		return len(p), nil
	}

	if !r.wrapped {
		if len(r.data)+len(p) <= r.max {
			r.data = append(r.data, p...)
			return len(p), nil
		}

		overflow := len(r.data) + len(p) - r.max
		ring := make([]byte, r.max)
		n := copy(ring, r.data[overflow:])
		copy(ring[n:], p)
		r.data = ring
		r.start = 0
		r.wrapped = true

		return len(p), nil
	}

	first := copy(r.data[r.start:], p)
	if first < len(p) {
		copy(r.data, p[first:])
	}

	r.start = (r.start + len(p)) % r.max

	return len(p), nil
}

// Bytes returns a contiguous copy of the retained bytes in chronological order.
func (r *Ring) Bytes() []byte {
	if len(r.data) == 0 {
		return nil
	}

	if !r.wrapped || r.start == 0 {
		return slices.Clone(r.data)
	}

	out := make([]byte, len(r.data))
	n := copy(out, r.data[r.start:])
	copy(out[n:], r.data[:r.start])

	return out
}

// String returns the retained bytes in chronological order.
func (r *Ring) String() string {
	if len(r.data) == 0 {
		return ""
	}

	if !r.wrapped || r.start == 0 {
		return string(r.data)
	}

	var sb strings.Builder
	sb.Grow(len(r.data))
	sb.Write(r.data[r.start:])
	sb.Write(r.data[:r.start])

	return sb.String()
}

// WriteTo writes the retained bytes to w in chronological order without
// allocating an intermediate linear copy.
func (r *Ring) WriteTo(w io.Writer) (int64, error) {
	if len(r.data) == 0 {
		return 0, nil
	}

	if !r.wrapped || r.start == 0 {
		n, err := w.Write(r.data)
		return int64(n), err
	}

	n1, err := w.Write(r.data[r.start:])
	if err != nil {
		return int64(n1), err
	}

	n2, err := w.Write(r.data[:r.start])

	return int64(n1 + n2), err
}

// Reset clears the buffered content while preserving any allocated backing
// capacity for reuse.
func (r *Ring) Reset() {
	r.data = r.data[:0]
	r.start = 0
	r.wrapped = false
}
