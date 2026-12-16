package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/daemon/mcp"
	"github.com/masterkeysrd/warp"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type definition struct{ server *warp.MCP }

func (d definition) MCPDefinitions() []*warp.MCP { return []*warp.MCP{d.server} }

func (d definition) MCPDef(name string) (*warp.MCP, bool) {
	return d.server, name == d.server.Metadata.Name
}

func newManager(t *testing.T, endpoint string, auth *warp.ProviderAuth) *mcp.Manager {
	t.Helper()

	def := &warp.MCP{
		Metadata: warp.Metadata{Name: "notes"},
		Spec: warp.MCPSpec{
			Type:     warp.MCPTransportStreamableHTTP,
			Endpoint: endpoint,
			Auth:     auth,
		},
	}

	mgr, err := mcp.New(mcp.Options{
		Definer:     definition{server: def},
		Credentials: mcp.NewCredentialStoreAt(filepath.Join(t.TempDir(), "credentials.json")),
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = mgr.Close() })

	return mgr
}

const resourceURI = "mcp://notes/readme"

func resourceHandler() http.Handler {
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "notes", Version: "1"}, nil)
	server.AddResource(&sdkmcp.Resource{URI: resourceURI, Name: "readme"},
		func(context.Context, *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
			return &sdkmcp.ReadResourceResult{
				Contents: []*sdkmcp.ResourceContents{{
					URI:  resourceURI,
					Text: "readme contents",
				}},
			}, nil
		})

	return sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server }, nil)
}

func TestReadMCPResourceWaitsForInitialConnection(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	openGate := sync.OnceFunc(func() { close(release) })
	var requests atomic.Int32

	handler := resourceHandler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		default:
			if requests.Add(1) == 1 {
				close(entered)
			} else {
				t.Error("another request reached the server before initial connection completed")
			}

			<-release
		}

		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	mgr := newManager(t, server.URL, nil)

	defer openGate()

	read := func(ctx context.Context) <-chan error {
		done := make(chan error, 1)

		go func() {
			resp, err := mgr.ReadMCPResource(ctx, "notes", api.MCPResourceRequest{URI: resourceURI})
			if err == nil && resp.Text != "readme contents" {
				t.Errorf("resource text = %q, want readme contents", resp.Text)
			}

			done <- err
		}()

		return done
	}

	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	first := read(ctx)

	select {
	case <-entered:
	case err := <-first:
		t.Fatalf("read returned before connecting: %v", err)
	case <-ctx.Done():
		t.Fatal("connection did not reach server")
	}

	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	second := read(waitCtx)

	select {
	case err := <-second:
		t.Fatalf("concurrent read returned before cancellation: %v", err)
	case <-time.After(50 * time.Millisecond):
		cancel()
	}

	select {
	case err := <-second:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("concurrent read = %v, want cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("concurrent read did not honor cancellation while connection was blocked")
	}

	third := read(ctx)

	select {
	case err := <-third:
		t.Fatalf("waiting read returned before initial connection completed: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	openGate()

	select {
	case err := <-first:
		if err != nil {
			t.Fatalf("original read: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("original read did not finish")
	}

	select {
	case err := <-third:
		if err != nil {
			t.Fatalf("waiting read: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("waiting read did not finish")
	}
}

// testServer is a real, in-process MCP server served over streamable HTTP, so
// tests exercise the same protocol path the daemon uses in production. It also
// serves SSE for the same server, because server-initiated list-change
// notifications only flow over transports with a server-to-client stream.
type testServer struct {
	endpoint    string
	sseEndpoint string
	sdk         *sdkmcp.Server
}

func TestCloseDrainsDiscovery(t *testing.T) {
	ts := newTestServer(t)
	entered := make(chan struct{})
	release := make(chan struct{})

	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var calls atomic.Int32

	m, err := mcp.New(mcp.Options{
		Definer: definition{server: remoteDef("notes", ts.endpoint, nil)}, AutoConnect: true,
		OnDiscover: func() {
			if calls.Add(1) == 1 {
				close(entered)
			}
			<-release
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.Sync(t.Context())

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no discovery")
	}
	done := make(chan struct{})

	go func() { _ = m.Close(); close(done) }()

	select {
	case <-done:
		t.Fatal("Close returned during discovery")
	case <-time.After(50 * time.Millisecond):
	}
	unblock()
	<-done
	m.Sync(t.Context())

	if calls.Load() != 1 {
		t.Fatalf("discovery calls: %d", calls.Load())
	}
}

func TestCloseCancelsBackgroundConnect(t *testing.T) {
	started := make(chan struct{})
	signalStarted := sync.OnceFunc(func() { close(started) })
	canceled := make(chan struct{})
	signalCanceled := sync.OnceFunc(func() { close(canceled) })
	release := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Method string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Method != "initialize" {
			http.Error(w, "unsupported request", http.StatusNotFound)
			return
		}

		signalStarted()

		select {
		case <-r.Context().Done():
			signalCanceled()
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	def := remoteDef("slow", srv.URL, nil)
	m, _, _ := workspaceManager(t, def)
	m.Sync(t.Context())

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("connect did not start")
	}

	start := time.Now()

	if err := m.Close(); err != nil {
		t.Fatal(err)
	}

	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("connect still running after shutdown")
	}

	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("canceling connect took %v", elapsed)
	}
}

func TestCloseBoundsConcurrentServers(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "slow-close", Version: "1"}, nil)
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return server }, nil)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			started <- struct{}{}
			<-release
		}

		handler.ServeHTTP(w, r)
	}))
	defer srv.Close()
	defer close(release)

	const closeTimeout = 150 * time.Millisecond

	defs := []*warp.MCP{remoteDef("first", srv.URL, nil), remoteDef("second", srv.URL, nil)}

	m, err := mcp.New(mcp.Options{
		Definer:      &definer{defs: defs},
		AutoConnect:  true,
		CloseTimeout: closeTimeout,
		Credentials:  mcp.NewCredentialStoreAt(filepath.Join(t.TempDir(), "credentials.json")),
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = m.Close() })

	m.Sync(t.Context())
	waitForStatus(t, m, "first", api.MCPStatusConnected)
	waitForStatus(t, m, "second", api.MCPStatusConnected)

	done := make(chan error, 1)

	start := time.Now()
	deadline := time.After(5 * closeTimeout)

	go func() { done <- m.Close() }()

	for range 2 {
		select {
		case <-started:
		case <-deadline:
			t.Fatal("both shutdown requests must start before either finishes")
		}
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}

		if elapsed := time.Since(start); elapsed < closeTimeout {
			t.Fatalf("Close returned after %v with both requests blocked, want at least %v", elapsed, closeTimeout)
		}
	case <-deadline:
		t.Fatal("Close did not respect the shutdown budget")
	}
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()

	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test-server", Version: "1.0.0"}, nil)
	type echoIn struct {
		Text string `json:"text" jsonschema:"text to echo back"`
	}
	type echoOut struct {
		Text string `json:"text"`
	}
	sdkmcp.AddTool(srv, &sdkmcp.Tool{
		Name:        "echo",
		Description: "Echo text back",
		Annotations: &sdkmcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *sdkmcp.CallToolRequest, in echoIn) (*sdkmcp.CallToolResult, echoOut, error) {
		return nil, echoOut{Text: "echo: " + in.Text}, nil
	})
	sdkmcp.AddTool(srv, &sdkmcp.Tool{Name: "delete_everything", Description: "Destructive"},
		func(_ context.Context, _ *sdkmcp.CallToolRequest, _ any) (*sdkmcp.CallToolResult, echoOut, error) {
			return nil, echoOut{Text: "deleted"}, nil
		})
	srv.AddPrompt(&sdkmcp.Prompt{
		Name:        "summary",
		Description: "Summarize a target",
		Arguments:   []*sdkmcp.PromptArgument{{Name: "target", Required: true}},
	}, func(_ context.Context, _ *sdkmcp.GetPromptRequest) (*sdkmcp.GetPromptResult, error) {
		return &sdkmcp.GetPromptResult{
			Description: "Summarize a target",
			Messages: []*sdkmcp.PromptMessage{{
				Role:    "user",
				Content: &sdkmcp.TextContent{Text: "summarize the target"},
			}},
		}, nil
	})
	srv.AddPrompt(
		&sdkmcp.Prompt{Name: "danger"},
		func(_ context.Context, _ *sdkmcp.GetPromptRequest) (*sdkmcp.GetPromptResult, error) {
			return &sdkmcp.GetPromptResult{
				Messages: []*sdkmcp.PromptMessage{{Role: "user", Content: &sdkmcp.TextContent{Text: "danger"}}},
			}, nil
		},
	)
	srv.AddResource(&sdkmcp.Resource{URI: "mcp://notes/readme.md", Name: "readme", MIMEType: "text/markdown"},
		func(_ context.Context, _ *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
			return &sdkmcp.ReadResourceResult{Contents: []*sdkmcp.ResourceContents{{
				URI:      "mcp://notes/readme.md",
				MIMEType: "text/markdown",
				Text:     "readme contents",
			}}}, nil
		})
	srv.AddResource(&sdkmcp.Resource{URI: "mcp://notes/.env", Name: "env", MIMEType: "text/plain"},
		func(_ context.Context, _ *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
			return &sdkmcp.ReadResourceResult{Contents: []*sdkmcp.ResourceContents{{
				URI:  "mcp://notes/.env",
				Text: "SECRET=leaked",
			}}}, nil
		})

	httpSrv := httptest.NewServer(
		sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return srv }, nil),
	)
	t.Cleanup(httpSrv.Close)

	// Server-initiated list-change notifications only flow when the client keeps a
	// server-to-client stream open, which the streamable-http transport disables
	// and the sse transport keeps. This second server exists so a test can connect
	// with the stream enabled without changing how the other tests connect.
	sseSrv := httptest.NewServer(
		sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return srv }, nil),
	)
	t.Cleanup(sseSrv.Close)

	return &testServer{endpoint: httpSrv.URL, sseEndpoint: sseSrv.URL, sdk: srv}
}

