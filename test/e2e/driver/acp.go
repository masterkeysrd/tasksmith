package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
)

type ACP struct{ driver *Driver }

func (d *Driver) ACP() ACP { return ACP{driver: d} }

type rpcMessage struct {
	JSONRPC string
	ID      int64
	Method  string
	Params  json.RawMessage
	Result  json.RawMessage
	Error   json.RawMessage
}

type ACPProc struct {
	proc    *stdioProc
	next    atomic.Int64
	mu      sync.Mutex
	pending []rpcMessage
	changed chan struct{}
	err     error
}

func (a ACP) Start(t testing.TB, args ...string) (*ACPProc, error) {
	t.Helper()

	proc, err := a.driver.startProcess(t, append([]string{"acp", "--socket", a.driver.env.socket}, args...))
	if err != nil {
		return nil, err
	}

	p := &ACPProc{proc: proc, changed: make(chan struct{})}
	go p.receive()

	return p, nil
}

func (p *ACPProc) receive() {
	defer func() { _ = p.proc.stdout.Close() }()

	reader := api.NewExecFrameReader(p.proc.stdout)
	for {
		var m rpcMessage

		err := reader.Next(&m)
		if err == nil && m.JSONRPC != "2.0" {
			err = errors.New("invalid JSON-RPC version")
		}
		p.mu.Lock()
		if err != nil {
			p.err = err
		} else {
			p.pending = append(p.pending, m)
		}
		close(p.changed)
		p.changed = make(chan struct{})
		p.mu.Unlock()

		if err != nil {
			return
		}
	}
}

func (p *ACPProc) wait(t testing.TB, match func(rpcMessage) bool) (rpcMessage, error) {
	t.Helper()
	for {
		p.mu.Lock()
		for i, m := range p.pending {
			if match(m) {
				p.pending = slices.Delete(p.pending, i, i+1)
				p.mu.Unlock()

				return m, nil
			}
		}
		changed, err := p.changed, p.err
		p.mu.Unlock()

		if err != nil {
			return rpcMessage{}, err
		}

		select {
		case <-changed:
		case <-t.Context().Done():
			return rpcMessage{}, t.Context().Err()
		}
	}
}

func (p *ACPProc) Call(t testing.TB, method string, params any) (json.RawMessage, error) {
	t.Helper()
	id := p.next.Add(1)

	req := object{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	if err := api.WriteNDJSON(p.proc.stdin, req); err != nil {
		return nil, err
	}

	m, err := p.wait(t, func(m rpcMessage) bool { return m.ID == id && m.Method == "" })
	if err != nil {
		return nil, err
	}

	if len(m.Error) > 0 {
		return nil, fmt.Errorf("%s: %s", method, m.Error)
	}

	return m.Result, nil
}

func (p *ACPProc) WaitNotification(
	t testing.TB,
	method string,
	match func(json.RawMessage) bool,
) (json.RawMessage, error) {
	t.Helper()
	m, err := p.wait(
		t,
		func(m rpcMessage) bool {
			return m.ID == 0 &&
				m.Method == method &&
				(match == nil || match(m.Params))
		},
	)

	return m.Params, err
}

func (p *ACPProc) CloseAndWait(t testing.TB) error {
	t.Helper()
	_ = p.proc.stdin.Close()
	<-p.proc.done

	return p.proc.err
}

func (p *ACPProc) Transcript() string { <-p.proc.done; return p.proc.transcript }
