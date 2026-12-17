package shellguard

import (
	"fmt"
	"path"
	"slices"
	"strings"

	pwshsyntax "github.com/masterkeysrd/pwsh/syntax"
)

const maxPowerShellNestedDepth = 3

var pwshModulePrefixes = []string{
	"microsoft.powershell.core\\",
	"microsoft.powershell.management\\",
	"microsoft.powershell.utility\\",
	"microsoft.powershell.security\\",
	"microsoft.powershell.diagnostics\\",
	"microsoft.powershell.host\\",
	"microsoft.powershell.archive\\",
	"cimcmdlets\\",
	"psreadline\\",
}

var pwshAliases = map[string]string{
	"iex":     "invoke-expression",
	"icm":     "invoke-command",
	"saps":    "start-process",
	"start":   "start-process",
	"sajb":    "start-job",
	"rv":      "remove-variable",
	"clv":     "clear-variable",
	"iwmi":    "invoke-wmimethod",
	"gwmi":    "get-wmiobject",
	"icim":    "invoke-cimmethod",
	"spps":    "stop-process",
	"kill":    "stop-process",
	"etsn":    "enter-pssession",
	"nsn":     "new-pssession",
	"ipmo":    "import-module",
	"sl":      "set-location",
	"chdir":   "set-location",
	"gc":      "get-content",
	"cat":     "get-content",
	"type":    "get-content",
	"gci":     "get-childitem",
	"ls":      "get-childitem",
	"dir":     "get-childitem",
	"sls":     "select-string",
	"rvpa":    "resolve-path",
	"gi":      "get-item",
	"gp":      "get-itemproperty",
	"gpv":     "get-itempropertyvalue",
	"compare": "compare-object",
	"diff":    "compare-object",
	"gl":      "get-location",
	"pwd":     "get-location",
	"measure": "measure-object",
	"where":   "where-object",
	"?":       "where-object",
	"select":  "select-object",
	"sort":    "sort-object",
	"group":   "group-object",
	"ft":      "format-table",
	"fl":      "format-list",
	"fw":      "format-wide",
	"write":   "write-output",
	"echo":    "write-output",
	"gcm":     "get-command",
	"help":    "get-help",
	"man":     "get-help",
	"gps":     "get-process",
	"ps":      "get-process",
	"gdr":     "get-psdrive",
	"gsv":     "get-service",
	"gal":     "get-alias",
	"gmo":     "get-module",
	"gm":      "get-member",
	"foreach": "foreach-object",
	"%":       "foreach-object",
	"sc":      "set-content",
	"ac":      "add-content",
	"ni":      "new-item",
	"md":      "new-item",
	"mkdir":   "new-item",
	"cpi":     "copy-item",
	"cp":      "copy-item",
	"copy":    "copy-item",
	"mi":      "move-item",
	"mv":      "move-item",
	"move":    "move-item",
	"rni":     "rename-item",
	"ren":     "rename-item",
	"clc":     "clear-content",
	"si":      "set-item",
	"sp":      "set-itemproperty",
	"tee":     "tee-object",
	"ri":      "remove-item",
	"rm":      "remove-item",
	"del":     "remove-item",
	"erase":   "remove-item",
	"rd":      "remove-item",
	"rmdir":   "remove-item",
	"rp":      "remove-itemproperty",
	"iwr":     "invoke-webrequest",
	"curl":    "invoke-webrequest",
	"wget":    "invoke-webrequest",
	"irm":     "invoke-restmethod",
	"tnc":     "test-netconnection",
}

var pwshLocationCmdlets = map[string]string{
	"set-location":  "cd",
	"cd":            "cd",
	"push-location": "pushd",
	"pushd":         "pushd",
	"pop-location":  "popd",
	"popd":          "popd",
}

var pwshEnvMutatingCmdlets = map[string]bool{
	"set-item":            true,
	"new-item":            true,
	"remove-item":         true,
	"clear-content":       true,
	"copy-item":           true,
	"move-item":           true,
	"rename-item":         true,
	"set-content":         true,
	"add-content":         true,
	"out-file":            true,
	"set-itemproperty":    true,
	"new-itemproperty":    true,
	"remove-itemproperty": true,
}

var pwshNonFSProviders = []string{
	"hklm:",
	"hkcu:",
	"hkcr:",
	"hkcc:",
	"hku:",
	"registry::",
	"cert:",
	"wsman:",
	"alias:",
	"function:",
	"variable:",
}

var pwshSafeEnvVars = map[string]bool{
	"GOOS":                    true,
	"GOARCH":                  true,
	"CGO_ENABLED":             true,
	"GOARM":                   true,
	"GOAMD64":                 true,
	"GO386":                   true,
	"GOMAXPROCS":              true,
	"GODEBUG":                 true,
	"GOEXPERIMENT":            true,
	"RUST_BACKTRACE":          true,
	"RUST_LOG":                true,
	"CARGO_TERM_COLOR":        true,
	"CI":                      true,
	"NO_COLOR":                true,
	"FORCE_COLOR":             true,
	"CLICOLOR":                true,
	"CLICOLOR_FORCE":          true,
	"COLORTERM":               true,
	"TERM":                    true,
	"TZ":                      true,
	"LANG":                    true,
	"LC_ALL":                  true,
	"LC_CTYPE":                true,
	"PAGER":                   true,
	"GIT_PAGER":               true,
	"GIT_TERMINAL_PROMPT":     true,
	"NODE_ENV":                true,
	"DEBUG":                   true,
	"VERBOSE":                 true,
	"PYTHONDONTWRITEBYTECODE": true,
	"PYTHONUNBUFFERED":        true,
}

var pwshSafeInstanceMethods = map[string]bool{
	"trim":             true,
	"trimstart":        true,
	"trimend":          true,
	"replace":          true,
	"split":            true,
	"substring":        true,
	"tolower":          true,
	"tolowerinvariant": true,
	"toupper":          true,
	"toupperinvariant": true,
	"contains":         true,
	"startswith":       true,
	"endswith":         true,
	"indexof":          true,
	"lastindexof":      true,
	"padleft":          true,
	"padright":         true,
}

var pwshSafeStaticProps = map[string]bool{
	"environment::currentdirectory":              true,
	"system.environment::currentdirectory":       true,
	"environment::newline":                       true,
	"system.environment::newline":                true,
	"environment::osversion":                     true,
	"system.environment::osversion":              true,
	"environment::processorcount":                true,
	"system.environment::processorcount":         true,
	"environment::is64bitoperatingsystem":        true,
	"system.environment::is64bitoperatingsystem": true,
	"environment::is64bitprocess":                true,
	"system.environment::is64bitprocess":         true,
	"path::directoryseparatorchar":               true,
	"io.path::directoryseparatorchar":            true,
	"system.io.path::directoryseparatorchar":     true,
	"path::altdirectoryseparatorchar":            true,
	"io.path::altdirectoryseparatorchar":         true,
	"system.io.path::altdirectoryseparatorchar":  true,
	"path::pathseparator":                        true,
	"io.path::pathseparator":                     true,
	"system.io.path::pathseparator":              true,
}

