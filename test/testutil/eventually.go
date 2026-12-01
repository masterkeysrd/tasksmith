package testutil

import (
	"testing"
	"time"
)

// Eventually retries fn until it succeeds, reporting its last error on timeout.
func Eventually(t testing.TB, timeout time.Duration, desc string, fn func() error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for delay := time.Millisecond; ; delay = min(2*delay, 25*time.Millisecond) {
		lastErr := fn()
		if lastErr == nil {
			return
		}

		left := time.Until(deadline)
		if left <= 0 {
			t.Fatalf("%s: not satisfied within %s (last error: %v)", desc, timeout, lastErr)
		}
		time.Sleep(min(delay, left))
	}
}
