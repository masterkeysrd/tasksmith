package shellguard

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/guard"
)

var defaultPolicy = DefaultPolicy()

// DefaultPolicy returns the built-in declarative classification and argument
// extraction ruleset.
func DefaultPolicy() Policy {
	p := Policy{
		DefaultCategory: api.ActionUnknown,
		Rules:           make(map[string]CommandRule),
	}

	// Read-only commands whose positional arguments are file paths (TargetsAll).
	for _, exec := range []string{
		"cat", "fd", "ls", "file", "wc", "sort", "uniq", "stat", "tree", "diff",
	} {
		p.Rules[exec] = CommandRule{
			DefaultCategory: api.ActionRead,
			TargetMode:      TargetsAll,
		}
	}

	// Read-only commands that take no file path positional arguments (TargetsNone).
	for _, exec := range []string{
		"pwd", "echo", "printf", "which", "true", "false", "sleep",
		"whoami", "uname", "date", "env", "printenv", "type",
	} {
		p.Rules[exec] = CommandRule{
			DefaultCategory: api.ActionRead,
			TargetMode:      TargetsNone,
		}
	}

	// head / tail: -n and -c consume a count value; remaining positional args are paths.
	for _, exec := range []string{"head", "tail"} {
		p.Rules[exec] = CommandRule{
			DefaultCategory: api.ActionRead,
			TargetMode:      TargetsAll,
			ValueFlags:      []string{"-n", "-c", "--lines", "--bytes"},
		}
	}

	// grep / rg: first positional arg is search pattern (unless -e/-f is used); rest are paths.
	for _, exec := range []string{"grep", "rg"} {
		p.Rules[exec] = CommandRule{
			DefaultCategory: api.ActionRead,
			TargetMode:      TargetsSkipFirst,
			ValueFlags: []string{
				"-e", "--regexp", "-m", "--max-count", "-A", "--after-context",
				"-B", "--before-context", "-C", "--context", "--include", "--exclude",
				"--exclude-dir", "--color", "--colour", "--label", "-d", "--directories",
				"--devices", "-g", "--glob", "--iglob", "-t", "--type", "--type-not",
				"--type-add", "-M", "--max-columns", "--max-depth", "--max-filesize",
				"--replace", "-j", "--threads", "--encoding",
			},
			PathFlags: []string{"-f", "--file", "--exclude-from"},
		}
	}

	// jq / yq: first positional arg is filter expression (unless -f is used); rest are paths.
	for _, exec := range []string{"jq", "yq"} {
		p.Rules[exec] = CommandRule{
			DefaultCategory: api.ActionRead,
			TargetMode:      TargetsSkipFirst,
			PathFlags:       []string{"-f", "--from-file"},
		}
	}

	// find: positional args before the first "-" predicate/operator are search paths.
	p.Rules["find"] = CommandRule{
		DefaultCategory: api.ActionRead,
		TargetMode:      TargetsPredicateStop,
		PathFlags:       []string{"-f"},
		ArgRules: []ArgRule{
			{
				Category:    api.ActionDelete,
				ContainsAny: []string{"-delete"},
			},
			{
				Category:    api.ActionExec,
				ContainsAny: []string{"-exec", "-execdir", "-ok", "-okdir"},
			},
		},
	}

	// sed: first positional arg is script expression (unless -e/-f is used); -i makes it ActionWrite.
	p.Rules["sed"] = CommandRule{
		DefaultCategory: api.ActionRead,
		TargetMode:      TargetsSkipFirst,
		ValueFlags:      []string{"-e", "--expression"},
		PathFlags:       []string{"-f", "--file"},
		ArgRules: []ArgRule{
			{
				Category:    api.ActionWrite,
				ContainsAny: []string{"-i", "--in-place"},
			},
		},
	}

	// Write commands whose positional arguments are paths.
	for _, exec := range []string{"mkdir", "touch", "mv", "ln", "tee"} {
		p.Rules[exec] = CommandRule{
			DefaultCategory: api.ActionWrite,
			TargetMode:      TargetsAll,
		}
	}

	// cp: destination is the last positional argument (or all paths checked).
	p.Rules["cp"] = CommandRule{
		DefaultCategory: api.ActionWrite,
		TargetMode:      TargetsLast,
	}

	// chmod / chown: first positional arg is mode or owner; remaining positional args are paths.
	for _, exec := range []string{"chmod", "chown"} {
		p.Rules[exec] = CommandRule{
			DefaultCategory: api.ActionWrite,
			TargetMode:      TargetsSkipFirst,
		}
	}

	// Delete / Destructive commands.
	for _, exec := range []string{"rm", "rmdir", "dd", "mkfs", "sudo", "shred", "unlink"} {
		p.Rules[exec] = CommandRule{
			DefaultCategory: api.ActionDelete,
			TargetMode:      TargetsAll,
		}
	}

	// Network / HTTP / remote commands.
	p.Rules["curl"] = CommandRule{
		DefaultCategory: api.ActionNet,
		TargetMode:      TargetsNone,
		PathFlags: []string{
			"-o", "--output", "-K", "--config", "-T", "--upload-file",
			"-D", "--dump-header", "-c", "--cookie-jar",
		},
	}

	p.Rules["wget"] = CommandRule{
		DefaultCategory: api.ActionNet,
		TargetMode:      TargetsNone,
		PathFlags: []string{
			"-O", "--output-document", "-P", "--directory-prefix",
			"-i", "--input-file", "-o", "--output-file",
		},
	}

	for _, exec := range []string{"http", "https", "xh"} {
		p.Rules[exec] = CommandRule{
			DefaultCategory: api.ActionNet,
			TargetMode:      TargetsNone,
			PathFlags:       []string{"-o", "--output"},
		}
	}

	for _, exec := range []string{
		"ssh", "scp", "sftp", "rsync", "ftp", "telnet",
		"nc", "netcat", "ncat", "socat",
		"ping", "dig", "nslookup", "host", "traceroute", "whois",
	} {
		p.Rules[exec] = CommandRule{
			DefaultCategory: api.ActionNet,
			TargetMode:      TargetsNone,
		}
	}

	// Git: declarative subcommand target modes, path flags (-C), value flags (-m, etc.), and action rules.
	p.Rules["git"] = CommandRule{
		DefaultCategory: api.ActionWrite,
		TargetMode:      TargetsAll,
		PathFlags:       []string{"-C", "--git-dir", "--work-tree", "-F", "--file"},
		ValueFlags: []string{
			"-m", "--message", "-c", "--config-env", "-u", "--set-upstream-to",
			"--author", "--date", "--cleanup", "--format", "--pretty", "--encoding",
			"-n", "--max-count", "--skip", "--depth", "--shallow-since", "--shallow-exclude",
			"-s", "--strategy", "-X", "--strategy-option", "--grep", "--committer",
			"-b", "-B", "--orphan",
		},
		SubcommandModes: map[string]TargetMode{
			"clone":        TargetsSkipFirst,
			"branch":       TargetsAfterDashDash,
			"tag":          TargetsAfterDashDash,
			"switch":       TargetsAfterDashDash,
			"checkout":     TargetsAfterDashDash,
			"merge":        TargetsAfterDashDash,
			"rebase":       TargetsAfterDashDash,
			"cherry-pick":  TargetsAfterDashDash,
			"revert":       TargetsAfterDashDash,
			"stash":        TargetsAfterDashDash,
			"fetch":        TargetsAfterDashDash,
			"pull":         TargetsAfterDashDash,
			"push":         TargetsAfterDashDash,
			"remote":       TargetsAfterDashDash,
			"config":       TargetsAfterDashDash,
			"rev-parse":    TargetsAfterDashDash,
			"log":          TargetsAfterDashDash,
			"show":         TargetsAfterDashDash,
			"ls-tree":      TargetsAfterDashDash,
			"cat-file":     TargetsAfterDashDash,
			"blame":        TargetsAfterDashDash,
			"shortlog":     TargetsAfterDashDash,
			"describe":     TargetsAfterDashDash,
			"merge-base":   TargetsAfterDashDash,
			"rev-list":     TargetsAfterDashDash,
			"show-ref":     TargetsAfterDashDash,
			"for-each-ref": TargetsAfterDashDash,
			"name-rev":     TargetsAfterDashDash,
			"check-ignore": TargetsAfterDashDash,
		},
		ArgRules: []ArgRule{
			{
				Category:    api.ActionDelete,
				Subcommands: []string{"rm"},
			},
			{
				Category:    api.ActionDelete,
				Subcommands: []string{"reset"},
				ContainsAll: []string{"--hard"},
			},
			{
				Category:    api.ActionDelete,
				Subcommands: []string{"clean"},
				ContainsAny: []string{"-f", "-fd", "-df", "-fx", "-fX", "--force", "--remove-untracked"},
			},
			{
				Category:    api.ActionDelete,
				Subcommands: []string{"branch"},
				ContainsAny: []string{"-D", "-d", "--delete"},
			},
			{
				Category:    api.ActionDelete,
				Subcommands: []string{"tag"},
				ContainsAny: []string{"-d", "--delete"},
			},
			{
				Category:    api.ActionDelete,
				Subcommands: []string{"push"},
				ContainsAny: []string{"--force", "-f", "--force-with-lease"},
			},
			{
				Category:    api.ActionNet,
				Subcommands: []string{"clone", "fetch", "pull", "push"},
			},
			{
				Category: api.ActionRead,
				Subcommands: []string{
					"status", "diff", "log", "show", "branch", "rev-parse", "ls-files",
					"remote", "tag", "ls-tree", "cat-file", "blame", "shortlog",
					"describe", "merge-base", "rev-list", "show-ref", "for-each-ref",
					"name-rev", "check-ignore",
				},
			},
		},
	}

	p.Rules["go"] = CommandRule{
		DefaultCategory: api.ActionExec,
		TargetMode:      TargetsNone,
		ArgRules: []ArgRule{
			{
				Category:    api.ActionExec,
				Subcommands: []string{"env"},
				ContainsAny: []string{"-w", "--w", "-u", "--u"},
			},
			{
				Category:    api.ActionRead,
				Subcommands: []string{"doc", "list", "env", "version"},
			},
		},
	}

	p.Rules["gofmt"] = CommandRule{
		DefaultCategory: api.ActionRead,
		TargetMode:      TargetsAll,
		PathFlags:       []string{"-cpuprofile", "--cpuprofile"},
		ValueFlags:      []string{"-r", "--r"},
		ArgRules: []ArgRule{
			{
				Category:    api.ActionWrite,
				ContainsAny: []string{"-w", "--w", "-cpuprofile", "--cpuprofile"},
			},
		},
	}

	return p
}

