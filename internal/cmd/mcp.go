package cmd

import (
	"fmt"
	"text/tabwriter"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver"
	_ "github.com/masterkeysrd/tasksmith/internal/mcpserver/builtins"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/computer"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
)

func newMCPCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "List or run built-in MCP servers",
	}

	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List built-in MCP servers",
		Args:  cobra.NoArgs,
		RunE:  listMCPServers,
	}, &cobra.Command{
		Use:                "serve <name> [server-flags...]",
		Short:              "Run a built-in MCP server over stdio",
		DisableFlagParsing: true,
		Args:               cobra.MinimumNArgs(1),
		RunE:               serveMCP,
	}, &cobra.Command{
		Use:                "capture [flags...]",
		Short:              "Capture a screenshot in a short-lived helper process",
		Hidden:             true,
		DisableFlagParsing: true,
		SilenceUsage:       true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return computer.RunCapture(args, cmd.OutOrStdout())
		},
	})

	return cmd
}

func listMCPServers(cmd *cobra.Command, _ []string) error {
	servers := mcpserver.List()
	if len(servers) == 0 {
		_, err := fmt.Fprintln(cmd.OutOrStdout(), "No built-in MCP servers registered.")

		return err
	}

	out := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	for _, spec := range servers {
		if _, err := fmt.Fprintf(out, "%s\t%s\n", spec.Name, spec.Description); err != nil {
			return err
		}
	}

	return out.Flush()
}

func serveMCP(cmd *cobra.Command, args []string) error {
	name := args[0]
	if name == "--help" || name == "-h" {
		return cmd.Help()
	}

	spec, ok := mcpserver.Lookup(name)
	if !ok {
		return fmt.Errorf("unknown built-in MCP server %q; run `tasksmith mcp list` for available servers", name)
	}

	return spec.Run(cmd.Context(), args[1:], &mcp.StdioTransport{})
}
