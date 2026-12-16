package shellguard

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/core/pwsh"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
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

func (g *Guard) parseChain(commandStr string) (CommandChain, error) {
	if g.shellFlavor == shell.ShellFlavorPowerShell {
		return g.parsePowerShellChain(commandStr, 0)
	}

	return Parse(commandStr)
}

func (g *Guard) parsePowerShellChain(commandStr string, depth int) (CommandChain, error) {
	if g.pwshParser == nil {
		return CommandChain{}, pwsh.ErrUnavailable
	}

	script, err := g.pwshParser.Parse(context.Background(), commandStr)
	if err != nil {
		return CommandChain{}, err
	}

	if script == nil {
		return CommandChain{}, pwsh.ErrUnavailable
	}

	if script.ParseErrors > 0 {
		return CommandChain{}, fmt.Errorf("parse powershell syntax: %d error(s)", script.ParseErrors)
	}

	return g.lowerPowerShellScript(script, commandStr, depth)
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

func scriptHasUnsafeEnvWrite(script *pwsh.Script) bool {
	if !script.HasEnvWrite {
		return false
	}

	if len(script.EnvWrites) == 0 {
		return true
	}

	for _, name := range script.EnvWrites {
		if !pwshSafeEnvVars[strings.ToUpper(strings.TrimSpace(name))] {
			return true
		}
	}

	return false
}

func scriptTaintsTmpDir(script *pwsh.Script) bool {
	for _, name := range script.EnvWrites {
		switch strings.ToUpper(strings.TrimSpace(name)) {
		case "TMPDIR", "TEMP", "TMP":
			return true
		}
	}

	return false
}

func (g *Guard) lowerPowerShellScript(
	script *pwsh.Script,
	rawScript string,
	depth int,
) (CommandChain, error) {
	unsafeEnvWrite := scriptHasUnsafeEnvWrite(script)
	taintsTmp := scriptTaintsTmpDir(script)

	hasDisallowedControlFlow := script.HasControlFlow && !script.ControlFlowIsExitGuardOnly
	excludeBlocked := hasDisallowedControlFlow ||
		script.HasNonCommandStmt ||
		script.HasAssignment ||
		script.HasEnvWrite ||
		script.HasSubExpression ||
		script.HasDotNetCall ||
		script.HasDynamicCall ||
		script.HasScriptBlockExec

	chain := CommandChain{
		IsCompound: script.HasControlFlow || script.HasScriptBlockExec,
		Opaque: script.HasDotNetCall ||
			script.HasDynamicCall ||
			script.HasScriptBlockExec ||
			unsafeEnvWrite,
		excludeBlocked: excludeBlocked,
	}

	scriptUnsafe := script.HasDotNetCall ||
		script.HasDynamicCall ||
		script.HasScriptBlockExec ||
		unsafeEnvWrite

	if len(script.Commands) == 0 {
		if scriptUnsafe || script.HasSubExpression || script.HasAssignment {
			pcmd := ParsedCommand{
				Raw:          rawScript,
				HasCmdSubst:  script.HasSubExpression,
				forceUnsafe:  scriptUnsafe,
				opaque:       scriptUnsafe || script.HasSubExpression || script.HasAssignment,
				taintsTmpDir: taintsTmp,
			}
			if unsafeEnvWrite {
				pcmd.Redirects = []Redirect{{Op: ">", Fd: 1, Target: "env:", IsDynamic: false}}
			}

			if scriptUnsafe || script.HasAssignment {
				pcmd.execIsDynamic = true
			}

			chain.Pipelines = []Pipeline{{Commands: []ParsedCommand{pcmd}}}
		}

		return chain, nil
	}

	var currentPipeline Pipeline

	prevOp := ""

	for i := range script.Commands {
		psCmd := &script.Commands[i]
		pcmd := g.lowerPowerShellCommand(psCmd, script, unsafeEnvWrite, depth)

		pcmd.precedingOperator = prevOp
		if taintsTmp {
			pcmd.taintsTmpDir = true
		}

		if pcmd.opaque {
			chain.Opaque = true
		}

		currentPipeline.Commands = append(currentPipeline.Commands, pcmd)

		nextOp := psCmd.NextOperator
		if nextOp == "|" || nextOp == "&&" || nextOp == "||" {
			currentPipeline.Operator = nextOp
			prevOp = nextOp

			continue
		}

		chain.Pipelines = append(chain.Pipelines, currentPipeline)
		currentPipeline = Pipeline{}
		prevOp = ""
	}

	if len(currentPipeline.Commands) > 0 {
		chain.Pipelines = append(chain.Pipelines, currentPipeline)
	}

	if len(chain.Pipelines) > 1 {
		chain.IsCompound = true
	}

	return chain, nil
}

func (g *Guard) lowerPowerShellCommand(
	cmd *pwsh.Command,
	script *pwsh.Script,
	unsafeEnvWrite bool,
	depth int,
) ParsedCommand {
	redirs := lowerPowerShellRedirections(cmd.Redirections)

	if cmd.Name == "" && !cmd.HasDynamicName {
		unsafe := script.HasDotNetCall ||
			script.HasDynamicCall ||
			script.HasScriptBlockExec ||
			unsafeEnvWrite

		return ParsedCommand{
			Raw:         cmd.Raw,
			Redirects:   redirs,
			HasCmdSubst: script.HasSubExpression,
			forceUnsafe: unsafe,
			opaque:      true,
		}
	}

	tokens := expandPowerShellElements(cmd.Elements)

	argTokens := tokens
	if len(argTokens) > 0 && !cmd.HasDynamicName {
		argTokens = argTokens[1:]
	}

	if cmd.HasDynamicName || cmd.HasSplatting {
		args, argsDyn, argsGlob, argsArrCont := lowerPowerShellArgArrays(argTokens, false)

		return ParsedCommand{
			Executable:        cmd.Name,
			DisplayExecutable: cmd.Name,
			Args:              args,
			ArgsIsDynamic:     argsDyn,
			ArgsUnquotedGlob:  argsGlob,
			argsIsArrayCont:   argsArrCont,
			Redirects:         redirs,
			execIsDynamic:     true,
			forceUnsafe:       true,
			opaque:            true,
			HasCmdSubst:       script.HasSubExpression,
			Raw:               cmd.Raw,
		}
	}

	// Dot-sourcing a script (e.g. ". .\env.ps1") executes arbitrary script code.
	if cmd.Operator == "." {
		return ParsedCommand{
			Executable:        ".",
			DisplayExecutable: ".",
			Args:              []string{cmd.Name},
			ArgsIsDynamic:     []bool{false},
			ArgsUnquotedGlob:  []bool{strings.ContainsAny(cmd.Name, "*?[")},
			Redirects:         redirs,
			opaque:            true,
			HasCmdSubst:       script.HasSubExpression,
			Raw:               cmd.Raw,
		}
	}

	normExec, displayExec, isCmdlet := normalizePowerShellExecutable(cmd.Name)

	// Location cmdlets normalize into cd / pushd / popd so classifier.go tracks
	// virtual CWD and ExtractScriptPaths tracks chain CWD uniformly.
	if locExec, ok := pwshLocationCmdlets[normExec]; ok {
		args, argsDyn := lowerLocationArgs(locExec, argTokens)
		unsafeLoc := pwshHasUnsafeProviderOrEnv(cmd, false) ||
			script.HasDotNetCall ||
			script.HasDynamicCall ||
			script.HasScriptBlockExec ||
			unsafeEnvWrite

		return ParsedCommand{
			Executable:        locExec,
			DisplayExecutable: displayExec,
			Args:              args,
			ArgsIsDynamic:     argsDyn,
			Redirects:         redirs,
			forceUnsafe:       unsafeLoc,
			opaque:            unsafeLoc,
			HasCmdSubst:       script.HasSubExpression,
			Raw:               cmd.Raw,
		}
	}

	// Remove-Item Env:GOOS, Env:GOARCH ... is PowerShell's process-local unset.
	// Lower pure allowlisted Env: removals into "unset" rather than treating
	// Env:GOOS as a workspace filesystem deletion; unsafe/mixed/wildcard
	// removals remain fail-closed as remove-item (delete/unsafe).
	if normExec == "remove-item" {
		if envNames, ok := extractSafeEnvRemovals(argTokens); ok {
			unsafeUnset := script.HasDotNetCall ||
				script.HasDynamicCall ||
				script.HasScriptBlockExec ||
				unsafeEnvWrite ||
				pwshRedirectionUnsafe(cmd.Redirections)

			return ParsedCommand{
				Executable:        "unset",
				DisplayExecutable: displayExec,
				Args:              envNames,
				ArgsIsDynamic:     make([]bool, len(envNames)),
				Redirects:         redirs,
				forceUnsafe:       unsafeUnset,
				opaque:            unsafeUnset,
				HasCmdSubst:       script.HasSubExpression,
				Raw:               cmd.Raw,
			}
		}
	}

	args, argsDyn, argsGlob, argsArrCont := lowerPowerShellArgArrays(argTokens, isCmdlet)

	forceUnsafe := script.HasDotNetCall ||
		script.HasDynamicCall ||
		script.HasScriptBlockExec ||
		unsafeEnvWrite ||
		pwshHasUnsafeProviderOrEnv(cmd, pwshEnvMutatingCmdlets[normExec]) ||
		pwshRedirectionUnsafe(cmd.Redirections)

	opaque := forceUnsafe || normExec == "invoke-expression" || normExec == "invoke-command"

	pcmd := ParsedCommand{
		Executable:        normExec,
		DisplayExecutable: displayExec,
		Args:              args,
		ArgsIsDynamic:     argsDyn,
		ArgsUnquotedGlob:  argsGlob,
		argsIsArrayCont:   argsArrCont,
		Redirects:         redirs,
		forceUnsafe:       forceUnsafe,
		opaque:            opaque,
		HasCmdSubst:       script.HasSubExpression,
		Raw:               cmd.Raw,
	}

	if normExec == "pwsh" || normExec == "powershell" {
		g.lowerNestedPowerShell(&pcmd, argTokens, depth)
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

func (g *Guard) lowerNestedPowerShell(pcmd *ParsedCommand, argTokens []pwshArgToken, depth int) {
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

			subChain, err := g.parsePowerShellChain(argTokens[i+1].value, depth+1)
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

func lowerPowerShellRedirections(redirs []pwsh.Redirection) []Redirect {
	out := make([]Redirect, 0, len(redirs))

	for _, r := range redirs {
		if r.ToStream != "" {
			out = append(out, Redirect{
				Op:     ">&",
				Fd:     pwshStreamFD(r.Stream),
				Target: fmt.Sprintf("%d", pwshStreamFD(r.ToStream)),
			})

			continue
		}

		op := ">"
		if r.Append {
			op = ">>"
		}

		if strings.EqualFold(r.Stream, "All") {
			op = "&>"
			if r.Append {
				op = "&>>"
			}
		}

		target := r.TargetLiteral
		if r.IsDynamic || target == "" {
			target = r.Target
		}

		if !r.IsDynamic && isPowerShellNullTarget(target) {
			target = "/dev/null"
		}

		out = append(out, Redirect{
			Op:        op,
			Fd:        pwshStreamFD(r.Stream),
			Target:    target,
			IsDynamic: r.IsDynamic,
		})
	}

	return out
}

func pwshStreamFD(stream string) int {
	switch strings.ToLower(strings.TrimSpace(stream)) {
	case "error", "2":
		return 2
	default:
		return 1
	}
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

func expandPowerShellElements(elems []pwsh.Element) []pwshArgToken {
	out := make([]pwshArgToken, 0, len(elems))

	for _, el := range elems {
		if el.IsParameter {
			val := el.Value
			if val == "" {
				val = el.Text
			}

			if before, after, hasColon := strings.Cut(val, ":"); hasColon && after != "" {
				out = append(out, pwshArgToken{
					text:        before,
					value:       before,
					isLiteral:   true,
					isParameter: true,
				})
				out = append(out, pwshArgToken{
					text:         after,
					value:        after,
					isLiteral:    true,
					unquotedGlob: strings.ContainsAny(after, "*?["),
				})

				continue
			}

			out = append(out, pwshArgToken{
				text:        el.Text,
				value:       val,
				isLiteral:   true,
				isParameter: true,
			})

			continue
		}

		unquoted := el.IsLiteral && !strings.HasPrefix(el.Text, "'") && !strings.HasPrefix(el.Text, `"`)
		out = append(out, pwshArgToken{
			text:         el.Text,
			value:        el.Value,
			isLiteral:    el.IsLiteral,
			isVariable:   el.IsVariable,
			isSplat:      el.IsSplat,
			isDynamic:    el.IsDynamic || !el.IsLiteral,
			unquotedGlob: unquoted && strings.ContainsAny(el.Value, "*?["),
			isArrayCont:  el.IsArrayCont,
		})
	}

	return out
}

func pwshHasUnsafeProviderOrEnv(cmd *pwsh.Command, checkEnv bool) bool {
	if isPowerShellNonFSProvider(cmd.Name) || (checkEnv && isPowerShellEnvProvider(cmd.Name)) {
		return true
	}

	for _, el := range cmd.Elements {
		val := el.Value
		if val == "" {
			val = el.Text
		}

		if isPowerShellNonFSProvider(val) || (checkEnv && isPowerShellEnvProvider(val)) {
			return true
		}
	}

	return false
}

func pwshRedirectionUnsafe(redirs []pwsh.Redirection) bool {
	for _, r := range redirs {
		if r.ToStream != "" || r.IsDynamic {
			continue
		}

		t := r.TargetLiteral
		if t == "" {
			t = r.Target
		}

		if isPowerShellNonFSProvider(t) || isPowerShellEnvProvider(t) {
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