type trackerState struct {
	virtualCWD   string
	isCWDUnknown bool
}

// Analyze parses the command string and returns operations for permission evaluation.
// If the command chain produces more than g.maxOperations operations or
// contains compound control-flow clauses / multi-statement inline scripts, it
// collapses them into a single summary Operation (IsCompound: true).
func (g *Guard) Analyze(commandStr string) ([]Operation, error) {
	chain, ops, err := g.analyzeChain(commandStr)
	if err != nil {
		return nil, err
	}

	if len(ops) == 0 {
		return ops, nil
	}

	if len(ops) > g.maxOperations || chain.IsCompound {
		return []Operation{collapseOperations(ops, commandStr)}, nil
	}

	return ops, nil
}

// AnalyzeDetailed parses the command string and returns all individual granular
// operations without compound collapsing.
func (g *Guard) AnalyzeDetailed(commandStr string) ([]Operation, error) {
	_, ops, err := g.analyzeChain(commandStr)
	if err != nil {
		return nil, err
	}

	return ops, nil
}

func (g *Guard) analyzeChain(commandStr string) (CommandChain, []Operation, error) {
	chain, err := Parse(commandStr)
	if err != nil {
		return CommandChain{}, nil, err
	}

	state := &trackerState{
		virtualCWD:   g.workspaceDir,
		isCWDUnknown: false,
	}
	var ops []Operation

	g.analyzePipelines(chain.Pipelines, state, &ops)

	// Piping a download into a shell or interpreter is unsafe as a whole even
	// when each program looks routine on its own, so it adds an unsafe
	// operation that no per-command approval can offset.
	if HasDangerousCombination(commandStr) {
		ops = append(ops, Operation{
			Command: &ParsedCommand{Raw: commandStr},
			Action:  api.ActionExec,
			Safety:  api.SafetyUnsafe,
			Path:    g.workspaceDir,
			CWD:     g.workspaceDir,
		})
	}

	return chain, ops, nil
}