type pwshArgToken struct {
	text         string
	value        string
	isLiteral    bool
	isParameter  bool
	isVariable   bool
	isSplat      bool
	isDynamic    bool
	unquotedGlob bool
	isArrayCont  bool
}

type pwshBlockFlags struct {
	hasUnsafeDotNet bool
	hasUnsafeEnv    bool
	taintsTmpDir    bool
	hasAssignment   bool
	hasSubExpr      bool
}

// ParsePowerShell parses a raw PowerShell command string into a CommandChain
// using the latest PowerShell language variant.
func ParsePowerShell(commandStr string) (CommandChain, error) {
	return pwshDialect{variant: pwshsyntax.LangLatest}.Parse(commandStr)
}

func (d pwshDialect) Parse(commandStr string) (CommandChain, error) {
	return d.parseChain(commandStr, 0)
}

func (d pwshDialect) parseChain(commandStr string, depth int) (CommandChain, error) {
	sb, err := d.parse(commandStr)
	if err != nil {
		return CommandChain{}, fmt.Errorf("parse powershell syntax: %w", err)
	}

	return d.parseScriptBlock(sb, commandStr, depth), nil
}

func (d pwshDialect) parseScriptBlock(sb *pwshsyntax.ScriptBlock, src string, depth int) CommandChain {
	var chain CommandChain
	var flags pwshBlockFlags

	if len(sb.Using) > 0 || sb.ParamBlock != nil {
		chain.IsCompound = true
		chain.Opaque = true
	}

	if sb.ParamBlock != nil && pwshHasUnsafeDotNet(sb.ParamBlock) {
		flags.hasUnsafeDotNet = true
	}

	for _, nb := range []*pwshsyntax.NamedBlock{
		sb.DynamicParam,
		sb.Begin,
		sb.Process,
		sb.EndBlock,
		sb.Clean,
	} {
		if nb == nil {
			continue
		}

		chain.IsCompound = true
		if nb.Kind == pwshsyntax.BlockDynamicParam || len(nb.Traps) > 0 {
			chain.Opaque = true
		}

		for _, tr := range nb.Traps {
			d.appendTrap(&chain, &flags, tr, src, depth)
		}

		d.appendStmts(&chain, &flags, nb.Stmts, src, depth)
	}

	for _, tr := range sb.Traps {
		chain.IsCompound = true
		chain.Opaque = true
		d.appendTrap(&chain, &flags, tr, src, depth)
	}

	d.appendStmts(&chain, &flags, sb.Stmts, src, depth)

	if flags.hasUnsafeDotNet || flags.hasUnsafeEnv {
		chain.Opaque = true
	}

	if len(chain.Pipelines) == 0 {
		if flags.hasUnsafeDotNet || flags.hasUnsafeEnv || flags.hasSubExpr || flags.hasAssignment {
			scriptUnsafe := flags.hasUnsafeDotNet || flags.hasUnsafeEnv
			pcmd := ParsedCommand{
				Raw:          src,
				HasCmdSubst:  flags.hasSubExpr,
				forceUnsafe:  scriptUnsafe,
				opaque:       true,
				taintsTmpDir: flags.taintsTmpDir,
			}

			if flags.hasUnsafeEnv {
				pcmd.Redirects = []Redirect{{Op: ">", Fd: 1, Target: "env:"}}
			}

			if scriptUnsafe || flags.hasAssignment {
				pcmd.execIsDynamic = true
			}

			chain.Pipelines = []Pipeline{{Commands: []ParsedCommand{pcmd}}}
		}

		return chain
	}

	if flags.hasUnsafeEnv || flags.hasUnsafeDotNet || flags.taintsTmpDir {
		for pi := range chain.Pipelines {
			for ci := range chain.Pipelines[pi].Commands {
				cmd := &chain.Pipelines[pi].Commands[ci]
				if flags.taintsTmpDir {
					cmd.taintsTmpDir = true
				}

				if flags.hasUnsafeEnv || flags.hasUnsafeDotNet {
					cmd.forceUnsafe = true
					cmd.opaque = true
				}
			}
		}
	}

	if len(chain.Pipelines) > 1 {
		chain.IsCompound = true
	}

	return chain
}

func (d pwshDialect) appendTrap(
	chain *CommandChain,
	flags *pwshBlockFlags,
	tr *pwshsyntax.TrapStmt,
	src string,
	depth int,
) {
	if tr == nil || tr.Body == nil {
		return
	}

	d.appendStmtBlock(chain, flags, tr.Body, src, depth)
}

func (d pwshDialect) appendStmtBlock(
	chain *CommandChain,
	flags *pwshBlockFlags,
	blk *pwshsyntax.StmtBlock,
	src string,
	depth int,
) {
	if blk == nil {
		return
	}

	for _, tr := range blk.Traps {
		chain.Opaque = true
		d.appendTrap(chain, flags, tr, src, depth)
	}

	d.appendStmts(chain, flags, blk.Stmts, src, depth)
}

func (d pwshDialect) appendStmts(
	chain *CommandChain,
	flags *pwshBlockFlags,
	stmts []pwshsyntax.Stmt,
	src string,
	depth int,
) {
	for _, stmt := range stmts {
		d.appendStmt(chain, flags, stmt, src, depth)
	}
}

