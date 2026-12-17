package shellguard

import (
	"path"
	"slices"
	"strings"

	pwshsyntax "github.com/masterkeysrd/pwsh/syntax"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
	shsyntax "mvdan.cc/sh/v3/syntax"
)

const (
	pwshMaxInputBytes = 256 * 1024
	pwshMaxNestDepth  = 128
)

// dialect encapsulates syntax-specific AST parsing, script decomposition,
// sandbox-exclusion matching, and dangerous-combination detection for a shell
// flavor. Implementations must be stateless and safe for concurrent use.
type dialect interface {
	Parse(commandStr string) (CommandChain, error)
	ParseScript(commandStr string) Script
	MatchExcluded(commandStr string, patterns []string) bool
	HasDangerousCombination(commandStr string) bool
}

func dialectFor(flavor shell.ShellFlavor, shellPath string) dialect {
	if flavor == shell.ShellFlavorPowerShell {
		return pwshDialect{variant: pwshLangVariant(shellPath)}
	}

	return shDialect{}
}

// shDialect implements dialect for POSIX / Bash shells using mvdan.cc/sh/v3/syntax.
type shDialect struct{}

func (shDialect) parse(commandStr string) (*shsyntax.File, error) {
	return shsyntax.NewParser().Parse(strings.NewReader(commandStr), "")
}

// pwshDialect implements dialect for PowerShell using github.com/masterkeysrd/pwsh/syntax.
type pwshDialect struct {
	variant pwshsyntax.LangVariant
}

func (d pwshDialect) parse(commandStr string) (*pwshsyntax.ScriptBlock, error) {
	p := pwshsyntax.NewParser(
		pwshsyntax.Variant(d.variant),
		pwshsyntax.MaxInputBytes(pwshMaxInputBytes),
		pwshsyntax.MaxDepth(pwshMaxNestDepth),
	)

	return p.ParseString(commandStr, "")
}

func pwshLangVariant(shellPath string) pwshsyntax.LangVariant {
	trimmed := strings.TrimSpace(shellPath)
	if trimmed == "" {
		return pwshsyntax.LangLatest
	}

	slash := strings.ReplaceAll(trimmed, `\`, "/")
	base := strings.ToLower(stripWindowsBinaryExt(path.Base(slash)))

	if base == "powershell" {
		return pwshsyntax.LangPS51
	}

	return pwshsyntax.LangLatest
}

func countChainCommands(chain CommandChain) int {
	count := 0

	for _, p := range chain.Pipelines {
		for _, c := range p.Commands {
			switch {
			case c.group != nil:
				count += countChainCommands(*c.group)
			case c.Subshell != nil:
				count += countChainCommands(*c.Subshell)
			default:
				count++
			}
		}
	}

	return count
}

// isInlineInterpreterScript reports whether cmd invokes an inline script
// interpreter such as python -c, python3 -c, node -e, ruby -e, or perl -e.
func isInlineInterpreterScript(cmd ParsedCommand) bool {
	exec, args := resolveExecutableAndArgs(cmd)

	switch exec {
	case "python", "python2", "python3":
		return slices.Contains(args, "-c")
	case "node", "nodejs", "bun", "deno":
		return slices.Contains(args, "-e") || slices.Contains(args, "--eval")
	case "ruby", "perl":
		return slices.Contains(args, "-e")
	}

	return false
}