func (g *Guard) analyzePipelines(
	pipelines []Pipeline,
	state *trackerState,
	ops *[]Operation,
) {
	for _, pipeline := range pipelines {
		initial := *state
		success, failure := initial, initial
		conditional := false
		commands := pipeline.Commands
		for len(commands) > 0 {
			op := commands[0].precedingOperator

			input := success
			if op == "||" {
				input = failure
			}

			end := 1
			for end < len(commands) && isPipe(commands[end].precedingOperator) {
				end++
			}

			output := input
			for _, cmd := range commands[:end] {
				stage := input
				g.analyzeCommand(cmd, &stage, ops)

				if end == 1 && !isPipe(op) {
					output = stage
				}
			}

			failed := input
			if commands[0].group != nil {
				failed = mergeCWD(input, output)
			}

			if commands[0].negated {
				output, failed = failed, output
			}

			switch op {
			case "&&":
				conditional = true
				success, failure = output, mergeCWD(failure, failed)
			case "||":
				conditional = true
				success, failure = mergeCWD(success, output), failed
			default:
				success, failure = output, failed
			}
			commands = commands[end:]
		}

		if pipeline.Operator != "&" {
			*state = success
			if conditional {
				*state = mergeCWD(success, failure)
			}
		}
	}
}

func isPipe(op string) bool { return op == "|" || op == "|&" }

func mergeCWD(a, b trackerState) trackerState {
	if a != b {
		a.isCWDUnknown = true
	}

	return a
}

func (g *Guard) analyzeCommand(cmd ParsedCommand, state *trackerState, ops *[]Operation) {
	if cmd.group != nil || cmd.Subshell != nil {
		if len(cmd.Redirects) != 0 {
			*ops = append(*ops, g.determineOperation(cmd, state))
		}

		if cmd.group != nil {
			g.analyzePipelines(cmd.group.Pipelines, state, ops)
		} else {
			sub := *state
			g.analyzePipelines(cmd.Subshell.Pipelines, &sub, ops)
		}

		return
	}

	if cmd.Executable == "cd" {
		literal := literalCdTarget(cmd)
		if !literal || len(cmd.Redirects) != 0 || cmd.HasCmdSubst {
			*ops = append(*ops, g.determineOperation(cmd, state))
		}

		if literal {
			g.applyCdCommand(cmd, state)
		} else {
			state.isCWDUnknown = true
		}

		return
	}

	if cmd.Executable != "sudo" && cmd.SubChain != nil && countChainCommands(*cmd.SubChain) > 1 {
		sub := *state
		g.analyzePipelines(cmd.SubChain.Pipelines, &sub, ops)

		return
	}

	if cmd.Executable != "" || len(cmd.Redirects) != 0 || cmd.HasCmdSubst || len(cmd.SubstCommands) != 0 {
		*ops = append(*ops, g.determineOperation(cmd, state))
	}
}

func literalCdTarget(cmd ParsedCommand) bool {
	if len(cmd.Env) != 0 || len(cmd.Args) > 1 || slices.Contains(cmd.ArgsIsDynamic, true) {
		return false
	}

	if len(cmd.Args) == 0 {
		return true
	}
	target := cmd.Args[0]

	return target != "" && !strings.HasPrefix(target, "-") && !strings.ContainsAny(target, "*?[{}") &&
		(!strings.HasPrefix(target, "~") || target == "~" || strings.HasPrefix(target, "~/"))
}

func (g *Guard) applyCdCommand(cmd ParsedCommand, state *trackerState) {
	targetDir := "~"
	if len(cmd.Args) > 0 {
		targetDir = cmd.Args[0]
	}

	if (targetDir == "~" || strings.HasPrefix(targetDir, "~/")) && g.homeDir == "" {
		state.isCWDUnknown = true
		return
	}

	if !state.isCWDUnknown {
		state.virtualCWD = fsutils.ExpandAndCleanPath(targetDir, state.virtualCWD, g.homeDir)
	}
}