func (d pwshDialect) appendStmt(
	chain *CommandChain,
	flags *pwshBlockFlags,
	stmt pwshsyntax.Stmt,
	src string,
	depth int,
) {
	if stmt == nil {
		return
	}

	switch s := stmt.(type) {
	case *pwshsyntax.Pipeline:
		pl := d.parsePipeline(s, flags, src, depth)
		if len(pl.Commands) > 0 {
			chain.Pipelines = append(chain.Pipelines, pl)
		}

		if pl.hasOpaque() {
			chain.Opaque = true
		}

	case *pwshsyntax.PipelineChain:
		sub := d.parsePipelineChain(s, flags, src, depth)
		chain.Pipelines = append(chain.Pipelines, sub.Pipelines...)

		if sub.IsCompound {
			chain.IsCompound = true
		}

		if sub.Opaque {
			chain.Opaque = true
		}

	case *pwshsyntax.AssignmentStmt:
		flags.hasAssignment = true

		if pwshHasUnsafeDotNet(s) {
			flags.hasUnsafeDotNet = true
		}

		envWrites := pwshEnvWrites(s.Left)
		if pwshEnvWritesUnsafe(envWrites) {
			flags.hasUnsafeEnv = true
		}

		if pwshEnvWritesTaintTmpDir(envWrites) {
			flags.taintsTmpDir = true
		}

		if pwshNodeHasSubExpr(s) {
			flags.hasSubExpr = true
		}

		d.appendExprCommands(chain, flags, s.Left, src, depth)
		d.appendStmt(chain, flags, s.Right, src, depth)

	case *pwshsyntax.IfStmt:
		if isPwshExitCodeGuard(s) {
			return
		}

		chain.IsCompound = true

		for _, cl := range s.Clauses {
			d.appendStmt(chain, flags, cl.Cond, src, depth)
			d.appendStmtBlock(chain, flags, cl.Body, src, depth)
		}

		if s.Else != nil {
			d.appendStmtBlock(chain, flags, s.Else, src, depth)
		}

	case *pwshsyntax.ForStmt:
		chain.IsCompound = true
		d.appendStmt(chain, flags, s.Init, src, depth)
		d.appendStmt(chain, flags, s.Cond, src, depth)
		d.appendStmt(chain, flags, s.Iter, src, depth)
		d.appendStmtBlock(chain, flags, s.Body, src, depth)

	case *pwshsyntax.ForEachStmt:
		chain.IsCompound = true
		d.appendExprCommands(chain, flags, s.ThrottleLimit, src, depth)
		d.appendStmt(chain, flags, s.Collection, src, depth)
		d.appendStmtBlock(chain, flags, s.Body, src, depth)

	case *pwshsyntax.WhileStmt:
		chain.IsCompound = true
		d.appendStmt(chain, flags, s.Cond, src, depth)
		d.appendStmtBlock(chain, flags, s.Body, src, depth)

	case *pwshsyntax.DoStmt:
		chain.IsCompound = true
		d.appendStmtBlock(chain, flags, s.Body, src, depth)
		d.appendStmt(chain, flags, s.Cond, src, depth)

	case *pwshsyntax.SwitchStmt:
		chain.IsCompound = true
		d.appendExprCommands(chain, flags, s.File, src, depth)
		d.appendStmt(chain, flags, s.Condition, src, depth)

		for _, cl := range s.Clauses {
			d.appendExprCommands(chain, flags, cl.Condition, src, depth)
			d.appendStmtBlock(chain, flags, cl.Body, src, depth)
		}

	case *pwshsyntax.TryStmt:
		chain.IsCompound = true
		d.appendStmtBlock(chain, flags, s.Body, src, depth)

		for _, c := range s.Catches {
			d.appendStmtBlock(chain, flags, c.Body, src, depth)
		}

		if s.Finally != nil {
			d.appendStmtBlock(chain, flags, s.Finally, src, depth)
		}

	case *pwshsyntax.TrapStmt:
		chain.IsCompound = true
		chain.Opaque = true
		d.appendTrap(chain, flags, s, src, depth)

	case *pwshsyntax.FunctionDef:
		chain.IsCompound = true
		if s.Body != nil {
			sub := d.parseScriptBlock(s.Body, src, depth)
			chain.Pipelines = append(chain.Pipelines, sub.Pipelines...)

			if sub.Opaque {
				chain.Opaque = true
			}
		}

	case *pwshsyntax.DataStmt:
		chain.IsCompound = true
		for _, c := range s.Commands {
			d.appendExprCommands(chain, flags, c, src, depth)
		}

		d.appendStmtBlock(chain, flags, s.Body, src, depth)

	case *pwshsyntax.TypeDef:
		chain.IsCompound = true
		chain.Opaque = true

		if pwshHasUnsafeDotNet(s) {
			flags.hasUnsafeDotNet = true
		}

		for _, m := range s.Members {
			if m.Body != nil {
				sub := d.parseScriptBlock(m.Body, src, depth)
				chain.Pipelines = append(chain.Pipelines, sub.Pipelines...)

				if sub.Opaque {
					chain.Opaque = true
				}
			}
		}

	case *pwshsyntax.FlowControlStmt:
		if isPwshSimpleExitStmt(s) {
			return
		}

		d.appendExprCommands(chain, flags, s.Label, src, depth)
		d.appendStmt(chain, flags, s.Pipeline, src, depth)
	}
}

func (d pwshDialect) parsePipelineChain(
	pc *pwshsyntax.PipelineChain,
	flags *pwshBlockFlags,
	src string,
	depth int,
) CommandChain {
	var left CommandChain

	switch l := pc.Left.(type) {
	case *pwshsyntax.PipelineChain:
		left = d.parsePipelineChain(l, flags, src, depth)
	case *pwshsyntax.Pipeline:
		pl := d.parsePipeline(l, flags, src, depth)
		if len(pl.Commands) > 0 {
			left.Pipelines = []Pipeline{pl}
		}

		left.Opaque = pl.hasOpaque()
	}

	rightPl := d.parsePipeline(pc.Right, flags, src, depth)

	op := "||"
	if pc.Op == pwshsyntax.AndStmt {
		op = "&&"
	}

	if len(left.Pipelines) == 0 && len(rightPl.Commands) == 0 {
		return left
	}

	if len(left.Pipelines) == 0 {
		left.Pipelines = []Pipeline{rightPl}
		left.Opaque = left.Opaque || rightPl.hasOpaque()

		if pc.Background && len(left.Pipelines) > 0 {
			left.Pipelines[len(left.Pipelines)-1].Operator = "&"
		}

		return left
	}

	if len(rightPl.Commands) > 0 {
		rightPl.Commands[0].precedingOperator = op
		last := len(left.Pipelines) - 1
		left.Pipelines[last].Commands = append(left.Pipelines[last].Commands, rightPl.Commands...)

		if rightPl.Operator != "" {
			left.Pipelines[last].Operator = rightPl.Operator
		} else {
			left.Pipelines[last].Operator = op
		}
	}

	if pc.Background && len(left.Pipelines) > 0 {
		left.Pipelines[len(left.Pipelines)-1].Operator = "&"
	}

	left.Opaque = left.Opaque || rightPl.hasOpaque()

	return left
}