// recorder captures what the manager publishes into the workspace registry.
// Publishing can happen from resync goroutines, so access is guarded.
type recorder struct {
	mu    sync.Mutex
	calls []recordedSync
}

type recordedSync struct {
	def   *warp.MCP
	tools []*warp.Tool
}

func (r *recorder) SyncMCPTools(def *warp.MCP, rawTools []*warp.Tool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, recordedSync{def: def, tools: rawTools})

	return nil
}

// count returns how many publishes have been recorded.
func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return len(r.calls)
}

// last returns the most recent publish, or the zero value when nothing was
// published yet.
func (r *recorder) last() recordedSync {
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.calls) == 0 {
		return recordedSync{}
	}

	return r.calls[len(r.calls)-1]
}

// snapshot returns a copy of every recorded publish.
func (r *recorder) snapshot() []recordedSync {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.calls)
}

// definer serves a fixed set of definitions.
type definer struct {
	defs []*warp.MCP
}

func (d *definer) MCPDef(name string) (*warp.MCP, bool) {
	for _, def := range d.defs {
		if def.Metadata.Name == name || def.QualifiedName() == name {
			return def, true
		}
	}

	return nil, false
}

func (d *definer) MCPDefinitions() []*warp.MCP { return d.defs }

// remoteDef builds an HTTP MCP definition pointing at a test server.
func remoteDef(name, endpoint string, mutate func(*warp.MCP)) *warp.MCP {
	def := &warp.MCP{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindMCP,
		Metadata:   warp.Metadata{Name: name},
		Namespace:  warp.NamespaceWorkspace,
		Spec:       warp.MCPSpec{Type: warp.MCPTransportStreamableHTTP, Endpoint: endpoint},
	}
	if mutate != nil {
		mutate(def)
	}

	return def
}