func collapseOperations(ops []Operation, commandStr string) Operation {
	var primaryExec string

	for _, op := range ops {
		if op.Command != nil && op.Command.Executable != "" {
			primaryExec = op.Command.Executable
			break
		}
	}

	worstAction := ops[0].Action
	worstSafety := ops[0].Safety
	criticalPath := ops[0].Path
	bestSafety := ops[0].Safety
	bestAction := ops[0].Action

	for _, op := range ops[1:] {
		if op.Action.Severity() > worstAction.Severity() {
			worstAction = op.Action
		}

		if op.Safety.Severity() > worstSafety.Severity() {
			worstSafety = op.Safety
		}

		if op.Safety.Severity() > bestSafety.Severity() ||
			(op.Safety.Severity() == bestSafety.Severity() && op.Action.Severity() > bestAction.Severity()) ||
			(criticalPath == "" && op.Path != "") {
			bestSafety = op.Safety

			bestAction = op.Action
			if op.Path != "" {
				criticalPath = op.Path
			}
		}
	}

	return Operation{
		Command: &ParsedCommand{
			Executable: primaryExec,
			Raw:        commandStr,
		},
		Action:     worstAction,
		Safety:     worstSafety,
		Path:       criticalPath,
		CWD:        ops[0].CWD,
		IsCompound: true,
	}
}

func (g *Guard) determineOperation(cmd ParsedCommand, state *trackerState) Operation {
	// Sudo wrapper check
	if cmd.Executable == "sudo" {
		return Operation{
			Command: &cmd,
			Action:  api.ActionDelete,
			Safety:  api.SafetyUnsafe,
			Path:    state.virtualCWD,
			CWD:     state.virtualCWD,
		}
	}

	effectiveExec, effectiveArgs := resolveExecutableAndArgs(cmd)

	rule, hasRule := g.policy.Rules[effectiveExec]
	if cmd.Executable == "cd" && literalCdTarget(cmd) && !hasRule {
		rule = CommandRule{DefaultCategory: api.ActionRead, TargetMode: TargetsNone}
		hasRule = true
	}

	// Determine Action
	var action api.ActionType
	hasEval := (effectiveExec == "eval")
	hasSubst := cmd.HasCmdSubst
	currSub := &cmd
	for currSub.SubCommand != nil {
		currSub = currSub.SubCommand
		if currSub.Executable == "eval" {
			hasEval = true
		}

		if currSub.HasCmdSubst {
			hasSubst = true
		}
	}

	switch {
	case hasEval || hasSubst:
		action = api.ActionExec
	case strings.Contains(effectiveExec, "/"):
		action = api.ActionExec
	case hasRule:
		action = matchRule(rule, effectiveArgs)
	default:
		action = g.policy.DefaultCategory
	}

	// Collect write and input redirections across the wrapper hierarchy
	var writeRedirs []Redirect
	var readRedirs []Redirect
	currRedir := &cmd
	for currRedir != nil {
		for _, redir := range currRedir.Redirects {
			if !redir.IsDynamic && filepath.Clean(strings.TrimSpace(redir.Target)) == "/dev/null" {
				continue
			}

			switch redir.Op {
			case ">", ">>", ">|", "&>", "&>>":
				writeRedirs = append(writeRedirs, redir)
			case "<":
				readRedirs = append(readRedirs, redir)
			}
		}
		currRedir = currRedir.SubCommand
	}

	if len(writeRedirs) > 0 && action != api.ActionDelete && action != api.ActionNet {
		action = api.ActionWrite
	}

	// Gather all paths to evaluate
	type PathCheck struct {
		path      string
		isDynamic bool
		forAction api.ActionType
	}
	var checks []PathCheck

	redirAction := api.ActionWrite
	if action == api.ActionDelete {
		redirAction = api.ActionDelete
	}

	for _, redir := range writeRedirs {
		checks = append(checks, PathCheck{
			path:      redir.Target,
			isDynamic: redir.IsDynamic,
			forAction: redirAction,
		})
	}

	for _, redir := range readRedirs {
		checks = append(checks, PathCheck{
			path:      redir.Target,
			isDynamic: redir.IsDynamic,
			forAction: api.ActionRead,
		})
	}

	// Declarative command-aware target extraction
	for _, t := range extractTargets(rule, hasRule, cmd) {
		checks = append(checks, PathCheck{
			path:      t.Path,
			isDynamic: t.IsDynamic,
			forAction: action,
		})
	}

	var op Operation

	if len(checks) == 0 {
		safety := api.SafetySafe

		switch {
		case action == api.ActionDelete:
			safety = api.SafetyUnsafe
		case action == api.ActionNet:
			safety = api.SafetyUnknown
			if !state.isCWDUnknown {
				if s := g.evaluatePath(state.virtualCWD, action); s.Severity() > safety.Severity() {
					safety = s
				}
			}
		case action == api.ActionExec && (hasEval || hasSubst):
			safety = api.SafetyUnknown
		case state.isCWDUnknown:
			safety = api.SafetyUnknown
		default:
			pathToCheck := state.virtualCWD
			if action == api.ActionExec && strings.Contains(effectiveExec, "/") {
				pathToCheck = g.resolveTarget(effectiveExec, state.virtualCWD)
			}
			safety = g.evaluatePath(pathToCheck, action)
		}

		pathToReport := state.virtualCWD
		if action == api.ActionExec && strings.Contains(effectiveExec, "/") {
			pathToReport = g.resolveTarget(effectiveExec, state.virtualCWD)
		}

		op = Operation{
			Command: &cmd,
			Action:  action,
			Safety:  safety,
			Path:    pathToReport,
			CWD:     state.virtualCWD,
		}
	} else {
		worstSafety := api.SafetySafe
		if (action == api.ActionExec && (hasEval || hasSubst)) || action == api.ActionNet {
			worstSafety = api.SafetyUnknown
		}

		var chosenPath string

		for _, check := range checks {
			var resolved string

			var safety api.SafetyLevel

			switch {
			case action == api.ActionDelete:
				safety = api.SafetyUnsafe

				if !state.isCWDUnknown && !check.isDynamic && check.path != "" {
					resolved = g.resolveTarget(check.path, state.virtualCWD)
					if g.isSafeWriteDirDelete(resolved) {
						safety = api.SafetySafe
					}
				}
			case state.isCWDUnknown || check.isDynamic || check.path == "" ||
				((check.path == "~" || strings.HasPrefix(check.path, "~/")) && g.homeDir == ""):
				safety = api.SafetyUnknown
			default:
				resolved = g.resolveTarget(check.path, state.virtualCWD)
				safety = g.evaluatePath(resolved, check.forAction)
			}

			if safety.Severity() > worstSafety.Severity() {
				worstSafety = safety

				if resolved != "" {
					chosenPath = resolved
				} else {
					chosenPath = check.path
				}
			} else if chosenPath == "" {
				if resolved != "" {
					chosenPath = resolved
				} else {
					chosenPath = check.path
				}
			}
		}

		op = Operation{
			Command: &cmd,
			Action:  action,
			Safety:  worstSafety,
			Path:    chosenPath,
			CWD:     state.virtualCWD,
		}
	}

	// Evaluate any commands nested inside command substitutions $(...) or `...`
	// against an isolated value copy of trackerState, upgrading Action, Safety,
	// and Path if any substituted command is more severe.
	var substCmds []ParsedCommand
	curr := &cmd
	for curr != nil {
		substCmds = append(substCmds, curr.SubstCommands...)
		curr = curr.SubCommand
	}

	if len(substCmds) > 0 {
		subState := *state
		var substOps []Operation
		g.analyzePipelines([]Pipeline{{Commands: substCmds}}, &subState, &substOps)

		for _, subOp := range substOps {
			if subOp.Action.Severity() > op.Action.Severity() {
				op.Action = subOp.Action
			}

			if subOp.Safety.Severity() > op.Safety.Severity() {
				op.Safety = subOp.Safety
				if subOp.Path != "" {
					op.Path = subOp.Path
				}
			} else if subOp.Safety == op.Safety && subOp.Action.Severity() > action.Severity() && subOp.Path != "" {
				op.Path = subOp.Path
			}
		}
	}

	return op
}