func (d pwshDialect) parsePipeline(
	p *pwshsyntax.Pipeline,
	flags *pwshBlockFlags,
	src string,
	depth int,
) Pipeline {
	if p == nil {
		return Pipeline{}
	}

	var pl Pipeline

	prevOp := ""

	for i, elem := range p.Elements {
		hasNext := i < len(p.Elements)-1

		switch e := elem.(type) {
		case *pwshsyntax.Command:
			pcmd := d.parseCommand(e, src, depth)
			pcmd.precedingOperator = prevOp
			pl.Commands = append(pl.Commands, pcmd)

		case *pwshsyntax.CommandExpr:
			pcmd, emit := d.parseCommandExpr(e, flags, src, depth)
			if emit {
				pcmd.precedingOperator = prevOp
				pl.Commands = append(pl.Commands, pcmd)
			}
		}

		if hasNext {
			pl.Operator = "|"
			prevOp = "|"
		}
	}

	if p.Background {
		pl.Operator = "&"
	}

	return pl
}

func (p Pipeline) hasOpaque() bool {
	for _, cmd := range p.Commands {
		if cmd.opaque || cmd.forceUnsafe {
			return true
		}
	}

	return false
}

func (d pwshDialect) parseCommandExpr(
	ce *pwshsyntax.CommandExpr,
	flags *pwshBlockFlags,
	src string,
	depth int,
) (ParsedCommand, bool) {
	if ce == nil {
		return ParsedCommand{}, false
	}

	unsafeDotNet := pwshHasUnsafeDotNet(ce)
	if unsafeDotNet {
		flags.hasUnsafeDotNet = true
	}

	substCmds, hasSubst, substCompound := d.extractSubstFromNode(ce.Expr, src, depth)
	if hasSubst {
		flags.hasSubExpr = true
	}

	if len(ce.Redirections) == 0 {
		if len(substCmds) == 0 {
			if pwshNodeHasSubExpr(ce.Expr) {
				flags.hasSubExpr = true
			}

			return ParsedCommand{}, false
		}

		// Bare parenthesized/subexpression command expression without redirections.
		if len(substCmds) == 1 && !unsafeDotNet && !substCompound {
			return substCmds[0], true
		}

		return ParsedCommand{
			Raw:           pwshNodeRaw(src, ce),
			HasCmdSubst:   true,
			SubstCommands: substCmds,
			forceUnsafe:   unsafeDotNet,
			opaque:        unsafeDotNet || substCompound,
		}, true
	}

	redirs := lowerPwshRedirections(ce.Redirections, src)
	redirSubst, redirHasSubst, _ := d.extractSubstFromRedirections(ce.Redirections, src, depth)
	substCmds = append(substCmds, redirSubst...)

	if redirHasSubst {
		hasSubst = true
	}

	unsafe := unsafeDotNet || pwshRedirectionsUnsafe(ce.Redirections)

	return ParsedCommand{
		Raw:           pwshNodeRaw(src, ce),
		Redirects:     redirs,
		HasCmdSubst:   hasSubst,
		SubstCommands: substCmds,
		forceUnsafe:   unsafe,
		opaque:        true,
	}, true
}

func (d pwshDialect) appendExprCommands(
	chain *CommandChain,
	flags *pwshBlockFlags,
	expr pwshsyntax.Expr,
	src string,
	depth int,
) {
	if expr == nil {
		return
	}

	if pwshHasUnsafeDotNet(expr) {
		flags.hasUnsafeDotNet = true
	}

	substCmds, hasSubst, isComp := d.extractSubstFromNode(expr, src, depth)
	if hasSubst {
		flags.hasSubExpr = true
	}

	if isComp {
		chain.IsCompound = true
	}

	if len(substCmds) > 0 {
		chain.Pipelines = append(chain.Pipelines, Pipeline{Commands: substCmds})
	}
}

func (d pwshDialect) parseCommand(cmd *pwshsyntax.Command, src string, depth int) ParsedCommand {
	raw := pwshNodeRaw(src, cmd)
	redirs := lowerPwshRedirections(cmd.Redirections, src)

	unsafeDotNet := pwshHasUnsafeDotNet(cmd)
	redirUnsafe := pwshRedirectionsUnsafe(cmd.Redirections)

	substCmds, hasSubst, _ := d.extractSubstFromRedirections(cmd.Redirections, src, depth)

	cmdName, hasStaticName := cmd.StaticName()

	var argElems []pwshsyntax.CommandElement
	if len(cmd.Elements) > 0 {
		if hasStaticName {
			argElems = cmd.Elements[1:]
		} else {
			argElems = cmd.Elements
		}
	}

	for _, el := range argElems {
		sc, hs, _ := d.extractSubstFromNode(el, src, depth)
		if hs {
			hasSubst = true
		}

		substCmds = append(substCmds, sc...)
	}

	// Dynamic command name, variable splatting, or stop-parsing (--%) all fail closed.
	if !hasStaticName || cmd.HasSplat() || cmd.HasStopParsing() {
		var argTokens []pwshArgToken
		if hasStaticName {
			argTokens = pwshElementsToTokens(argElems, src)
		} else if len(cmd.Elements) > 1 {
			argTokens = pwshElementsToTokens(cmd.Elements[1:], src)
		}

		args, argsDyn, argsGlob, argsArrCont := lowerPowerShellArgArrays(argTokens, false)

		return ParsedCommand{
			Executable:        cmdName,
			DisplayExecutable: cmdName,
			Args:              args,
			ArgsIsDynamic:     argsDyn,
			ArgsUnquotedGlob:  argsGlob,
			argsIsArrayCont:   argsArrCont,
			Redirects:         redirs,
			HasCmdSubst:       hasSubst,
			SubstCommands:     substCmds,
			execIsDynamic:     true,
			forceUnsafe:       true,
			opaque:            true,
			Raw:               raw,
		}
	}

	// Dot-sourcing a script (e.g. ". .\env.ps1") executes arbitrary script code.
	if cmd.IsDotSourced() {
		return ParsedCommand{
			Executable:        ".",
			DisplayExecutable: ".",
			Args:              []string{cmdName},
			ArgsIsDynamic:     []bool{false},
			ArgsUnquotedGlob:  []bool{strings.ContainsAny(cmdName, "*?[")},
			Redirects:         redirs,
			HasCmdSubst:       hasSubst,
			SubstCommands:     substCmds,
			forceUnsafe:       unsafeDotNet || redirUnsafe,
			opaque:            true,
			Raw:               raw,
		}
	}

	argTokens := pwshElementsToTokens(argElems, src)
	normExec, displayExec, isCmdlet := normalizePowerShellExecutable(cmdName)

	// Location cmdlets normalize into cd / pushd / popd so classifier.go tracks
	// virtual CWD and ExtractScriptPaths tracks chain CWD uniformly.
	if locExec, ok := pwshLocationCmdlets[normExec]; ok {
		args, argsDyn := lowerLocationArgs(locExec, argTokens)
		unsafeLoc := pwshTokensHaveUnsafeProviderOrEnv(cmdName, argTokens, false) ||
			unsafeDotNet ||
			redirUnsafe

		return ParsedCommand{
			Executable:        locExec,
			DisplayExecutable: displayExec,
			Args:              args,
			ArgsIsDynamic:     argsDyn,
			Redirects:         redirs,
			HasCmdSubst:       hasSubst,
			SubstCommands:     substCmds,
			forceUnsafe:       unsafeLoc,
			opaque:            unsafeLoc,
			Raw:               raw,
		}
	}

	// Remove-Item Env:GOOS, Env:GOARCH ... is PowerShell's process-local unset.
	if normExec == "remove-item" {
		if envNames, ok := extractSafeEnvRemovals(argTokens); ok {
			unsafeUnset := unsafeDotNet || redirUnsafe

			return ParsedCommand{
				Executable:        "unset",
				DisplayExecutable: displayExec,
				Args:              envNames,
				ArgsIsDynamic:     make([]bool, len(envNames)),
				Redirects:         redirs,
				HasCmdSubst:       hasSubst,
				SubstCommands:     substCmds,
				forceUnsafe:       unsafeUnset,
				opaque:            unsafeUnset,
				Raw:               raw,
			}
		}
	}

	args, argsDyn, argsGlob, argsArrCont := lowerPowerShellArgArrays(argTokens, isCmdlet)

	forceUnsafe := unsafeDotNet ||
		pwshTokensHaveUnsafeProviderOrEnv(cmdName, argTokens, pwshEnvMutatingCmdlets[normExec]) ||
		redirUnsafe

	opaque := forceUnsafe || normExec == "invoke-expression" || normExec == "invoke-command"

	pcmd := ParsedCommand{
		Executable:        normExec,
		DisplayExecutable: displayExec,
		Args:              args,
		ArgsIsDynamic:     argsDyn,
		ArgsUnquotedGlob:  argsGlob,
		argsIsArrayCont:   argsArrCont,
		Redirects:         redirs,
		HasCmdSubst:       hasSubst,
		SubstCommands:     substCmds,
		forceUnsafe:       forceUnsafe,
		opaque:            opaque,
		Raw:               raw,
	}

	if normExec == "pwsh" || normExec == "powershell" {
		d.lowerNestedPowerShell(&pcmd, argTokens, depth)
	} else if normExec == "cmd" {
		for i, tok := range argTokens {
			if tok.isDynamic || (i < len(argsDyn) && argsDyn[i]) {
				pcmd.forceUnsafe = true
				pcmd.opaque = true

				break
			}

			low := strings.ToLower(tok.value)
			if low == "/c" || low == "/k" || low == "-c" || low == "-k" {
				pcmd.forceUnsafe = true
				pcmd.opaque = true

				break
			}
		}
	}

	return pcmd
}

