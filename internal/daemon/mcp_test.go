package daemon_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

const mcpManifestWithPolicies = `---
apiVersion: warp/v1alpha1
kind: MCP
metadata:
  name: github
  displayName: GitHub
  description: GitHub MCP server
spec:
  type: stdio
  command: ["./missing-test-mcp"]
  policies:
    tools:
      exclude: ["delete_*"]
    prompts:
      exclude: ["danger"]
    resources:
      exclude: ["file://.env*"]
---
`

func setupPolicyWorkspace(t *testing.T) (*daemon.Daemon, string) {
	t.Helper()
	testutils.SetupXDG(t, "mcp-policy")
	wsDir := t.TempDir()

	agents := filepath.Join(wsDir, ".agents")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(agents, "github.mcp.yaml"),
		[]byte(mcpManifestWithPolicies),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	if err := workspace.TrustFolder(wsDir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	return newTestDaemon(t), wsDir
}

func assertAPIError(t *testing.T, label string, err error, kind errs.Kind, code api.ErrorCode) {
	t.Helper()

	if errs.KindOf(err) != kind || errs.CodeOf(err) != code {
		t.Fatalf("%s: got %v (%s, %s), want %s, %s", label, err, errs.KindOf(err), errs.CodeOf(err), kind, code)
	}
}

func TestMCPProhibitedMessageNamesManifestAndSection(t *testing.T) {
	ctx := context.Background()
	srv, wsDir := setupPolicyWorkspace(t)

	_, err := srv.GetMCPPrompt(ctx, wsDir, "github", "danger", api.MCPPromptRequest{})
	assertAPIError(t, "prohibited prompt", err, errs.Permission, api.ErrCodeMCPPolicyProhibited)

	_, resourceErr := srv.ReadMCPResource(ctx, wsDir, "github", api.MCPResourceRequest{URI: "file://.env.local"})
	assertAPIError(t, "prohibited resource", resourceErr, errs.Permission, api.ErrCodeMCPPolicyProhibited)

	if !strings.Contains(resourceErr.Error(), "spec.policies.resources") ||
		!strings.Contains(resourceErr.Error(), "github.mcp.yaml") ||
		strings.Contains(resourceErr.Error(), wsDir) {
		t.Fatalf("resource rejection: %v", resourceErr)
	}

	if !strings.Contains(err.Error(), "spec.policies.prompts") {
		t.Errorf("message must name the policy section, got %q", err.Error())
	}

	if !strings.Contains(err.Error(), "github.mcp.yaml") {
		t.Errorf("message must name the manifest path, got %q", err.Error())
	}

	if strings.Contains(err.Error(), wsDir) {
		t.Errorf("message must not leak the absolute workspace path %q", err.Error())
	}
}

func TestMCPUnknownServerAndInvalidRequests(t *testing.T) {
	ctx := context.Background()
	srv, wsDir := setupPolicyWorkspace(t)

	_, err := srv.RestartMCP(ctx, wsDir, "nope")
	assertAPIError(t, "restart unknown server", err, errs.NotFound, "not_found")

	_, err = srv.GetMCPPrompt(ctx, wsDir, "github", "   ", api.MCPPromptRequest{})
	assertAPIError(t, "empty prompt name", err, errs.Invalid, "bad_request")

	_, err = srv.ReadMCPResource(ctx, wsDir, "github", api.MCPResourceRequest{})
	assertAPIError(t, "empty resource URI", err, errs.Invalid, "bad_request")

	_, err = srv.AllowMCPPolicy(ctx, wsDir, "github", api.MCPAllowPolicyRequest{Kind: "widget", Value: "x"})
	assertAPIError(t, "unknown policy kind", err, errs.Invalid, "bad_request")

	_, err = srv.AllowMCPPolicy(ctx, wsDir, "github", api.MCPAllowPolicyRequest{Kind: api.MCPAllowPolicyKindTool})
	assertAPIError(t, "empty policy value", err, errs.Invalid, "bad_request")
}

func TestBuiltinMCPInstallation(t *testing.T) {
	d, dir := setupPolicyWorkspace(t)
	t.Setenv("PATH", t.TempDir())
	ctx := t.Context()

	browser := func() api.BuiltinMCP {
		t.Helper()

		servers, err := d.ListBuiltinMCPs(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}

		for _, server := range servers {
			if server.Name == "browser" {
				return server
			}
		}

		t.Fatal("browser missing from built-ins")

		return api.BuiltinMCP{}
	}

	before := browser()
	if before.Installed || len(before.Flags) != 4 {
		t.Fatalf("unexpected built-in: %+v", before)
	}

	for i, name := range []string{"headless", "enable-diagnostics", "enable-eval", "enable-uploads"} {
		flag := before.Flags[i]
		if flag.Name != name ||
			flag.Description == "" ||
			flag.Destructive != (i >= 2) {
			t.Fatalf("unexpected flag: %+v", flag)
		}
	}

	req := api.EnableBuiltinMCPRequest{
		Name:  "browser",
		Scope: "global",
		Flags: []string{"headless"},
	}

	servers, err := d.EnableBuiltinMCP(ctx, dir, req)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.ContainsFunc(servers, func(server api.MCPServer) bool {
		return server.Name == "browser" && server.Enabled && slices.Contains(server.Command, "--headless")
	}) || !browser().Installed {
		t.Fatalf("browser not installed: %+v", servers)
	}

	_, err = d.EnableBuiltinMCP(ctx, dir, req)
	assertAPIError(t, "duplicate", err, errs.Conflict, api.ErrCodeConflict)
}

func TestBuiltinMCPWorkspaceInstallationRequiresRenewedTrust(t *testing.T) {
	d, dir := setupPolicyWorkspace(t)
	t.Setenv("PATH", t.TempDir())
	ctx := t.Context()

	servers, err := d.EnableBuiltinMCP(ctx, dir, api.EnableBuiltinMCPRequest{Name: "browser"})
	if err != nil {
		t.Fatal(err)
	}

	if slices.ContainsFunc(servers, func(s api.MCPServer) bool { return s.Name == "browser" && s.Enabled }) {
		t.Fatal("workspace MCP enabled before renewed trust")
	}

	if err := d.TrustWorkspace(ctx, api.TrustFolderRequest{Path: dir}); err != nil {
		t.Fatal(err)
	}

	builtins, err := d.ListBuiltinMCPs(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.ContainsFunc(builtins, func(b api.BuiltinMCP) bool { return b.Name == "browser" && b.Installed }) {
		t.Fatalf("browser missing after trust approval: %+v", builtins)
	}
}

func TestEnableBuiltinMCPRejectsUnknownInputs(t *testing.T) {
	d, dir := setupPolicyWorkspace(t)

	_, err := d.EnableBuiltinMCP(t.Context(), dir, api.EnableBuiltinMCPRequest{Name: "unknown"})
	assertAPIError(t, "unknown built-in", err, errs.NotFound, api.ErrCodeNotFound)

	_, err = d.EnableBuiltinMCP(t.Context(), dir, api.EnableBuiltinMCPRequest{
		Name:  "browser",
		Flags: []string{"headless", "chrome-path=other"},
	})
	assertAPIError(t, "unknown flag", err, errs.Invalid, api.ErrCodeBadRequest)
}

func TestListMCPsFromManifests(t *testing.T) {
	d, dir := setupPolicyWorkspace(t)
	path := filepath.Join(dir, ".agents", "archive.mcp.yaml")

	manifest := `apiVersion: warp/v1alpha1
kind: MCP
metadata:
  name: archive
spec:
  enabled: false
  type: http
  endpoint: https://example.invalid/archive
  auth:
    type: oauth2
`
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := workspace.TrustFolder(dir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	list, err := d.ListMCPs(t.Context(), dir)
	if err != nil || len(list) != 2 {
		t.Fatalf("listing: %+v, %v", list, err)
	}

	archive := list[0]
	if archive.Name != "archive" || archive.Enabled || archive.DisabledBy != api.DisabledByManifest ||
		archive.Transport != "http" || archive.AuthType != api.MCPAuthOAuth2 ||
		archive.Endpoint != "https://example.invalid/archive" {
		t.Fatalf("disabled manifest: %+v", archive)
	}

	github := list[1]
	if github.Name != "github" || !github.Enabled || github.DisplayName != "GitHub" ||
		github.Transport != "stdio" || !slices.Equal(github.Command, []string{"./missing-test-mcp"}) {
		t.Fatalf("enabled manifest: %+v", github)
	}

	for _, server := range list {
		if server.Status != api.MCPStatusDisconnected || server.Scope != "Project" ||
			filepath.IsAbs(server.Path) || !strings.HasSuffix(server.Path, server.Name+".mcp.yaml") ||
			len(server.Tools)+len(server.Prompts)+len(server.Resources) != 0 {
			t.Errorf("disconnected manifest: %+v", server)
		}
	}
}

func TestMCPCallbackValidation(t *testing.T) {
	d, dir := setupPolicyWorkspace(t)
	ctx := t.Context()

	err := d.CompleteMCPAuth(ctx, dir, "github", api.MCPAuthCallbackRequest{CallbackURL: " "})
	assertAPIError(t, "blank callback", err, errs.Invalid, api.ErrCodeBadRequest)

	req := api.MCPAuthCallbackRequest{CallbackURL: "code=test"}
	err = d.CompleteMCPAuth(ctx, dir, "unknown", req)
	assertAPIError(t, "unknown server", err, errs.NotFound, api.ErrCodeNotFound)

	err = d.CompleteMCPAuth(ctx, dir, "github", req)
	if err == nil || !strings.Contains(err.Error(), "no authorization is in progress for github") {
		t.Fatalf("unexpected callback error: %v", err)
	}
}

func oauthMCPServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	metadata := func(path string, doc map[string]any) {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")

			if err := json.NewEncoder(w).Encode(doc); err != nil {
				t.Error(err)
			}
		})
	}
	resource := srv.URL + "/mcp"
	metadata("/.well-known/oauth-protected-resource", map[string]any{
		"resource":              resource,
		"authorization_servers": []string{srv.URL},
	})
	metadata("/.well-known/oauth-authorization-server", map[string]any{
		"issuer":                           srv.URL,
		"authorization_endpoint":           srv.URL + "/authorize",
		"token_endpoint":                   srv.URL + "/token",
		"response_types_supported":         []string{"code"},
		"code_challenge_methods_supported": []string{"S256"},
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("code") != "test-code" {
			http.Error(w, "unexpected authorization code", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"test-token","token_type":"Bearer"}`))
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			challenge := `Bearer resource_metadata="` + srv.URL + `/.well-known/oauth-protected-resource"`
			w.Header().Set("WWW-Authenticate", challenge)
			w.WriteHeader(http.StatusUnauthorized)

			return
		}
		handler.ServeHTTP(w, r)
	})

	return srv
}

func TestLiveMCPPolicy(t *testing.T) {
	testutils.SetupXDG(t, "live-policy")
	ctx := t.Context()
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "notes", Version: "1"}, nil)
	srv.AddPrompt(&sdkmcp.Prompt{Name: "preview", Arguments: []*sdkmcp.PromptArgument{{Name: "target"}}},
		func(_ context.Context, req *sdkmcp.GetPromptRequest) (*sdkmcp.GetPromptResult, error) {
			return &sdkmcp.GetPromptResult{Messages: []*sdkmcp.PromptMessage{{
				Role:    "user",
				Content: &sdkmcp.TextContent{Text: req.Params.Arguments["target"]},
			}}}, nil
		})
	const uri = "mcp://notes/readme"
	srv.AddResource(&sdkmcp.Resource{URI: uri, Name: "readme"},
		func(context.Context, *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
			return &sdkmcp.ReadResourceResult{Contents: []*sdkmcp.ResourceContents{{URI: uri, Text: "contents"}}}, nil
		})
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return srv }, nil)
	httpSrv := oauthMCPServer(t, handler)

	agents, err := xdg.SubConfigDir("agents")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(agents, 0o700); err != nil {
		t.Fatal(err)
	}

	manifest := "apiVersion: warp/v1alpha1\nkind: MCP\nmetadata:\n  name: notes\nspec:\n  type: http\n  endpoint: " +
		httpSrv.URL + "/mcp\n  auth:\n    type: oauth2\n    oauth:\n      clientId: test-client\n" +
		"  policies:\n    prompts:\n      exclude: [preview]\n"
	if err := os.WriteFile(filepath.Join(agents, "notes.mcp.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	d := newTestDaemon(t)
	dir := t.TempDir()

	list, err := d.ListMCPs(ctx, dir)
	if err != nil || len(list) != 1 || list[0].Status != api.MCPStatusDisconnected {
		t.Fatalf("initial listing: %+v, %v", list, err)
	}

	flow, err := d.AuthenticateMCP(ctx, dir, "notes")
	if err != nil || flow.Status != api.MCPStatusAuthRequired {
		t.Fatalf("start authorization: %+v, %v", flow, err)
	}

	authURL, err := url.Parse(flow.AuthURL)
	if err != nil || authURL.Query().Get("state") == "" {
		t.Fatalf("invalid authorization URL: %q, %v", flow.AuthURL, err)
	}
	query := authURL.Query()
	callback := query.Get("redirect_uri") + "?code=test-code&state=" + url.QueryEscape(query.Get("state"))

	paste := api.MCPAuthCallbackRequest{CallbackURL: "  " + callback + " "}
	if err := d.CompleteMCPAuth(ctx, dir, "notes", paste); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		list, err = d.ListMCPs(ctx, dir)
		if err != nil || len(list) != 1 || time.Now().After(deadline) {
			t.Fatalf("waiting for callback connection: %+v, %v", list, err)
		}

		if list[0].Status == api.MCPStatusConnected {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	server, err := d.RestartMCP(ctx, dir, "notes")
	if err != nil || server.Status != api.MCPStatusConnected || filepath.IsAbs(server.Path) {
		t.Fatalf("restart: %+v, %v", server, err)
	}

	list, err = d.ListMCPs(ctx, dir)
	if err != nil || len(list) != 1 || len(list[0].Prompts) != 1 || list[0].Prompts[0].Allowed {
		t.Fatalf("discovered prompt: %+v, %v", list, err)
	}

	auth, err := d.AuthenticateMCP(ctx, dir, "notes")
	if err != nil || auth.Status != api.MCPStatusConnected || auth.AuthURL != "" {
		t.Fatalf("already connected: %+v, %v", auth, err)
	}

	req := api.MCPPromptRequest{Args: map[string]string{"target": "readme"}, AllowProhibited: true}

	response, err := d.GetMCPPrompt(ctx, dir, "notes", "preview", req)
	if err != nil || len(response.Messages) != 1 || response.Messages[0].Text != "readme" {
		t.Fatalf("one-use permission: %+v, %v", response, err)
	}

	resource, err := d.ReadMCPResource(ctx, dir, "notes", api.MCPResourceRequest{URI: uri})
	if err != nil || resource.URI != uri || resource.Text != "contents" {
		t.Fatalf("resource: %+v, %v", resource, err)
	}

	policy := api.MCPAllowPolicyRequest{Kind: api.MCPAllowPolicyKindPrompt, Value: "preview"}

	updated, err := d.AllowMCPPolicy(ctx, dir, "notes", policy)
	if err != nil || len(updated.Prompts) != 1 || !updated.Prompts[0].Allowed {
		t.Fatalf("policy update: %+v, %v", updated, err)
	}
	req.AllowProhibited = false

	response, err = d.GetMCPPrompt(ctx, dir, "notes", "preview", req)
	if err != nil || len(response.Messages) != 1 || response.Messages[0].Text != "readme" {
		t.Fatalf("updated permission: %+v, %v", response, err)
	}
}

func TestWorkspaceMCPDefinitionsResolveByShortAndQualifiedName(t *testing.T) {
	ctx := context.Background()
	srv, wsDir := setupPolicyWorkspace(t)

	ws, err := workspace.Open(ctx, wsDir)
	if err != nil {
		t.Fatal(err)
	}

	def, ok := ws.MCPDef("github")
	if !ok || def == nil {
		t.Fatalf("MCPDef(github) not resolved")
	}

	if !strings.HasSuffix(def.QualifiedName(), "/MCP/github") {
		t.Errorf("qualified name = %q, want suffix /MCP/github", def.QualifiedName())
	}

	if byQualified, ok := ws.MCPDef(def.QualifiedName()); !ok || byQualified != def {
		t.Errorf("MCPDef(qualified) = %v", ok)
	}

	if _, ok := ws.MCPDef("missing"); ok {
		t.Errorf("expected missing MCP server to be unresolved")
	}

	if _, ok := ws.MCPDef(""); ok {
		t.Errorf("expected empty MCP name to be unresolved")
	}

	// Policy filtering is enforced from the resolved manifest.
	if def.AllowsTool("delete_repo") {
		t.Errorf("expected delete_repo to be excluded by spec.policies.tools")
	}

	if !def.AllowsTool("create_issue") {
		t.Errorf("expected create_issue to be allowed")
	}

	if def.AllowsResource("file://.env.local") {
		t.Errorf("expected file://.env.local to be excluded by spec.policies.resources")
	}

	if _, err := srv.ListMCPs(ctx, wsDir); err != nil {
		t.Fatal(err)
	}

	if err := srv.ReloadWorkspace(ctx, wsDir); err != nil {
		t.Fatal(err)
	}

	servers, err := srv.ListMCPs(ctx, wsDir)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.ContainsFunc(servers, func(s api.MCPServer) bool { return s.Name == "github" }) {
		t.Fatal("github MCP missing after reload")
	}
}
