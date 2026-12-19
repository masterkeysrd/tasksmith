package browser_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/browser"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMain(m *testing.M) {
	switch os.Getenv("TASKSMITH_BROWSER_HELPER_MODE") {
	case "relaunch-active-port":
		runHelperActivePort()
	case "fail-with-stderr":
		_, _ = fmt.Fprintln(os.Stderr, "fatal launch error: gpu init failed")

		os.Exit(1)
	}

	os.Exit(m.Run())
}

func runHelperActivePort() {
	var profileDir string

	for _, arg := range os.Args[1:] {
		if dir, ok := strings.CutPrefix(arg, "--user-data-dir="); ok {
			profileDir = dir

			break
		}
	}

	if profileDir == "" {
		os.Exit(2)
	}

	if delay := os.Getenv("TASKSMITH_BROWSER_HELPER_DELAY"); delay != "" {
		if d, err := time.ParseDuration(delay); err == nil {
			time.Sleep(d)
		}
	}

	port := os.Getenv("TASKSMITH_BROWSER_HELPER_PORT")
	content := fmt.Sprintf("%s\n/devtools\n", port)

	if err := os.WriteFile(filepath.Join(profileDir, "DevToolsActivePort"), []byte(content), 0600); err != nil {
		os.Exit(3)
	}

	os.Exit(0)
}

func TestTools(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		var flags []string
		expected := map[string]string{
			"list_tabs":     "1010",
			"read_page":     "1010",
			"find":          "1010",
			"get_page_text": "1010",
			"screenshot":    "1010",
			"zoom":          "1010",
			"wait":          "1010",
			"navigate":      "0011",
			"tab":           "0001",
			"click":         "0001",
			"hover":         "0010",
			"drag":          "0001",
			"type":          "0001",
			"form_input":    "0011",
			"key":           "0001",
			"scroll":        "0000",
		}

		if enabled {
			flags = []string{"--enable-diagnostics", "--enable-eval", "--enable-uploads"}
			expected["read_diagnostics"] = "1010"
			expected["eval"] = "0101"
			expected["upload_file"] = "0101"
		}
		f := start(t, flags...)

		list, err := f.client.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}

		if len(list.Tools) != len(expected) {
			t.Fatal(len(list.Tools))
		}

		for _, tool := range list.Tools {
			a := tool.Annotations
			if a == nil || a.Title == "" || a.DestructiveHint == nil || a.OpenWorldHint == nil {
				t.Fatal(tool.Name)
			}
			var bits string

			for _, v := range []bool{a.ReadOnlyHint, *a.DestructiveHint, a.IdempotentHint, *a.OpenWorldHint} {
				if v {
					bits += "1"
				} else {
					bits += "0"
				}
			}

			if bits != expected[tool.Name] {
				t.Errorf("%s: %s", tool.Name, bits)
			}
			delete(expected, tool.Name)
		}

		if f.dials.Load() != 0 {
			t.Fatal("early CDP dial")
		}

		if out := f.call("list_tabs", object{}); !strings.Contains(out, `"active":true`) || f.dials.Load() != 1 {
			t.Fatal(out)
		}
	}
}

func TestBounds(t *testing.T) {
	f := start(t, "--enable-diagnostics", "--enable-eval", "--enable-uploads")

	for _, tc := range []struct {
		name string
		args object
	}{
		{"list_tabs", object{"tab_id": "one"}},
		{"navigate", object{"action": "refresh"}},
		{"tab", object{}},
		{"click", object{"x": nil, "y": 1}},
		{"drag", object{"modifiers": nil}},
		{"zoom", object{"region": []int{0, 0, 1}}},
		{"zoom", object{"region": []int{0, 0, 1, 1, 2}}},
		{"zoom", object{"region": []int{-1, 0, 1, 1}}},
		{"form_input", object{"ref": "e1", "value": []int{1}}},
		{"form_input", object{"ref": "e1", "value": nil}},
		{"upload_file", object{"ref": "e1", "paths": []string{}}},
		{"wait", object{"duration_ms": 30001}},
		{"wait", object{"timeout_ms": 0}},
		{"eval", object{"expression": "1", "timeout_ms": 30001}},
		{"key", object{"key": "Enter", "repeat": 101}},
		{"key", object{"key": "Enter", "hold_ms": -1}},
		{"scroll", object{"amount": 21}},
		{"read_page", object{"depth": 0}},
		{"read_diagnostics", object{"source": "console", "limit": 101}},
	} {
		result, err := f.client.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if err == nil && !result.IsError {
			t.Fatalf("accepted %s: %v", tc.name, tc.args)
		}
	}

	if f.dials.Load() != 0 {
		t.Fatal("invalid calls reached Chrome")
	}
}