// resolveExecutableAndArgs unpacks wrapper commands recursively.
func resolveExecutableAndArgs(cmd ParsedCommand) (string, []string) {
	curr := &cmd
	for curr.SubCommand != nil {
		curr = curr.SubCommand
	}

	return curr.Executable, curr.Args
}

// extractTargets declaratively extracts target file or directory arguments from
// a command using its CommandRule configuration (TargetMode, ValueFlags, PathFlags,
// and SubcommandModes). When hasRule is false (an unknown CLI whose positional
// grammar is unspecified), only arguments that syntactically resemble paths are
// treated as filesystem targets so subcommands, IDs, and query strings do not
// trigger false path-escape or dynamic-path classifications.
func extractTargets(rule CommandRule, hasRule bool, cmd ParsedCommand) []TargetArg {
	if isInlineInterpreterScript(cmd) {
		return nil
	}

	curr := &cmd
	for curr.SubCommand != nil {
		curr = curr.SubCommand
	}
	args := curr.Args
	argsDyn := curr.ArgsIsDynamic
	isDyn := func(i int) bool {
		return i >= 0 && i < len(argsDyn) && argsDyn[i]
	}

	if len(args) == 0 {
		return nil
	}

	// TargetsPredicateStop (e.g. find): collect path arguments before the first
	// "-" predicate or expression operator token.
	if rule.TargetMode == TargetsPredicateStop {
		var targets []TargetArg
		for i := 0; i < len(args); i++ {
			arg := args[i]
			if slices.Contains(rule.PathFlags, arg) && i+1 < len(args) {
				i++
				targets = append(targets, TargetArg{Path: args[i], IsDynamic: isDyn(i)})

				continue
			}

			if strings.HasPrefix(arg, "-") || arg == "(" || arg == ")" || arg == "!" || arg == "," {
				break
			}
			targets = append(targets, TargetArg{Path: arg, IsDynamic: isDyn(i)})
		}

		return targets
	}

	var targets []TargetArg
	var beforeDash []TargetArg
	var afterDash []TargetArg
	hasExplicitPatternOrScript := false
	endOfFlags := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOfFlags {
			if arg == "--" {
				endOfFlags = true
				continue
			}

			if matchedPath, nextIdx, ok := matchPathFlag(rule.PathFlags, args, i, isDyn); ok {
				targets = append(targets, matchedPath)

				if isPatternOrScriptFlag(arg) {
					hasExplicitPatternOrScript = true
				}
				i = nextIdx

				continue
			}

			if nextIdx, ok := matchValueFlag(rule.ValueFlags, args, i); ok {
				if isPatternOrScriptFlag(arg) {
					hasExplicitPatternOrScript = true
				}
				i = nextIdx

				continue
			}
			// Handle BSD sed -i '' empty backup suffix
			if arg == "-i" && i+1 < len(args) && args[i+1] == "" {
				i++
				continue
			}

			if strings.HasPrefix(arg, "-") {
				continue
			}
		}

		if endOfFlags {
			afterDash = append(afterDash, TargetArg{Path: arg, IsDynamic: isDyn(i)})
		} else {
			beforeDash = append(beforeDash, TargetArg{Path: arg, IsDynamic: isDyn(i)})
		}
	}

	mode := rule.TargetMode
	if len(rule.SubcommandModes) > 0 && len(beforeDash) > 0 {
		subcmd := beforeDash[0].Path
		beforeDash = beforeDash[1:]

		if subMode, ok := rule.SubcommandModes[subcmd]; ok {
			mode = subMode
		}
	}

	positional := slices.Concat(beforeDash, afterDash)

	switch mode {
	case TargetsNone:
		return targets
	case TargetsAfterDashDash:
		return append(targets, afterDash...)
	case TargetsSkipFirst:
		if !hasExplicitPatternOrScript && len(positional) > 0 {
			return append(targets, positional[1:]...)
		}

		return append(targets, positional...)
	case TargetsLast:
		if len(positional) > 0 {
			return append(targets, positional[len(positional)-1])
		}

		return targets
	default: // TargetsAll
		out := slices.Concat(targets, positional)
		if !hasRule {
			filtered := out[:0]
			for _, t := range out {
				if looksLikePathTarget(t) {
					filtered = append(filtered, t)
				}
			}

			return filtered
		}

		return out
	}
}

