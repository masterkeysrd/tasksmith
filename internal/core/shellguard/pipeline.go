package shellguard

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

var (
	// networkFetchers hold programs whose output is untrusted remote content.
	networkFetchers = map[string]bool{
		"curl":              true,
		"wget":              true,
		"invoke-webrequest": true,
		"iwr":               true,
		"invoke-restmethod": true,
		"irm":               true,
		"nc":                true,
		"ncat":              true,
		"netcat":            true,
		"socat":             true,
		"telnet":            true,
		"ssh":               true,
		"aria2c":            true,
		"http":              true,
		"https":             true,
		"fetch":             true,
		"ftp":               true,
		"lftp":              true,
		"tftp":              true,
		"lwp-get":           true,
	}

	// textExecutors hold programs that run the text they are given as code:
	// shells, language interpreters, and the builtins that evaluate strings.
	textExecutors = map[string]bool{
		"sh":                true,
		"bash":              true,
		"zsh":               true,
		"dash":              true,
		"ksh":               true,
		"ash":               true,
		"fish":              true,
		"csh":               true,
		"tcsh":              true,
		"python":            true,
		"python2":           true,
		"python3":           true,
		"pypy":              true,
		"pypy3":             true,
		"node":              true,
		"nodejs":            true,
		"deno":              true,
		"bun":               true,
		"ruby":              true,
		"perl":              true,
		"php":               true,
		"lua":               true,
		"luajit":            true,
		"tclsh":             true,
		"Rscript":           true,
		"osascript":         true,
		"pwsh":              true,
		"powershell":        true,
		"cmd":               true,
		"invoke-expression": true,
		"iex":               true,
		"invoke-command":    true,
		"icm":               true,
		"eval":              true,
		"source":            true,
		".":                 true,
		"xargs":             true,
	}

	// commandWrappers run the program named by one of their arguments.
	commandWrappers = map[string]bool{
		"sudo":        true,
		"doas":        true,
		"env":         true,
		"nohup":       true,
		"time":        true,
		"command":     true,
		"exec":        true,
		"nice":        true,
		"ionice":      true,
		"timeout":     true,
		"stdbuf":      true,
		"setsid":      true,
		"proxychains": true,
		"torify":      true,
	}
)

// HasDangerousCombination reports whether commandStr feeds untrusted network
// output to something that executes it, a combination that stays unsafe even if
// every individual program is approved:
//
//   - a pipeline whose earlier stage runs a network fetcher (curl, wget, nc,
//     ssh, ...) and whose later stage runs a shell, language interpreter,
//     eval/source, xargs, or a dynamically named program
//     ("curl x | sh", "wget -qO- x | sudo bash", "curl x | tee f | python3");
//   - an executor handed a fetcher's output through a command or process
//     substitution or a redirect ("bash <(curl x)", "sh -c \"$(curl x)\"",
//     "eval \"$(wget -qO- x)\"", "source <(curl x)", "bash < <(curl x)").
//
// Unparsable input reports false; callers already treat that as unsafe.
func HasDangerousCombination(commandStr string) bool {
	parsed, err := syntax.NewParser().Parse(strings.NewReader(commandStr), "")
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

// stageHasCall reports whether any command inside node runs a program in set,
// directly or through a wrapper. A dynamically named program counts only when
// dynamic is true.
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

// stmtExecutesFetchedText reports whether stmt runs an executor and hands it
// the output of a network fetcher through a substitution or redirect.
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

// chainHasDangerousCombination reports whether any pipeline or command
// substitution in chain feeds untrusted network fetcher output into an executor.
func chainHasDangerousCombination(chain CommandChain) bool {
	for _, p := range chain.Pipelines {
		fetched := false

		for _, cmd := range p.Commands {
			if cmd.group != nil && chainHasDangerousCombination(*cmd.group) {
				return true
			}

			if cmd.Subshell != nil && chainHasDangerousCombination(*cmd.Subshell) {
				return true
			}

			if cmd.SubChain != nil && chainHasDangerousCombination(*cmd.SubChain) {
				return true
			}

			if !isPipe(cmd.precedingOperator) {
				fetched = false
			}

			if fetched && (cmd.execIsDynamic || chainCmdRuns(cmd, textExecutors)) {
				return true
			}

			if (cmd.execIsDynamic || chainCmdRuns(cmd, textExecutors)) &&
				substListHasCall(cmd.SubstCommands, networkFetchers) {
				return true
			}

			if chainCmdRuns(cmd, networkFetchers) {
				fetched = true
			}
		}
	}

	return false
}

func chainCmdRuns(cmd ParsedCommand, set map[string]bool) bool {
	if cmd.Executable == "" {
		return false
	}

	name := strings.ToLower(stripWindowsBinaryExt(path.Base(strings.ReplaceAll(cmd.Executable, `\`, "/"))))
	if set[name] {
		return true
	}

	if commandWrappers[name] {
		for _, arg := range cmd.Args {
			argBase := strings.ToLower(stripWindowsBinaryExt(path.Base(strings.ReplaceAll(arg, `\`, "/"))))
			if set[argBase] {
				return true
			}
		}
	}

	if cmd.SubCommand != nil {
		return chainCmdRuns(*cmd.SubCommand, set)
	}

	return false
}

func substListHasCall(cmds []ParsedCommand, set map[string]bool) bool {
	for _, c := range cmds {
		if chainCmdRuns(c, set) || substListHasCall(c.SubstCommands, set) {
			return true
		}
	}

	return false
}
