package shellguard

import (
	"path"
	"regexp"
	"strings"
)

// GrantCommand names the command a standing permission pattern should cover:
// the primary command of a shell script with its subcommand when one is well
// formed.
type GrantCommand struct {
	// Executable is the command name or path exactly as written.
	Executable string
	// Subcommand is the bare first argument (for example "test" in
	// "go test ./..."). It is empty when the first argument is a flag, a path,
	// a value, or dynamic.
	Subcommand string
	// AllowBare reports whether a pattern covering every invocation of
	// Executable is acceptable. It is false for interpreters, where a bare
	// pattern would amount to arbitrary code execution.
	AllowBare bool
}

const (
	maxGrantExecutableLen = 40
	maxGrantSubcommandLen = 24
)

var (
	grantExecutablePattern = regexp.MustCompile(`^[A-Za-z0-9_./+@:~-]+$`)
	grantSubcommandPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9:_-]*$`)

	// grantPlumbing holds shell builtins that set up state for the real work
	// ("cd dir && ...", "set -eu; ...") and never identify a task worth
	// granting on their own.
	grantPlumbing = map[string]bool{
		"cd":       true,
		"pushd":    true,
		"popd":     true,
		"set":      true,
		"unset":    true,
		"shopt":    true,
		"export":   true,
		"declare":  true,
		"local":    true,
		"readonly": true,
		"typeset":  true,
		"umask":    true,
		"true":     true,
		"false":    true,
		":":        true,
		"wait":     true,
		"test":     true,
		"[":        true,
	}

	// grantSoftPlumbing holds output helpers that are skipped when a real
	// command follows ("echo === build ===; go build") but still used when
	// they are all the script does.
	grantSoftPlumbing = map[string]bool{
		"echo":         true,
		"printf":       true,
		"write-output": true,
		"write-host":   true,
	}

	// grantOpaque holds commands that run other commands or arbitrary text.
	// A pattern naming one of them would grant far more than the command
	// the user actually saw, so no pattern is offered.
	grantOpaque = map[string]bool{
		"sudo":              true,
		"doas":              true,
		"su":                true,
		"bash":              true,
		"sh":                true,
		"zsh":               true,
		"dash":              true,
		"ksh":               true,
		"fish":              true,
		"pwsh":              true,
		"powershell":        true,
		"cmd":               true,
		"invoke-expression": true,
		"iex":               true,
		"invoke-command":    true,
		"icm":               true,
		"start-process":     true,
		"saps":              true,
		"start":             true,
		"start-job":         true,
		"sajb":              true,
		"start-threadjob":   true,
		"eval":              true,
		"exec":              true,
		"env":               true,
		"xargs":             true,
		"nohup":             true,
		"command":           true,
		"builtin":           true,
		"time":              true,
		"timeout":           true,
		"nice":              true,
		"ionice":            true,
		"watch":             true,
		"source":            true,
		".":                 true,
		"npx":               true,
	}

	// grantInterpreters holds language runtimes whose bare pattern would
	// authorize arbitrary code; only an explicit subcommand pattern is valid.
	grantInterpreters = map[string]bool{
		"python":  true,
		"python2": true,
		"python3": true,
		"node":    true,
		"ruby":    true,
		"perl":    true,
		"php":     true,
		"lua":     true,
	}
)

type grantClass int

const (
	grantSkip grantClass = iota
	grantSoft
	grantOpaqueCommand
	grantReal
)

// PrimaryGrantCommand returns the first meaningful command of commandStr for
// deriving a standing permission pattern. Shell plumbing (cd, set, variable
// assignments, loop and conditional keywords, redirections) is skipped, so
// "cd dir && go test ./..." yields "go test". It reports false when the script
// cannot be parsed, begins with a dynamic or delegating command (sudo, sh -c,
// eval, "$CMD ..."), or has no meaningful command at all; callers must then
// offer no pattern rather than a broad one.
func PrimaryGrantCommand(commandStr string) (GrantCommand, bool) {
	chain, err := Parse(commandStr)
	if err != nil {
		return GrantCommand{}, false
	}

	var soft *ParsedCommand

	leaves := leafCommands(chain, nil)
	for i := range leaves {
		cmd := &leaves[i]

		switch classifyForGrant(cmd) {
		case grantSkip:
			continue
		case grantSoft:
			if soft == nil {
				soft = cmd
			}
		case grantOpaqueCommand:
			return GrantCommand{}, false
		case grantReal:
			return grantFromScript(cmd, commandStr)
		}
	}

	if soft != nil {
		return grantFromScript(soft, commandStr)
	}

	return GrantCommand{}, false
}

// grantFromScript derives the grant for a command found in script, additionally
// requiring its executable to appear as a literal whole word of the script.
func grantFromScript(cmd *ParsedCommand, script string) (GrantCommand, bool) {
	grant, ok := grantCommandFrom(cmd)
	if !ok || !appearsAsWord(script, grant.Executable) {
		return GrantCommand{}, false
	}

	return grant, true
}

// particleGrant derives the grant for one already-isolated program of a script:
// the executable with its subcommand when well formed. Delegating wrappers
// (sudo, env, sh, eval, ...) and programs without a safe pattern report false.
func particleGrant(cmd *ParsedCommand) (GrantCommand, bool) {
	if grantOpaque[strings.ToLower(path.Base(cmd.Executable))] {
		return GrantCommand{}, false
	}

	return grantCommandFrom(cmd)
}

// PrimaryGrantCommandFromScript derives the primary standing grant command from
// an already-parsed [Script], returning false when the script is opaque,
// dangerous, or starts with an ungrantable command.
func PrimaryGrantCommandFromScript(script Script, raw string) (GrantCommand, bool) {
	if script.Opaque || script.Dangerous {
		return GrantCommand{}, false
	}

	var soft *GrantCommand

	for _, p := range script.Particles {
		if !p.Grantable {
			if soft != nil {
				return *soft, true
			}

			return GrantCommand{}, false
		}

		lower := strings.ToLower(path.Base(p.Grant.Executable))
		if grantSoftPlumbing[lower] {
			if soft == nil && appearsAsWord(raw, p.Grant.Executable) {
				cp := p.Grant
				soft = &cp
			}

			continue
		}

		if appearsAsWord(raw, p.Grant.Executable) {
			return p.Grant, true
		}

		return GrantCommand{}, false
	}

	if soft != nil {
		return *soft, true
	}

	return GrantCommand{}, false
}

// leafCommands flattens chain into its executable commands in source order,
// descending into subshells and command groups.
func leafCommands(chain CommandChain, out []ParsedCommand) []ParsedCommand {
	for _, pipeline := range chain.Pipelines {
		for _, cmd := range pipeline.Commands {
			switch {
			case cmd.Subshell != nil:
				out = leafCommands(*cmd.Subshell, out)
			case cmd.group != nil:
				out = leafCommands(*cmd.group, out)
			default:
				out = append(out, cmd)
			}
		}
	}

	return out
}

func classifyForGrant(cmd *ParsedCommand) grantClass {
	if cmd.Executable == "" {
		// Assignments and bare redirections have no executable; "$CMD arg" and
		// "$(cmd)" do, but it is only known at run time.
		if len(cmd.Args) > 0 || (len(cmd.Env) == 0 && cmd.HasCmdSubst) {
			return grantOpaqueCommand
		}

		return grantSkip
	}

	name := path.Base(cmd.Executable)

	switch {
	case grantPlumbing[name]:
		return grantSkip
	case grantSoftPlumbing[name]:
		return grantSoft
	case grantOpaque[name]:
		return grantOpaqueCommand
	default:
		return grantReal
	}
}

func grantCommandFrom(cmd *ParsedCommand) (GrantCommand, bool) {
	exe := cmd.displayName()
	if len(exe) > maxGrantExecutableLen ||
		strings.HasPrefix(exe, "-") ||
		!grantExecutablePattern.MatchString(exe) {
		return GrantCommand{}, false
	}

	out := GrantCommand{
		Executable: exe,
		AllowBare:  !grantInterpreters[strings.ToLower(path.Base(cmd.Executable))],
	}

	if len(cmd.Args) > 0 && !isPowerShellCmdletGrant(cmd) {
		first := cmd.Args[0]
		dynamic := len(cmd.ArgsIsDynamic) > 0 && cmd.ArgsIsDynamic[0]

		if !dynamic && len(first) <= maxGrantSubcommandLen && grantSubcommandPattern.MatchString(first) {
			out.Subcommand = first
		}
	}

	if out.Subcommand == "" && !out.AllowBare {
		return GrantCommand{}, false
	}

	return out, true
}

// isPowerShellCmdletGrant reports whether cmd is a PowerShell Verb-Noun cmdlet
// whose first positional argument is always a parameter value rather than a
// subcommand (e.g. Write-Output "NO_GH", Select-Object FullName, Format-Table Name).
func isPowerShellCmdletGrant(cmd *ParsedCommand) bool {
	norm := strings.ToLower(path.Base(strings.ReplaceAll(cmd.Executable, `\`, "/")))
	if !strings.Contains(norm, "-") {
		return false
	}

	rule, ok := defaultPolicy.Rules[norm]

	return ok && rule.CaseInsensitive && len(rule.SubcommandModes) == 0
}

// appearsAsWord reports whether word occurs in script as a whole shell word.
// The parser drops variable expansions embedded in a word ("foo$X" parses as
// "foo"), so a literal whole-word occurrence guards against deriving a
// pattern from a command that was only partly static.
func appearsAsWord(script, word string) bool {
	const before = " \t\r\n;&|(){}`"

	const after = " \t\r\n;&|()"

	for offset := 0; ; {
		idx := strings.Index(script[offset:], word)
		if idx < 0 {
			return false
		}

		start := offset + idx
		end := start + len(word)
		startOK := start == 0 || strings.IndexByte(before, script[start-1]) >= 0
		endOK := end == len(script) || strings.IndexByte(after, script[end]) >= 0

		if startOK && endOK {
			return true
		}

		offset = start + 1
	}
}