func looksLikePathTarget(t TargetArg) bool {
	p := strings.TrimSpace(t.Path)
	if p == "" {
		return false
	}

	return strings.Contains(p, "/") || strings.HasPrefix(p, ".") || strings.HasPrefix(p, "~")
}

func matchPathFlag(pathFlags []string, args []string, idx int, isDyn func(int) bool) (TargetArg, int, bool) {
	arg := args[idx]
	for _, pf := range pathFlags {
		if arg == pf {
			if idx+1 < len(args) {
				return TargetArg{Path: args[idx+1], IsDynamic: isDyn(idx + 1)}, idx + 1, true
			}

			return TargetArg{}, idx, true
		}

		if strings.HasPrefix(pf, "--") {
			if after, ok := strings.CutPrefix(arg, pf+"="); ok {
				return TargetArg{Path: after, IsDynamic: isDyn(idx)}, idx, true
			}
		} else if len(pf) == 2 && pf[0] == '-' && strings.HasPrefix(arg, pf) && len(arg) > 2 {
			return TargetArg{Path: arg[2:], IsDynamic: isDyn(idx)}, idx, true
		}
	}

	return TargetArg{}, idx, false
}

func matchValueFlag(valueFlags []string, args []string, idx int) (int, bool) {
	arg := args[idx]
	for _, vf := range valueFlags {
		if arg == vf {
			return idx + 1, true
		}

		if strings.HasPrefix(vf, "--") && strings.HasPrefix(arg, vf+"=") {
			return idx, true
		}
		// Combined short flag ending in a value-consuming flag char (e.g. git commit -am "msg")
		if len(vf) == 2 && vf[0] == '-' && strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") &&
			len(arg) > 2 && strings.HasSuffix(arg, vf[1:]) {
			return idx + 1, true
		}
	}

	return idx, false
}

func isPatternOrScriptFlag(arg string) bool {
	return arg == "-e" || arg == "-f" || arg == "--regexp" || arg == "--expression" ||
		arg == "--file" || arg == "--from-file" ||
		strings.HasPrefix(arg, "--regexp=") || strings.HasPrefix(arg, "--expression=") ||
		strings.HasPrefix(arg, "--file=") || strings.HasPrefix(arg, "--from-file=")
}

// resolveTarget resolves a target against baseDir, expanding ~ with the Guard's homeDir.
func (g *Guard) resolveTarget(target string, baseDir string) string {
	return fsutils.ExpandAndCleanPath(target, baseDir, g.homeDir)
}

// IsProtectedPath reports whether targetPath (either workspace-relative or
// absolute within the workspace) resides inside one of the Guard's configured
// protected directories (such as .git, .bare, or .agents).
func (g *Guard) IsProtectedPath(targetPath string) bool {
	return guard.IsProtectedPath(targetPath, g.workspaceDir, g.protectedDirs...)
}

// EvaluatePath resolves targetPath against the Guard's workspaceDir (and expands ~
// with homeDir) and classifies its SafetyLevel for the given ActionType.
func (g *Guard) EvaluatePath(targetPath string, action api.ActionType) (string, api.SafetyLevel) {
	return guard.EvaluatePathWithConfig(targetPath, action, guard.PathConfig{
		WorkspaceDir:  g.workspaceDir,
		HomeDir:       g.homeDir,
		ProtectedDirs: g.protectedDirs,
		ReadDirs:      g.readDirs,
		WriteDirs:     g.writeDirs,
	})
}

// PathPosture reports whether targetPath is confined inside the Guard's
// workspace directory and whether it (or its symlink target) points to a
// protected control-plane, secret, XDG policy, or sensitive host path.
func (g *Guard) PathPosture(targetPath string) (insideWorkspace bool, protected bool) {
	resolved := fsutils.ExpandAndCleanPath(targetPath, g.workspaceDir, g.homeDir)
	if g.workspaceDir != "" {
		insideWorkspace = fsutils.IsConfinedInsideDir(resolved, filepath.Clean(g.workspaceDir))
	}
	protected = guard.IsProtectedTarget(resolved, g.workspaceDir, g.homeDir)

	return insideWorkspace, protected
}

