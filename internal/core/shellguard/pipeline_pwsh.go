package shellguard

import (
	"path"
	"strings"

	pwshsyntax "github.com/masterkeysrd/pwsh/syntax"
)

func (d pwshDialect) HasDangerousCombination(commandStr string) bool {
	sb, err := d.parse(commandStr)
	if err != nil || sb == nil {
		return false
	}

	return d.blockHasDangerousCombination(sb, 0)
}

func (d pwshDialect) blockHasDangerousCombination(sb *pwshsyntax.ScriptBlock, depth int) bool {
	found := false

	pwshsyntax.Walk(sb, func(node pwshsyntax.Node) bool {
		if found {
			return false
		}

		switch n := node.(type) {
		case *pwshsyntax.Pipeline:
			if pwshPipelineFeedsExecutor(n) {
				found = true
			}
		case *pwshsyntax.Command:
			if d.pwshCommandExecutesFetchedText(n, depth) {
				found = true
			}
		}

		return !found
	})

	return found
}

func pwshPipelineFeedsExecutor(p *pwshsyntax.Pipeline) bool {
	fetched := false

	for _, elem := range p.Elements {
		if fetched && pwshNodeHasCall(elem, textExecutors, true) {
			return true
		}

		if pwshNodeHasCall(elem, networkFetchers, false) {
			fetched = true
		}
	}

	return false
}

func pwshNodeHasCall(node pwshsyntax.Node, set map[string]bool, dynamic bool) bool {
	found := false

	pwshsyntax.Walk(node, func(n pwshsyntax.Node) bool {
		if found {
			return false
		}

		if cmd, ok := n.(*pwshsyntax.Command); ok && pwshCommandRuns(cmd, set, dynamic) {
			found = true
		}

		return !found
	})

	return found
}

func pwshCommandRuns(cmd *pwshsyntax.Command, set map[string]bool, dynamic bool) bool {
	if cmd == nil || len(cmd.Elements) == 0 {
		return false
	}

	if cmd.IsDotSourced() {
		return set["."]
	}

	rawName, ok := cmd.StaticName()
	if !ok {
		return dynamic
	}

	norm, _, _ := normalizePowerShellExecutable(rawName)
	base := strings.ToLower(stripWindowsBinaryExt(path.Base(strings.ReplaceAll(norm, `\`, "/"))))

	if set[norm] || set[base] {
		return true
	}

	if !commandWrappers[norm] && !commandWrappers[base] {
		return false
	}

	for _, el := range cmd.Elements[1:] {
		val, static := pwshsyntax.StaticValue(el)
		if !static {
			if dynamic {
				return true
			}

			continue
		}

		argNorm, _, _ := normalizePowerShellExecutable(val)
		argBase := strings.ToLower(stripWindowsBinaryExt(path.Base(strings.ReplaceAll(argNorm, `\`, "/"))))

		if set[argNorm] || set[argBase] {
			return true
		}
	}

	return false
}

func (d pwshDialect) pwshCommandExecutesFetchedText(cmd *pwshsyntax.Command, depth int) bool {
	if !pwshCommandRuns(cmd, textExecutors, true) {
		return false
	}

	for _, el := range cmd.Elements[1:] {
		if pwshArgFeedsFetchedText(el) {
			return true
		}
	}

	for _, r := range cmd.Redirections {
		if r != nil && r.Target != nil && pwshArgFeedsFetchedText(r.Target) {
			return true
		}
	}

	// Check nested `pwsh -Command "..."` recursively up to maxPowerShellNestedDepth.
	if depth < maxPowerShellNestedDepth {
		if rawName, ok := cmd.StaticName(); ok {
			norm, _, _ := normalizePowerShellExecutable(rawName)
			if norm == "pwsh" || norm == "powershell" {
				argTokens := pwshElementsToTokens(cmd.Elements[1:], "")
				for i := range argTokens {
					tok := argTokens[i]
					if !tok.isParameter && !strings.HasPrefix(tok.value, "-") && !strings.HasPrefix(tok.value, "/") {
						continue
					}

					if isPwshCommandParam(tok.value) && i+1 < len(argTokens) && argTokens[i+1].isLiteral {
						if inner, err := d.parse(argTokens[i+1].value); err == nil && inner != nil {
							if d.blockHasDangerousCombination(inner, depth+1) {
								return true
							}
						}

						break
					}
				}
			}
		}
	}

	return false
}

func pwshArgFeedsFetchedText(node pwshsyntax.Node) bool {
	found := false

	pwshsyntax.Walk(node, func(n pwshsyntax.Node) bool {
		if found {
			return false
		}

		switch n.(type) {
		case *pwshsyntax.SubExpr, *pwshsyntax.ArrayExpr, *pwshsyntax.ParenExpr:
			if pwshNodeHasCall(n, networkFetchers, false) {
				found = true
			}

			return false
		}

		return true
	})

	return found
}