func TestNavigation(t *testing.T) {
	f := start(t)

	blocked := []string{"file://host/path", "javascript:alert(1)", "chrome://settings", "data:text/plain,hello"}
	for _, url := range blocked {
		f.invoke("navigate", object{"url": url}, true)
		f.invoke("tab", object{"action": "new", "url": url}, true)
	}

	local := f.call("navigate", object{"url": "localhost:8443/app", "wait_until": "domcontentloaded"})
	if !strings.Contains(local, "https://localhost:8443/app") {
		t.Fatal(local)
	}

	out := f.call("navigate", object{"url": "example.test", "wait_until": "networkidle"})
	if !strings.Contains(out, "status 200\n[tab one] Test — https://example.test") {
		t.Fatal(out)
	}

	if out := f.call("tab", object{"action": "new", "url": "other.test"}); !strings.Contains(out, "[tab two]") {
		t.Fatal(out)
	}

	if out := f.call("tab", object{"action": "switch", "tab_id": "one"}); !strings.Contains(out, "[tab one]") {
		t.Fatal(out)
	}

	if out := f.call("tab", object{"action": "close", "tab_id": "two"}); strings.Contains(out, "two") {
		t.Fatal(out)
	}
}

func TestTree(t *testing.T) {
	f := start(t)

	limited := f.call("read_page", object{"depth": 1})
	if strings.Contains(limited, "Save") || !strings.Contains(limited, "[e2] group") {
		t.Fatal(limited)
	}

	sub := f.call("read_page", object{"ref": "e2", "filter": "interactive"})
	if !strings.Contains(sub, "Save") || strings.Contains(sub, "Edit") {
		t.Fatal(sub)
	}

	full := f.call("read_page", object{"filter": "all"})
	if len(full) != 50000 || !strings.HasSuffix(full, "[truncated]") {
		t.Fatal(len(full))
	}
	f.invoke("click", object{"ref": "e2"}, true)

	found := f.call("find", object{"query": "BUTTON sav"})
	if !strings.Contains(found, `button "Save"`) {
		t.Fatal(found)
	}
	ref, _, _ := strings.Cut(strings.TrimPrefix(found, "["), "]")

	if text := f.call("get_page_text", object{}); text != "welcome home" {
		t.Fatal(text)
	}
	f.call("navigate", object{"url": "about:blank"})

	stale := f.invoke("click", object{"ref": ref}, true)
	if !strings.Contains(stale.Content[0].(*mcp.TextContent).Text, "call read_page or find to refresh") {
		t.Fatal(stale)
	}
}

func TestImages(t *testing.T) {
	f := start(t, "--max-image-width=40")
	check := func(result *mcp.CallToolResult, mime string, w, h int) {
		t.Helper()
		img := result.Content[1].(*mcp.ImageContent)

		cfg, _, err := image.DecodeConfig(bytes.NewReader(img.Data))
		if err != nil || img.MIMEType != mime || cfg.Width != w || cfg.Height != h {
			t.Fatalf("%+v %s %v", cfg, img.MIMEType, err)
		}
	}
	check(f.invoke("screenshot", object{"format": "jpeg"}, false), "image/jpeg", 40, 20)
	f.call("read_page", object{"filter": "interactive"})
	check(f.invoke("zoom", object{"region": []int{3, 2, 15, 10}}, false), "image/png", 24, 16)
}