// TouchesProtectedPath parses cmdStr and reports whether any command
// executable, argument, redirection, or command substitution references a
// protected control-plane, secret, XDG policy, or sensitive host path.
func (g *Guard) TouchesProtectedPath(cmdStr string) bool {
	return TouchesProtectedPath(cmdStr, g.workspaceDir, g.homeDir)
}

// evaluatePath classifies resolvedPath using g.EvaluatePath.
func (g *Guard) evaluatePath(resolvedPath string, action api.ActionType) api.SafetyLevel {
	_, safety := g.EvaluatePath(resolvedPath, action)
	return safety
}

// IsInWriteDirs reports whether targetPath resolves inside one of the Guard's configured WriteDirs.
func (g *Guard) IsInWriteDirs(targetPath string) bool {
	resolved := fsutils.ExpandAndCleanPath(targetPath, g.workspaceDir, g.homeDir)
	for _, wd := range g.writeDirs {
		if fsutils.IsInsideDir(resolved, wd) {
			return true
		}
	}

	return false
}

func (g *Guard) isSafeWriteDirDelete(resolved string) bool {
	if !g.IsInWriteDirs(resolved) {
		return false
	}

	_, safety := guard.EvaluatePathWithConfig(resolved, api.ActionDelete, guard.PathConfig{
		HomeDir:   g.homeDir,
		WriteDirs: g.writeDirs,
	})

	return safety == api.SafetySafe
}

// IsInReadDirs reports whether targetPath resolves inside one of the Guard's configured ReadDirs.
func (g *Guard) IsInReadDirs(targetPath string) bool {
	resolved := fsutils.ExpandAndCleanPath(targetPath, g.workspaceDir, g.homeDir)
	for _, rd := range g.readDirs {
		if fsutils.IsInsideDir(resolved, rd) {
			return true
		}
	}

	return false
}

// matchRule evaluates a CommandRule against the given arguments.
func matchRule(rule CommandRule, args []string) api.ActionType {
	subcmd := findSubcommand(rule, args)
	for _, argRule := range rule.ArgRules {
		if matchesArgRule(subcmd, args, argRule) {
			return argRule.Category
		}
	}

	return rule.DefaultCategory
}

// matchesArgRule checks if args satisfy an ArgRule's conditions.
func matchesArgRule(subcmd string, args []string, argRule ArgRule) bool {
	if len(argRule.Subcommands) > 0 {
		if subcmd == "" || !slices.Contains(argRule.Subcommands, subcmd) {
			return false
		}
	}

	if len(argRule.ContainsAny) > 0 {
		if !containsAny(args, argRule.ContainsAny) {
			return false
		}
	}

	if len(argRule.ContainsAll) > 0 {
		if !containsAll(args, argRule.ContainsAll) {
			return false
		}
	}

	return true
}

func findSubcommand(rule CommandRule, args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if slices.Contains(rule.PathFlags, arg) || slices.Contains(rule.ValueFlags, arg) {
			i++
			continue
		}

		if strings.HasPrefix(arg, "-") {
			continue
		}

		return arg
	}

	return ""
}

func containsAny(args []string, targets []string) bool {
	for _, target := range targets {
		if slices.Contains(args, target) {
			return true
		}

		if strings.HasPrefix(target, "-") {
			prefix := target + "="
			for _, arg := range args {
				if strings.HasPrefix(arg, prefix) {
					return true
				}
			}
		}
		// Support attached short flags such as sed -i.bak
		if target == "-i" {
			for _, arg := range args {
				if strings.HasPrefix(arg, "-i") {
					return true
				}
			}
		}
	}

	return false
}

func containsAll(args []string, targets []string) bool {
	for _, target := range targets {
		if !slices.Contains(args, target) {
			return false
		}
	}

	return true
}

// TouchesProtectedPath parses cmdStr and reports whether any command
// executable, argument, redirection, or command substitution references a
// protected control-plane, secret, XDG policy, or sensitive host path.
func TouchesProtectedPath(cmdStr, wsRoot, homeDir string) bool {
	if strings.TrimSpace(cmdStr) == "" || strings.TrimSpace(wsRoot) == "" {
		return false
	}

	chain, err := Parse(cmdStr)
	if err != nil {
		return false
	}

	wsClean := filepath.Clean(wsRoot)
	var checkChain func(ch CommandChain) bool
	checkChain = func(ch CommandChain) bool {
		for _, p := range ch.Pipelines {
			for _, cmd := range p.Commands {
				if cmd.group != nil && checkChain(*cmd.group) {
					return true
				}

				if cmd.Subshell != nil && checkChain(*cmd.Subshell) {
					return true
				}

				if cmd.SubChain != nil && checkChain(*cmd.SubChain) {
					return true
				}

				if commandTouchesProtectedPath(cmd, wsClean, homeDir) {
					return true
				}
			}
		}

		return false
	}

	return checkChain(chain)
}

func commandTouchesProtectedPath(cmd ParsedCommand, wsClean, homeDir string) bool {
	for curr := &cmd; curr != nil; curr = curr.SubCommand {
		if curr.Executable != "" && tokenTouchesProtectedPath(curr.Executable, wsClean, homeDir) {
			return true
		}

		for _, r := range curr.Redirects {
			if r.Target != "" && tokenTouchesProtectedPath(r.Target, wsClean, homeDir) {
				return true
			}
		}

		for _, subst := range curr.SubstCommands {
			if commandTouchesProtectedPath(subst, wsClean, homeDir) {
				return true
			}
		}

		for _, arg := range curr.Args {
			if tokenTouchesProtectedPath(arg, wsClean, homeDir) {
				return true
			}
		}
	}

	return false
}