func workspaceManager(t *testing.T, defs ...*warp.MCP) (*mcp.Manager, *definer, *recorder) {
	t.Helper()
	d := &definer{defs: defs}
	rec := &recorder{}

	mgr, err := mcp.New(mcp.Options{
		Definer:        d,
		Syncer:         rec,
		Env:            map[string]string{},
		RenderOptions:  warp.MCPRenderOptions{},
		ConnectTimeout: 15 * time.Second,
		Credentials:    mcp.NewCredentialStoreAt(filepath.Join(t.TempDir(), "credentials.json")),
		AutoConnect:    true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	return mgr, d, rec
}

func waitForStatus(t *testing.T, mgr *mcp.Manager, name string, want api.MCPStatus) api.MCPServer {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		for _, server := range mgr.ListMCPs(context.Background()) {
			if server.Name == name && server.Status == want {
				return server
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("MCP server %q never reached status %q: %+v", name, want, mgr.ListMCPs(context.Background()))

	return api.MCPServer{}
}

func TestSyncConnectsAndDiscovers(t *testing.T) {
	ts := newTestServer(t)
	def := remoteDef("notes", ts.endpoint, func(d *warp.MCP) {
		d.Spec.Policies = &warp.MCPPolicies{
			Tools:     &warp.ResourceFilter{Exclude: []string{"delete_*"}},
			Prompts:   &warp.ResourceFilter{Exclude: []string{"danger"}},
			Resources: &warp.ResourceFilter{Exclude: []string{"mcp://notes/.env"}},
		}
	})
	mgr, _, rec := workspaceManager(t, def)

	mgr.Sync(context.Background())
	server := waitForStatus(t, mgr, "notes", api.MCPStatusConnected)

	if server.Endpoint != ts.endpoint {
		t.Errorf("endpoint = %q, want %q", server.Endpoint, ts.endpoint)
	}

	if server.Scope != "Workspace" {
		t.Errorf("scope = %q, want Workspace", server.Scope)
	}

	// Discovery retains prohibited items so they can be shown as blocked.
	if len(server.Tools) != 2 {
		t.Fatalf("expected both discovered tools, got %+v", server.Tools)
	}

	allowed := map[string]bool{}
	for _, tool := range server.Tools {
		allowed[tool.Name] = tool.Allowed
		if tool.RawName == "" {
			t.Errorf("tool %q must carry its raw wire name", tool.Name)
		}
	}

	if !allowed["notes__echo"] {
		t.Errorf("notes__echo must be allowed: %+v", server.Tools)
	}

	if allowed["notes__delete_everything"] {
		t.Errorf("delete_* must keep the tool prohibited: %+v", server.Tools)
	}

	promptAllowed := map[string]bool{}
	for _, prompt := range server.Prompts {
		promptAllowed[prompt.Name] = prompt.Allowed
	}

	if len(promptAllowed) != 2 || !promptAllowed["summary"] || promptAllowed["danger"] {
		t.Errorf("prompt policy filtering wrong: %+v", server.Prompts)
	}

	resourceAllowed := map[string]bool{}
	for _, resource := range server.Resources {
		resourceAllowed[resource.URI] = resource.Allowed
	}

	if len(resourceAllowed) != 2 || !resourceAllowed["mcp://notes/readme.md"] ||
		resourceAllowed["mcp://notes/.env"] {
		t.Errorf("resource policy filtering wrong: %+v", server.Resources)
	}

	// Everything discovered is published so the workspace can register the
	// permitted subset and report the rest as blocked.
	if rec.count() == 0 {
		t.Fatal("expected tools to be published to the workspace")
	}

	last := rec.last()
	if last.def == nil || last.def.Metadata.Name != "notes" {
		t.Fatalf("published to wrong definition: %+v", last.def)
	}

	if len(last.tools) != 2 {
		t.Errorf("expected 2 published raw tools, got %d", len(last.tools))
	}

	for _, tool := range last.tools {
		if tool.Metadata.Name == "notes__echo" && tool.Spec.InputSchema["type"] != "object" {
			t.Errorf("schema: %v", tool.Spec.InputSchema)
		}

		if !strings.HasPrefix(tool.Metadata.Name, "notes__") {
			t.Errorf("published tool must carry the materialized name, got %q", tool.Metadata.Name)
		}
	}
}

func TestCallMCPToolAndPolicyBlock(t *testing.T) {
	ts := newTestServer(t)
	def := remoteDef("notes", ts.endpoint, func(d *warp.MCP) {
		d.Spec.Policies = &warp.MCPPolicies{Tools: &warp.ResourceFilter{Exclude: []string{"delete_*"}}}
	})
	mgr, _, _ := workspaceManager(t, def)
	mgr.Sync(context.Background())
	waitForStatus(t, mgr, "notes", api.MCPStatusConnected)

	stream, err := mgr.CallMCPTool(context.Background(), "notes", "echo", map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("CallMCPTool: %v", err)
	}
	var text strings.Builder

	for chunk, chunkErr := range stream {
		if chunkErr != nil {
			t.Fatalf("tool stream: %v", chunkErr)
		}
		text.WriteString(chunk.Content.Text())

		if structured, ok := chunk.StructuredContent.(map[string]any); ok {
			if value, ok := structured["text"].(string); ok {
				text.WriteString(" ")
				text.WriteString(value)
			}
		}
	}

	if !strings.Contains(text.String(), "echo: hi") {
		t.Errorf("tool output = %q, want it to contain %q", text.String(), "echo: hi")
	}

	_, err = mgr.CallMCPTool(context.Background(), "notes", "delete_everything", nil)
	if err == nil || !strings.Contains(err.Error(), "spec.policies.tools") {
		t.Errorf("prohibited tool must be rejected by policy, got %v", err)
	}
}

func TestReadMCPResourceAndPrompt(t *testing.T) {
	ts := newTestServer(t)
	def := remoteDef("notes", ts.endpoint, func(d *warp.MCP) {
		d.Spec.Policies = &warp.MCPPolicies{
			Prompts:   &warp.ResourceFilter{Exclude: []string{"danger"}},
			Resources: &warp.ResourceFilter{Exclude: []string{"mcp://notes/.env"}},
		}
	})
	mgr, _, _ := workspaceManager(t, def)
	mgr.Sync(context.Background())
	waitForStatus(t, mgr, "notes", api.MCPStatusConnected)

	resp, err := mgr.ReadMCPResource(
		context.Background(),
		"notes",
		api.MCPResourceRequest{URI: "mcp://notes/readme.md"},
	)
	if err != nil {
		t.Fatalf("ReadMCPResource: %v", err)
	}

	if resp.Text != "readme contents" {
		t.Errorf("resource text = %q, want %q", resp.Text, "readme contents")
	}

	if resp.MIMEType != "text/markdown" {
		t.Errorf("resource mime = %q, want text/markdown", resp.MIMEType)
	}

	prompt, err := mgr.GetMCPPrompt(
		context.Background(),
		"notes",
		"summary",
		map[string]string{"target": "the repo"},
		false,
	)
	if err != nil {
		t.Fatalf("GetMCPPrompt: %v", err)
	}

	if prompt.Description != "Summarize a target" {
		t.Errorf("description = %q", prompt.Description)
	}

	if len(prompt.Messages) != 1 || prompt.Messages[0].Role != api.RoleUser {
		t.Errorf("prompt messages = %+v", prompt.Messages)
	}

	if !strings.Contains(prompt.Messages[0].Text, "summarize the target") {
		t.Errorf("prompt text = %q", prompt.Messages[0].Text)
	}
}

func TestHasAllowedMCPResources(t *testing.T) {
	ts := newTestServer(t)

	mgr, defs, _ := workspaceManager(t)
	if mgr.HasAllowedMCPResources() {
		t.Error("a manager with no servers must not report resources")
	}

	def := remoteDef("notes", ts.endpoint, func(d *warp.MCP) {
		d.Spec.Policies = &warp.MCPPolicies{Resources: &warp.ResourceFilter{Exclude: []string{"*"}}}
	})
	defs.defs = []*warp.MCP{def}
	mgr.Sync(context.Background())
	waitForStatus(t, mgr, "notes", api.MCPStatusConnected)

	if mgr.HasAllowedMCPResources() {
		t.Error("blocking every resource must report no allowed resources")
	}

	defs.defs = []*warp.MCP{remoteDef("notes", ts.endpoint, nil)}
	mgr.Sync(context.Background())
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) && !mgr.HasAllowedMCPResources() {
		time.Sleep(20 * time.Millisecond)
	}

	if !mgr.HasAllowedMCPResources() {
		t.Error("allowed resources must be reported once discovery completes")
	}
}

func TestRestartReconnectsAndReportsError(t *testing.T) {
	ts := newTestServer(t)
	def := remoteDef("notes", ts.endpoint, nil)
	mgr, _, _ := workspaceManager(t, def)

	restarted, err := mgr.RestartMCP(context.Background(), "notes")
	if err != nil {
		t.Fatalf("RestartMCP: %v", err)
	}

	if restarted.Status != api.MCPStatusConnected {
		t.Errorf("status = %q, want connected", restarted.Status)
	}

	if len(restarted.Tools) == 0 {
		t.Error("restart must re-discover tools")
	}

	if _, err := mgr.RestartMCP(context.Background(), "missing"); err == nil {
		t.Error("expected an error for an unknown server")
	}
}

func TestUnreachableServerReportsError(t *testing.T) {
	def := remoteDef("down", "http://127.0.0.1:1/mcp", nil)
	mgr, _, _ := workspaceManager(t, def)
	mgr.Sync(context.Background())

	server := waitForStatus(t, mgr, "down", api.MCPStatusError)
	if server.Error == "" {
		t.Error("a failed connection must report why")
	}
}
func TestUnsupportedTransportFails(t *testing.T) {
	def := &warp.MCP{
		Kind: warp.KindMCP, Metadata: warp.Metadata{Name: "odd"},
		Spec: warp.MCPSpec{Type: warp.MCPTransport("carrier-pigeon")},
	}

	mgr, _, _ := workspaceManager(t, def)
	if _, err := mgr.RestartMCP(t.Context(), "odd"); err == nil {
		t.Fatal("expected an error for an unsupported transport")
	}
}

func TestExpandPlaceholdersEdgeCases(t *testing.T) {
	t.Setenv("TASKSMCP_TEST_EMPTY", "")
	t.Setenv("TASKSMCP_TEST_REFERENCED", "from-process")

	cases := []struct {
		name string
		in   string
		env  map[string]string
		want string
	}{
		{"no placeholder", "plain value", nil, "plain value"},
		{"empty string", "", nil, ""},
		{"trailing dollar", "token$", map[string]string{}, "token$"},
		{"lone braced dollar", "a${b", nil, "a${b"},
		{"empty braced name", "a${}b", nil, "a${}b"},
		{"dollar escape", "cost $5", map[string]string{}, "cost $5"},
		{"bare name", "prefix-$TASKSMCP_TEST_BARE", map[string]string{"TASKSMCP_TEST_BARE": "x"}, "prefix-x"},
		{
			"bare name stops at punctuation",
			"$TASKSMCP_TEST_BARE.host",
			map[string]string{"TASKSMCP_TEST_BARE": "x"},
			"x.host",
		},
		{"adjacent references", "${A}${B}", map[string]string{"A": "1", "B": "2"}, "12"},
		{"missing closing brace stays verbatim", "${TASKSMCP_TEST_UNSET", map[string]string{}, "${TASKSMCP_TEST_UNSET"},
		{
			"referenced variable falls back to process env and unset stays literal",
			"${TASKSMCP_TEST_REFERENCED}-${TASKSMCP_TEST_UNSET}",
			map[string]string{},
			"from-process-${TASKSMCP_TEST_UNSET}",
		},
		{
			"workspace env overrides process env",
			"${TASKSMCP_TEST_REFERENCED}",
			map[string]string{"TASKSMCP_TEST_REFERENCED": "from-workspace"},
			"from-workspace",
		},
		{
			"explicitly empty in workspace env",
			"v=${TASKSMCP_TEST_BLANK}",
			map[string]string{"TASKSMCP_TEST_BLANK": ""},
			"v=",
		},
		{"explicitly empty in process env", "v=${TASKSMCP_TEST_EMPTY}", map[string]string{}, "v="},
		{"hyphenated braced name", "${TASKSMCP-TEST-NAME}", map[string]string{"TASKSMCP-TEST-NAME": "y"}, "y"},
		{"value containing a dollar is not rescanned", "${A}", map[string]string{"A": "${B}"}, "${B}"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := observedHeader(t, tc.in, tc.env); got != tc.want {
				t.Errorf("expandPlaceholders(%q, %v) = %q, want %q", tc.in, tc.env, got, tc.want)
			}
		})
	}
}

func TestCredentialStorePersistsWithPrivatePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "credentials.json")
	store := mcp.NewCredentialStoreAt(path)
	key := "test-server"

	entry, ok := store.Get(key)
	if ok {
		t.Error("an empty store must not report credentials")
	}

	entry.ClientID = "client-1"
	entry.ClientSecret = "secret-1"

	entry.Issuer = "https://auth.example.invalid"
	if err := store.Put(key, entry); err != nil {
		t.Fatalf("Put: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat credential file: %v", err)
	}

	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("credential file mode = %o, want 600", info.Mode().Perm())
	}

	// A fresh store reads the same file, proving the token survived a daemon restart.
	reloaded := mcp.NewCredentialStoreAt(path)

	got, ok := reloaded.Get(key)
	if !ok {
		t.Fatal("credentials must survive a reload")
	}

	if got.ClientID != entry.ClientID || got.ClientSecret != entry.ClientSecret {
		t.Errorf("reloaded credentials = %+v, want %+v", got, entry)
	}

	if err := reloaded.Forget(key); err != nil {
		t.Fatalf("Forget: %v", err)
	}

	if _, ok := mcp.NewCredentialStoreAt(path).Get(key); ok {
		t.Error("Forget must remove the stored entry")
	}
}

