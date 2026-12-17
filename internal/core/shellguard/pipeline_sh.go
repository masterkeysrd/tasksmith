package shellguard

import (
	"path"

	"mvdan.cc/sh/v3/syntax"
)

func (d shDialect) HasDangerousCombination(commandStr string) bool {
	parsed, err := d.parse(commandStr)
	if err != nil || parsed == nil {
		return false
	}

	return fileHasDangerousCombination(parsed)
}

func fileHasDangerousCombination(file *syntax.File) bool {
	found := false

	syntax.Walk(file, func(node syntax.Node) bool {
		if found {
			return false
		}

		switch n := node.(type) {
		case *syntax.BinaryCmd:
			if isPipeOp(n.Op) && pipelineFeedsExecutor(n) {
				found = true
			}
		case *syntax.Stmt:
			if stmtExecutesFetchedText(n) {
				found = true
			}
		}

		return !found
	})

	return found
}

func isPipeOp(op syntax.BinCmdOperator) bool {
	return op == syntax.Pipe || op == syntax.PipeAll
}

func pipeStages(stmt *syntax.Stmt, out []*syntax.Stmt) []*syntax.Stmt {
	if stmt == nil {
		return out
	}

	if bin, ok := stmt.Cmd.(*syntax.BinaryCmd); ok && isPipeOp(bin.Op) {
		out = pipeStages(bin.X, out)

		return pipeStages(bin.Y, out)
	}

	return append(out, stmt)
}

func pipelineFeedsExecutor(bin *syntax.BinaryCmd) bool {
	stages := pipeStages(bin.Y, pipeStages(bin.X, nil))
	fetched := false

	for _, stage := range stages {
		if fetched && stageHasCall(stage, textExecutors, true) {
			return true
		}

		if stageHasCall(stage, networkFetchers, false) {
			fetched = true
		}
	}

	return false
}

func stageHasCall(node syntax.Node, set map[string]bool, dynamic bool) bool {
	found := false

	syntax.Walk(node, func(n syntax.Node) bool {
		if found {
			return false
		}

		if call, ok := n.(*syntax.CallExpr); ok && callRuns(call, set, dynamic) {
			found = true
		}

		return !found
	})

	return found
}

func callRuns(call *syntax.CallExpr, set map[string]bool, dynamic bool) bool {
	if len(call.Args) == 0 {
		return false
	}

	if hasVariableOrCmdSubst(call.Args[0]) {
		return dynamic
	}

	name := path.Base(wordString(call.Args[0]))
	if set[name] {
		return true
	}

	if !commandWrappers[name] {
		return false
	}

	for _, word := range call.Args[1:] {
		if hasVariableOrCmdSubst(word) {
			if dynamic {
				return true
			}

			continue
		}

		if set[path.Base(wordString(word))] {
			return true
		}
	}

	return false
}

func stmtExecutesFetchedText(stmt *syntax.Stmt) bool {
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || !callRuns(call, textExecutors, true) {
		return false
	}

	found := false

	syntax.Walk(stmt, func(node syntax.Node) bool {
		if found {
			return false
		}

		switch node.(type) {
		case *syntax.CmdSubst, *syntax.ProcSubst:
			if stageHasCall(node, networkFetchers, false) {
				found = true
			}

			return false
		}

		return true
	})

	return found
}
