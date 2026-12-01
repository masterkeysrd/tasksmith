package gateway

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
)

// Pool manages a thread-safe cache of Gateway instances keyed by their
// canonical configuration fingerprint (SHA-256).
type Pool interface {
	// Acquire returns an existing Gateway matching the configuration fingerprint,
	// or initializes and caches a new one.
	Acquire(ctx context.Context, cfg Config) (Gateway, error)
	Release(Gateway) error

	// Close shuts down this pool's cached gateways.
	Close() error
}

type poolImpl struct {
	opts     []Option
	mu       sync.Mutex
	leases   map[Gateway]*lease
	gateways map[string]Gateway
	closed   bool
}

type lease struct {
	key  string
	refs int
}

// NewPool creates an empty, content-addressable Gateway Pool.
func NewPool(opts ...Option) Pool {
	return &poolImpl{
		opts:     slices.Clone(opts),
		gateways: make(map[string]Gateway),
		leases:   make(map[Gateway]*lease),
	}
}

func (p *poolImpl) Acquire(ctx context.Context, cfg Config) (Gateway, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	key := cfg.Fingerprint()

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return nil, ErrGatewayClosed
	}

	if gw, ok := p.gateways[key]; ok {
		p.leases[gw].refs++
		return gw, nil
	}

	gw, err := New(ctx, cfg, p.opts...)
	if err != nil {
		return nil, fmt.Errorf("pool: failed to initialize gateway: %w", err)
	}

	p.leases[gw] = &lease{key: key, refs: 1}
	p.gateways[key] = gw

	return gw, nil
}

func (p *poolImpl) Release(gw Gateway) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	l := p.leases[gw]
	if l == nil {
		return nil
	}

	l.refs--
	if l.refs != 0 {
		return nil
	}
	delete(p.gateways, l.key)
	delete(p.leases, gw)

	return gw.Close()
}

func (p *poolImpl) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return nil
	}
	p.closed = true
	clear(p.leases)

	var errs []error

	for key, gw := range p.gateways {
		if err := gw.Close(); err != nil {
			errs = append(errs, err)
		}
		delete(p.gateways, key)
	}

	return errors.Join(errs...)
}