func TestActions(t *testing.T) {
	f := start(t)
	f.call("read_page", object{"filter": "interactive"})
	f.call("click", object{
		"ref":       "e1",
		"button":    "right",
		"clicks":    2,
		"modifiers": []string{"Alt", "Shift"},
	})

	event := f.last("Input.dispatchMouseEvent")
	if event["button"] != "right" || event["clickCount"] != 2.0 || event["modifiers"] != 9.0 || event["x"] != 20.0 {
		t.Fatal(event)
	}
	f.call("click", object{"x": 0, "y": 1})
	f.call("hover", object{"ref": "e1"})
	f.call("drag", object{
		"from_ref": "e1",
		"to_x":     50,
		"to_y":     60,
	})

	if e := f.last("Input.dispatchMouseEvent"); e["type"] != "mouseReleased" || e["x"] != 50.0 {
		t.Fatal(e)
	}

	typed := f.call("type", object{
		"ref":    "e2",
		"text":   "private",
		"clear":  true,
		"submit": true,
	})
	if strings.Contains(typed, "private") || !strings.Contains(typed, "[redacted]\n[tab one]") {
		t.Fatal(typed)
	}

	if text := f.call("form_input", object{"ref": "e2", "value": true}); !strings.Contains(text, "updated") {
		t.Fatal(text)
	}
	f.call("key", object{
		"key":     "Ctrl+a",
		"repeat":  2,
		"hold_ms": 1,
	})

	if e := f.last("Input.dispatchKeyEvent"); e["type"] != "keyUp" || e["modifiers"] != 2.0 {
		t.Fatal(e)
	}
	f.call("scroll", object{"direction": "up", "amount": 2})

	if e := f.last("Input.dispatchMouseEvent"); e["deltaY"] != -200.0 {
		t.Fatal(e)
	}
	f.call("scroll", object{"into_view": true, "ref": "e1"})
	f.call("wait", object{
		"duration_ms": 1,
		"text":        "welcome",
		"text_gone":   "gone",
	})
	f.invoke("wait", object{"text": "missing", "timeout_ms": 50}, true)
}

func TestOptIn(t *testing.T) {
	f := start(t, "--enable-diagnostics", "--enable-eval", "--enable-uploads")

	network := f.call("read_diagnostics", object{"source": "network", "clear": true})
	for _, secret := range []string{"hidden", "private", "user:pw", "token="} {
		if strings.Contains(network, secret) {
			t.Fatal(network)
		}
	}

	if !strings.Contains(network, "204 https://example.test/path") || !strings.Contains(network, "cancelled") {
		t.Fatal(network)
	}

	if out := f.call("read_diagnostics", object{"source": "network"}); out != "" {
		t.Fatal(out)
	}

	if out := f.call("read_diagnostics", object{"source": "console", "limit": 1}); out != "error: oops " {
		t.Fatal(out)
	}

	out := f.call("read_diagnostics", object{
		"source": "console",
		"level":  "log",
		"filter": "HEL",
	})
	if out != "log: hello" {
		t.Fatal(out)
	}
	f.invoke("eval", object{"expression": "noReply", "timeout_ms": 50}, true)

	if out := f.call("eval", object{"expression": "21*2"}); !strings.HasPrefix(out, "42\n[tab one]") {
		t.Fatal(out)
	}
	f.call("find", object{"query": "edit"})

	file := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(file, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}

	out = f.call("upload_file", object{"ref": "e1", "paths": []string{file}})
	if !strings.Contains(out, "sample.txt (4 bytes)") || f.last("DOM.setFileInputFiles")["backendNodeId"] != 5.0 {
		t.Fatal(out)
	}
}

