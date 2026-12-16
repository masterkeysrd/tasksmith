package workspace

import (
	"context"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
	"github.com/masterkeysrd/tasksmith/internal/core/vcs"
)

// DefaultSafePath is the fallback executable search path used when the
// workspace subprocess environment does not define PATH, matching the sandbox's
// default PATH so capability probes reflect what commands can execute.
const DefaultSafePath = shell.DefaultUnixSafePath

// RuntimeEnv describes non-secret host, working directory, VCS, and CLI
// capability facts published to WARP templates under {{.Environment.*}}.
type RuntimeEnv struct {
	Date         string
	OS           string
	Arch         string
	User         string
	Host         string
	Shell        string
	ShellFlavor  string
	Home         string
	CWD          string
	Terminal     string
	GitRepo      bool
	GitBranch    string
	GitAvailable bool
	RgAvailable  bool
	GhAvailable  bool
}

// RuntimeLimits describes active tool output and session context caps published
// to WARP templates under {{.Limits.*}}.
type RuntimeLimits struct {
	OutputMaxBytes   int
	OutputMaxLines   int
	OutputHeadLines  int
	OutputTailLines  int
	ViewDefaultLines int
	ViewMaxLines     int
	ViewMaxBytes     int
	GrepDefaultLimit int
	GrepMaxLimit     int
	GlobDefaultLimit int
	GlobMaxLimit     int
	ListDefaultLimit int
	ListMaxLimit     int
	ContextTokens    int
	OutputTokens     int
}

// ProbeEnvOptions configures [ProbeRuntimeEnv].
type ProbeEnvOptions struct {
	WorkDir         string
	SubprocessEnv   map[string]string
	ShellPreference string
	GOOS            string
	Stat            func(string) (os.FileInfo, error)
	Restricted      bool
	Now             func() time.Time
}

// ProbeRuntimeEnv discovers host metadata, CLI tool availability on the
// subprocess PATH, and Git repository state for opts.WorkDir. Binary probing
// inspects PATH entries directly without spawning subprocesses, and VCS probing
// is skipped in restricted workspaces so untrusted repositories cannot trigger
// external git commands.
func ProbeRuntimeEnv(ctx context.Context, opts ProbeEnvOptions) RuntimeEnv {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	goos := strings.TrimSpace(opts.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}

	envMap := opts.SubprocessEnv
	getenv := func(key string) string {
		if opts.GOOS == "" && key == "TASKSMITH_SHELL" {
			if v := strings.TrimSpace(os.Getenv(key)); v != "" {
				return v
			}
		}

		return shell.LookupEnv(envMap, key, goos)
	}

	pathEnv := strings.TrimSpace(getenv("PATH"))
	if pathEnv == "" {
		if goos == "windows" {
			pathEnv = shell.DefaultWindowsSafePath(getenv)
		} else {
			pathEnv = DefaultSafePath
		}
	}

	pathExt := strings.TrimSpace(getenv("PATHEXT"))

	workDir := strings.TrimSpace(opts.WorkDir)
	if workDir != "" {
		workDir = filepath.Clean(workDir)
	}

	username := strings.TrimSpace(getenv("USER"))
	if username == "" {
		username = strings.TrimSpace(getenv("LOGNAME"))
	}

	if username == "" && goos == "windows" {
		username = strings.TrimSpace(getenv("USERNAME"))
	}

	if username == "" {
		if u, err := user.Current(); err == nil {
			username = strings.TrimSpace(u.Username)
		}
	}

	hostname, _ := os.Hostname()
	hostname = strings.TrimSpace(hostname)

	home := strings.TrimSpace(getenv("HOME"))
	if home == "" && goos == "windows" {
		home = strings.TrimSpace(getenv("USERPROFILE"))
	}

	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = strings.TrimSpace(h)
		}
	}

	terminal := strings.TrimSpace(getenv("TERM_PROGRAM"))
	if terminal == "" {
		terminal = strings.TrimSpace(getenv("TERM"))
	}

	resolvedShell, shellFlavor := resolveRuntimeShell(opts.ShellPreference, goos, getenv, opts.Stat)

	_, gitOK := shell.LookPath("git", pathEnv, pathExt, goos, opts.Stat)
	_, rgOK := shell.LookPath("rg", pathEnv, pathExt, goos, opts.Stat)
	_, ghOK := shell.LookPath("gh", pathEnv, pathExt, goos, opts.Stat)

	re := RuntimeEnv{
		Date:         nowFn().Format("2006-01-02"),
		OS:           goos,
		Arch:         runtime.GOARCH,
		User:         username,
		Host:         hostname,
		Shell:        resolvedShell,
		ShellFlavor:  shellFlavor,
		Home:         home,
		CWD:          workDir,
		Terminal:     terminal,
		GitAvailable: gitOK,
		RgAvailable:  rgOK,
		GhAvailable:  ghOK,
	}

	if !opts.Restricted && re.GitAvailable && workDir != "" {
		re.GitRepo, re.GitBranch = probeGitState(ctx, workDir)
	}

	return re
}

