package browser_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/browser"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type object = map[string]any

type command struct {
	ID                int
	Method, SessionID string
	Params            object
}

type fixture struct {
	t             *testing.T
	client        *mcp.ClientSession
	dials         atomic.Int32
	wsAccepts     atomic.Int32
	spawned       bool
	browserClosed atomic.Bool
	closed        chan struct{}
	closeOnce     sync.Once
	mu            sync.Mutex
	activeConn    *websocket.Conn
	connDone      chan struct{}
	calls         []command
}

func start(t *testing.T, flags ...string) *fixture {
	t.Helper()
	f := &fixture{t: t, closed: make(chan struct{})}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)

	a, b := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	done := make(chan error, 1)
	go func() { done <- browser.Run(ctx, append(flags, "--cdp-url", server.URL), a) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)

	connect, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()

	session, err := client.Connect(connect, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.client = session
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}

		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("MCP shutdown timed out")
		}

		if f.dials.Load() > 0 {
			select {
			case <-f.closed:
			case <-time.After(time.Second):
				t.Error("CDP connection leaked")
			}
		}
	})

	return f
}

func (f *fixture) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/json/version" {
		f.dials.Add(1)

		if err := json.NewEncoder(w).
			Encode(object{"webSocketDebuggerUrl": "ws://" + r.Host + "/devtools"}); err != nil {
			f.t.Error(err)
		}

		return
	}

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		f.t.Error(err)
		return
	}

	connDone := make(chan struct{})

	f.mu.Lock()
	f.activeConn = conn
	f.connDone = connDone
	f.wsAccepts.Add(1)
	f.mu.Unlock()

	defer close(connDone)
	defer func() {
		f.closeOnce.Do(func() {
			close(f.closed)
		})
	}()
	defer func() { _ = conn.CloseNow() }()

	ctx := r.Context()
	tabs := []object{{
		"targetId": "one",
		"title":    "Test",
		"url":      "about:blank",
		"type":     "page",
	}}
	var last int
	for {
		var cmd command
		if err := wsjson.Read(ctx, conn, &cmd); err != nil {
			return
		}

		if cmd.ID <= last {
			f.t.Error("non-monotonic ID")
		}

		last = cmd.ID
		if !strings.HasPrefix(cmd.Method, "Target.") &&
			!strings.HasPrefix(cmd.Method, "Browser.") &&
			cmd.SessionID != "s-one" {
			f.t.Errorf("wrong session: %+v", cmd)
		}
		f.mu.Lock()
		f.calls = append(f.calls, cmd)
		f.mu.Unlock()

		emit := func(method string, data object) {
			event := object{
				"method":    method,
				"sessionId": cmd.SessionID,
				"params":    data,
			}
			if err := wsjson.Write(ctx, conn, event); err != nil {
				f.t.Error(err)
			}
		}
		result := object{}

		switch cmd.Method {
		case "Browser.close":
			if !f.spawned {
				f.t.Error("attempted to close attached browser")
			}

			f.browserClosed.Store(true)

			if err := wsjson.Write(ctx, conn, object{"id": cmd.ID, "result": result}); err != nil {
				return
			}

			_ = conn.Close(websocket.StatusNormalClosure, "closed")

			return
		case "Target.getTargets":
			result["targetInfos"] = tabs
		case "Target.attachToTarget":
			if cmd.Params["flatten"] != true {
				f.t.Error("missing flatten")
			}
			result["sessionId"] = "s-one"
		case "Target.createTarget":
			tabs = append(tabs, object{
				"type":     "page",
				"targetId": "two",
				"url":      cmd.Params["url"],
			})
			result["targetId"] = "two"
		case "Target.closeTarget":
			tabs = tabs[:1]
			emit("Target.targetDestroyed", object{"targetId": "two"})
		case "Page.navigate", "Page.reload":
			if cmd.Method == "Page.navigate" {
				tabs[0]["url"] = cmd.Params["url"]
			}
			emit("Page.frameNavigated", object{})
			emit("Network.responseReceived", object{"type": "Document", "response": object{"status": 200}})

			for _, name := range []string{"DOMContentLoaded", "load", "networkIdle"} {
				emit("Page.lifecycleEvent", object{"name": name})
			}
		case "Runtime.enable":
			emit("Runtime.consoleAPICalled", object{"type": "log", "args": []object{{"value": "hello"}}})
			emit("Runtime.exceptionThrown", object{"exceptionDetails": object{"text": "oops"}})
			const raw = "https://user:pw@example.test/path?token=hidden"
			headers := object{"Authorization": "hidden", "Cookie": "private"}
			emit("Network.requestWillBeSent", object{"request": object{
				"method":  "GET",
				"url":     raw,
				"headers": headers,
			}})
			emit("Network.responseReceived", object{"response": object{
				"url":      raw,
				"headers":  headers,
				"status":   204,
				"mimeType": "text/plain",
			}})
			emit("Network.loadingFailed", object{"errorText": "cancelled"})
		case "Accessibility.getFullAXTree":
			result["nodes"] = tree()
		case "DOM.getBoxModel":
			result["model"] = object{"border": []int{0, 0, 40, 0, 40, 20, 0, 20}}
		case "DOM.resolveNode":
			result["object"] = object{"objectId": "field"}
		case "Runtime.callFunctionOn":
			result["result"] = object{"value": "updated"}
		case "Runtime.evaluate":
			expr := cmd.Params["expression"].(string)
			var value any = "  welcome   home "

			switch {
			case expr == "noReply":
				continue
			case expr == "21*2":
				value = 42
			case strings.Contains(expr, "password"):
				value = true
			case strings.Contains(expr, "scrollX"):
				value = object{"x": 0, "y": 100}
			}
			result["result"] = object{"value": value}
		case "Page.captureScreenshot":
			var buf bytes.Buffer
			if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 80, 40))); err != nil {
				f.t.Error(err)
			}
			result["data"] = buf.Bytes()
		}

		if err := wsjson.Write(ctx, conn, object{"id": cmd.ID, "result": result}); err != nil {
			return
		}
	}
}

