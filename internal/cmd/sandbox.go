package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/spf13/cobra"
)

func newSandboxCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sandbox",
		Short: "Inspect and configure host OS kernel sandbox support",
	}

	cmd.AddCommand(
		newSandboxStatusCmd(),
		newSandboxSetupCmd(),
		newSandboxTeardownCmd(),
	)

	return cmd
}

func newSandboxStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Report native OS sandbox backend availability and host setup status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			avail := sandbox.Availability()
			status, statusErr := sandbox.CheckHostSetup()
			out := cmd.OutOrStdout()

			backend := avail.Backend
			if backend == "" {
				backend = "none"
			}

			_, _ = fmt.Fprintf(out, "Backend:    %s\n", backend)
			_, _ = fmt.Fprintf(out, "Available:  %t\n", avail.Available)

			if status.Required {
				_, _ = fmt.Fprintf(out, "Host setup: %s\n", hostSetupLabel(status.Ready))

				if status.CapabilitySID != "" {
					_, _ = fmt.Fprintf(out, "Capability: %s\n", status.CapabilitySID)
				}

				if len(status.Paths) > 0 {
					_, _ = fmt.Fprintf(out, "Paths:      %s\n", strings.Join(status.Paths, ", "))
				}

				if len(status.MissingPaths) > 0 {
					_, _ = fmt.Fprintf(out, "Missing:    %s\n", strings.Join(status.MissingPaths, ", "))
				}
			}

			if avail.Error != "" {
				_, _ = fmt.Fprintf(out, "Detail:     %s\n", avail.Error)
			}

			if avail.Remediation != "" {
				_, _ = fmt.Fprintf(out, "Next step:  %s\n", avail.Remediation)
			}

			return statusErr
		},
	}
}

func newSandboxSetupCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "setup",
		Short: "Perform one-time host preparation for native OS sandboxing (Windows AppContainer)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			status, err := sandbox.SetupHost()
			if err != nil {
				if errors.Is(err, sandbox.ErrElevationRequired) {
					return fmt.Errorf(
						"administrator privileges required to configure Windows AppContainer host permissions.\n"+
							"Open an elevated (Run as Administrator) PowerShell terminal and run:\n\n"+
							"  tasksmith sandbox setup\n\n(%w)",
						err,
					)
				}

				return err
			}

			out := cmd.OutOrStdout()
			if !status.Required {
				_, _ = fmt.Fprintf(
					out,
					"No one-time host setup is required on this platform (backend: %s).\n",
					status.Backend,
				)

				if status.Remediation != "" {
					_, _ = fmt.Fprintf(out, "Note: %s\n", status.Remediation)
				}

				return nil
			}

			_, _ = fmt.Fprintf(out, "Windows AppContainer sandbox host setup complete.\n")
			_, _ = fmt.Fprintf(out, "Capability SID: %s\n", status.CapabilitySID)
			_, _ = fmt.Fprintf(out, "Configured:     %s\n", strings.Join(status.Paths, ", "))

			return nil
		},
	}
}

func newSandboxTeardownCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "teardown",
		Short: "Remove machine-level host preparation installed by 'tasksmith sandbox setup'",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			status, err := sandbox.TeardownHost()
			if err != nil {
				if errors.Is(err, sandbox.ErrElevationRequired) {
					return fmt.Errorf(
						"administrator privileges required to remove Windows AppContainer host permissions.\n"+
							"Open an elevated (Run as Administrator) PowerShell terminal and run:\n\n"+
							"  tasksmith sandbox teardown\n\n(%w)",
						err,
					)
				}

				return err
			}

			out := cmd.OutOrStdout()
			if !status.Required {
				_, _ = fmt.Fprintf(
					out,
					"No machine-level sandbox setup exists on this platform (backend: %s).\n",
					status.Backend,
				)

				return nil
			}

			_, _ = fmt.Fprintf(out, "Windows AppContainer sandbox host permissions removed from: %s\n",
				strings.Join(status.Paths, ", "))

			return nil
		},
	}
}

func hostSetupLabel(ready bool) string {
	if ready {
		return "ready"
	}

	return "required"
}
