package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type params = map[string]any

type message struct {
	ID        uint64
	SessionID string
	Method    string
	Params    json.RawMessage
	Result    json.RawMessage
	Error     *struct {
		Code    int
		Message string
	}
}

type listener func(message)

type cdp struct {
	conn      *websocket.Conn
	done      chan struct{}
	err       error
	mu        sync.Mutex
	next      uint64
	pending   map[uint64]chan message
	listeners map[*listener]struct{}
}

func dial(ctx context.Context, endpoint string) (*cdp, error) {
	conn, _, err := websocket.Dial(ctx, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("connect to Chrome: %w", err)
	}

	conn.SetReadLimit(64 << 20)
	c := &cdp{
		conn:      conn,
		done:      make(chan struct{}),
		pending:   make(map[uint64]chan message),
		listeners: make(map[*listener]struct{}),
	}

	go c.read()

	return c, nil
}

func (c *cdp) read() {
	defer close(c.done)

	for {
		var m message
		if err := wsjson.Read(context.Background(), c.conn, &m); err != nil {
			c.err = fmt.Errorf("connection to Chrome closed: %w", err)

			return
		}

		c.mu.Lock()
		if m.ID == 0 {
			for fn := range c.listeners {
				(*fn)(m)
			}
		} else if ch := c.pending[m.ID]; ch != nil {
			delete(c.pending, m.ID)
			ch <- m
		}
		c.mu.Unlock()
	}
}

func (c *cdp) subscribe(fn listener) func() {
	c.mu.Lock()
	c.listeners[&fn] = struct{}{}
	c.mu.Unlock()

	return func() {
		c.mu.Lock()
		delete(c.listeners, &fn)
		c.mu.Unlock()
	}
}

func (c *cdp) call(ctx context.Context, session, method string, args params, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if err := ctx.Err(); err != nil {
		return err
	}

	reply := make(chan message, 1)
	c.mu.Lock()
	c.next++
	id := c.next
	c.pending[id] = reply
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	request := params{"id": id, "method": method}
	if session != "" {
		request["sessionId"] = session
	}

	if args != nil {
		request["params"] = args
	}

	if err := wsjson.Write(ctx, c.conn, request); err != nil {
		return fmt.Errorf("write %s: %w", method, err)
	}

	select {
	case <-ctx.Done():
		return fmt.Errorf("%s: %w", method, ctx.Err())
	case <-c.done:
		return c.err
	case m := <-reply:
		if m.Error != nil {
			return fmt.Errorf("%s (%d): %s", method, m.Error.Code, m.Error.Message)
		}

		if out != nil {
			if err := json.Unmarshal(m.Result, out); err != nil {
				return fmt.Errorf("decode %s: %w", method, err)
			}
		}

		return nil
	}
}

func (c *cdp) Close() error {
	err := c.conn.CloseNow()
	<-c.done

	return err
}
