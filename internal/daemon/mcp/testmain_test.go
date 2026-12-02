package mcp_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

const stdioHelperEnv = "TASKSMITH_MCP_TEST_STDIO"

func TestMain(m *testing.M) {
	if os.Getenv(stdioHelperEnv) == "1" {
		runStdioHelperServer()
		return
	}

	os.Exit(testutils.RunWithXDG(m, "tasksmith"))
}

func runStdioHelperServer() {
	type out struct {
		Token string `json:"token"`
		Args  string `json:"args"`
	}

	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "stdio-test", Version: "1.0.0"}, nil)
	sdkmcp.AddTool(
		srv,
		&sdkmcp.Tool{Name: "inspect", Description: "Report process token and args"},
		func(_ context.Context, _ *sdkmcp.CallToolRequest, _ any) (*sdkmcp.CallToolResult, out, error) {
			return nil, out{
				Token: os.Getenv("TOKEN"),
				Args:  strings.Join(os.Args[1:], " "),
			}, nil
		},
	)

	if err := srv.Run(context.Background(), &sdkmcp.StdioTransport{}); err != nil {
		os.Exit(1)
	}
}