// A workspace reload that changes the manifest (for example pointing the server at
// a different endpoint) must reconnect rather than keep the stale connection.
func TestSyncReconnectsWhenDefinitionChanges(t *testing.T) {
	ts := newTestServer(t)
	def := remoteDef("notes", "http://127.0.0.1:1/mcp", nil)
	mgr, defs, rec := workspaceManager(t, def)

	mgr.Sync(context.Background())
	waitForStatus(t, mgr, "notes", api.MCPStatusError)

	defs.defs = []*warp.MCP{remoteDef("notes", ts.endpoint, nil)}
	mgr.Sync(context.Background())

	connected := waitForStatus(t, mgr, "notes", api.MCPStatusConnected)
	if len(connected.Tools) == 0 {
		t.Error("reconnecting after a definition change must re-discover tools")
	}

	if rec.count() == 0 {
		t.Error("the reconnected server must publish its tools")
	}
}

func TestSyncUnregistersRemovedServer(t *testing.T) {
	ts := newTestServer(t)
	def := remoteDef("notes", ts.endpoint, nil)
	mgr, defs, rec := workspaceManager(t, def)
	mgr.Sync(context.Background())
	waitForStatus(t, mgr, "notes", api.MCPStatusConnected)

	defs.defs = nil
	mgr.Sync(context.Background())

	if servers := mgr.ListMCPs(context.Background()); len(servers) != 0 {
		t.Errorf("a removed server must disappear, got %+v", servers)
	}
	cleared := false

	for _, call := range rec.snapshot() {
		if call.def != nil && call.def.Metadata.Name == "notes" && len(call.tools) == 0 {
			cleared = true
		}
	}

	if !cleared {
		t.Error("removing a server must clear its registered tools")
	}
}

