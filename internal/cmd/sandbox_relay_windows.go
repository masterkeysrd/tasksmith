//go:build windows

package cmd

import (
	"errors"
	osexec "os/exec"

	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/exec"
	"github.com/spf13/cobra"
)

// newSandboxRelayCmd wires the hidden sandbox-relay subcommand used by the
// Windows AppContainer Named Pipe proxy relay.
func newSandboxRelayCmd() *cobra.Command {
	var (
		pipeName string
		port     int
	)

	cmd := &cobra.Command{
		Use:    sandbox.SandboxRelayArg + " [--pipe NAME --port N] [--] [COMMAND ...]",
		Short:  "Internal: bridge sandbox loopback traffic to the daemon network proxy",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Usage()
			}

			err := sandbox.RelayRunWindows(cmd.Context(), pipeName, port, args)
			if err == nil {
				return nil
			}

			if exitErr, ok := errors.AsType[*osexec.ExitError](err); ok {
				return &exec.ExitCodeError{
					Code: exitErr.ExitCode(),
					Err:  err,
				}
			}

			return err
		},
	}

	cmd.Flags().StringVar(&pipeName, "pipe", "", "Proxy Named Pipe path")
	cmd.Flags().IntVar(&port, "port", 0, "Loopback port to bridge (0 picks an ephemeral port)")

	return cmd
}
