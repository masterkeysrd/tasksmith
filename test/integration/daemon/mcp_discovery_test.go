package daemon_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/tasksmith/test/integration/driver"
	"github.com/masterkeysrd/tasksmith/test/testutil"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSubprojectReceivesDiscoveredMCPToolsAndResources(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	mcpSrv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "notes-server", Version: "1.0.0"}, nil)
	type echoIn struct {
		Text string `json:"text"`
	}
	type echoOut struct {
		Text string `json:"text"`
	}
	falseVal := false
	sdkmcp.AddTool(mcpSrv, &sdkmcp.Tool{
		Name:        "echo",
		Description: "Echo note",
		Annotations: &sdkmcp.ToolAnnotations{
			ReadOnlyHint:    true,
			DestructiveHint: &falseVal,
			OpenWorldHint:   &falseVal,
		},
	}, func(_ context.Context, _ *sdkmcp.CallToolRequest, in echoIn) (*sdkmcp.CallToolResult, echoOut, error) {
		return nil, echoOut{Text: "sub-echo:" + in.Text}, nil
	})
	mcpSrv.AddResource(&sdkmcp.Resource{URI: "mcp://notes/readme.md", Name: "readme", MIMEType: "text/markdown"},
		func(_ context.Context, _ *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
			return &sdkmcp.ReadResourceResult{Contents: []*sdkmcp.ResourceContents{{
				URI:      "mcp://notes/readme.md",
				MIMEType: "text/markdown",
				Text:     "hello mcp resource",
			}}}, nil
		})

	httpSrv := httptest.NewServer(
		sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return mcpSrv }, nil),
	)
	defer httpSrv.Close()

	isolated := driver.IsolateXDG(t)

	var (
		mu   sync.Mutex
		step int
	)
	prov := &driver.FakeLLM{
		Handler: func(_ context.Context, req *llm.Request) (llm.StreamResponse, error) {
			if len(req.Messages) > 0 && strings.Contains(req.Messages[0].GetContent().Text(), "title-generator") {
				return func(yield func(message.AssistantChunk, error) bool) {
					yield(message.AssistantChunk{
						ID:      uuid.NewString(),
						Model:   req.Model,
						Content: message.Content{&message.TextBlock{Text: "Title"}},
						Done:    true,
					}, nil)
				}, nil
			}
			mu.Lock()
			step++
			cur := step
			mu.Unlock()

			var content message.Content

			switch cur {
			case 1:
				content = message.Content{&message.ToolCall{
					ID:   "call-echo",
					Name: "notes__echo",
					Args: map[string]any{"text": "ping"},
				}}
			case 2:
				content = message.Content{&message.ToolCall{
					ID:   "call-res",
					Name: "read_mcp_resource",
					Args: map[string]any{"server": "notes", "uri": "mcp://notes/readme.md"},
				}}
			default:
				content = message.Content{&message.TextBlock{Text: "MCP ok"}}
			}

			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:      uuid.NewString(),
					Model:   req.Model,
					Content: content,
					Done:    true,
				}, nil)
			}, nil
		},
	}

	ws := testutil.NewWorkspace(t)
	d := driver.New(
		t,
		testEnv,
		driver.WithWorkspace(ws),
		isolated,
		driver.WithTrustedWorkspace(false),
		driver.WithGatewayPool(prov),
		driver.WithDisableMCPAutoConnect(false),
	)
	wsDir := ws.Dir()

	subDir := filepath.Join(wsDir, "packages", "sub")
	if err := os.MkdirAll(filepath.Join(wsDir, ".agents", "mcps"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(subDir, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(wsDir, "WORKSPACE.md"),
		[]byte(
			"---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: mcp-mono\nspec:\n"+
				"  projects: [\".\", \"packages/sub\"]\n  defaultProvider: fake\n  defaultModels:\n"+
				"    completion: fake-default-model\n---\n",
		),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	mcpManifest := fmt.Sprintf(
		"---\napiVersion: warp/v1alpha1\nkind: MCP\nmetadata:\n  name: notes\nspec:\n  type: http\n"+
			"  endpoint: %s\n---\n",
		httpSrv.URL,
	)
	if err := os.WriteFile(
		filepath.Join(wsDir, ".agents", "mcps", "notes.mcp.yaml"),
		[]byte(mcpManifest),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(subDir, "AGENTS.md"), []byte("subproject mcp"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := workspace.TrustFolder(wsDir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	if err := workspace.TrustFolder(subDir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	cli := d.Daemon().Client()
	rootCLI := cli.WithCWD(wsDir)
	subCLI := cli.WithCWD(subDir)

	// Open root FIRST and wait until root has discovered both the MCP tool and resource
	// BEFORE opening the subproject runtime.
	if _, err := rootCLI.GetWorkspace(ctx); err != nil {
		t.Fatalf("rootCLI.GetWorkspace: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mcps, err := rootCLI.ListMCPs(ctx)
		if err != nil {
			t.Fatalf("rootCLI.ListMCPs: %v", err)
		}

		if len(mcps) == 1 && mcps[0].Status == api.MCPStatusConnected && len(mcps[0].Tools) > 0 &&
			len(mcps[0].Resources) > 0 {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for root MCP discovery: %+v", mcps)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Subproject opened AFTER discovery must immediately list notes__echo and read_mcp_resource.
	subTools, err := subCLI.ListTools(ctx, "main")
	if err != nil {
		t.Fatalf("subCLI.ListTools: %v", err)
	}

	hasTool := func(list []api.Tool, name string) bool {
		for _, tl := range list {
			if tl.Name == name && tl.Status != api.ToolStatusInactive && tl.Status != api.ToolStatusDenied {
				return true
			}
		}

		return false
	}
	if !hasTool(subTools, "notes__echo") || !hasTool(subTools, "read_mcp_resource") {
		t.Fatalf("subproject tools missing MCP tool/resource reader: %+v", subTools)
	}

	subSess, err := subCLI.CreateSession(ctx, api.CreateSessionRequest{
		Title:  "sub-mcp",
		Config: api.SessionConfig{Mode: api.ModeAuto},
	})
	if err != nil {
		t.Fatalf("subCLI.CreateSession: %v", err)
	}

	ready := make(chan struct{})
	doneTurn := make(chan struct{})
	var (
		turnErr     error
		toolResults = make(map[string]api.Message)
	)

	go func() {
		for event, err := range subCLI.EventsWithReady(
			ctx, "", "", func(string) { close(ready) },
			api.SessionStreamTopic(subSess.ID),
		) {
			if err != nil {
				return
			}

			switch event.Type {
			case api.EventError:
				if ev, ok := event.Payload.(api.ErrorEvent); ok {
					turnErr = errors.New(ev.Error)
				}
				close(doneTurn)

				return
			case api.EventPermissionRequested:
				if ev, ok := event.Payload.(api.PermissionRequestedEvent); ok {
					turnErr = fmt.Errorf("unexpected permission request: %+v", ev.Permissions)
				}
				close(doneTurn)

				return
			case api.EventEntryAdded:
				if ev, ok := event.Payload.(api.EntryAddedEvent); ok && ev.Entry.Message != nil &&
					ev.Entry.Message.Role == api.RoleTool {
					toolResults[ev.Entry.Message.ToolCallID] = *ev.Entry.Message
				}
			case api.EventCompleted:
				close(doneTurn)
				return
			}
		}
	}()

	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if err := subCLI.Send(ctx, subSess.ID, api.SendRequest{Content: "Call MCP tool and resource"}); err != nil {
		t.Fatalf("subCLI.Send: %v", err)
	}

	select {
	case <-doneTurn:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if turnErr != nil {
		t.Fatalf("subSess MCP turn error: %v", turnErr)
	}

	if msg := toolResults["call-echo"]; msg.IsError || !strings.Contains(fmt.Sprint(msg.Content), "sub-echo:ping") {
		t.Fatalf("notes__echo result = %+v", msg)
	}

	if msg := toolResults["call-res"]; msg.IsError ||
		!strings.Contains(string(msg.StructuredContent), "hello mcp resource") {
		t.Fatalf("read_mcp_resource result = %+v (structured=%s)", msg, string(msg.StructuredContent))
	}

	// Reloading root must re-sync MCP tools onto the subproject workspace too.
	if err := rootCLI.ReloadWorkspace(ctx); err != nil {
		t.Fatalf("rootCLI.ReloadWorkspace: %v", err)
	}

	subToolsAfter, err := subCLI.ListTools(ctx, "main")
	if err != nil {
		t.Fatalf("subCLI.ListTools after reload: %v", err)
	}

	if !hasTool(subToolsAfter, "notes__echo") || !hasTool(subToolsAfter, "read_mcp_resource") {
		t.Fatalf("subproject tools after root reload missing MCP tool/resource reader: %+v", subToolsAfter)
	}
}