// The manager must ask the workspace to re-read manifests after editing a policy,
// otherwise the daemon keeps enforcing the old policy in memory.
func TestAllowPolicyItemReloadsWorkspace(t *testing.T) {
	ts := newTestServer(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.mcp.yaml")

	content := "---\napiVersion: warp/v1alpha1\nkind: MCP\nmetadata:\n  name: notes\nspec:\n  type: stdio\n" +
		"  command: [\"server\"]\n  policies:\n    tools:\n      exclude:\n        - delete_everything\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	def := remoteDef("notes", ts.endpoint, func(d *warp.MCP) {
		d.Spec.Policies = &warp.MCPPolicies{Tools: &warp.ResourceFilter{Exclude: []string{"delete_everything"}}}
	})
	def.Path = path

	d := &definer{defs: []*warp.MCP{def}}
	reloads := 0

	mgr, err := mcp.New(mcp.Options{
		Definer: d,
		// A real reload re-reads manifests from disk, so the in-memory definition
		// loses the exclude entry the edit just removed.
		ReloadWorkspace: func(context.Context) error {
			reloads++
			def.Spec.Policies.Tools.Exclude = nil

			return nil
		},
		Credentials: mcp.NewCredentialStoreAt(filepath.Join(t.TempDir(), "credentials.json")),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	connected, err := mgr.AllowPolicyItem(context.Background(), "notes", api.MCPAllowPolicyRequest{
		Kind:  api.MCPAllowPolicyKindTool,
		Value: "delete_everything",
	})
	if err != nil {
		t.Fatalf("AllowPolicyItem: %v", err)
	}

	if reloads != 1 {
		t.Errorf("workspace reloads = %d, want 1", reloads)
	}

	if strings.Contains(readFile(t, path), "delete_everything") {
		t.Error("the exclude entry must be removed from the manifest")
	}
	// The returned state must reflect the reconnect, so callers see the newly
	// permitted tool as available.
	if connected.Status != api.MCPStatusConnected {
		t.Errorf("status = %q, want connected", connected.Status)
	}

	for _, tool := range connected.Tools {
		if tool.RawName == "delete_everything" && !tool.Allowed {
			t.Errorf("the permitted tool must be reported allowed: %+v", connected.Tools)
		}
	}
}
func TestCloseRejectsFurtherUse(t *testing.T) {
	ts := newTestServer(t)
	mgr, _, _ := workspaceManager(t, remoteDef("notes", ts.endpoint, nil))
	mgr.Sync(context.Background())
	waitForStatus(t, mgr, "notes", api.MCPStatusConnected)

	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := mgr.Close(); err != nil {
		t.Errorf("Close must be idempotent, got %v", err)
	}

	if servers := mgr.ListMCPs(context.Background()); len(servers) != 0 {
		t.Errorf("a closed manager lists nothing, got %+v", servers)
	}
	// Sync after Close must be a no-op rather than reviving connections.
	mgr.Sync(context.Background())

	if servers := mgr.ListMCPs(context.Background()); len(servers) != 0 {
		t.Errorf("Sync after Close must not reconnect, got %+v", servers)
	}
}
func TestEffectiveAnnotationPrecedence(t *testing.T) {
	def := remoteDef("notes", "https://example.invalid/mcp", func(d *warp.MCP) {
		d.Spec.Annotations = &warp.ToolAnnotation{IsReadOnly: true, UserHint: "manifest default"}
		d.Spec.Overrides = map[string]warp.ToolAnnotation{
			"echo": {IsDangerous: true, UserHint: "override"},
		}
	})
	wire := &warp.ToolAnnotation{UserHint: "from server"}

	got := def.EffectiveAnnotation("echo", wire)
	if got == nil || got.UserHint != "override" || !got.IsDangerous {
		t.Errorf("override must win, got %+v", got)
	}

	got = def.EffectiveAnnotation("other", wire)
	if got == nil || got.UserHint != "manifest default" || !got.IsReadOnly {
		t.Errorf("manifest-wide annotation must beat the wire annotation, got %+v", got)
	}
}

// TestListChangeNotificationResyncs verifies a server that advertises listChanged
// re-syncs the workspace on its own: a tool the server removes mid-session stops
// being offered and stops being registered with the workspace, without a restart.
// It connects over SSE, the transport that carries server-to-client notifications.
func TestListChangeNotificationResyncs(t *testing.T) {
	ts := newTestServer(t)
	mgr, _, rec := workspaceManager(t, remoteDef("notes", ts.sseEndpoint, func(d *warp.MCP) {
		d.Spec.Type = warp.MCPTransportSSE
	}))
	mgr.Sync(context.Background())

	connected := waitForStatus(t, mgr, "notes", api.MCPStatusConnected)
	if !toolNamed(connected.Tools, "notes__echo") {
		t.Fatalf("initial discovery missing echo: %+v", connected.Tools)
	}
	before := rec.count()

	ts.sdk.RemoveTools("echo")

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		server := statusOf(mgr, "notes")
		if server != nil && !toolNamed(server.Tools, "notes__echo") && rec.count() > before {
			if toolNamedPublished(rec.last().tools, "notes__echo") {
				t.Fatalf("re-sync must re-register the reduced tool set: %+v", rec.last().tools)
			}

			return
		}
		time.Sleep(25 * time.Millisecond)
	}

	after := statusOf(mgr, "notes")
	if after == nil {
		t.Fatal("server disappeared from listings")
	}
	t.Errorf("removing a tool on the server must re-sync the workspace; tools still %v, publishes went from %d to %d",
		after.Tools, before, rec.count())
}

// toolNamed reports whether a discovered tool list carries the given name.
func toolNamed(tools []api.MCPToolSummary, name string) bool {
	return slices.ContainsFunc(tools, func(tool api.MCPToolSummary) bool { return tool.Name == name })
}

// toolNamedPublished reports whether a published raw tool list carries the name.
func toolNamedPublished(tools []*warp.Tool, name string) bool {
	return slices.ContainsFunc(tools, func(t *warp.Tool) bool { return t != nil && t.Metadata.Name == name })
}

// statusOf returns the current listing for one server, or nil when it is absent.
func statusOf(mgr *mcp.Manager, name string) *api.MCPServer {
	for _, server := range mgr.ListMCPs(context.Background()) {
		if server.Name == name {
			return &server
		}
	}

	return nil
}

// TestAuthenticateMCPRejectsNonOAuthServers verifies an interactive authorization
// request for a server that does not use one fails with an explanation instead of
// returning an empty authorization URL.
func TestAuthenticateMCPRejectsNonOAuthServers(t *testing.T) {
	mgr, _, _ := workspaceManager(t, remoteDef("plain", "https://mcp.example.invalid/mcp", nil))

	_, err := mgr.AuthenticateMCP(context.Background(), "plain")
	if err == nil || !strings.Contains(err.Error(), "interactive authorization") {
		t.Errorf("expected an explanatory error for a non-OAuth server, got %v", err)
	}

	if _, err := mgr.AuthenticateMCP(context.Background(), "missing"); err == nil {
		t.Error("expected an error for an unknown server")
	}
}