func (d pwshDialect) lowerNestedPowerShell(pcmd *ParsedCommand, argTokens []pwshArgToken, depth int) {
	pcmd.opaque = true

	for i := range argTokens {
		tok := argTokens[i]
		if !tok.isParameter && !strings.HasPrefix(tok.value, "-") && !strings.HasPrefix(tok.value, "/") {
			continue
		}

		if isPwshEncodedCommandParam(tok.value) {
			pcmd.forceUnsafe = true
			return
		}

		if isPwshCommandParam(tok.value) {
			if i+1 >= len(argTokens) || !argTokens[i+1].isLiteral || depth >= maxPowerShellNestedDepth {
				pcmd.forceUnsafe = true
				return
			}

			subChain, err := d.parseChain(argTokens[i+1].value, depth+1)
			if err != nil {
				pcmd.forceUnsafe = true
				return
			}

			if len(subChain.Pipelines) > 0 && len(subChain.Pipelines[0].Commands) > 0 {
				cp := subChain.Pipelines[0].Commands[0]
				pcmd.SubCommand = &cp
			}

			if countChainCommands(subChain) > 1 || subChain.IsCompound {
				pcmd.SubChain = &subChain
			}

			return
		}
	}
}

func (d pwshDialect) extractSubstFromNode(
	node pwshsyntax.Node,
	src string,
	depth int,
) ([]ParsedCommand, bool, bool) {
	if node == nil {
		return nil, false, false
	}

	var cmds []ParsedCommand
	var hasSubst bool
	var isCompound bool

	pwshsyntax.Walk(node, func(n pwshsyntax.Node) bool {
		if n == nil {
			return false
		}

		switch sub := n.(type) {
		case *pwshsyntax.SubExpr:
			hasSubst = true

			var subChain CommandChain
			var subFlags pwshBlockFlags

			d.appendStmts(&subChain, &subFlags, sub.Stmts, src, depth)
			if subChain.IsCompound {
				isCompound = true
			}

			for _, p := range subChain.Pipelines {
				cmds = append(cmds, p.Commands...)
			}

			return false

		case *pwshsyntax.ArrayExpr:
			var subChain CommandChain
			var subFlags pwshBlockFlags

			d.appendStmts(&subChain, &subFlags, sub.Stmts, src, depth)
			if subChain.IsCompound {
				isCompound = true
			}

			if len(subChain.Pipelines) > 0 || subFlags.hasUnsafeDotNet || subFlags.hasUnsafeEnv {
				hasSubst = true

				for _, p := range subChain.Pipelines {
					cmds = append(cmds, p.Commands...)
				}
			}

			return false

		case *pwshsyntax.ParenExpr:
			var subChain CommandChain
			var subFlags pwshBlockFlags

			d.appendStmt(&subChain, &subFlags, sub.Pipeline, src, depth)
			if subChain.IsCompound {
				isCompound = true
			}

			if len(subChain.Pipelines) > 0 || subFlags.hasUnsafeDotNet || subFlags.hasUnsafeEnv {
				hasSubst = true

				for _, p := range subChain.Pipelines {
					cmds = append(cmds, p.Commands...)
				}
			}

			return false

		case *pwshsyntax.ScriptBlockExpr:
			if sub.Block != nil {
				subChain := d.parseScriptBlock(sub.Block, src, depth)
				if len(subChain.Pipelines) > 0 {
					hasSubst = true

					if subChain.IsCompound {
						isCompound = true
					}

					for _, p := range subChain.Pipelines {
						cmds = append(cmds, p.Commands...)
					}
				}
			}

			return false
		}

		return true
	})

	return cmds, hasSubst, isCompound
}

