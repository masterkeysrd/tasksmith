package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/updatecheck"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
	"github.com/masterkeysrd/tasksmith/internal/version"
	"github.com/spf13/cobra"
)

type rootOptions struct {
	workspace string
	socket    string
}

func (o *rootOptions) resolveWorkspace() (string, error) {
	if ws := strings.TrimSpace(o.workspace); ws != "" {
		return filepath.Abs(ws)
	}

	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("resolve working directory: %w", err)
	}

	return cwd, nil
}

func (o *rootOptions) resolveSocket() (string, error) {
	if sock := strings.TrimSpace(o.socket); sock != "" {
		return sock, nil
	}

	sock, err := daemon.DefaultSocketPath()
	if err != nil {
		return "", fmt.Errorf("resolve socket path: %w", err)
	}

	return sock, nil
}

// socketExplicit reports whether the --socket flag overrode the default path.
func (o *rootOptions) socketExplicit() bool {
	return strings.TrimSpace(o.socket) != ""
}

// NewRootCmd constructs the root `tasksmith` Cobra command and attaches all
// subcommands (`repl`, `exec`, `daemon`).
func NewRootCmd() *cobra.Command {
	return NewRootCmdWithBackend(nil)
}

func NewRootCmdWithBackend(b backend.Backend) *cobra.Command {
	rootOpts := &rootOptions{}
	replOpts := &replOptions{backend: b}
	printMode := &printOptions{}

	cmd := &cobra.Command{
		Use:           "tasksmith [prompt...]",
		Short:         "TaskSmith AI coding assistant and background Brain Daemon",
		Version:       version.Get(),
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if printMode.active {
				return printMode.runExec(cmd, rootOpts, replOpts, args)
			}

			if len(args) > 0 {
				return fmt.Errorf(
					"unknown command %q for %q\nRun `tasksmith --help` for usage",
					args[0],
					cmd.CommandPath(),
				)
			}

			return runREPL(cmd, rootOpts, replOpts)
		},
	}

	cmd.PersistentFlags().StringVarP(
		&rootOpts.workspace, "workspace", "w", "",
		"Target workspace directory (defaults to current working directory)",
	)
	cmd.PersistentFlags().StringVar(&rootOpts.socket, "socket", "", "Daemon Unix domain socket path")

	bindREPLFlags(cmd, replOpts)
	printMode.bind(cmd)

	cmd.AddCommand(
		newREPLCmd(rootOpts, b),
		newExecCmd(rootOpts),
		newACPCmd(rootOpts),
		newDaemonCmd(rootOpts),
		newSandboxCmd(),
		newVersionCmd(rootOpts),
		newAuthCmd(rootOpts),
		newSandboxRelayCmd(),
	)

	return cmd
}

// newVersionCmd prints the client binary version and, when reachable, the
// running daemon's version without spawning one.
func newVersionCmd(rootOpts *rootOptions) *cobra.Command {
	var checkUpdate bool

	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print the client version and the running daemon's version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "TaskSmith %s\n", version.Get())

			sockPath, err := rootOpts.resolveSocket()
			if err != nil {
				return err
			}

			c, err := client.New(sockPath)
			if err != nil {
				return err
			}

			ctx, cancel := context.WithTimeout(cmd.Context(), 500*time.Millisecond)
			defer cancel()

			h, err := c.Health(ctx)
			if err != nil {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Daemon not running\n")
			} else {
				daemonVersion := h.Version
				if daemonVersion == "" {
					daemonVersion = "unknown (predates version reporting)"
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Daemon  %s (pid=%d)\n", daemonVersion, h.PID)
			}

			printVersionUpdateNotice(cmd, checkUpdate)

			return nil
		},
	}

	cmd.Flags().BoolVar(&checkUpdate, "check", false, "Check GitHub Releases immediately for a newer version")

	return cmd
}

func printVersionUpdateNotice(cmd *cobra.Command, forceCheck bool) {
	checker := updatecheck.DefaultChecker()

	if forceCheck {
		cur := version.Get()
		if cur == "v0.0.0-dev" || strings.HasPrefix(cur, "v0.0.0-") {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Update check skipped for development build (%s)\n", cur)
			return
		}

		notice, err := checker.Refresh(cmd.Context())
		if err != nil {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Update check failed: %v\n", err)
			return
		}

		if notice != nil {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", notice.Summary())
		} else {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "TaskSmith is up to date (%s)\n", cur)
		}

		return
	}

	if updatecheck.Disabled() {
		return
	}

	if notice, _ := checker.CachedNotice(); notice != nil {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", notice.Summary())
	}
}

// Execute builds and executes the root TaskSmith CLI command with ctx.
func Execute(ctx context.Context) error {
	return NewRootCmd().ExecuteContext(ctx)
}
