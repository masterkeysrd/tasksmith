package buffer_test

import (
	"bytes"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/buffer"
)

func TestRingSmallWritesAndWrap(t *testing.T) {
	const maxCap = 64

	r := buffer.NewRing(maxCap)

	var expected bytes.Buffer

	chunks := [][]byte{
		[]byte("hello "),
		[]byte("world! "),
		bytes.Repeat([]byte("abcde"), 6), // 30 bytes (still under cap)
		bytes.Repeat([]byte("1234567890"), 3),
		bytes.Repeat([]byte("XYZ"), 15),
		[]byte("tail-end"),
	}

	for i, ch := range chunks {
		n, err := r.Write(ch)
		if err != nil || n != len(ch) {
			t.Fatalf("Write(%d): n=%d err=%v, want %d, nil", i, n, err, len(ch))
		}

		expected.Write(ch)

		want := expected.Bytes()
		if len(want) > maxCap {
			want = want[len(want)-maxCap:]
		}

		if r.Len() != len(want) {
			t.Fatalf("step %d: Len() = %d, want %d", i, r.Len(), len(want))
		}

		if got := r.String(); got != string(want) {
			t.Fatalf("step %d: String() = %q, want %q", i, got, string(want))
		}

		if got := r.Bytes(); !bytes.Equal(got, want) {
			t.Fatalf("step %d: Bytes() = %q, want %q", i, string(got), string(want))
		}

		var out bytes.Buffer
		if wn, err := r.WriteTo(&out); err != nil || int(wn) != len(want) {
			t.Fatalf("step %d: WriteTo n=%d err=%v, want %d, nil", i, wn, err, len(want))
		}

		if !bytes.Equal(out.Bytes(), want) {
			t.Fatalf("step %d: WriteTo = %q, want %q", i, out.String(), string(want))
		}
	}
}

func TestRingOversizedWriteResetAndZeroCap(t *testing.T) {
	r := buffer.NewRing(16)

	big := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	if _, err := r.Write(big); err != nil {
		t.Fatalf("Write(big): %v", err)
	}

	want := string(big[len(big)-16:])
	if got := r.String(); got != want {
		t.Fatalf("String() after oversized write = %q, want %q", got, want)
	}

	r.Reset()

	if r.Len() != 0 || r.String() != "" || r.Bytes() != nil {
		t.Fatalf("Reset() did not clear ring: len=%d str=%q", r.Len(), r.String())
	}

	_, _ = r.Write([]byte("after"))
	if got := r.String(); got != "after" {
		t.Fatalf("String() after Reset+Write = %q, want after", got)
	}

	// Zero-cap ring discards writes cleanly.
	var zero buffer.Ring
	if n, err := zero.Write([]byte("ignored")); err != nil || n != 7 || zero.Len() != 0 {
		t.Fatalf("zero Ring Write: n=%d err=%v len=%d", n, err, zero.Len())
	}
}

func TestRingSteadyStateZeroAllocs(t *testing.T) {
	r := buffer.NewRing(64 * 1024)
	chunk := bytes.Repeat([]byte("a"), 4096)

	// Fill past cap to enter steady-state circular mode.
	for range 20 {
		_, _ = r.Write(chunk)
	}

	allocs := testing.AllocsPerRun(50, func() {
		_, _ = r.Write(chunk)
	})
	if allocs != 0 {
		t.Fatalf("steady-state Ring.Write allocs = %.1f, want 0", allocs)
	}
}