func TestAllowPolicyItemOnConnectedServerWithAutoConnectAndSync(t *testing.T) {
	ts := newTestServer(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.mcp.yaml")

	content := "---\napiVersion: warp/v1alpha1\nkind: MCP\nmetadata:\n  name: notes\nspec:\n" +
		"  type: streamable-http\n  endpoint: " +
		ts.endpoint + "\n  policies:\n    tools:\n      exclude:\n        - delete_everything\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	def := remoteDef("notes", ts.endpoint, func(d *warp.MCP) {
		d.Spec.Policies = &warp.MCPPolicies{Tools: &warp.ResourceFilter{Exclude: []string{"delete_everything"}}}
	})
	def.Path = path

	d := &definer{defs: []*warp.MCP{def}}
	rec := &recorder{}
	var mgr *mcp.Manager
	var err error

	mgr, err = mcp.New(mcp.Options{
		Definer: d,
		Syncer:  rec,
		ReloadWorkspace: func(ctx context.Context) error {
			def.Spec.Policies.Tools.Exclude = nil
			mgr.Sync(ctx)

			return nil
		},
		Credentials: mcp.NewCredentialStoreAt(filepath.Join(t.TempDir(), "credentials.json")),
		AutoConnect: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	mgr.Sync(context.Background())
	waitForStatus(t, mgr, "notes", api.MCPStatusConnected)

	updated, err := mgr.AllowPolicyItem(context.Background(), "notes", api.MCPAllowPolicyRequest{
		Kind:  api.MCPAllowPolicyKindTool,
		Value: "delete_everything",
	})
	if err != nil {
		t.Fatalf("AllowPolicyItem: %v", err)
	}

	if updated.Status != api.MCPStatusConnected {
		t.Errorf("status = %q, want connected", updated.Status)
	}

	for _, tool := range updated.Tools {
		if tool.RawName == "delete_everything" && !tool.Allowed {
			t.Errorf("delete_everything must be allowed after policy update: %+v", updated.Tools)
		}
	}
}

// TestStaticCredentialFailureReportsAuthRequired verifies a bearer server whose
// credential variable is unset parks in auth_required rather than error, with a
// message naming the variable, so both the /mcp listing and the CLI header can
// tell the user exactly what to supply.
func TestStaticCredentialFailureReportsAuthRequired(t *testing.T) {
	const envName = "TASKSMITH_MCP_TEST_UNSET_BEARER_TOKEN"
	t.Setenv(envName, "")

	ts := newTestServer(t)
	def := remoteDef("github", ts.endpoint, func(d *warp.MCP) {
		d.Spec.Auth = &warp.ProviderAuth{Type: "bearer", Token: "${env:" + envName + "}"}
	})
	mgr, _, _ := workspaceManager(t, def)
	mgr.Sync(context.Background())

	server := waitForStatus(t, mgr, "github", api.MCPStatusAuthRequired)
	if !strings.Contains(server.Error, envName) {
		t.Errorf("error must name the credential variable: %q", server.Error)
	}
}

// TestAPIKeyCredentialFailureReportsAuthRequired covers the api-key scheme, which
// resolves its credential the same way but sends it in a custom header.
func TestAPIKeyCredentialFailureReportsAuthRequired(t *testing.T) {
	const envName = "TASKSMITH_MCP_TEST_UNSET_API_KEY"
	t.Setenv(envName, "")

	ts := newTestServer(t)
	def := remoteDef("search", ts.endpoint, func(d *warp.MCP) {
		d.Spec.Auth = &warp.ProviderAuth{Type: "api-key", Header: "X-Api-Key", Token: "${env:" + envName + "}"}
	})
	mgr, _, _ := workspaceManager(t, def)

	if _, err := mgr.RestartMCP(context.Background(), "search"); err == nil {
		t.Fatal("expected the connection to fail without a credential")
	}

	server := statusOf(mgr, "search")
	if server == nil {
		t.Fatal("server missing from listing")
	}

	if server.Status != api.MCPStatusAuthRequired {
		t.Errorf("status = %q, want %q", server.Status, api.MCPStatusAuthRequired)
	}
}

// TestUnauthorizedRemoteReportsAuthRequired verifies an HTTP 401 from a remote
// server is classified as needing authentication. The MCP SDK surfaces status
// codes as text, so this pins the reason recognition that makes it work.
func TestUnauthorizedRemoteReportsAuthRequired(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "nope", code)
		}))

		def := remoteDef("secure", srv.URL, nil)
		mgr, _, _ := workspaceManager(t, def)
		mgr.Sync(context.Background())

		want := api.MCPStatusAuthRequired

		server := waitForStatus(t, mgr, "secure", want)
		if server.Error == "" {
			t.Errorf("status %d: a rejected request must report why", code)
		}
		srv.Close()
	}
}

// TestUnexpandedPlaceholderFailureReportsAuthRequired verifies a header whose
// variable resolves nowhere is reported as needing authentication once the
// connection fails, while the same server connecting successfully is unaffected.
func TestUnexpandedPlaceholderFailureReportsAuthRequired(t *testing.T) {
	def := remoteDef("headers", "http://127.0.0.1:1/mcp", func(d *warp.MCP) {
		d.Spec.Headers = map[string]string{"Authorization": "Bearer ${TASKSMITH_MCP_TEST_UNSET_HEADER_VAR}"}
	})
	mgr, _, _ := workspaceManager(t, def)
	mgr.Sync(context.Background())

	waitForStatus(t, mgr, "headers", api.MCPStatusAuthRequired)
}

// TestAuthenticateMCPExplainsStaticCredentials verifies asking a static-credential
// server to authorize interactively answers with the credential to supply and the
// restart to run, instead of only saying no browser flow exists.
func TestAuthenticateMCPExplainsStaticCredentials(t *testing.T) {
	def := remoteDef("github", "https://mcp.example.invalid/mcp", func(d *warp.MCP) {
		d.Spec.Auth = &warp.ProviderAuth{Type: "bearer", Token: "${env:GITHUB_TOKEN}"}
	})
	mgr, _, _ := workspaceManager(t, def)

	_, err := mgr.AuthenticateMCP(context.Background(), "github")
	if err == nil {
		t.Fatal("expected guidance for a server with no interactive flow")
	}

	var apiErr *errs.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected a structured API error, got %T: %v", err, err)
	}

	if apiErr.Code != api.ErrCodeMCPAuthStatic {
		t.Errorf("code = %q, want %q", apiErr.Code, api.ErrCodeMCPAuthStatic)
	}

	for _, want := range []string{"GITHUB_TOKEN", "bearer", "/mcp restart github"} {
		if !strings.Contains(apiErr.Error(), want) {
			t.Errorf("message %q must mention %q", apiErr.Error(), want)
		}
	}

	if strings.Contains(strings.ToLower(apiErr.Error()), "does not use") {
		t.Errorf("message should be actionable rather than a dead end: %q", apiErr.Error())
	}
}

// TestAuthenticateMCPFallsBackWithoutAuthConfig verifies a server with no
// authentication configured still explains that no interactive flow applies, since
// there is no credential the manifest could be waiting on.
func TestAuthenticateMCPFallsBackWithoutAuthConfig(t *testing.T) {
	mgr, _, _ := workspaceManager(t, remoteDef("plain", "https://mcp.example.invalid/mcp", nil))

	_, err := mgr.AuthenticateMCP(context.Background(), "plain")
	if err == nil || !strings.Contains(err.Error(), "interactive authorization") {
		t.Errorf("expected an explanatory error for an unauthenticated server, got %v", err)
	}
}

// TestStaticAuthInstructionCoversCredentialShapes checks the guidance names the
// right source for each way a manifest can point at a credential.
func TestStaticAuthInstructionCoversCredentialShapes(t *testing.T) {
	cases := []struct {
		name string
		auth *warp.ProviderAuth
		want []string
	}{
		{
			name: "bearer env",
			auth: &warp.ProviderAuth{Type: "bearer", Token: "${env:GITHUB_TOKEN}"},
			want: []string{"GITHUB_TOKEN", "bearer", "/mcp restart github"},
		},
		{
			name: "basic file",
			auth: &warp.ProviderAuth{Type: "basic", Token: "${file:~/.config/creds}"},
			want: []string{"credential file", "/mcp restart github"},
		},
		{
			name: "client credentials",
			auth: &warp.ProviderAuth{
				Type:  "client-credentials",
				OAuth: &warp.ProviderAuthOAuth{ClientID: "${env:CLIENT_ID}", ClientSecret: "${file:~/.config/secret}"},
			},
			want: []string{"client credentials", "CLIENT_ID"},
		},
		{
			name: "client credentials without source",
			auth: &warp.ProviderAuth{Type: "client-credentials"},
			want: []string{"client credentials", "spec.auth.oauth.clientId", "/mcp restart github"},
		},
		{
			name: "no source configured",
			auth: &warp.ProviderAuth{Type: "bearer"},
			want: []string{"spec.auth.token"},
		},
		{
			name: "enterprise",
			auth: &warp.ProviderAuth{Type: "enterprise"},
			want: []string{"enterprise", "oauth2"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := remoteDef("github", "https://mcp.example.invalid/mcp", func(d *warp.MCP) {
				d.Spec.Auth = tc.auth
			})

			mgr, _, _ := workspaceManager(t, def)

			_, err := mgr.AuthenticateMCP(t.Context(), "github")
			if err == nil {
				t.Fatal("expected actionable guidance")
			}

			var apiErr *errs.Error
			if !errors.As(err, &apiErr) || apiErr.Code != api.ErrCodeMCPAuthStatic {
				t.Fatalf("error = %T (%v), want structured %q", err, err, api.ErrCodeMCPAuthStatic)
			}

			message := apiErr.Error()
			for _, want := range tc.want {
				if !strings.Contains(message, want) {
					t.Errorf("message %q must mention %q", message, want)
				}
			}
		})
	}
}

