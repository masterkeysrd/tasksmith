package shellguard

import (
	"path"
	"strings"

	pwshsyntax "github.com/masterkeysrd/pwsh/syntax"
)

func (d pwshDialect) MatchExcluded(commandStr string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}

	sb, err := d.parse(commandStr)
	if err != nil || sb == nil || len(sb.Stmts) == 0 {
		return false
	}

	if len(sb.Using) > 0 ||
		sb.ParamBlock != nil ||
		sb.DynamicParam != nil ||
		sb.Begin != nil ||
		sb.Process != nil ||
		sb.EndBlock != nil ||
		sb.Clean != nil ||
		len(sb.Traps) > 0 {
		return false
	}

	matchedCmds := 0

	for _, stmt := range sb.Stmts {
		if isPwshExitCodeGuard(stmt) || isPwshSimpleExitStmt(stmt) {
			continue
		}

		if !pwshStmtMatchesExcluded(stmt, patterns, &matchedCmds) {
			return false
		}
	}

	return matchedCmds > 0
}

func pwshStmtMatchesExcluded(stmt pwshsyntax.Stmt, patterns []string, matchedCmds *int) bool {
	if stmt == nil {
		return false
	}

	switch s := stmt.(type) {
	case *pwshsyntax.PipelineChain:
		if s.Background {
			return false
		}

		if s.Op != pwshsyntax.AndStmt && s.Op != pwshsyntax.OrStmt {
			return false
		}

		return pwshStmtMatchesExcluded(s.Left, patterns, matchedCmds) &&
			pwshStmtMatchesExcluded(s.Right, patterns, matchedCmds)

	case *pwshsyntax.Pipeline:
		if s.Background || len(s.Elements) == 0 {
			return false
		}

		for _, el := range s.Elements {
			cmd, ok := el.(*pwshsyntax.Command)
			if !ok {
				return false
			}

			if !pwshCmdMatchesExcluded(cmd, patterns) {
				return false
			}

			*matchedCmds++
		}

		return true

	default:
		return false
	}
}

func pwshCmdMatchesExcluded(cmd *pwshsyntax.Command, patterns []string) bool {
	if cmd == nil ||
		cmd.IsDotSourced() ||
		cmd.IsCallOperator() ||
		cmd.HasSplat() ||
		cmd.HasStopParsing() ||
		len(cmd.Elements) == 0 {
		return false
	}

	for _, r := range cmd.Redirections {
		if !pwshSafeExcludedRedirect(r) {
			return false
		}
	}

	argv := make([]string, 0, len(cmd.Elements))
	for _, el := range cmd.Elements {
		if !appendPwshExcludedArgv(&argv, el) {
			return false
		}
	}

	if len(argv) == 0 {
		return false
	}

	if pwshIsExcludedWrapper(argv[0]) {
		return false
	}

	for _, pattern := range patterns {
		if argvMatchesExcludedPattern(argv, pattern) {
			return true
		}
	}

	return false
}

func pwshIsExcludedWrapper(rawExec string) bool {
	slash := strings.ReplaceAll(strings.TrimSpace(rawExec), `\`, "/")
	base := strings.ToLower(stripWindowsBinaryExt(path.Base(slash)))

	if excludedWrapperBuiltins[base] {
		return true
	}

	if canonical, ok := pwshAliases[base]; ok && excludedWrapperBuiltins[canonical] {
		return true
	}

	return false
}

func appendPwshExcludedArgv(argv *[]string, el pwshsyntax.CommandElement) bool {
	if el == nil {
		return false
	}

	switch e := el.(type) {
	case *pwshsyntax.CommandParameter:
		val := "-" + e.Name
		if e.Name == "-" {
			val = "--"
		}

		*argv = append(*argv, val)
		if e.Arg != nil {
			return appendPwshExcludedArgv(argv, e.Arg)
		}

		return true

	case *pwshsyntax.BareWord:
		if e.Value == "" || strings.ContainsAny(e.Value, "*?[") {
			return false
		}

		*argv = append(*argv, e.Value)

		return true

	case *pwshsyntax.StringLit:
		if e.Value == "" {
			return false
		}

		*argv = append(*argv, e.Value)

		return true

	case *pwshsyntax.NumberLit:
		if e.Raw == "" {
			return false
		}

		*argv = append(*argv, e.Raw)

		return true

	case *pwshsyntax.ExpandableString:
		val, ok := pwshsyntax.StaticValue(e)
		if !ok || val == "" {
			return false
		}

		*argv = append(*argv, val)

		return true

	case *pwshsyntax.CompoundWord:
		val, ok := pwshsyntax.StaticValue(e)
		if !ok || val == "" || pwshCompoundHasUnquotedGlob(e) {
			return false
		}

		*argv = append(*argv, val)

		return true

	default:
		return false
	}
}

func pwshSafeExcludedRedirect(r *pwshsyntax.Redirection) bool {
	if r == nil {
		return false
	}

	if r.IsMerge() {
		validFrom := r.Stream == pwshsyntax.RedirOutput ||
			r.Stream == pwshsyntax.RedirError ||
			r.Stream == pwshsyntax.RedirAll
		validTo := r.MergeTarget == pwshsyntax.RedirOutput || r.MergeTarget == pwshsyntax.RedirError

		return validFrom && validTo
	}

	if r.Stream != pwshsyntax.RedirOutput &&
		r.Stream != pwshsyntax.RedirError &&
		r.Stream != pwshsyntax.RedirAll {
		return false
	}

	if lit, ok := r.StaticTarget(); ok {
		return isPowerShellNullTarget(lit)
	}

	if v, ok := r.Target.(*pwshsyntax.VariableExpr); ok &&
		!v.Splat && v.Scope == "" && strings.EqualFold(v.Name, "null") {
		return true
	}

	return false
}