func startSpawned(t *testing.T, flags ...string) (*fixture, func() error) {
	t.Helper()

	f := &fixture{
		t:       t,
		spawned: true,
		closed:  make(chan struct{}),
	}

	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)

	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}

	_, port, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("TASKSMITH_BROWSER_HELPER_PORT", port)

	a, b := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	done := make(chan error, 1)
	go func() {
		done <- browser.Run(ctx, flags, a)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)

	connect, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()

	session, err := client.Connect(connect, b, nil)
	if err != nil {
		t.Fatal(err)
	}

	f.client = session

	shutdown := func() error {
		closeErr := session.Close()

		select {
		case runErr := <-done:
			if closeErr != nil {
				return closeErr
			}

			return runErr
		case <-time.After(3 * time.Second):
			return fmt.Errorf("MCP shutdown timed out")
		}
	}

	return f, shutdown
}

func TestLaunchDevToolsActivePort(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("TASKSMITH_BROWSER_HELPER_MODE", "relaunch-active-port")

	f, shutdown := startSpawned(t, "--chrome-path", exe)

	out := f.call("list_tabs", object{})
	if !strings.Contains(out, `"active":true`) || !strings.Contains(out, `"tab_id":"one"`) {
		t.Fatalf("unexpected list_tabs output: %s", out)
	}

	if err := shutdown(); err != nil {
		t.Fatal(err)
	}

	if !f.browserClosed.Load() {
		t.Fatal("expected Browser.close to be sent on shutdown")
	}
}

func TestLaunchStaleDevToolsActivePort(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	profileDir := t.TempDir()
	stalePath := filepath.Join(profileDir, "DevToolsActivePort")

	if err := os.WriteFile(stalePath, []byte("1\n/devtools/stale\n"), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TASKSMITH_BROWSER_HELPER_MODE", "relaunch-active-port")
	t.Setenv("TASKSMITH_BROWSER_HELPER_DELAY", "60ms")

	f, shutdown := startSpawned(t, "--chrome-path", exe, "--user-data-dir", profileDir)

	out := f.call("list_tabs", object{})
	if !strings.Contains(out, `"active":true`) || !strings.Contains(out, `"tab_id":"one"`) {
		t.Fatalf("unexpected list_tabs output: %s", out)
	}

	if err := shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestLaunchExitIncludesStderr(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("TASKSMITH_BROWSER_HELPER_MODE", "fail-with-stderr")

	f, shutdown := startSpawned(t, "--chrome-path", exe)
	t.Cleanup(func() {
		_ = shutdown()
	})

	result := f.invoke("list_tabs", object{}, true)
	text := result.Content[0].(*mcp.TextContent).Text

	if !strings.Contains(text, "browser exited before CDP became available") ||
		!strings.Contains(text, "fatal launch error: gpu init failed") {
		t.Fatalf("expected stderr in error, got: %s", text)
	}
}

func TestReconnectAfterBrowserClose(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("TASKSMITH_BROWSER_HELPER_MODE", "relaunch-active-port")

	f, shutdown := startSpawned(t, "--chrome-path", exe)

	if tree := f.call("read_page", object{}); !strings.Contains(tree, "Home") {
		t.Fatalf("unexpected initial read_page output: %s", tree)
	}

	if f.wsAccepts.Load() != 1 {
		t.Fatalf("expected 1 WebSocket connection, got %d", f.wsAccepts.Load())
	}

	f.dropConnection()
	time.Sleep(30 * time.Millisecond)

	out := f.call("list_tabs", object{})
	if !strings.Contains(out, `"active":true`) || !strings.Contains(out, `"tab_id":"one"`) {
		t.Fatalf("unexpected list_tabs output after reconnect: %s", out)
	}

	if f.wsAccepts.Load() != 2 {
		t.Fatalf("expected reconnect to open a second WebSocket connection, got %d", f.wsAccepts.Load())
	}

	if err := shutdown(); err != nil {
		t.Fatal(err)
	}

	if !f.browserClosed.Load() {
		t.Fatal("expected Browser.close to be sent on shutdown")
	}
}