func (d pwshDialect) extractSubstFromRedirections(
	redirs []*pwshsyntax.Redirection,
	src string,
	depth int,
) ([]ParsedCommand, bool, bool) {
	var cmds []ParsedCommand
	var hasSubst bool
	var isCompound bool

	for _, r := range redirs {
		if r == nil || r.Target == nil {
			continue
		}

		sc, hs, ic := d.extractSubstFromNode(r.Target, src, depth)
		cmds = append(cmds, sc...)

		if hs {
			hasSubst = true
		}

		if ic {
			isCompound = true
		}
	}

	return cmds, hasSubst, isCompound
}

func pwshElementsToTokens(elems []pwshsyntax.CommandElement, src string) []pwshArgToken {
	out := make([]pwshArgToken, 0, len(elems))
	for _, el := range elems {
		appendPwshElementTokens(&out, el, src)
	}

	return out
}

func appendPwshElementTokens(out *[]pwshArgToken, el pwshsyntax.CommandElement, src string) {
	if el == nil {
		return
	}

	switch e := el.(type) {
	case *pwshsyntax.CommandParameter:
		val := "-" + e.Name
		text := e.Raw

		if e.Name == "-" {
			val = "--"
		} else if e.Arg != nil {
			text = val
		}

		*out = append(*out, pwshArgToken{
			text:        text,
			value:       val,
			isLiteral:   true,
			isParameter: true,
		})

		if e.Arg != nil {
			appendPwshElementTokens(out, e.Arg, src)
		}

	case *pwshsyntax.ArrayLiteral:
		startIdx := len(*out)
		for _, item := range e.Elements {
			appendPwshElementTokens(out, item, src)
		}

		for k := startIdx + 1; k < len(*out); k++ {
			(*out)[k].isArrayCont = true
		}

	case *pwshsyntax.BareWord:
		*out = append(*out, pwshArgToken{
			text:         e.Raw,
			value:        e.Value,
			isLiteral:    true,
			unquotedGlob: strings.ContainsAny(e.Value, "*?["),
		})

	case *pwshsyntax.StringLit:
		*out = append(*out, pwshArgToken{
			text:      e.Raw,
			value:     e.Value,
			isLiteral: true,
		})

	case *pwshsyntax.NumberLit:
		*out = append(*out, pwshArgToken{
			text:      e.Raw,
			value:     e.Raw,
			isLiteral: true,
		})

	case *pwshsyntax.ExpandableString:
		if val, ok := pwshsyntax.StaticValue(e); ok {
			*out = append(*out, pwshArgToken{
				text:      e.Raw,
				value:     val,
				isLiteral: true,
			})

			return
		}

		*out = append(*out, pwshArgToken{
			text:      e.Raw,
			isDynamic: true,
		})

	case *pwshsyntax.CompoundWord:
		raw := pwshNodeRaw(src, e)
		if val, ok := pwshsyntax.StaticValue(e); ok {
			*out = append(*out, pwshArgToken{
				text:         raw,
				value:        val,
				isLiteral:    true,
				unquotedGlob: pwshCompoundHasUnquotedGlob(e),
			})

			return
		}

		*out = append(*out, pwshArgToken{
			text:      raw,
			isDynamic: true,
		})

	case *pwshsyntax.VariableExpr:
		*out = append(*out, pwshArgToken{
			text:       e.Raw,
			isVariable: true,
			isSplat:    e.Splat,
			isDynamic:  true,
		})

	default:
		*out = append(*out, pwshArgToken{
			text:      pwshNodeRaw(src, el),
			isDynamic: true,
		})
	}
}

func pwshCompoundHasUnquotedGlob(cw *pwshsyntax.CompoundWord) bool {
	for _, part := range cw.Parts {
		if bw, ok := part.(*pwshsyntax.BareWord); ok && strings.ContainsAny(bw.Value, "*?[") {
			return true
		}
	}

	return false
}

func pwshNodeRaw(src string, n pwshsyntax.Node) string {
	if n == nil {
		return ""
	}

	start := n.Pos()
	end := n.End()

	if !start.IsValid() || !end.IsValid() {
		return ""
	}

	sOff := int(start.Offset)
	eOff := int(end.Offset)

	if sOff < 0 || eOff < sOff || eOff > len(src) {
		return ""
	}

	return src[sOff:eOff]
}

func pwshHasUnsafeDotNet(root pwshsyntax.Node) bool {
	if root == nil {
		return false
	}

	assignLHS := make(map[pwshsyntax.Node]bool)

	pwshsyntax.Walk(root, func(n pwshsyntax.Node) bool {
		if assign, ok := n.(*pwshsyntax.AssignmentStmt); ok && assign.Left != nil {
			assignLHS[assign.Left] = true
		}

		return true
	})

	unsafe := false

	pwshsyntax.Walk(root, func(n pwshsyntax.Node) bool {
		if unsafe || n == nil {
			return false
		}

		switch node := n.(type) {
		case *pwshsyntax.InvokeMemberExpr:
			if !pwshIsSafeInstanceMethod(node) {
				unsafe = true
				return false
			}
		case *pwshsyntax.MemberExpr:
			if node.IsStatic() && !pwshIsSafeStaticProperty(node, assignLHS) {
				unsafe = true
				return false
			}
		}

		return true
	})

	return unsafe
}

func pwshIsSafeInstanceMethod(m *pwshsyntax.InvokeMemberExpr) bool {
	if m.IsStatic() || m.IsNullConditional() || len(m.TypeArgs) > 0 {
		return false
	}

	name, ok := m.StaticMemberName()
	if !ok {
		return false
	}

	return pwshSafeInstanceMethods[strings.ToLower(name)]
}

func pwshIsSafeStaticProperty(m *pwshsyntax.MemberExpr, assignLHS map[pwshsyntax.Node]bool) bool {
	if !m.IsStatic() || assignLHS[m] {
		return false
	}

	typ, ok1 := m.StaticTargetType()
	mem, ok2 := m.StaticMemberName()

	if !ok1 || !ok2 {
		return false
	}

	return pwshSafeStaticProps[strings.ToLower(typ+"::"+mem)]
}

func pwshEnvWrites(left pwshsyntax.Expr) []string {
	if left == nil {
		return nil
	}

	var names []string

	pwshsyntax.Walk(left, func(n pwshsyntax.Node) bool {
		if v, ok := n.(*pwshsyntax.VariableExpr); ok && strings.EqualFold(v.Scope, "env") {
			names = append(names, v.Name)
		}

		return true
	})

	return names
}

func pwshEnvWritesUnsafe(names []string) bool {
	for _, name := range names {
		if !pwshSafeEnvVars[strings.ToUpper(strings.TrimSpace(name))] {
			return true
		}
	}

	return false
}

