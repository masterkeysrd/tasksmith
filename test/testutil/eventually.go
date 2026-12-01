package testutil

import (
	"testing"
	"time"
)

// Eventually retries fn until it succeeds, reporting its last error on timeout.
func Eventually(t testing.TB, timeout time.Duration, desc string, fn func() error) {
	t.Helper()

	var lastErr error
	if !WaitUntil(timeout, func() bool {
		lastErr = fn()
		return lastErr == nil
	}) {
		t.Fatalf("%s: not satisfied within %s (last error: %v)", desc, timeout, lastErr)
	}
}

func WaitUntil(timeout time.Duration, ready func() bool) bool {
	deadline := time.Now().Add(timeout)
	for delay := time.Millisecond; ; delay = min(2*delay, 25*time.Millisecond) {
		if ready() {
			return true
		}

		left := time.Until(deadline)
		if left <= 0 {
			return false
		}
		time.Sleep(min(delay, left))
	}
}
