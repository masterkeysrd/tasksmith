package state

import (
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
)

func TestWarningsProjection(t *testing.T) {
	workspace := NewWorkspace()
	transcript := NewTranscript()

	workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{}))
	workspace.Update(kites.Bind((*WorkspaceState).SetMCPServers, nil))
	transcript.Reset()

	auth := api.MCPServer{
		Name:     "notes",
		Status:   api.MCPStatusAuthRequired,
		AuthType: api.MCPAuthBearer,
		Error:    `missing credential environment variable "NOTES_TOKEN"`,
	}
	broken := api.MCPServer{Name: "search", Status: api.MCPStatusError, Error: "connection refused"}
	const sandboxWarning = "sandbox enforcement unavailable"
	workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{
		Warnings: []string{"provider warning", "provider warning", "manifest warning", sandboxWarning},
		Sandbox:  []string{sandboxWarning},
	}))
	workspace.Update(kites.Bind((*WorkspaceState).SetMCPServers, []api.MCPServer{
		auth,
		{Name: "in-flight", Status: api.MCPStatusConnecting},
		broken,
		{Name: "healthy", Status: api.MCPStatusConnected},
		{Name: "disconnected", Status: api.MCPStatusDisconnected},
	}))
	transcript.Update(func(s *TranscriptState) {
		s.Append(
			HeaderData{},
			TranscriptItem{
				Kind: TranscriptKindNotice,
				Data: NoticeData{Text: "historical warning", Severity: NoticeSeverityWarning},
			},
		)
	})

	snapshot := func() []WarningItem {
		s := workspace.Get()
		return s.CollectWarnings()
	}

	want := []WarningItem{
		{Source: "Workspace", Message: "provider warning"},
		{Source: "Workspace", Message: "manifest warning"},
		{Source: "Workspace", Message: sandboxWarning},
		{Source: "MCP", Message: MCPServerWarning(auth)},
		{Source: "MCP", Message: MCPServerWarning(broken)},
	}
	if got := snapshot(); !slices.Equal(got, want) {
		t.Fatalf("warnings = %#v, want %#v", got, want)
	}

	auth.Status = api.MCPStatusConnected
	workspace.Update(kites.Bind((*WorkspaceState).SetMCPServers, []api.MCPServer{auth}))

	if got := snapshot(); !slices.Equal(got, want[:3]) {
		t.Fatalf("warnings after MCP recovery/removal = %#v, want %#v", got, want[:3])
	}
	workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{}))

	if got := snapshot(); len(got) != 0 {
		t.Fatalf("historical transcript warnings must not be projected: %#v", got)
	}

	if got := transcriptWarnings(t, transcript); !slices.Equal(got, []string{"historical warning"}) {
		t.Fatalf("only the explicit warning should reach the transcript, got %q", got)
	}
}

func TestMCPServerWarning(t *testing.T) {
	authServer := api.MCPServer{
		Name:     "linear",
		Status:   api.MCPStatusAuthRequired,
		AuthType: api.MCPAuthOAuth2,
	}
	if got := MCPServerWarning(
		authServer,
	); got != `MCP server "linear" requires authentication — run /mcp auth linear` {
		t.Errorf("oauth auth_required warning = %q", got)
	}

	pendingURL := api.MCPServer{
		Name:    "linear",
		Status:  api.MCPStatusAuthRequired,
		AuthURL: "https://auth.example/authorize",
	}
	if got := MCPServerWarning(pendingURL); !strings.Contains(got, "run /mcp auth linear") {
		t.Errorf("pending authorization URL warning = %q", got)
	}

	missingToken := api.MCPServer{
		Name:   "github",
		Status: api.MCPStatusAuthRequired,
		Error: `connect MCP server "github": failed to get auth handler: mcp authentication required: ` +
			`missing credential environment variable "GITHUB_TOKEN"`,
	}

	got := MCPServerWarning(missingToken)
	if !strings.Contains(got, `missing credential environment variable "GITHUB_TOKEN"`) {
		t.Errorf("static credential warning should name the credential: %q", got)
	}

	if !strings.Contains(got, "run /mcp restart github") {
		t.Errorf("static credential warning should advise a restart: %q", got)
	}

	if strings.Contains(got, "rejected by transport") || strings.Contains(got, "connect MCP server") {
		t.Errorf("warning leaked transport wrappers: %q", got)
	}

	bareAuth := api.MCPServer{Name: "legacy", Status: api.MCPStatusAuthRequired}
	if got := MCPServerWarning(bareAuth); !strings.Contains(got, "run /mcp to inspect") {
		t.Errorf("bare auth_required warning = %q", got)
	}

	broken := api.MCPServer{
		Name:   "notes",
		Status: api.MCPStatusError,
		Error:  `connect MCP server "notes": calling "initialize": connection refused`,
	}
	if got := MCPServerWarning(
		broken,
	); got != `MCP server "notes" failed to connect (connection refused) — run /mcp to inspect` {
		t.Errorf("error warning = %q", got)
	}

	for _, status := range []api.MCPStatus{
		api.MCPStatusConnected,
		api.MCPStatusConnecting,
		api.MCPStatusDisconnected,
		"",
	} {
		if got := MCPServerWarning(api.MCPServer{Name: "notes", Status: status}); got != "" {
			t.Errorf("status %q should not warn, got %q", status, got)
		}
	}
}

func TestMCPServerWarningsSkipsHealthyServers(t *testing.T) {
	servers := []api.MCPServer{
		{Name: "healthy", Status: api.MCPStatusConnected},
		{Name: "github", Status: api.MCPStatusAuthRequired},
		{Name: "notes", Status: api.MCPStatusError, Error: "connection refused"},
	}

	warnings := MCPServerWarnings(servers)
	if len(warnings) != 2 {
		t.Fatalf("expected 2 warnings, got %v", warnings)
	}

	if !strings.Contains(warnings[0], "github") || !strings.Contains(warnings[1], "notes") {
		t.Errorf("unexpected warnings: %v", warnings)
	}

	if got := MCPServerWarnings(nil); got != nil {
		t.Errorf("no servers should produce no warnings, got %v", got)
	}
}