func resolveRuntimeShell(
	pref, goos string,
	getenv func(string) string,
	stat func(string) (os.FileInfo, error),
) (display, flavor string) {
	resolved, err := shell.Resolve(shell.ResolverConfig{
		GOOS:       goos,
		Preference: pref,
		Getenv:     getenv,
		Stat:       stat,
	})
	if err == nil {
		display = resolved.Display()
		flavor = string(resolved.Flavor)

		if goos != "windows" && resolved.Preference == api.DefaultShell {
			if rawShell := strings.TrimSpace(getenv("SHELL")); rawShell != "" {
				display = rawShell
			}
		}

		return display, flavor
	}

	effective := strings.TrimSpace(getenv("TASKSMITH_SHELL"))
	if effective == "" {
		effective = strings.TrimSpace(pref)
	}

	return effective, string(shell.InferFlavor(effective, goos))
}

// ForDir returns a copy of e specialized for workDir, reusing cached host
// metadata and binary availability probes while refreshing CWD and Git state.
func (e RuntimeEnv) ForDir(ctx context.Context, workDir string, restricted bool) RuntimeEnv {
	out := e
	out.Date = time.Now().Format("2006-01-02")

	cleaned := strings.TrimSpace(workDir)
	if cleaned == "" {
		return out
	}

	cleaned = filepath.Clean(cleaned)
	if cleaned == out.CWD {
		return out
	}

	out.CWD = cleaned
	out.GitRepo = false
	out.GitBranch = ""

	if !restricted && out.GitAvailable {
		out.GitRepo, out.GitBranch = probeGitState(ctx, cleaned)
	}

	return out
}

// withCurrentDate returns a copy of e with Date refreshed to the current local
// calendar day so long-lived daemons crossing midnight stay accurate while
// remaining cache-stable within each day.
func (e RuntimeEnv) withCurrentDate() RuntimeEnv {
	e.Date = time.Now().Format("2006-01-02")
	return e
}

// RenderGlobals builds a fresh WARP template globals map containing Environment,
// Limits, and Attribution overlaid with any additional caller-supplied global
// maps in order.
func RenderGlobals(env RuntimeEnv, limits RuntimeLimits, extra ...map[string]any) map[string]any {
	out := map[string]any{
		"Environment": env,
		"Limits":      limits,
		"Attribution": Attribution{},
	}

	for _, m := range extra {
		maps.Copy(out, m)
	}

	return out
}

// AttributionGlobals returns a template globals overlay publishing attr under
// {{.Attribution.*}} for [RenderGlobals] or [MergeGlobals].
func AttributionGlobals(attr Attribution) map[string]any {
	return map[string]any{
		"Attribution": attr,
	}
}

// MergeGlobals returns a fresh map merging layers in order without mutating any
// input map.
func MergeGlobals(layers ...map[string]any) map[string]any {
	out := make(map[string]any)

	for _, m := range layers {
		maps.Copy(out, m)
	}

	return out
}

func probeGitState(ctx context.Context, workDir string) (bool, string) {
	if ctx == nil {
		ctx = context.Background()
	}

	info, err := vcs.Inspect(ctx, workDir)
	if err != nil || info == nil || info.Type == vcs.RepoTypeNone {
		return false, ""
	}

	if branch := strings.TrimSpace(info.Branch); branch != "" {
		return true, branch
	}

	if info.Detached {
		if commit := strings.TrimSpace(info.Commit); commit != "" {
			if len(commit) > 7 {
				commit = commit[:7]
			}

			return true, "HEAD@" + commit
		}
	}

	return true, ""
}