func pwshEnvWritesTaintTmpDir(names []string) bool {
	for _, name := range names {
		switch strings.ToUpper(strings.TrimSpace(name)) {
		case "TMPDIR", "TEMP", "TMP":
			return true
		}
	}

	return false
}

func pwshNodeHasSubExpr(root pwshsyntax.Node) bool {
	if root == nil {
		return false
	}

	found := false

	pwshsyntax.Walk(root, func(n pwshsyntax.Node) bool {
		if found {
			return false
		}

		if _, ok := n.(*pwshsyntax.SubExpr); ok {
			found = true
			return false
		}

		return true
	})

	return found
}

func isPwshLastExitCodeVar(expr pwshsyntax.Expr) bool {
	v, ok := expr.(*pwshsyntax.VariableExpr)
	if !ok {
		return false
	}

	return !v.Splat && v.Scope == "" && strings.EqualFold(v.Name, "LASTEXITCODE")
}

func isPwshSimpleExitStmt(stmt pwshsyntax.Stmt) bool {
	fc, ok := stmt.(*pwshsyntax.FlowControlStmt)
	if !ok || fc.Kind != pwshsyntax.FlowExit {
		return false
	}

	if fc.Pipeline == nil {
		return true
	}

	pl, ok := fc.Pipeline.(*pwshsyntax.Pipeline)
	if !ok || pl.Background || len(pl.Elements) != 1 {
		return false
	}

	ce, ok := pl.Elements[0].(*pwshsyntax.CommandExpr)
	if !ok || len(ce.Redirections) != 0 {
		return false
	}

	if isPwshLastExitCodeVar(ce.Expr) {
		return true
	}

	_, isNum := ce.Expr.(*pwshsyntax.NumberLit)

	return isNum
}

func isPwshExitCodeGuard(stmt pwshsyntax.Stmt) bool {
	ifStmt, ok := stmt.(*pwshsyntax.IfStmt)
	if !ok || len(ifStmt.Clauses) != 1 || ifStmt.Else != nil {
		return false
	}

	cl := ifStmt.Clauses[0]
	if cl == nil || cl.Body == nil {
		return false
	}

	condPipe, ok := cl.Cond.(*pwshsyntax.Pipeline)
	if !ok || condPipe.Background || len(condPipe.Elements) != 1 {
		return false
	}

	condElem, ok := condPipe.Elements[0].(*pwshsyntax.CommandExpr)
	if !ok || len(condElem.Redirections) != 0 {
		return false
	}

	bin, ok := condElem.Expr.(*pwshsyntax.BinaryExpr)
	if !ok {
		return false
	}

	switch bin.Op {
	case pwshsyntax.Ne, pwshsyntax.INe, pwshsyntax.Gt, pwshsyntax.IGt:
	default:
		return false
	}

	if !isPwshLastExitCodeVar(bin.X) {
		return false
	}

	num, ok := bin.Y.(*pwshsyntax.NumberLit)
	if !ok || num.Raw != "0" {
		return false
	}

	if len(cl.Body.Traps) > 0 || len(cl.Body.Stmts) != 1 {
		return false
	}

	return isPwshSimpleExitStmt(cl.Body.Stmts[0])
}

func lowerLocationArgs(locExec string, argTokens []pwshArgToken) ([]string, []bool) {
	if locExec == "popd" {
		return nil, nil
	}

	var pos []pwshArgToken

	for i := 0; i < len(argTokens); i++ {
		tok := argTokens[i]
		if tok.isParameter {
			pname := strings.ToLower(strings.TrimPrefix(tok.value, "-"))
			if isPwshParamPrefix(pname, "path", "p", "pa", "pat") ||
				isPwshParamPrefix(pname, "literalpath", "lp", "lit") {
				if i+1 < len(argTokens) && !argTokens[i+1].isParameter {
					i++
					pos = append(pos, argTokens[i])
				}
			}

			continue
		}

		pos = append(pos, tok)
	}

	if len(pos) == 0 {
		// In PowerShell, Set-Location with no args is a no-op (does not jump to ~).
		return []string{"."}, []bool{false}
	}

	args := make([]string, len(pos))
	argsDyn := make([]bool, len(pos))

	for i, tok := range pos {
		if tok.isDynamic {
			args[i] = tok.text
			argsDyn[i] = true
		} else {
			args[i] = tok.value
		}
	}

	return args, argsDyn
}

func lowerPowerShellArgArrays(
	argTokens []pwshArgToken,
	canonicalizeParams bool,
) ([]string, []bool, []bool, []bool) {
	args := make([]string, len(argTokens))
	argsDyn := make([]bool, len(argTokens))
	argsGlob := make([]bool, len(argTokens))
	argsArrCont := make([]bool, len(argTokens))

	for i, tok := range argTokens {
		argsArrCont[i] = tok.isArrayCont

		if tok.isDynamic {
			args[i] = tok.text
			argsDyn[i] = true

			continue
		}

		val := tok.value
		if canonicalizeParams && tok.isParameter {
			val = canonicalizePowerShellParam(val)
		}

		args[i] = val
		argsGlob[i] = tok.unquotedGlob
	}

	return args, argsDyn, argsGlob, argsArrCont
}

func lowerPwshRedirections(redirs []*pwshsyntax.Redirection, src string) []Redirect {
	out := make([]Redirect, 0, len(redirs))

	for _, r := range redirs {
		if r == nil {
			continue
		}

		if r.IsMerge() {
			out = append(out, Redirect{
				Op:     ">&",
				Fd:     pwshRedirStreamFD(r.Stream),
				Target: fmt.Sprintf("%d", pwshRedirStreamFD(r.MergeTarget)),
			})

			continue
		}

		op := ">"
		if r.Append {
			op = ">>"
		}

		if r.Stream == pwshsyntax.RedirAll {
			op = "&>"
			if r.Append {
				op = "&>>"
			}
		}

		target, isDyn := pwshRedirectionTarget(r, src)
		if !isDyn && isPowerShellNullTarget(target) {
			target = "/dev/null"
		}

		out = append(out, Redirect{
			Op:        op,
			Fd:        pwshRedirStreamFD(r.Stream),
			Target:    target,
			IsDynamic: isDyn,
		})
	}

	return out
}

func pwshRedirectionTarget(r *pwshsyntax.Redirection, src string) (target string, isDynamic bool) {
	if lit, ok := r.StaticTarget(); ok {
		return lit, false
	}

	if v, ok := r.Target.(*pwshsyntax.VariableExpr); ok && !v.Splat && v.Scope == "" && strings.EqualFold(v.Name, "null") {
		return "$null", false
	}

	return pwshNodeRaw(src, r.Target), true
}