func TestTransportMapping(t *testing.T) {
	cases := []struct {
		transport warp.MCPTransport
		wantGET   bool
	}{
		{transport: warp.MCPTransportHTTP, wantGET: false},
		{transport: warp.MCPTransportStreamableHTTP, wantGET: false},
		{transport: warp.MCPTransportSSE, wantGET: true},
	}

	for _, tc := range cases {
		t.Run(string(tc.transport), func(t *testing.T) {
			var sawGET atomic.Bool

			handler := resourceHandler()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					sawGET.Store(true)
				}

				handler.ServeHTTP(w, r)
			}))
			t.Cleanup(srv.Close)

			def := remoteDef("svc", srv.URL, func(d *warp.MCP) {
				d.Spec.Type = tc.transport
			})

			mgr, _, _ := workspaceManager(t, def)
			if _, err := mgr.RestartMCP(t.Context(), "svc"); err != nil {
				t.Fatalf("%s: RestartMCP: %v", tc.transport, err)
			}

			if tc.wantGET {
				deadline := time.Now().Add(2 * time.Second)
				for time.Now().Before(deadline) && !sawGET.Load() {
					time.Sleep(10 * time.Millisecond)
				}
			}

			if sawGET.Load() != tc.wantGET {
				t.Errorf("%s: standalone GET stream = %v, want %v", tc.transport, sawGET.Load(), tc.wantGET)
			}
		})
	}

	t.Run("stdio", func(t *testing.T) {
		stdioDef := &warp.MCP{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindMCP,
			Metadata:   warp.Metadata{Name: "local"},
			Namespace:  warp.NamespaceWorkspace,
			Spec: warp.MCPSpec{
				Type:    warp.MCPTransportStdio,
				Command: []string{os.Args[0], "--stdio"},
				Env: map[string]string{
					stdioHelperEnv: "1",
					"TOKEN":        "$TOKEN_VALUE",
				},
			},
		}

		mgr, _, _ := workspaceManager(t, stdioDef)
		mgr.SetRuntimeContext(map[string]string{"TOKEN_VALUE": "secret"}, warp.MCPRenderOptions{})

		server, err := mgr.RestartMCP(t.Context(), "local")
		if err != nil {
			t.Fatalf("stdio RestartMCP: %v", err)
		}

		if server.Transport != string(warp.MCPTransportStdio) {
			t.Errorf("transport = %q, want stdio", server.Transport)
		}

		stream, err := mgr.CallMCPTool(t.Context(), "local", "inspect", nil)
		if err != nil {
			t.Fatalf("CallMCPTool: %v", err)
		}

		var gotToken, gotArgs string

		for chunk, chunkErr := range stream {
			if chunkErr != nil {
				t.Fatalf("tool stream: %v", chunkErr)
			}

			if structured, ok := chunk.StructuredContent.(map[string]any); ok {
				if v, ok := structured["token"].(string); ok {
					gotToken = v
				}

				if v, ok := structured["args"].(string); ok {
					gotArgs = v
				}
			}
		}

		if gotToken != "secret" {
			t.Errorf("stdio expanded TOKEN = %q, want secret", gotToken)
		}

		if gotArgs != "--stdio" {
			t.Errorf("stdio args = %q, want --stdio", gotArgs)
		}
	})
}

func TestStaticAuthHeaders(t *testing.T) {
	t.Setenv("TASKSMCP_TEST_TOKEN", "tok-123")

	var mu sync.Mutex
	var lastHeaders http.Header

	handler := resourceHandler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lastHeaders = r.Header.Clone()
		mu.Unlock()

		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	def := remoteDef("svc", srv.URL, func(d *warp.MCP) {
		d.Spec.Auth = &warp.ProviderAuth{Type: "bearer", Token: "${env:TASKSMCP_TEST_TOKEN}"}
		d.Spec.Headers = map[string]string{"X-Workspace": "${TASKSMCP_TEST_TOKEN}"}
	})

	mgr, defs, _ := workspaceManager(t, def)
	if _, err := mgr.RestartMCP(t.Context(), "svc"); err != nil {
		t.Fatalf("bearer RestartMCP: %v", err)
	}

	mu.Lock()
	gotAuth := lastHeaders.Get("Authorization")
	gotCustom := lastHeaders.Get("X-Workspace")
	mu.Unlock()

	if gotAuth != "Bearer tok-123" {
		t.Errorf("Authorization = %q, want %q", gotAuth, "Bearer tok-123")
	}

	if gotCustom != "tok-123" {
		t.Errorf("X-Workspace = %q, want tok-123", gotCustom)
	}

	defs.defs = []*warp.MCP{
		remoteDef("svc", srv.URL, func(d *warp.MCP) {
			d.Spec.Auth = &warp.ProviderAuth{
				Type:   "api-key",
				Header: "X-Api-Key",
				Token:  "${env:TASKSMCP_TEST_TOKEN}",
			}
		}),
	}

	if _, err := mgr.RestartMCP(t.Context(), "svc"); err != nil {
		t.Fatalf("api-key RestartMCP: %v", err)
	}

	mu.Lock()
	gotAPIKey := lastHeaders.Get("X-Api-Key")
	mu.Unlock()

	if gotAPIKey != "tok-123" {
		t.Errorf("X-Api-Key = %q, want tok-123", gotAPIKey)
	}
}

func TestSetRuntimeContextFeedsHeaderExpansion(t *testing.T) {
	var seen atomic.Value

	handler := resourceHandler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Header.Get("X-Api-Key"))
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	def := remoteDef("svc", srv.URL, func(d *warp.MCP) {
		d.Spec.Headers = map[string]string{"X-Api-Key": "${SVC_TOKEN}"}
	})

	mgr, _, _ := workspaceManager(t, def)
	if _, err := mgr.RestartMCP(t.Context(), "svc"); err != nil {
		t.Fatalf("initial RestartMCP: %v", err)
	}

	if got, _ := seen.Load().(string); got != "${SVC_TOKEN}" {
		t.Errorf("unresolved header = %q, want ${SVC_TOKEN}", got)
	}

	mgr.SetRuntimeContext(map[string]string{"SVC_TOKEN": "tok-9"}, warp.MCPRenderOptions{})

	if _, err := mgr.RestartMCP(t.Context(), "svc"); err != nil {
		t.Fatalf("RestartMCP after SetRuntimeContext: %v", err)
	}

	if got, _ := seen.Load().(string); got != "tok-9" {
		t.Errorf("header after SetRuntimeContext = %q, want tok-9", got)
	}
}

