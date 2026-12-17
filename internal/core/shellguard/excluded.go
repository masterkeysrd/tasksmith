package shellguard

import "strings"

// excludedWrapperBuiltins are commands that only change the execution context
// or re-inject a program under a different identity (environment, privilege,
// interpreter). An excluded pattern matching one of these would silently
// extend to whatever it wraps, so commands invoking them are never excluded.
var excludedWrapperBuiltins = map[string]bool{
	"cd": true, "pushd": true, "popd": true, "eval": true, "exec": true, "export": true,
	"set": true, "unset": true, "alias": true, "source": true, ".": true, "command": true,
	"env": true, "builtin": true, "sh": true, "bash": true, "zsh": true, "dash": true,
	"ksh": true, "pwsh": true, "powershell": true, "cmd": true, "sudo": true, "doas": true,
	"nohup": true, "time": true, "xargs": true, "invoke-expression": true, "iex": true,
	"invoke-command": true, "icm": true, "start-process": true, "saps": true, "start": true,
	"set-location": true, "sl": true, "chdir": true, "push-location": true, "pop-location": true,
}

// MatchExcludedCommand reports whether an entire POSIX/Bash shell command is
// exempt from kernel sandboxing because every simple command in its syntax tree
// matches at least one excludedCommands pattern (e.g. "git commit *",
// "docker compose *").
//
// It walks the raw syntax tree rather than the lossy ParsedCommand projection,
// and is deliberately strict: any statement form the projection could drop or
// flatten, background or disowned statements, file redirects (other than
// /dev/null), subshells or other compounds, environment assignment prefixes,
// and any word with a non-literal part disqualifies the whole command and keeps
// it sandboxed.
func MatchExcludedCommand(commandStr string, patterns []string) bool {
	return shDialect{}.MatchExcluded(commandStr, patterns)
}

// argvMatchesExcludedPattern matches the static argv token-by-token. A
// "<prefix> *" pattern matches the token sequence of <prefix> followed by zero
// or more additional tokens; any other pattern must equal the full token
// sequence. Patterns containing shell metacharacters or quotes are rejected as
// ambiguous.
func argvMatchesExcludedPattern(argv []string, pattern string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false
	}

	prefix := pattern
	wildcard := false

	if p, ok := strings.CutSuffix(pattern, " *"); ok {
		prefix = strings.TrimSpace(p)
		wildcard = true
	}

	if prefix == "" {
		return false
	}

	if strings.ContainsAny(prefix, "\"'`|&;()<>$\n\\") {
		return false
	}

	parts := strings.Fields(prefix)
	if len(parts) == 0 || len(argv) < len(parts) {
		return false
	}

	for i, part := range parts {
		if argv[i] != part {
			return false
		}
	}

	if !wildcard && len(argv) != len(parts) {
		return false
	}

	return true
}