func pwshRedirStreamFD(stream pwshsyntax.RedirStream) int {
	if stream == pwshsyntax.RedirError {
		return 2
	}

	return 1
}

func pwshRedirectionsUnsafe(redirs []*pwshsyntax.Redirection) bool {
	for _, r := range redirs {
		if r == nil || r.IsMerge() {
			continue
		}

		lit, ok := r.StaticTarget()
		if !ok {
			continue
		}

		if isPowerShellNonFSProvider(lit) || isPowerShellEnvProvider(lit) {
			return true
		}
	}

	return false
}

func normalizePowerShellExecutable(raw string) (normExec, displayExec string, isCmdlet bool) {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)

	for _, mod := range pwshModulePrefixes {
		if after, ok := strings.CutPrefix(lower, mod); ok && after != "" {
			if canonical, ok := pwshAliases[after]; ok {
				return canonical, trimmed[len(mod):], true
			}

			return after, trimmed[len(mod):], true
		}
	}

	if strings.ContainsAny(trimmed, `/\`) {
		slash := strings.ReplaceAll(trimmed, `\`, "/")
		base := strings.ToLower(path.Base(slash))
		baseNoExt := stripWindowsBinaryExt(base)

		if baseNoExt == "pwsh" || baseNoExt == "powershell" || baseNoExt == "cmd" {
			return baseNoExt, trimmed, false
		}

		return trimmed, trimmed, false
	}

	hasExe := strings.HasSuffix(lower, ".exe") ||
		strings.HasSuffix(lower, ".cmd") ||
		strings.HasSuffix(lower, ".bat")
	baseNoExt := stripWindowsBinaryExt(lower)

	if !hasExe {
		if canonical, ok := pwshAliases[baseNoExt]; ok {
			return canonical, trimmed, true
		}

		if strings.Contains(baseNoExt, "-") {
			return baseNoExt, trimmed, true
		}
	}

	return baseNoExt, trimmed, false
}

func stripWindowsBinaryExt(lower string) string {
	for _, ext := range []string{".exe", ".cmd", ".bat"} {
		if trimmed, ok := strings.CutSuffix(lower, ext); ok {
			return trimmed
		}
	}

	return lower
}

func canonicalizePowerShellParam(raw string) string {
	if !strings.HasPrefix(raw, "-") {
		return raw
	}

	pname := strings.ToLower(strings.TrimPrefix(raw, "-"))

	switch {
	case isPwshParamPrefix(pname, "literalpath", "lp", "lit"):
		return "-LiteralPath"
	case pname == "p" || pname == "pa" || pname == "path":
		return "-Path"
	case isPwshParamPrefix(pname, "filepath", "fp"):
		return "-FilePath"
	case isPwshParamPrefix(pname, "destination", "des", "dest"):
		return "-Destination"
	case isPwshParamPrefix(pname, "outfile", "outf", "ou"):
		return "-OutFile"
	case isPwshParamPrefix(pname, "pattern", "patt"):
		return "-Pattern"
	default:
		return raw
	}
}

func pwshTokensHaveUnsafeProviderOrEnv(cmdName string, tokens []pwshArgToken, checkEnv bool) bool {
	if isPowerShellNonFSProvider(cmdName) || (checkEnv && isPowerShellEnvProvider(cmdName)) {
		return true
	}

	for _, tok := range tokens {
		val := tok.value
		if val == "" {
			val = tok.text
		}

		if isPowerShellNonFSProvider(val) || (checkEnv && isPowerShellEnvProvider(val)) {
			return true
		}
	}

	return false
}

func isPowerShellNullTarget(target string) bool {
	return strings.EqualFold(target, "$null") ||
		strings.EqualFold(target, "nul") ||
		target == "/dev/null"
}

func isPowerShellNonFSProvider(s string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(s))
	if trimmed == "" {
		return false
	}

	for _, prefix := range pwshNonFSProviders {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}

	if !strings.Contains(trimmed, "://") {
		if before, _, hasColon := strings.Cut(trimmed, "::"); hasColon && before != "" {
			if strings.HasPrefix(before, "microsoft.powershell.") && !strings.HasSuffix(before, "\\filesystem") {
				return true
			}

			switch before {
			case "registry", "certificate", "environment", "wsman", "variable", "function", "alias":
				return true
			}
		}
	}

	return false
}

func isPowerShellEnvProvider(s string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(trimmed, "env:")
}

func extractSafeEnvRemovals(argTokens []pwshArgToken) ([]string, bool) {
	if len(argTokens) == 0 {
		return nil, false
	}

	var names []string

	for i := 0; i < len(argTokens); i++ {
		tok := argTokens[i]
		if tok.isParameter {
			pname := strings.ToLower(strings.TrimPrefix(tok.value, "-"))
			switch {
			case isPwshParamPrefix(pname, "path", "p", "pa", "pat"),
				isPwshParamPrefix(pname, "literalpath", "lp", "lit"):
				continue
			case pname == "erroraction" || pname == "ea" || pname == "warningaction" || pname == "wa":
				if i+1 < len(argTokens) && !argTokens[i+1].isParameter {
					i++
				}

				continue
			case pname == "force" || pname == "whatif" || pname == "confirm":
				continue
			default:
				return nil, false
			}
		}

		if tok.isDynamic || !tok.isLiteral || tok.unquotedGlob {
			return nil, false
		}

		val := strings.TrimSpace(tok.value)
		if !isPowerShellEnvProvider(val) {
			return nil, false
		}

		varName := strings.TrimSpace(val[len("env:"):])
		if varName == "" || strings.ContainsAny(varName, `*?[]/\`) {
			return nil, false
		}

		if !pwshSafeEnvVars[strings.ToUpper(varName)] {
			return nil, false
		}

		names = append(names, varName)
	}

	if len(names) == 0 {
		return nil, false
	}

	return names, true
}

func isPwshEncodedCommandParam(raw string) bool {
	lower := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(raw, "-"), "/"))
	if lower == "ec" {
		return true
	}

	return isPowerShellAbbrev(lower, "encodedcommand")
}

func isPwshCommandParam(raw string) bool {
	lower := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(raw, "-"), "/"))
	return isPowerShellAbbrev(lower, "command")
}

func isPowerShellAbbrev(abbr, full string) bool {
	return len(abbr) >= 1 && strings.HasPrefix(full, abbr)
}

func isPwshParamPrefix(pname, full string, shortcuts ...string) bool {
	if pname == full || slices.Contains(shortcuts, pname) {
		return true
	}

	return len(pname) >= 2 && strings.HasPrefix(full, pname)
}
