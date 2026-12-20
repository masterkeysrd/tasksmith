package cmd_test

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/cmd"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func init() {
	mcpserver.Register(mcpserver.ServerSpec{
		Name:        "test-stdio",
		Description: "Test stdio server",
		Run: func(_ context.Context, args []string, transport mcp.Transport) error {
			if _, ok := transport.(*mcp.StdioTransport); !ok {
				return fmt.Errorf("unexpected transport %T", transport)
			}

			return fmt.Errorf("test server received %q", args)
		},
	})
}

func runMCP(t *testing.T, args ...string) (string, error) {
	t.Helper()

	var out bytes.Buffer

	root := cmd.NewRootCmd()
	root.SetArgs(append([]string{"mcp"}, args...))
	root.SetOut(&out)

	err := root.ExecuteContext(t.Context())

	return out.String(), err
}

func TestMCPList(t *testing.T) {
	out, err := runMCP(t, "list")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out, "browser ") ||
		!strings.Contains(out, "computer ") ||
		!strings.Contains(out, "mobile ") {
		t.Fatalf("unexpected built-ins: %q", out)
	}

	for line := range strings.Lines(out) {
		if slices.Equal(strings.Fields(line), []string{"test-stdio", "Test", "stdio", "server"}) {
			return
		}
	}

	t.Fatalf("test server missing from %q", out)
}

func TestMCPBrowserHelp(t *testing.T) {
	out, err := runMCP(t, "serve", "browser", "--help")
	if err != nil || out != "" {
		t.Fatalf("stdout = %q, error = %v", out, err)
	}
}

func TestMCPMobileHelp(t *testing.T) {
	out, err := runMCP(t, "serve", "mobile", "--help")
	if err != nil || out != "" {
		t.Fatalf("stdout = %q, error = %v", out, err)
	}
}

func TestMCPComputerHelp(t *testing.T) {
	out, err := runMCP(t, "serve", "computer", "--help")
	if err != nil || out != "" {
		t.Fatalf("stdout = %q, error = %v", out, err)
	}
}

func TestMCPServeUnknown(t *testing.T) {
	out, err := runMCP(t, "serve", "missing-server")
	if err == nil ||
		!strings.Contains(err.Error(), `unknown built-in MCP server "missing-server"`) ||
		out != "" {
		t.Fatalf("stdout = %q, error = %v", out, err)
	}
}

func TestMCPServeFlags(t *testing.T) {
	flags := []string{"--help", "--custom=value", "--workspace", "two words", "--", "-h"}

	out, err := runMCP(t, append([]string{"serve", "test-stdio"}, flags...)...)
	if err == nil ||
		err.Error() != fmt.Sprintf("test server received %q", flags) ||
		out != "" {
		t.Fatalf("stdout = %q, error = %v", out, err)
	}
}

func TestMCPServeHelp(t *testing.T) {
	for _, flag := range []string{"--help", "-h"} {
		out, err := runMCP(t, "serve", flag)
		if err != nil || !strings.Contains(out, "tasksmith mcp serve <name>") {
			t.Fatalf("%s: stdout = %q, error = %v", flag, out, err)
		}
	}
}