func tokenTouchesProtectedPath(token, wsClean, homeDir string) bool {
	token = strings.TrimSpace(token)
	if token == "" {
		return false
	}

	if _, val, hasEq := strings.Cut(token, "="); hasEq {
		token = strings.TrimSpace(val)
	}

	token = strings.TrimPrefix(token, "@")
	if token == "" || strings.HasPrefix(token, "-") {
		return false
	}

	isBareProtected := token == ".env" ||
		strings.HasPrefix(token, ".env.") ||
		token == "WORKSPACE.md" ||
		slices.Contains(guard.DefaultProtectedDirs, token) ||
		slices.Contains(guard.ProtectedWorkspaceWriteFiles, token)

	if !strings.ContainsAny(token, "/~") && !isBareProtected {
		return false
	}
	resolved := fsutils.ExpandAndCleanPath(token, wsClean, homeDir)

	return guard.IsProtectedTarget(resolved, wsClean, homeDir)
}

var scriptInterpreters = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true,
	"python": true, "python2": true, "python3": true,
	"node": true, "nodejs": true, "bun": true, "deno": true,
	"ruby": true, "perl": true, "awk": true,
}

// ExtractScriptPaths parses cmdStr and returns deduplicated local script paths
// invoked directly (./scripts/foo.sh) or via common script interpreters
// (python3 tools/gen.py, sh build.sh, awk -f script.awk).
func ExtractScriptPaths(cmdStr string) []string {
	cmdStr = strings.TrimSpace(cmdStr)
	if cmdStr == "" {
		return nil
	}

	chain, err := Parse(cmdStr)
	if err != nil {
		return nil
	}

	var candidates []string
	var collect func(ch CommandChain)
	collect = func(ch CommandChain) {
		for _, p := range ch.Pipelines {
			for _, cmd := range p.Commands {
				if cmd.group != nil {
					collect(*cmd.group)
				}

				if cmd.Subshell != nil {
					collect(*cmd.Subshell)
					continue
				}

				if cmd.SubChain != nil {
					collect(*cmd.SubChain)
				}

				if cand := scriptCandidateFromCommand(cmd); cand != "" && !slices.Contains(candidates, cand) {
					candidates = append(candidates, cand)
				}
			}
		}
	}
	collect(chain)

	return candidates
}

func scriptCandidateFromCommand(cmd ParsedCommand) string {
	curr := &cmd
	for curr.SubCommand != nil {
		curr = curr.SubCommand
	}

	execName := strings.TrimSpace(curr.Executable)
	if execName == "" || curr.HasCmdSubst {
		return ""
	}

	if strings.Contains(execName, "/") || strings.HasPrefix(execName, ".") {
		return execName
	}

	base := filepath.Base(execName)
	if !scriptInterpreters[base] {
		return ""
	}
	for i := 0; i < len(curr.Args); i++ {
		arg := curr.Args[i]
		dyn := i < len(curr.ArgsIsDynamic) && curr.ArgsIsDynamic[i]

		if arg == "-c" || arg == "-e" || arg == "--eval" {
			return ""
		}

		if base == "awk" && arg == "-f" && i+1 < len(curr.Args) {
			if i+1 < len(curr.ArgsIsDynamic) && curr.ArgsIsDynamic[i+1] {
				return ""
			}

			return curr.Args[i+1]
		}

		if base == "awk" {
			continue
		}

		if strings.HasPrefix(arg, "-") {
			continue
		}

		if dyn {
			return ""
		}

		return arg
	}

	return ""
}

// Match checks if a parsed command matches a user's permission grant target.
// It supports wrapper unpacking, wildcard argument matching (e.g. "git *"),
// and subcommand matching (e.g. "git commit").
func (g *Guard) Match(grantTarget string, matchMethod string, cmd ParsedCommand) bool {
	grantTarget = strings.TrimSpace(grantTarget)
	if grantTarget == "" {
		return false
	}

	if grantTarget == "*" {
		return true
	}

	// If cmd is a collapsed compound command with Raw set, support exact matching on Raw.
	if cmd.Raw != "" && matchMethod == "exact" && strings.TrimSpace(cmd.Raw) == grantTarget {
		return true
	}

	// Resolve the effective executable after wrapper unpacking.
	effectiveExec, effectiveArgs := resolveExecutableAndArgs(cmd)

	// Parse the grant target.
	parts := strings.Fields(grantTarget)
	if len(parts) == 0 {
		return false
	}

	grantExec := parts[0]

	// Match the executable.
	if effectiveExec != grantExec {
		return false
	}

	// If only executable in grant (e.g. "git"), match is confirmed.
	if len(parts) == 1 {
		return true
	}

	// Wildcard support: "git *" matches any git command.
	if len(parts) == 2 && parts[1] == "*" {
		return true
	}

	// Subcommand prefix matching: grant is "git commit", args must start with ["commit"]
	// (or when global flags precede the subcommand, match the resolved subcommand).
	grantArgs := parts[1:]
	if len(grantArgs) > 0 {
		if len(effectiveArgs) < len(grantArgs) {
			return false
		}

		if !slices.Equal(effectiveArgs[:len(grantArgs)], grantArgs) {
			if rule, ok := g.policy.Rules[effectiveExec]; ok && len(grantArgs) == 1 &&
				findSubcommand(rule, effectiveArgs) == grantArgs[0] {
				return true
			}

			return false
		}
	}

	return true
}