func tree() []object {
	makeNode := func(id string, backend int, role, name string, children ...string) object {
		return object{
			"nodeId":           id,
			"backendDOMNodeId": backend,
			"role":             object{"value": role},
			"name":             object{"value": name},
			"childIds":         children,
		}
	}

	return []object{
		makeNode("root", 1, "RootWebArea", "Home", "section", "edit"),
		makeNode("section", 2, "group", "Menu", "ok", "text"),
		makeNode("ok", 3, "button", "Save"),
		makeNode("text", 4, "StaticText", strings.Repeat("a", 50100)),
		makeNode("edit", 5, "textbox", "Edit"),
	}
}

func (f *fixture) last(method string) object {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, v := range slices.Backward(f.calls) {
		if v.Method == method {
			return v.Params
		}
	}
	f.t.Fatalf("missing %s", method)

	return nil
}

func (f *fixture) invoke(name string, args object, wantErr bool) *mcp.CallToolResult {
	f.t.Helper()

	ctx, cancel := context.WithTimeout(f.t.Context(), 4*time.Second)
	defer cancel()

	result, err := f.client.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		f.t.Fatalf("%s: %v", name, err)
	}

	if result.IsError != wantErr {
		f.t.Fatalf("%s: unexpected result: %s", name, result.Content[0].(*mcp.TextContent).Text)
	}

	return result
}

func (f *fixture) dropConnection() {
	f.t.Helper()
	f.mu.Lock()
	conn := f.activeConn
	done := f.connDone
	f.mu.Unlock()

	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "browser closed")
		<-done
	}
}

func (f *fixture) call(name string, args object) string {
	f.t.Helper()

	return f.invoke(name, args, false).Content[0].(*mcp.TextContent).Text
}
