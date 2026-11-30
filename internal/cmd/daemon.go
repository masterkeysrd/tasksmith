package cmd

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/mattn/go-isatty"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/spf13/cobra"
)

func newStartupStatusReporter(w io.Writer) (func(string), func()) {
	f, ok := w.(*os.File)
	if !ok || !isatty.IsTerminal(f.Fd()) {
		return func(string) {}, func() {}
	}

	return transientStatusLine(w)
}

func transientStatusLine(w io.Writer) (func(string), func()) {
	const erase = "\r\033[2K"

	var printed bool

	return func(msg string) {
			msg = strings.Map(func(r rune) rune {
				if unicode.IsControl(r) {
					return ' '
				}

				return r
			}, msg)
			_, _ = fmt.Fprint(w, erase, msg)
			printed = true
		}, func() {
			if printed {
				_, _ = fmt.Fprint(w, erase)
				printed = false
			}
		}
}

func newDaemonCmd(rootOpts *rootOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Manage the background TaskSmith Brain Daemon",
	}

	cmd.AddCommand(
		newDaemonServeCmd(rootOpts),
		newDaemonStartCmd(rootOpts),
		newDaemonStopCmd(rootOpts),
		newDaemonStatusCmd(rootOpts),
	)

	return cmd
}

func newDaemonServeCmd(rootOpts *rootOptions) *cobra.Command {
	var lockPath string
	var enablePprof bool

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the Brain Daemon server in the foreground",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDaemonServe(cmd, rootOpts, lockPath, enablePprof)
		},
	}

	cmd.Flags().BoolVar(&enablePprof, "pprof", false, "Serve Go profiling endpoints on the daemon Unix socket")
	cmd.Flags().StringVar(&lockPath, "lock", "", "Daemon lockfile path override")

	return cmd
}

func newDaemonStartCmd(rootOpts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "start",
		Short: "Ensure the background Brain Daemon is running",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDaemonStart(cmd, rootOpts)
		},
	}
}

func newDaemonStopCmd(rootOpts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Gracefully stop the running Brain Daemon",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDaemonStop(cmd, rootOpts)
		},
	}
}

func newDaemonStatusCmd(rootOpts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Check the health and open workspaces of the Brain Daemon",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDaemonStatus(cmd, rootOpts)
		},
	}
}

func runDaemonServe(cmd *cobra.Command, rootOpts *rootOptions, lockOverride string, enablePprof bool) error {
	logsDir, err := xdg.LogsDir()
	if err != nil {
		return fmt.Errorf("resolve logs directory: %w", err)
	}

	logger, rw, err := log.NewRotating(log.RotatingWriterConfig{
		Dir:    logsDir,
		Stream: "daemon",
	}, log.LevelInfo)
	if err != nil {
		return fmt.Errorf("initialize rotating logger: %w", err)
	}

	defer func() {
		_ = rw.Close()
	}()
	log.SetDefault(logger)

	sockPath, err := rootOpts.resolveSocket()
	if err != nil {
		return err
	}

	lockPath := strings.TrimSpace(lockOverride)
	if lockPath == "" {
		if rootOpts.socketExplicit() {
			// A custom socket must carry its own lock; sharing the default
			// lock across different sockets lets an unrelated daemon block
			// this one's startup (and vice versa).
			lockPath = daemon.LockPathForSocket(sockPath)
		} else {
			defaultLock, err := daemon.DefaultLockPath()
			if err != nil {
				return fmt.Errorf("resolve lock path: %w", err)
			}
			lockPath = defaultLock
		}
	}

	srv, err := daemon.New(daemon.Config{
		EnablePprof: enablePprof,
		SocketPath:  sockPath,
		LockPath:    lockPath,
		GatewayPool: gateway.NewPool(),
		Logger:      logger,
	})
	if err != nil {
		return fmt.Errorf("initialize daemon server: %w", err)
	}

	return srv.Serve(cmd.Context())
}

func runDaemonStart(cmd *cobra.Command, rootOpts *rootOptions) error {
	sockPath, err := rootOpts.resolveSocket()
	if err != nil {
		return err
	}

	status, clear := newStartupStatusReporter(cmd.ErrOrStderr())
	defer clear()

	opts := client.ConnectOptions{OnStatus: status}

	c, notices, err := client.ConnectOrStartWithOptions(cmd.Context(), sockPath, opts)
	if err != nil {
		return err
	}

	clear()

	for _, notice := range notices {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", notice)
	}

	h, err := c.Health(cmd.Context())
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Daemon running (version=%s pid=%d socket=%s)\n",
		daemonVersionLabel(h), h.PID, c.SocketPath())

	return nil
}

func runDaemonStop(cmd *cobra.Command, rootOpts *rootOptions) error {
	sockPath, err := rootOpts.resolveSocket()
	if err != nil {
		return err
	}

	c, err := client.New(sockPath)
	if err != nil {
		return err
	}

	if err := c.Shutdown(cmd.Context()); err != nil {
		return fmt.Errorf("stop daemon: %w", err)
	}

	if err := client.WaitForSocketLockRelease(cmd.Context(), sockPath); err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", err)
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Daemon stopped.")

	return nil
}

func runDaemonStatus(cmd *cobra.Command, rootOpts *rootOptions) error {
	sockPath, err := rootOpts.resolveSocket()
	if err != nil {
		return err
	}

	c, err := client.New(sockPath)
	if err != nil {
		return err
	}

	h, err := c.Health(cmd.Context())
	if err != nil {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Daemon is not running (socket=%s)\n", sockPath)
		return nil
	}

	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Daemon running (version=%s pid=%d started_at=%s socket=%s workspaces=%d)\n",
		daemonVersionLabel(h), h.PID, h.StartedAt.Format(time.RFC3339), sockPath, len(h.Workspaces))
	for _, ws := range h.Workspaces {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "  - %s\n", ws)
	}

	return nil
}

// daemonVersionLabel renders a health response version, tolerating daemons
// that predate version reporting.
func daemonVersionLabel(h *api.HealthResponse) string {
	if h == nil || strings.TrimSpace(h.Version) == "" {
		return "unknown"
	}

	return h.Version
}
