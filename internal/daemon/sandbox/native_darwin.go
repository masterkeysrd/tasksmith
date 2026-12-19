//go:build darwin

package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

const darwinSandboxExecBin = "/usr/bin/sandbox-exec"

// nativeBackendName identifies the macOS kernel sandbox backend.
func nativeBackendName() string { return "seatbelt" }

// nativeAvailabilityRemediation returns guidance for a failed Seatbelt probe.
// sandbox-exec ships with macOS, so a failing probe means the daemon itself
// runs inside a restricted context (a sandboxed parent, IDE, or CI runner)
// that offers no user-side fix; sessions simply degrade to local isolation.
func nativeAvailabilityRemediation(_ error) string { return "" }

// checkNativeAvailable verifies that the macOS Seatbelt binary exists and can
// actually apply a sandbox profile in this environment. A parent process that
// is itself Seatbelt-sandboxed (IDE/CI runners) or otherwise restricted keeps
// sandbox-exec on disk yet fails every sandbox_apply, so a trivial probe run
// decides availability instead of a bare stat.
func checkNativeAvailable() error {
	info, err := os.Stat(darwinSandboxExecBin)
	if err != nil || info.IsDir() {
		return fmt.Errorf("%w: %s not found on darwin host", ErrNativeUnavailable, darwinSandboxExecBin)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	probe := exec.CommandContext(ctx, darwinSandboxExecBin, "-p", "(version 1)\n(allow default)\n", "/usr/bin/true")
	if out, err := probe.CombinedOutput(); err != nil {
		detail := strings.TrimSpace(string(out))
		if detail == "" {
			detail = err.Error()
		}

		return fmt.Errorf(
			"%w: %s cannot apply a sandbox profile: %s",
			ErrNativeUnavailable,
			darwinSandboxExecBin,
			detail,
		)
	}

	return nil
}

// wrapNativeCommand wraps a resolved command invocation in macOS Seatbelt (sandbox-exec).
func wrapNativeCommand(
	s *session,
	_ string,
	resolvedBin string,
	args []string,
	cmdReadOnly bool,
) (string, []string, error) {
	p := s.fsPolicy.Load()

	policy := FilesystemPolicy{}
	if p != nil {
		policy = *p
	}

	network, proxyPort := s.networkPostureLocked()
	if network.Allowlist && !network.Disabled && proxyPort == 0 {
		return "", nil, fmt.Errorf(
			"%w: network allowlist is active but the sandbox network proxy is not running",
			ErrProxyUnavailable,
		)
	}
	profile := buildSeatbeltProfile(seatbeltParams{
		WorkDir:          s.workDir,
		RealWorkDir:      s.realWorkDir,
		TempDir:          s.tempDir,
		RealTempDir:      s.realTempDir,
		ReadOnly:         s.readOnly.Load() || cmdReadOnly,
		NetworkDisabled:  network.Disabled,
		NetworkAllowlist: network.Allowlist && !network.Disabled,
		ProxyPort:        proxyPort,
		Filesystem:       policy,

		SessionWriteDirs: s.sessionWriteDirs,
		SessionReadDirs:  s.sessionReadDirs,
	})
	wrappedArgs := make([]string, 0, 4+len(args))
	wrappedArgs = append(wrappedArgs, "-p", profile, "--", resolvedBin)
	wrappedArgs = append(wrappedArgs, args...)

	return darwinSandboxExecBin, wrappedArgs, nil
}

// seatbeltParams carries the resolved confinement inputs for
// [buildSeatbeltProfile].
type seatbeltParams struct {
	WorkDir     string
	RealWorkDir string
	TempDir     string
	RealTempDir string
	ReadOnly    bool
	// NetworkDisabled drops all network rules from the profile.
	NetworkDisabled bool
	// NetworkAllowlist confines outbound traffic to the daemon-side
	// allowlist proxy. Without an active ProxyPort the profile stays
	// fail-closed (no network rules at all).
	NetworkAllowlist bool
	// ProxyPort is the loopback port of the active allowlist proxy.
	ProxyPort  int
	Filesystem FilesystemPolicy
	// SessionWriteDirs and SessionReadDirs are the session-private directories
	// outside WorkDir: writable when ReadOnly is false (read-only re-open when
	// ReadOnly is true) and read-only in every posture respectively.
	SessionWriteDirs []string
	SessionReadDirs  []string
}

// buildSeatbeltProfile generates a macOS Seatbelt SBPL policy string.
//
// The policy allows reading system files and executing child processes, while
// restricting file writes to WorkDir (and its symlink-resolved path, such as
// /private/var/folders/... on macOS), the dedicated temp directory, and every
// ExtraWritePaths entry when ReadOnly is false, or denying writes to WorkDir
// when ReadOnly is true. Outbound/inbound network access is omitted when
// NetworkDisabled is true, and confined to the loopback proxy port when
// ProxyPort is non-zero (allowlist posture).
//
// Seatbelt resolves file rules by last-match wins, so read rules are emitted
// after the blanket read allow sorted from broadest to narrowest path —
// narrower DeniedReadPaths entries re-mask secrets inside subtrees an
// AllowReadPaths entry re-opened. User ExtraWritePaths (and WorkDir when
// covered by an unauthorized DeniedWritePaths entry) are emitted before the
// breadth-sorted write rules so any DeniedWritePaths covering them always wins,
// while daemon-owned operational roots (TempDir, and WorkDir when writable and
// authorized by ReopenWriteUnder) are breadth-sorted with DeniedWritePaths so a
// managed WorkDir beneath an authorized store deny re-opens only itself and
// narrower protected paths stay denied.
func buildSeatbeltProfile(params seatbeltParams) string {
	var b strings.Builder
	b.WriteString("(version 1)\n")
	b.WriteString("(deny default)\n")
	b.WriteString("(allow process*)\n")
	b.WriteString("(allow sysctl-read)\n")
	b.WriteString("(allow mach*)\n")
	b.WriteString("(allow ipc*)\n")
	b.WriteString("(allow signal)\n")
	b.WriteString("(allow file-read*)\n")
	b.WriteString(
		"(allow file-write* (literal \"/dev/null\") (literal \"/dev/tty\") (literal \"/dev/zero\") " +
			"(literal \"/dev/urandom\") (literal \"/dev/random\") (literal \"/dev/dtracehelper\"))\n",
	)

	reopenWorkDir := !params.ReadOnly && canReopenWorkDirWrite(params.WorkDir, params.RealWorkDir, params.Filesystem)

	if !params.ReadOnly {
		if !reopenWorkDir {
			for _, wd := range withCanonicalVariants([]string{params.WorkDir, params.RealWorkDir}) {
				fmt.Fprintf(&b, "(allow file-write* (subpath \"%s\"))\n", escapeSeatbeltString(wd))
			}
		}

		for _, extra := range withCanonicalVariants(params.Filesystem.ExtraWritePaths) {
			fmt.Fprintf(&b, "(allow file-write* (subpath \"%s\"))\n", escapeSeatbeltString(extra))
		}
	}

	writeDenied := slices.Clone(params.Filesystem.DeniedWritePaths)
	writeReopens := []string{params.TempDir, params.RealTempDir}

	if params.ReadOnly {
		writeDenied = append(writeDenied, params.WorkDir, params.RealWorkDir)
	} else {
		if reopenWorkDir {
			writeReopens = append(writeReopens, params.WorkDir, params.RealWorkDir)
		}

		// Session-private write directories (e.g. scratchpad/plans) live under
		// XDG_DATA_HOME/tasksmith (which is in DeniedWritePaths), so re-open
		// them through mergeWriteRules only when ReadOnly is false.
		writeReopens = append(writeReopens, params.SessionWriteDirs...)
	}

	for _, rule := range mergeWriteRules(writeDenied, writeReopens) {
		fmt.Fprintf(&b, "(%s file-write* (subpath \"%s\"))\n", rule.Op, escapeSeatbeltString(rule.Path))
	}

	switch {
	case params.NetworkDisabled:
		// No network rules: the implicit deny default keeps children offline.
	case params.NetworkAllowlist:
		// Allowlist posture: children may only reach the daemon-side domain
		// proxy on loopback. Outbound is pinned to the proxy's port; the bind
		// rule lets children open the (ephemeral) client socket itself.
		// If the proxy failed to start (ProxyPort == 0) the profile keeps the
		// implicit deny: an allowlist must never fail open to full access.
		if params.ProxyPort > 0 {
			fmt.Fprintf(&b, "(allow network-outbound (remote ip \"localhost:%d\"))\n", params.ProxyPort)
			b.WriteString("(allow network-bind (local ip \"localhost:*\"))\n")
		}
	default:
		b.WriteString("(allow network*)\n")
	}

	// A broad DeniedReadPaths mask (e.g. denyRead: ["~"]) must never blanket the
	// sandbox's own operational roots: without read access to the work or temp
	// directory no command can run. Roots are re-opened at their own breadth, so
	// a narrower denyRead (e.g. <workDir>/secrets) still wins inside them.
	// Session-private read directories stay readable even under a broad
	// DeniedReadPaths mask, re-opened at their own breadth.
	sessionReadAllow := append(slices.Clone(params.Filesystem.AllowReadPaths), params.SessionReadDirs...)
	sessionReadAllow = append(sessionReadAllow, params.SessionWriteDirs...)

	readRules := mergeReadRules(
		params.Filesystem.DeniedReadPaths,
		sessionReadAllow,
		operationalPolicyRoots(
			params.WorkDir,
			params.RealWorkDir,
			params.TempDir,
			params.RealTempDir,
			params.Filesystem.ExtraWritePaths,
		),
	)
	for _, rule := range readRules {
		fmt.Fprintf(&b, "(%s file-read* (subpath \"%s\"))\n", rule.Op, escapeSeatbeltString(rule.Path))
	}

	return b.String()
}

func escapeSeatbeltString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)

	return s
}
