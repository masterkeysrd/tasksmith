package auth

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"

	loomauth "github.com/masterkeysrd/loom/auth"
)

func TestSupersededBrowserFlowSettlement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const provider = "browser"
		mgr := NewManager(ManagerConfig{})
		t.Cleanup(func() { _ = mgr.Close() })

		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		t.Cleanup(unblock)
		mgr.beginBrowserFlow(provider, func(context.Context) (func() (string, error), error) {
			return func() (string, error) {
				<-release
				return "old", nil
			}, nil
		})
		synctest.Wait()

		mu := mgr.browserWriteLock(provider)
		if mu.TryLock() {
			mu.Unlock()
			t.Fatal("browser commit did not hold the provider lock")
		}

		old := mgr.flows[provider]

		mgr.registerFlow(provider)
		unblock()
		synctest.Wait()

		if out := old.snapshot(); out.Status != "error" || out.Error != context.Canceled.Error() {
			t.Fatalf("replaced flow = %+v; want canceled", out)
		}
	})
}

func TestClaimedPKCEFlowIgnoresLateFailure(t *testing.T) {
	mgr := NewManager(ManagerConfig{})

	flow := &authFlow{status: "authorizing", session: &loomauth.AuthSession{}}
	if !flow.claim() || flow.claim() {
		t.Fatal("PKCE flow must be claimed exactly once")
	}
	flow.settle("authenticated", "keep@example.com", "")
	mgr.failFlow(flow, context.Canceled)

	got := flow.snapshot()
	if got.Status != "authenticated" || got.Account != "keep@example.com" || got.Error != "" {
		t.Fatalf("late failure changed outcome: %+v", got)
	}
}

type logoutLockProbe struct {
	BrowserOAuthDriver
	check func()
}

func (d logoutLockProbe) Logout() (bool, error) { d.check(); return true, nil }

func TestLogoutHoldsProviderWriteLock(t *testing.T) {
	const provider = "browser"
	mgr := NewManager(ManagerConfig{})

	driver := logoutLockProbe{check: func() {
		mu := mgr.browserWriteLock(provider)
		if mu.TryLock() {
			mu.Unlock()
			t.Fatal("credential deletion did not hold the provider lock")
		}
	}}
	if _, err := mgr.logoutBrowser(provider, driver); err != nil {
		t.Fatal(err)
	}
}
