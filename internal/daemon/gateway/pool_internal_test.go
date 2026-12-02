package gateway

import (
	"errors"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
)

type poolTestGateway struct {
	Gateway
	closeErr error
	closes   int
}

func (g *poolTestGateway) Close() error {
	g.closes++
	return g.closeErr
}

func TestPoolPreservesObserversOnCacheHit(t *testing.T) {
	rec := &captureRecorder{}
	obs := &recordingAuthObserver{}
	pool := NewPool(WithMetrics(rec), WithAuthObserver(obs))
	t.Cleanup(func() { _ = pool.Close() })

	for range 2 {
		gw, err := pool.Acquire(t.Context(), Config{})
		if err != nil {
			t.Fatal(err)
		}

		impl := gw.(*gatewayImpl)
		if impl.metrics != rec || impl.authObserver != obs {
			t.Fatal("pooled gateway lost its observers")
		}
	}
}

func TestFinalReleaseClosesGateway(t *testing.T) {
	pool := NewPool()
	acquire := func() Gateway {
		t.Helper()

		gw, err := pool.Acquire(t.Context(), Config{})
		if err != nil {
			t.Fatal(err)
		}

		return gw
	}

	first, second := acquire(), acquire()
	if first != second {
		t.Fatal("identical acquisitions returned different gateways")
	}

	if err := pool.Release(first); err != nil || first.(*gatewayImpl).closed {
		t.Fatalf("first release closed a shared gateway: %v", err)
	}

	if err := pool.Release(second); err != nil || !first.(*gatewayImpl).closed {
		t.Fatalf("last release did not close gateway: %v", err)
	}

	if acquire() == first {
		t.Fatal("pool reused released gateway")
	}

	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPoolCloseAggregatesGatewayErrors(t *testing.T) {
	first := &poolTestGateway{closeErr: errors.New("first gateway close failed")}
	second := &poolTestGateway{closeErr: errors.New("second gateway close failed")}
	pool := &poolImpl{gateways: map[string]Gateway{"first": first, "second": second}}

	err := pool.Close()
	for _, gw := range []*poolTestGateway{first, second} {
		if !errors.Is(err, gw.closeErr) {
			t.Errorf("pool Close error %v does not contain %v", err, gw.closeErr)
		}
	}

	if len(pool.gateways) != 0 {
		t.Errorf("pool retained %d gateways after Close", len(pool.gateways))
	}

	if err := pool.Close(); err != nil {
		t.Errorf("closing the pool again: %v", err)
	}

	if first.closes != 1 || second.closes != 1 {
		t.Errorf("first and second gateway close counts: got %d and %d, want 1 and 1", first.closes, second.closes)
	}
}

type poolTestOAuthDriver struct {
	auth.BrowserOAuthDriver
	closes int
}

func (d *poolTestOAuthDriver) Close() error {
	d.closes++
	return nil
}

func TestPoolCloseLeavesOtherPoolsAndOAuthDriversOpen(t *testing.T) {
	const provider = providers.ClaudeCodeName

	driver := &poolTestOAuthDriver{}
	manager := auth.NewManager(auth.ManagerConfig{BrowserDrivers: map[string]auth.BrowserOAuthDriver{provider: driver}})
	own, peer := &poolTestGateway{}, &poolTestGateway{}
	pool := &poolImpl{opts: options{manager: manager}, gateways: map[string]Gateway{"same-key": own}}
	other := &poolImpl{gateways: map[string]Gateway{"same-key": peer}}

	if err := pool.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}

	if own.closes != 1 || peer.closes != 0 || other.closed {
		t.Errorf(
			"gateway close counts: own = %d, peer = %d, other pool closed = %t; want 1, 0, false",
			own.closes,
			peer.closes,
			other.closed,
		)
	}

	if err := other.Close(); err != nil || peer.closes != 1 {
		t.Fatalf("closing peer pool: err = %v, close count = %d; want nil, 1", err, peer.closes)
	}

	if driver.closes != 0 {
		t.Errorf("driver close count = %d, want 0", driver.closes)
	}
}

func testAuthManager() *auth.Manager { return providers.NewAuthManager(auth.ManagerConfig{}) }