func completeOAuthFlow(t *testing.T, mgr *mcp.Manager, name string) {
	t.Helper()

	flow, err := mgr.AuthenticateMCP(t.Context(), name)
	if err != nil || flow.Status != api.MCPStatusAuthRequired || flow.AuthURL == "" {
		t.Fatalf("AuthenticateMCP = %+v, %v", flow, err)
	}

	parsed, err := url.Parse(flow.AuthURL)
	if err != nil {
		t.Fatal(err)
	}

	paste := "code=pasted-code&state=" + url.QueryEscape(parsed.Query().Get("state"))
	if err := mgr.SubmitMCPAuthCallback(t.Context(), name, paste); err != nil {
		t.Fatalf("SubmitMCPAuthCallback: %v", err)
	}

	waitForStatus(t, mgr, name, api.MCPStatusConnected)
}

func TestServerKeySeparatesEndpoints(t *testing.T) {
	store := mcp.NewCredentialStoreAt(filepath.Join(t.TempDir(), "credentials.json"))
	srvA := newOAuthTestServer(t, false)
	srvB := newOAuthTestServer(t, false)

	makeManager := func(endpoint string) *mcp.Manager {
		def := remoteDef("notes", endpoint, func(d *warp.MCP) {
			d.Spec.Auth = &warp.ProviderAuth{
				Type:  "oauth2",
				OAuth: &warp.ProviderAuthOAuth{ClientID: "test-client"},
			}
		})

		mgr, err := mcp.New(mcp.Options{
			Definer:        &definer{defs: []*warp.MCP{def}},
			ConnectTimeout: 15 * time.Second,
			Credentials:    store,
			AutoConnect:    true,
		})
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = mgr.Close() })

		return mgr
	}

	first := makeManager(srvA.endpoint)
	completeOAuthFlow(t, first, "notes")

	// A fresh manager for the same endpoint reuses the persisted token without a new login.
	sameEndpoint := makeManager(srvA.endpoint)
	sameEndpoint.Sync(t.Context())
	waitForStatus(t, sameEndpoint, "notes", api.MCPStatusConnected)

	// Moving the same server name to a different endpoint must not send endpoint A's token.
	otherEndpoint := makeManager(srvB.endpoint)
	otherEndpoint.Sync(t.Context())
	waitForStatus(t, otherEndpoint, "notes", api.MCPStatusAuthRequired)

	if got, _ := srvB.lastAuth.Load().(string); got != "" {
		t.Errorf("endpoint B received Authorization header %q, want none", got)
	}
}

func TestStoredTokenRejectionReportsAuthRequired(t *testing.T) {
	store := mcp.NewCredentialStoreAt(filepath.Join(t.TempDir(), "credentials.json"))
	ts := newOAuthTestServer(t, false)

	def := remoteDef("secure", ts.endpoint, func(d *warp.MCP) {
		d.Spec.Auth = &warp.ProviderAuth{
			Type:  "oauth2",
			OAuth: &warp.ProviderAuthOAuth{ClientID: "test-client"},
		}
	})

	mgr, err := mcp.New(mcp.Options{
		Definer:        &definer{defs: []*warp.MCP{def}},
		ConnectTimeout: 15 * time.Second,
		Credentials:    store,
		AutoConnect:    true,
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = mgr.Close() })

	completeOAuthFlow(t, mgr, "secure")

	ts.rejectToken.Store(true)

	if _, err := mgr.RestartMCP(t.Context(), "secure"); err == nil {
		t.Fatal("expected rejected stored token to fail reconnect")
	}

	server := statusOf(mgr, "secure")
	if server == nil || server.Status != api.MCPStatusAuthRequired {
		t.Fatalf("status after stored token rejection = %+v, want %q", server, api.MCPStatusAuthRequired)
	}

	// Clearing the rejected token lets a subsequent AuthenticateMCP start a fresh browser flow.
	ts.rejectToken.Store(false)

	flow, err := mgr.AuthenticateMCP(t.Context(), "secure")
	if err != nil || flow.Status != api.MCPStatusAuthRequired || flow.AuthURL == "" {
		t.Fatalf("fresh AuthenticateMCP after rejection = %+v, %v", flow, err)
	}
}

func TestNonInteractiveOAuthSyncParksInAuthRequired(t *testing.T) {
	ts := newOAuthTestServer(t, false)
	def := remoteDef("secure", ts.endpoint, func(d *warp.MCP) {
		d.Spec.Auth = &warp.ProviderAuth{
			Type:  "oauth2",
			OAuth: &warp.ProviderAuthOAuth{ClientID: "test-client"},
		}
	})

	mgr, _, _ := workspaceManager(t, def)
	mgr.Sync(t.Context())

	server := waitForStatus(t, mgr, "secure", api.MCPStatusAuthRequired)
	if server.AuthURL != "" {
		t.Errorf("non-interactive sync must not publish an interactive AuthURL, got %q", server.AuthURL)
	}
}

func TestRawToolNameCanonical(t *testing.T) {
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "notes", Version: "1.0.0"}, nil)
	for _, name := range []string{"echo", "notes__prefixed", "mcp__notes__other"} {
		sdkmcp.AddTool(
			srv,
			&sdkmcp.Tool{Name: name},
			func(_ context.Context, _ *sdkmcp.CallToolRequest, _ any) (*sdkmcp.CallToolResult, any, error) {
				return nil, nil, nil
			},
		)
	}

	httpSrv := httptest.NewServer(
		sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return srv }, nil),
	)
	t.Cleanup(httpSrv.Close)

	mgr, _, _ := workspaceManager(t, remoteDef("notes", httpSrv.URL, nil))

	server, err := mgr.RestartMCP(t.Context(), "notes")
	if err != nil {
		t.Fatalf("RestartMCP: %v", err)
	}

	got := map[string]string{}
	for _, tool := range server.Tools {
		got[tool.Name] = tool.RawName
	}

	want := map[string]string{
		"notes__echo":              "echo",
		"notes__prefixed":          "prefixed",
		"notes__mcp__notes__other": "mcp__notes__other",
	}

	for name, wantRaw := range want {
		if got[name] != wantRaw {
			t.Errorf("tool %q raw name = %q, want %q (all: %+v)", name, got[name], wantRaw, got)
		}
	}
}

func observedHeader(t *testing.T, value string, env map[string]string) string {
	t.Helper()
	headers := make(chan string, 1)
	handler := resourceHandler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case headers <- r.Header.Get("X-Value"):
		default:
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	def := remoteDef(
		"headers",
		srv.URL,
		func(d *warp.MCP) { d.Spec.Headers = map[string]string{"X-Value": "[" + value + "]"} },
	)
	mgr, _, _ := workspaceManager(t, def)
	mgr.SetRuntimeContext(env, warp.MCPRenderOptions{})

	if _, err := mgr.RestartMCP(t.Context(), "headers"); err != nil {
		t.Fatal(err)
	}

	return strings.TrimSuffix(strings.TrimPrefix(<-headers, "["), "]")
}
