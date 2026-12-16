package shellguard

import (
	"path"
	"path/filepath"
	"regexp"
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
		"dirname", "basename", "unset",
	} {
		p.Rules[exec] = CommandRule{
			DefaultCategory: api.ActionRead,
			TargetMode:      TargetsNone,
		}
	}

	p.Rules["realpath"] = CommandRule{
		DefaultCategory: api.ActionRead,
		TargetMode:      TargetsAll,
		PathFlags:       []string{"--relative-to", "--relative-base"},
	}

	for _, exec := range []string{"test", "[", "[["} {
		p.Rules[exec] = CommandRule{
			DefaultCategory: api.ActionRead,
			TargetMode:      TargetsTestPredicates,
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
			"-b", "-B", "--orphan", "--contains", "--no-contains", "--merged",
			"--no-merged", "--points-at", "--sort", "-U", "--unified",
		},
		SubcommandModes: map[string]TargetMode{
			"archive":      TargetsAfterDashDash,
			"format-patch": TargetsAfterDashDash,
			"clone":        TargetsSkipFirst,
			"diff":         TargetsAfterDashDashOrPaths,
			"grep":         TargetsSkipFirst,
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
		SubcommandPathFlags: map[string][]string{
			"archive":      {"-o", "--output"},
			"format-patch": {"-o", "--output-directory"},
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
				Category:    api.ActionDelete,
				Subcommands: []string{"remote"},
				SubActions:  []string{"remove", "rm", "prune"},
			},
			{
				Category:    api.ActionNet,
				Subcommands: []string{"remote"},
				SubActions:  []string{"update"},
			},
			{
				Category:    api.ActionWrite,
				Subcommands: []string{"remote"},
				SubActions:  []string{"add", "rename", "set-url", "set-head", "set-branches"},
			},
			{
				Category:    api.ActionNet,
				Subcommands: []string{"clone", "fetch", "pull", "push"},
			},
			{
				Category:    api.ActionRead,
				Subcommands: []string{"config"},
				ContainsAny: []string{
					"--get", "--get-all", "--get-regexp", "--get-urlmatch",
					"--list", "-l", "--get-color", "--get-colorbool",
				},
				NotContainsAny: []string{
					"--unset", "--unset-all", "--replace-all", "--add",
					"--remove-section", "--rename-section", "-e", "--edit",
				},
			},
			{
				Category:    api.ActionWrite,
				Safety:      api.SafetyUnsafe,
				Subcommands: []string{"config"},
				ContainsAny: []string{"--global", "--system"},
			},
			{
				Category:    api.ActionWrite,
				Subcommands: []string{"branch"},
				ContainsAny: []string{
					"-m", "-M", "--move", "-c", "-C", "--copy",
					"-u", "--set-upstream-to", "--unset-upstream", "--edit-description",
				},
			},
			{
				Category:    api.ActionRead,
				Subcommands: []string{"branch"},
				ContainsAny: []string{"-l", "--list", "--show-current"},
			},
			{
				Category:           api.ActionWrite,
				Subcommands:        []string{"branch"},
				HasExtraPositional: true,
			},
			{
				Category:    api.ActionRead,
				Subcommands: []string{"tag"},
				ContainsAny: []string{"-l", "--list", "-v", "--verify"},
			},
			{
				Category:    api.ActionWrite,
				Subcommands: []string{"tag"},
				ContainsAny: []string{"-a", "--annotate", "-s", "--sign", "-f", "--force", "-m", "--message"},
			},
			{
				Category:           api.ActionWrite,
				Subcommands:        []string{"tag"},
				HasExtraPositional: true,
			},
			{
				Category: api.ActionRead,
				Subcommands: []string{
					"status", "diff", "log", "show", "branch", "rev-parse", "ls-files",
					"remote", "tag", "ls-tree", "cat-file", "blame", "shortlog",
					"describe", "merge-base", "rev-list", "show-ref", "for-each-ref",
					"name-rev", "check-ignore", "check-attr", "grep",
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
				Subcommands: []string{"doc", "list", "env", "version", "vet"},
			},
		},
	}

	p.Rules["golangci-lint"] = CommandRule{
		DefaultCategory: api.ActionExec,
		TargetMode:      TargetsNone,
		PathFlags:       []string{"-c", "--config"},
		ArgRules: []ArgRule{
			{
				Category:    api.ActionExec,
				Subcommands: []string{"run"},
				ContainsAny: []string{"--fix"},
			},
			{
				Category:    api.ActionRead,
				Subcommands: []string{"run"},
			},
		},
	}

	p.Rules["sqlite3"] = CommandRule{
		DefaultCategory: api.ActionExec,
		TargetMode:      TargetsFirst,
		ValueFlags: []string{
			"-separator", "--separator", "-newline", "--newline",
			"-nullvalue", "--nullvalue", "-cmd", "--cmd",
			"-vfs", "--vfs", "-maxsize", "--maxsize",
		},
		PathFlags: []string{"-init", "--init"},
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

	p.Rules["gh"] = CommandRule{
		DefaultCategory: api.ActionNet,
		TargetMode:      TargetsNone,
		ValueFlags: []string{
			"-R", "--repo", "-b", "--branch", "-w", "--workflow",
			"--jq", "-q", "-t", "--template", "--json", "-L", "--limit",
			"--base", "--head", "--title", "--body", "--state", "--author",
			"--assignee", "--label", "--milestone", "--search",
			"-f", "-F", "--raw-field", "--field", "-H", "--header", "-X", "--method",
		},
		PathFlags: []string{"--body-file", "--input", "--output", "-o"},
	}

	registerPowerShellPolicyRules(&p)

	return p
}

type trackerState struct {
	virtualCWD    string
	isCWDUnknown  bool
	tmpDirTainted bool
	dirStack      []string
}

// Analyze parses the command string and returns operations for permission evaluation.
// If the command chain produces more than g.maxOperations operations or
// contains compound control-flow clauses / multi-statement inline scripts, it
// collapses them into a single summary Operation (IsCompound: true).
func (g *Guard) Analyze(commandStr string) ([]Operation, error) {
	return g.AnalyzeInDir("", commandStr)
}

// AnalyzeInDir parses commandStr starting from dir (relative to WorkspaceDir,
// or WorkspaceDir when dir is empty) and returns operations for permission
// evaluation.
func (g *Guard) AnalyzeInDir(dir, commandStr string) ([]Operation, error) {
	chain, ops, err := g.analyzeChainInDir(dir, commandStr)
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
	return g.AnalyzeDetailedInDir("", commandStr)
}

// AnalyzeDetailedInDir parses commandStr starting from dir and returns all
// individual granular operations without compound collapsing.
func (g *Guard) AnalyzeDetailedInDir(dir, commandStr string) ([]Operation, error) {
	_, ops, err := g.analyzeChainInDir(dir, commandStr)
	if err != nil {
		return nil, err
	}

	return ops, nil
}

func (g *Guard) analyzeChainInDir(dir, commandStr string) (CommandChain, []Operation, error) {
	chain, err := g.parseChain(commandStr)
	if err != nil {
		return CommandChain{}, nil, err
	}

	initialCWD := g.workspaceDir
	if strings.TrimSpace(dir) != "" {
		initialCWD = g.resolveTarget(dir, g.workspaceDir)
	}

	state := &trackerState{
		virtualCWD:   initialCWD,
		isCWDUnknown: false,
	}

	var ops []Operation

	g.analyzePipelines(chain.Pipelines, state, &ops)

	// Piping a download into a shell or interpreter is unsafe as a whole even
	// when each program looks routine on its own, so it adds an unsafe
	// operation that no per-command approval can offset.
	if chainHasDangerousCombination(chain) || HasDangerousCombination(commandStr) {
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
				failed = mergeState(input, output)
			}

			if commands[0].negated {
				output, failed = failed, output
			}

			switch op {
			case "&&":
				conditional = true
				success, failure = output, mergeState(failure, failed)
			case "||":
				conditional = true
				success, failure = mergeState(success, output), failed
			default:
				success, failure = output, failed
			}
			commands = commands[end:]
		}

		if pipeline.Operator != "&" {
			*state = success
			if conditional {
				*state = mergeState(success, failure)
			}
		}
	}
}

func isPipe(op string) bool { return op == "|" || op == "|&" }

func mergeState(a, b trackerState) trackerState {
	tainted := a.tmpDirTainted || b.tmpDirTainted
	if a.virtualCWD != b.virtualCWD || a.isCWDUnknown != b.isCWDUnknown {
		a.isCWDUnknown = true
	}

	a.tmpDirTainted = tainted

	return a
}

func (g *Guard) analyzeCommand(cmd ParsedCommand, state *trackerState, ops *[]Operation) {
	if cmd.taintsTmpDir || (cmd.Executable == "" && cmdSetsTmpDir(cmd)) {
		state.tmpDirTainted = true
	}

	effectiveExec, effectiveArgs := resolveExecutableAndArgs(cmd)
	if effectiveExec == "unset" && slices.Contains(effectiveArgs, "TMPDIR") {
		state.tmpDirTainted = true
	}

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

	if cmd.Executable == "cd" || cmd.Executable == "pushd" || cmd.Executable == "popd" {
		g.analyzeLocationCommand(cmd, state, ops)
		return
	}

	if cmd.Executable != "sudo" && cmd.SubChain != nil && countChainCommands(*cmd.SubChain) > 1 {
		sub := *state
		if cmdSetsTmpDir(cmd) {
			sub.tmpDirTainted = true
		}

		g.analyzePipelines(cmd.SubChain.Pipelines, &sub, ops)

		return
	}

	if cmd.Executable != "" ||
		cmd.execIsDynamic ||
		len(cmd.Redirects) != 0 ||
		cmd.HasCmdSubst ||
		len(cmd.SubstCommands) != 0 {
		*ops = append(*ops, g.determineOperation(cmd, state))
	}
}

func (g *Guard) analyzeLocationCommand(cmd ParsedCommand, state *trackerState, ops *[]Operation) {
	if cmd.Executable == "popd" {
		if cmd.forceUnsafe || len(cmd.Redirects) != 0 || cmd.HasCmdSubst {
			*ops = append(*ops, g.determineOperation(cmd, state))
		}

		if len(state.dirStack) == 0 {
			state.isCWDUnknown = true
			return
		}

		prev := state.dirStack[len(state.dirStack)-1]
		state.dirStack = state.dirStack[:len(state.dirStack)-1]

		if prev == "" {
			state.isCWDUnknown = true
		} else {
			state.virtualCWD = prev
			state.isCWDUnknown = false
		}

		return
	}

	literal := literalCdTarget(cmd)
	if !literal || cmd.forceUnsafe || len(cmd.Redirects) != 0 || cmd.HasCmdSubst {
		*ops = append(*ops, g.determineOperation(cmd, state))
	}

	if cmd.Executable == "pushd" {
		if state.isCWDUnknown {
			state.dirStack = append(state.dirStack, "")
		} else {
			state.dirStack = append(state.dirStack, state.virtualCWD)
		}
	}

	if literal {
		g.applyCdCommand(cmd, state)
	} else {
		state.isCWDUnknown = true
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
		(!strings.HasPrefix(target, "~") || hasTildePrefix(target))
}

func (g *Guard) applyCdCommand(cmd ParsedCommand, state *trackerState) {
	targetDir := "~"
	if len(cmd.Args) > 0 {
		targetDir = cmd.Args[0]
	}

	if hasTildePrefix(targetDir) && g.homeDir == "" {
		state.isCWDUnknown = true
		return
	}

	if !state.isCWDUnknown {
		state.virtualCWD = g.resolveTarget(targetDir, state.virtualCWD)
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

	effectiveCmd := resolveEffectiveCommand(&cmd)
	effectiveExec, effectiveArgs := effectiveCmd.Executable, effectiveCmd.Args

	rule, hasRule := g.policy.Rules[effectiveExec]
	if cmd.Executable == "cd" && literalCdTarget(cmd) && !hasRule {
		rule = CommandRule{DefaultCategory: api.ActionRead, TargetMode: TargetsNone}
		hasRule = true
	}

	// Determine Action
	var action api.ActionType
	var ruleSafety api.SafetyLevel
	var substCmds []ParsedCommand

	hasEval := effectiveExec == "eval"
	hasSubst := cmd.HasCmdSubst
	hasDynamicExec := cmd.execIsDynamic

	for curr := &cmd; curr != nil; curr = curr.SubCommand {
		substCmds = append(substCmds, curr.SubstCommands...)

		if curr.Executable == "eval" {
			hasEval = true
		}

		if curr.HasCmdSubst {
			hasSubst = true
		}

		if curr.execIsDynamic {
			hasDynamicExec = true
		}
	}

	hasOpaqueSubst := hasSubst && len(substCmds) == 0
	hasCodeExecSubst := hasSubst && isCodeExecWithSubst(cmd, effectiveExec)
	forceExecUnknown := hasEval || hasDynamicExec || hasOpaqueSubst || hasCodeExecSubst

	switch {
	case forceExecUnknown:
		action = api.ActionExec
	case hasPathSep(effectiveExec):
		action = api.ActionExec
	case hasRule && effectiveExec == "sqlite3":
		action = classifySqlite3(rule, effectiveCmd)
	case hasRule:
		action, ruleSafety = matchRule(rule, effectiveArgs)
	default:
		action = g.policy.DefaultCategory
	}

	// Collect write and input redirections across the wrapper hierarchy
	var writeRedirs []Redirect
	var readRedirs []Redirect
	currRedir := &cmd
	for currRedir != nil {
		for _, redir := range currRedir.Redirects {
			if !redir.IsDynamic && fsutils.NormalizePath(redir.Target) == "/dev/null" {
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
		isTmpDir  bool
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
			isTmpDir:  redir.isTmpDir,
			forAction: redirAction,
		})
	}

	for _, redir := range readRedirs {
		checks = append(checks, PathCheck{
			path:      redir.Target,
			isDynamic: redir.IsDynamic,
			isTmpDir:  redir.isTmpDir,
			forAction: api.ActionRead,
		})
	}

	// Declarative command-aware target extraction
	for _, t := range extractTargets(rule, hasRule, cmd) {
		targetAction := action
		if t.actionOverride != "" {
			targetAction = t.actionOverride
		}

		checks = append(checks, PathCheck{
			path:      t.Path,
			isDynamic: t.IsDynamic,
			isTmpDir:  t.isTmpDir,
			forAction: targetAction,
		})
	}

	var op Operation

	minSafety := api.SafetySafe
	if hasRule && rule.DefaultSafety != "" {
		minSafety = rule.DefaultSafety
	}

	if ruleSafety != "" && ruleSafety.Severity() > minSafety.Severity() {
		minSafety = ruleSafety
	}

	if cmd.forceUnsafe {
		minSafety = api.SafetyUnsafe

		if action == api.ActionUnknown {
			action = api.ActionExec
		}
	}

	if len(checks) == 0 {
		safety := minSafety

		switch {
		case action == api.ActionDelete:
			safety = api.SafetyUnsafe
		case action == api.ActionNet:
			if api.SafetyUnknown.Severity() > safety.Severity() {
				safety = api.SafetyUnknown
			}

			if !state.isCWDUnknown {
				if s := g.evaluatePath(state.virtualCWD, action); s.Severity() > safety.Severity() {
					safety = s
				}
			}
		case action == api.ActionExec && forceExecUnknown:
			if api.SafetyUnknown.Severity() > safety.Severity() {
				safety = api.SafetyUnknown
			}
		case state.isCWDUnknown:
			if api.SafetyUnknown.Severity() > safety.Severity() {
				safety = api.SafetyUnknown
			}
		default:
			pathToCheck := state.virtualCWD
			if action == api.ActionExec && hasPathSep(effectiveExec) {
				pathToCheck = g.resolveTarget(effectiveExec, state.virtualCWD)
			}

			if s := g.evaluatePath(pathToCheck, action); s.Severity() > safety.Severity() {
				safety = s
			}
		}

		pathToReport := state.virtualCWD
		if action == api.ActionExec && hasPathSep(effectiveExec) {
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
		worstSafety := minSafety
		if (action == api.ActionExec && forceExecUnknown) || action == api.ActionNet {
			if api.SafetyUnknown.Severity() > worstSafety.Severity() {
				worstSafety = api.SafetyUnknown
			}
		}

		var chosenPath string

		tmpDirTrusted := g.privateTempDir && !state.tmpDirTainted && !cmdSetsTmpDir(cmd)

		for _, check := range checks {
			var resolved string

			var safety api.SafetyLevel

			switch {
			case check.isTmpDir &&
				tmpDirTrusted &&
				(check.forAction == api.ActionRead ||
					check.forAction == api.ActionWrite ||
					(check.forAction == api.ActionDelete && hasNonEmptyTmpDirSubpath(check.path))):
				resolved = check.path
				safety = api.SafetySafe
			case action == api.ActionDelete:
				safety = api.SafetyUnsafe

				if !state.isCWDUnknown && !check.isDynamic && check.path != "" {
					resolved = g.resolveTarget(check.path, state.virtualCWD)
					if g.isSafeWriteDirDelete(resolved) {
						safety = api.SafetySafe
					}
				}
			case state.isCWDUnknown || check.isDynamic || check.path == "" ||
				(hasTildePrefix(check.path) && g.homeDir == ""):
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
	if len(substCmds) > 0 {
		subState := *state
		if cmdSetsTmpDir(cmd) {
			subState.tmpDirTainted = true
		}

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

// resolveEffectiveCommand unpacks wrapper commands recursively.
func resolveEffectiveCommand(cmd *ParsedCommand) *ParsedCommand {
	curr := cmd
	for curr.SubCommand != nil {
		curr = curr.SubCommand
	}

	return curr
}

// resolveExecutableAndArgs unpacks wrapper commands recursively.
func resolveExecutableAndArgs(cmd ParsedCommand) (string, []string) {
	curr := resolveEffectiveCommand(&cmd)

	return curr.Executable, curr.Args
}

func cmdSetsTmpDir(cmd ParsedCommand) bool {
	for curr := &cmd; curr != nil; curr = curr.SubCommand {
		for _, env := range curr.Env {
			if env.Name == "TMPDIR" {
				return true
			}
		}
	}

	return false
}

func hasNonEmptyTmpDirSubpath(tmpPath string) bool {
	sub, ok := strings.CutPrefix(tmpPath, "$TMPDIR")
	if !ok {
		return false
	}

	cleaned := path.Clean("/" + strings.ReplaceAll(sub, "\\", "/"))

	return cleaned != "/"
}

var sqliteAttachPattern = regexp.MustCompile(`(?i)\battach\b`)

func classifySqlite3(rule CommandRule, cmd *ParsedCommand) api.ActionType {
	if cmd == nil {
		return rule.DefaultCategory
	}

	args := cmd.Args
	argsDyn := cmd.ArgsIsDynamic
	isDyn := func(i int) bool {
		return i >= 0 && i < len(argsDyn) && argsDyn[i]
	}

	hasReadonly := false
	endOfFlags := false

	var posIdxs []int

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOfFlags {
			if arg == "--" {
				endOfFlags = true
				continue
			}

			if strings.HasPrefix(arg, "-") && arg != "-" {
				if isDyn(i) {
					return api.ActionExec
				}

				norm := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")

				flagName, _, _ := strings.Cut(norm, "=")
				if flagName == "cmd" || flagName == "init" {
					return api.ActionExec
				}

				if arg == "-readonly" || arg == "--readonly" {
					hasReadonly = true
					continue
				}

				if nextIdx, ok := matchValueFlag(rule.ValueFlags, args, i, rule.CaseInsensitive); ok {
					i = nextIdx
					continue
				}

				continue
			}
		}

		posIdxs = append(posIdxs, i)
	}

	if !hasReadonly || len(posIdxs) < 2 {
		return api.ActionExec
	}

	if strings.TrimSpace(args[posIdxs[0]]) == "" {
		return api.ActionExec
	}

	for _, idx := range posIdxs[1:] {
		if isDyn(idx) || isUnsafeSqliteSQL(args[idx]) {
			return api.ActionExec
		}
	}

	return api.ActionRead
}

func isUnsafeSqliteSQL(sql string) bool {
	normalized := strings.ReplaceAll(sql, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	for line := range strings.SplitSeq(normalized, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), ".") {
			return true
		}
	}

	return sqliteAttachPattern.MatchString(sql)
}

func isCodeExecWithSubst(cmd ParsedCommand, effectiveExec string) bool {
	if effectiveExec == "source" || effectiveExec == "." {
		return true
	}

	for curr := &cmd; curr != nil; curr = curr.SubCommand {
		if !curr.HasCmdSubst {
			continue
		}

		base := filepath.Base(curr.Executable)
		if scriptShells[base] && slices.ContainsFunc(curr.Args, shellCommandFlag.MatchString) {
			return true
		}
	}

	return false
}

var testUnaryFilePredicates = map[string]bool{
	"-b": true, "-c": true, "-d": true, "-e": true, "-f": true,
	"-g": true, "-G": true, "-h": true, "-k": true, "-L": true,
	"-N": true, "-O": true, "-p": true, "-r": true, "-s": true,
	"-S": true, "-u": true, "-w": true, "-x": true,
}

var testBinaryFileOperators = map[string]bool{
	"-nt": true, "-ot": true, "-ef": true,
}

func extractTestPredicateTargets(exec string, args []string, targetAt func(int) TargetArg) []TargetArg {
	end := len(args)
	if exec == "[" && end > 0 && args[end-1] == "]" {
		end--
	}

	var targets []TargetArg

	for i := 0; i < end; i++ {
		arg := args[i]

		if testUnaryFilePredicates[arg] && i+1 < end {
			targets = append(targets, targetAt(i+1))
			i++

			continue
		}

		if testBinaryFileOperators[arg] {
			if i > 0 {
				targets = append(targets, targetAt(i-1))
			}

			if i+1 < end {
				targets = append(targets, targetAt(i+1))
				i++
			}
		}
	}

	return targets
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
	argsTmp := curr.argsTmpDir
	argsArrCont := curr.argsIsArrayCont

	isDyn := func(i int) bool {
		return i >= 0 && i < len(argsDyn) && argsDyn[i]
	}

	isArrCont := func(i int) bool {
		return i >= 0 && i < len(argsArrCont) && argsArrCont[i]
	}

	tmpAt := func(i int) tmpDirArg {
		if i >= 0 && i < len(argsTmp) {
			return argsTmp[i]
		}

		return tmpDirArg{}
	}

	targetAt := func(i int) TargetArg {
		if tmp := tmpAt(i); tmp.whole != "" {
			return TargetArg{Path: tmp.whole, IsDynamic: isDyn(i), isTmpDir: true, isArrayCont: isArrCont(i)}
		}

		return TargetArg{Path: args[i], IsDynamic: isDyn(i), isArrayCont: isArrCont(i)}
	}

	if len(args) == 0 {
		return nil
	}

	if rule.TargetMode == TargetsTestPredicates {
		return extractTestPredicateTargets(curr.Executable, args, targetAt)
	}

	// TargetsPredicateStop (e.g. find): collect path arguments before the first
	// "-" predicate or expression operator token.
	if rule.TargetMode == TargetsPredicateStop {
		var targets []TargetArg

		for i := 0; i < len(args); i++ {
			arg := args[i]
			if slices.Contains(rule.PathFlags, arg) && i+1 < len(args) {
				i++
				targets = append(targets, targetAt(i))

				continue
			}

			if strings.HasPrefix(arg, "-") || arg == "(" || arg == ")" || arg == "!" || arg == "," {
				break
			}

			targets = append(targets, targetAt(i))
		}

		return targets
	}

	var targets []TargetArg
	var beforeDash []TargetArg
	var afterDash []TargetArg
	var destTargets []TargetArg
	hasExplicitPatternOrScript := false
	endOfFlags := false
	subcmd := ""

	var subPathFlags []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOfFlags {
			if arg == "--" {
				endOfFlags = true
				continue
			}

			matchedPath, nextIdx, ok := matchPathFlag(
				rule.PathFlags, args, i, isDyn, tmpAt, rule.CaseInsensitive,
			)
			if ok {
				addFlagTarget := func(t TargetArg) {
					if t.Path == "" {
						return
					}

					if rule.TargetMode == TargetsReadSourcesWriteDest && strings.EqualFold(arg, "-Destination") {
						t.actionOverride = api.ActionWrite
						destTargets = append(destTargets, t)

						return
					}

					if rule.TargetMode == TargetsReadSourcesWriteDest {
						t.actionOverride = api.ActionRead
					}

					targets = append(targets, t)
				}

				addFlagTarget(matchedPath)

				if nextIdx > i {
					for nextIdx+1 < len(args) && isArrCont(nextIdx+1) {
						nextIdx++
						if args[nextIdx] != "-" || isDyn(nextIdx) {
							addFlagTarget(targetAt(nextIdx))
						}
					}
				}

				if isPatternOrScriptFlag(arg, rule.CaseInsensitive) {
					hasExplicitPatternOrScript = true
				}
				i = nextIdx

				continue
			}

			matchedPath, nextIdx, ok = matchPathFlag(
				subPathFlags, args, i, isDyn, tmpAt, rule.CaseInsensitive,
			)
			if ok {
				if matchedPath.Path != "" {
					targets = append(targets, matchedPath)
				}

				if nextIdx > i {
					for nextIdx+1 < len(args) && isArrCont(nextIdx+1) {
						nextIdx++
						if args[nextIdx] != "-" || isDyn(nextIdx) {
							targets = append(targets, targetAt(nextIdx))
						}
					}
				}
				i = nextIdx

				continue
			}

			if nextIdx, ok := matchValueFlag(rule.ValueFlags, args, i, rule.CaseInsensitive); ok {
				if nextIdx > i {
					for nextIdx+1 < len(args) && isArrCont(nextIdx+1) {
						nextIdx++
					}
				}

				if isPatternOrScriptFlag(arg, rule.CaseInsensitive) {
					hasExplicitPatternOrScript = true
				}
				i = nextIdx

				continue
			}

			if matchSwitchFlag(rule.SwitchFlags, arg, rule.CaseInsensitive) {
				continue
			}
			// Handle BSD sed -i '' empty backup suffix
			if arg == "-i" && i+1 < len(args) && args[i+1] == "" {
				i++
				continue
			}

			if strings.HasPrefix(arg, "-") || (rule.SlashFlags && strings.HasPrefix(arg, "/")) {
				continue
			}
		}

		if endOfFlags {
			afterDash = append(afterDash, targetAt(i))
		} else {
			if subcmd == "" && (len(rule.SubcommandModes) > 0 || len(rule.SubcommandPathFlags) > 0) {
				subcmd = arg
				subPathFlags = rule.SubcommandPathFlags[subcmd]
			}
			beforeDash = append(beforeDash, targetAt(i))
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
		return slices.Concat(targets, destTargets)
	case TargetsAfterDashDash:
		return append(targets, afterDash...)
	case TargetsAfterDashDashOrPaths:
		if endOfFlags {
			return append(targets, afterDash...)
		}

		out := slices.Concat(targets, destTargets)

		for _, t := range beforeDash {
			if isGitRevisionRange(t.Path) {
				continue
			}

			out = append(out, t)
		}

		return out
	case TargetsSkipFirst:
		if !hasExplicitPatternOrScript && len(positional) > 0 {
			skip := 1
			for skip < len(positional) && positional[skip].isArrayCont {
				skip++
			}

			return append(targets, positional[skip:]...)
		}

		return append(targets, positional...)
	case TargetsFirst:
		if len(positional) > 0 {
			targets = append(targets, positional[0])
			for k := 1; k < len(positional) && positional[k].isArrayCont; k++ {
				targets = append(targets, positional[k])
			}
		}

		return targets
	case TargetsLast:
		if len(positional) > 0 {
			return append(targets, positional[len(positional)-1])
		}

		return targets
	case TargetsReadSourcesWriteDest:
		out := slices.Concat(targets, destTargets)

		if len(destTargets) > 0 {
			for i := range positional {
				positional[i].actionOverride = api.ActionRead
				out = append(out, positional[i])
			}

			return out
		}

		if len(positional) >= 2 {
			for i := range len(positional) - 1 {
				positional[i].actionOverride = api.ActionRead
				out = append(out, positional[i])
			}

			last := positional[len(positional)-1]
			last.actionOverride = api.ActionWrite

			return append(out, last)
		}

		if len(positional) == 1 {
			positional[0].actionOverride = api.ActionRead
			return append(out, positional[0])
		}

		return out
	case TargetsPathLike:
		out := slices.Concat(targets, destTargets)

		for _, t := range positional {
			if looksLikePathTarget(t) {
				out = append(out, t)
			}
		}

		return out
	default: // TargetsAll
		out := slices.Concat(targets, destTargets, positional)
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
	if t.isTmpDir {
		return true
	}

	p := strings.TrimSpace(t.Path)
	if p == "" {
		return false
	}

	if t.IsDynamic && isKnownPathEnvRef(p) {
		return true
	}

	return hasPathSep(p) || strings.HasPrefix(p, ".") || strings.HasPrefix(p, "~")
}

var knownPathEnvVars = map[string]bool{
	"HOME":            true,
	"USERPROFILE":     true,
	"APPDATA":         true,
	"LOCALAPPDATA":    true,
	"TEMP":            true,
	"TMP":             true,
	"TMPDIR":          true,
	"SYSTEMROOT":      true,
	"WINDIR":          true,
	"SYSTEMDRIVE":     true,
	"PROGRAMFILES":    true,
	"PROGRAMDATA":     true,
	"PUBLIC":          true,
	"XDG_CONFIG_HOME": true,
	"XDG_DATA_HOME":   true,
	"XDG_STATE_HOME":  true,
	"XDG_CACHE_HOME":  true,
	"XDG_RUNTIME_DIR": true,
}

func isKnownPathEnvRef(raw string) bool {
	s := strings.Trim(strings.TrimSpace(raw), `"'`)
	if !strings.HasPrefix(s, "$") {
		return false
	}

	s = strings.TrimPrefix(s, "$")
	s = strings.TrimPrefix(s, "{")
	s = strings.TrimSuffix(s, "}")

	upper := strings.ToUpper(s)
	upper = strings.TrimPrefix(upper, "ENV:")

	return knownPathEnvVars[upper]
}

func matchPathFlag(
	pathFlags []string,
	args []string,
	idx int,
	isDyn func(int) bool,
	tmpAt func(int) tmpDirArg,
	caseInsensitive bool,
) (TargetArg, int, bool) {
	arg := args[idx]
	for _, pf := range pathFlags {
		if flagEqual(arg, pf, caseInsensitive) {
			if idx+1 < len(args) {
				if args[idx+1] == "-" && !isDyn(idx+1) {
					return TargetArg{}, idx + 1, true
				}

				if tmp := tmpAt(idx + 1); tmp.whole != "" {
					return TargetArg{Path: tmp.whole, IsDynamic: isDyn(idx + 1), isTmpDir: true}, idx + 1, true
				}

				return TargetArg{Path: args[idx+1], IsDynamic: isDyn(idx + 1)}, idx + 1, true
			}

			return TargetArg{}, idx, true
		}

		if strings.HasPrefix(pf, "--") {
			if after, ok := strings.CutPrefix(arg, pf+"="); ok {
				if tmp := tmpAt(idx); tmp.afterEq != "" {
					return TargetArg{Path: tmp.afterEq, IsDynamic: isDyn(idx), isTmpDir: true}, idx, true
				}

				return TargetArg{Path: after, IsDynamic: isDyn(idx)}, idx, true
			}
		} else if len(pf) == 2 && pf[0] == '-' && strings.HasPrefix(arg, pf) && len(arg) > 2 {
			if tmp := tmpAt(idx); tmp.afterFlag != "" {
				return TargetArg{Path: tmp.afterFlag, IsDynamic: isDyn(idx), isTmpDir: true}, idx, true
			}

			return TargetArg{Path: arg[2:], IsDynamic: isDyn(idx)}, idx, true
		}
	}

	return TargetArg{}, idx, false
}

func matchValueFlag(valueFlags []string, args []string, idx int, caseInsensitive bool) (int, bool) {
	arg := args[idx]
	for _, vf := range valueFlags {
		if flagEqual(arg, vf, caseInsensitive) {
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

func matchSwitchFlag(switchFlags []string, arg string, caseInsensitive bool) bool {
	for _, sf := range switchFlags {
		if flagEqual(arg, sf, caseInsensitive) {
			return true
		}
	}

	return false
}

func flagEqual(a, b string, caseInsensitive bool) bool {
	if caseInsensitive {
		return strings.EqualFold(a, b)
	}

	return a == b
}

func isPatternOrScriptFlag(arg string, caseInsensitive bool) bool {
	if caseInsensitive && strings.EqualFold(arg, "-Pattern") {
		return true
	}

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
	if strings.TrimSpace(cmdStr) == "" || strings.TrimSpace(g.workspaceDir) == "" {
		return false
	}

	chain, err := g.parseChain(cmdStr)
	if err != nil {
		return false
	}

	return chainTouchesProtectedPath(chain, g.workspaceDir, g.homeDir)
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

// matchRule evaluates a CommandRule against the given arguments and returns the
// matched ActionType along with any rule-specific minimum SafetyLevel.
func matchRule(rule CommandRule, args []string) (api.ActionType, api.SafetyLevel) {
	subcmd, subAction, hasExtraPositional := findSubcommandAndPositionals(rule, args)
	for _, argRule := range rule.ArgRules {
		if matchesArgRule(subcmd, subAction, hasExtraPositional, args, argRule, rule.CaseInsensitive) {
			return argRule.Category, argRule.Safety
		}
	}

	return rule.DefaultCategory, ""
}

// matchesArgRule checks if args satisfy an ArgRule's conditions.
func matchesArgRule(
	subcmd string,
	subAction string,
	hasExtraPositional bool,
	args []string,
	argRule ArgRule,
	caseInsensitive bool,
) bool {
	if len(argRule.Subcommands) > 0 {
		if subcmd == "" || !containsToken(argRule.Subcommands, subcmd, caseInsensitive) {
			return false
		}
	}

	if len(argRule.SubActions) > 0 {
		if subAction == "" || !containsToken(argRule.SubActions, subAction, caseInsensitive) {
			return false
		}
	}

	if argRule.HasExtraPositional && !hasExtraPositional {
		return false
	}

	if len(argRule.ContainsAny) > 0 {
		if !containsAny(args, argRule.ContainsAny, caseInsensitive) {
			return false
		}
	}

	if len(argRule.ContainsAll) > 0 {
		if !containsAll(args, argRule.ContainsAll, caseInsensitive) {
			return false
		}
	}

	if len(argRule.NotContainsAny) > 0 {
		if containsAny(args, argRule.NotContainsAny, caseInsensitive) {
			return false
		}
	}

	return true
}

func findSubcommand(rule CommandRule, args []string) string {
	subcmd, _, _ := findSubcommandAndPositionals(rule, args)
	return subcmd
}

func findSubcommandAndPositionals(rule CommandRule, args []string) (subcmd, subAction string, hasExtraPositional bool) {
	var pos []string

	endOfFlags := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOfFlags {
			if arg == "--" {
				endOfFlags = true
				continue
			}

			if containsToken(rule.PathFlags, arg, rule.CaseInsensitive) ||
				containsToken(rule.ValueFlags, arg, rule.CaseInsensitive) {
				i++
				continue
			}

			if strings.HasPrefix(arg, "-") || (rule.SlashFlags && strings.HasPrefix(arg, "/")) {
				continue
			}
		}

		pos = append(pos, arg)
	}

	if len(pos) > 0 {
		subcmd = pos[0]
	}

	if len(pos) > 1 {
		subAction = pos[1]
		hasExtraPositional = true
	}

	return subcmd, subAction, hasExtraPositional
}

func isGitRevisionRange(arg string) bool {
	if arg == "" || hasPathSep(arg) || strings.HasPrefix(arg, ".") {
		return false
	}

	return strings.Contains(arg, "..")
}

func containsToken(list []string, target string, caseInsensitive bool) bool {
	if !caseInsensitive {
		return slices.Contains(list, target)
	}

	for _, item := range list {
		if strings.EqualFold(item, target) {
			return true
		}
	}

	return false
}

func containsAny(args []string, targets []string, caseInsensitive bool) bool {
	for _, target := range targets {
		if containsToken(args, target, caseInsensitive) {
			return true
		}

		if strings.HasPrefix(target, "-") || strings.HasPrefix(target, "/") {
			prefix := target + "="
			colonPrefix := target + ":"

			for _, arg := range args {
				if hasPrefixCase(arg, prefix, caseInsensitive) ||
					(strings.HasPrefix(target, "/") && hasPrefixCase(arg, colonPrefix, caseInsensitive)) {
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

func containsAll(args []string, targets []string, caseInsensitive bool) bool {
	for _, target := range targets {
		if !containsToken(args, target, caseInsensitive) {
			return false
		}
	}

	return true
}

func hasPrefixCase(s, prefix string, caseInsensitive bool) bool {
	if !caseInsensitive {
		return strings.HasPrefix(s, prefix)
	}

	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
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

	return chainTouchesProtectedPath(chain, wsRoot, homeDir)
}

func chainTouchesProtectedPath(chain CommandChain, wsRoot, homeDir string) bool {
	wsClean := fsutils.NormalizePath(wsRoot)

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
		if curr.Executable != "" &&
			!isSystemBinaryPath(curr.Executable) &&
			tokenTouchesProtectedPath(curr.Executable, wsClean, homeDir) {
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

func isBareProtectedToken(token string) bool {
	if guard.IsSecretEnvFile(token) || fsutils.NameEqual(token, "WORKSPACE.md") {
		return true
	}

	for _, d := range guard.DefaultProtectedDirs {
		if fsutils.NameEqual(token, d) {
			return true
		}
	}

	for _, f := range guard.ProtectedWorkspaceWriteFiles {
		if fsutils.NameEqual(token, f) {
			return true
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

	isBareProtected := isBareProtectedToken(token)

	if !hasPathSep(token) && !strings.Contains(token, "~") && !isBareProtected {
		return false
	}

	resolved := fsutils.ExpandAndCleanPath(token, wsClean, homeDir)

	return guard.IsProtectedTarget(resolved, wsClean, homeDir)
}

var scriptInterpreters = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true,
	"pwsh": true, "powershell": true,
	"python": true, "python2": true, "python3": true,
	"node": true, "nodejs": true, "bun": true, "deno": true,
	"ruby": true, "perl": true, "awk": true,
}

var systemBinaryDirs = []string{
	"/bin",
	"/usr/bin",
	"/sbin",
	"/usr/sbin",
	"/usr/local/bin",
	"/opt/homebrew/bin",
	"/opt/local/bin",
}

var nonScriptRuntimeSubcommands = map[string]bool{
	"install": true, "i": true, "add": true, "remove": true, "rm": true,
	"update": true, "outdated": true, "pm": true, "test": true, "build": true,
	"fmt": true, "lint": true, "check": true, "compile": true, "info": true,
	"upgrade": true, "completions": true, "types": true, "doc": true,
	"repl": true, "task": true, "x": true, "eval": true, "exec": true,
	"serve": true, "init": true, "create": true, "link": true, "unlink": true,
	"publish": true, "audit": true, "why": true, "patch": true, "bench": true,
	"coverage": true, "jupyter": true, "vendor": true, "uninstall": true,
}

var scriptFileExtensions = map[string]bool{
	".ts": true, ".tsx": true, ".js": true, ".jsx": true,
	".mjs": true, ".mts": true, ".cjs": true, ".cts": true,
}

// ExtractScriptPaths parses cmdStr using the Guard's configured shell flavor
// and returns deduplicated local script paths invoked directly or via common
// script interpreters.
func (g *Guard) ExtractScriptPaths(cmdStr string) []string {
	return g.ExtractScriptPathsInDir("", cmdStr)
}

// ExtractScriptPathsInDir parses cmdStr starting from dir using the Guard's
// configured shell flavor and returns deduplicated local script paths.
func (g *Guard) ExtractScriptPathsInDir(dir, cmdStr string) []string {
	cmdStr = strings.TrimSpace(cmdStr)
	if cmdStr == "" {
		return nil
	}

	chain, err := g.parseChain(cmdStr)
	if err != nil {
		return nil
	}

	return extractScriptPathsFromChain(dir, chain)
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

	return extractScriptPathsFromChain("", chain)
}

func extractScriptPathsFromChain(dir string, chain CommandChain) []string {
	var candidates []string

	var dirStack []string

	var collect func(ch CommandChain, cwd string, cwdKnown bool) (string, bool)
	collect = func(ch CommandChain, cwd string, cwdKnown bool) (string, bool) {
		for _, p := range ch.Pipelines {
			for _, cmd := range p.Commands {
				if cmd.group != nil {
					cwd, cwdKnown = collect(*cmd.group, cwd, cwdKnown)
				}

				if cmd.Subshell != nil {
					collect(*cmd.Subshell, cwd, cwdKnown)
					continue
				}

				if cmd.SubChain != nil {
					collect(*cmd.SubChain, cwd, cwdKnown)
				}

				if nextCwd, nextKnown, isLoc := trackChainLocation(cmd, cwd, cwdKnown, &dirStack); isLoc {
					cwd, cwdKnown = nextCwd, nextKnown
					continue
				}

				if cand := scriptCandidateFromCommand(cmd); cand != "" {
					cand = resolveChainScriptPath(cand, cwd, cwdKnown)
					if !slices.Contains(candidates, cand) {
						candidates = append(candidates, cand)
					}
				}
			}
		}

		return cwd, cwdKnown
	}

	collect(chain, strings.TrimSpace(dir), true)

	return candidates
}

func trackChainLocation(cmd ParsedCommand, cwd string, cwdKnown bool, dirStack *[]string) (string, bool, bool) {
	if cmd.SubCommand != nil {
		return cwd, cwdKnown, false
	}

	execName := strings.TrimSpace(cmd.Executable)
	switch execName {
	case "popd":
		if len(*dirStack) == 0 {
			return "", false, true
		}

		prev := (*dirStack)[len(*dirStack)-1]
		*dirStack = (*dirStack)[:len(*dirStack)-1]

		if prev == "" {
			return "", false, true
		}

		return prev, true, true
	case "pushd":
		if cwdKnown {
			*dirStack = append(*dirStack, cwd)
		} else {
			*dirStack = append(*dirStack, "")
		}
	case "cd":
	default:
		return cwd, cwdKnown, false
	}

	if cmd.HasCmdSubst {
		return "", false, true
	}

	for i, arg := range cmd.Args {
		if arg == "--" {
			if i+1 >= len(cmd.Args) {
				return "", false, true
			}

			arg = cmd.Args[i+1]
			dyn := i+1 < len(cmd.ArgsIsDynamic) && cmd.ArgsIsDynamic[i+1]

			return nextCwdFromArg(arg, dyn, cwd, cwdKnown)
		}

		if strings.HasPrefix(arg, "-") {
			if arg == "-" {
				return "", false, true
			}

			continue
		}

		dyn := i < len(cmd.ArgsIsDynamic) && cmd.ArgsIsDynamic[i]

		return nextCwdFromArg(arg, dyn, cwd, cwdKnown)
	}

	return "", false, true
}

func nextCwdFromArg(arg string, dyn bool, cwd string, cwdKnown bool) (string, bool, bool) {
	if dyn || arg == "" {
		return "", false, true
	}

	norm := fsutils.NormalizePath(arg)
	if filepath.IsAbs(norm) || strings.HasPrefix(norm, "~") {
		return norm, true, true
	}

	if !cwdKnown {
		return "", false, true
	}

	if cwd == "" || cwd == "." {
		return norm, true, true
	}

	return fsutils.ExpandAndCleanPath(arg, cwd, ""), true, true
}

func resolveChainScriptPath(cand, cwd string, cwdKnown bool) string {
	norm := fsutils.NormalizePath(cand)

	if !cwdKnown || cwd == "" || cwd == "." || filepath.IsAbs(norm) || strings.HasPrefix(norm, "~") {
		if filepath.IsAbs(norm) {
			return norm
		}

		return cand
	}

	return fsutils.ExpandAndCleanPath(cand, cwd, "")
}

func isSystemBinaryPath(execName string) bool {
	slash := strings.ReplaceAll(strings.TrimSpace(execName), `\`, "/")
	if slash == "" {
		return false
	}

	if len(slash) >= 3 && isDriveLetter(slash[0]) && slash[1] == ':' && slash[2] == '/' {
		rest := strings.ToLower(path.Clean(slash[2:]))
		for _, prefix := range windowsSystemBinaryPrefixes {
			if strings.HasPrefix(rest, prefix) {
				return true
			}
		}

		return false
	}

	if !filepath.IsAbs(execName) && !strings.HasPrefix(slash, "/") {
		return false
	}

	dir := path.Dir(path.Clean(slash))

	return slices.Contains(systemBinaryDirs, dir)
}

var windowsSystemBinaryPrefixes = []string{
	"/windows/system32/",
	"/windows/syswow64/",
	"/windows/systemapps/",
	"/program files/",
	"/program files (x86)/",
}

func isDriveLetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isShortFlagBundleWith(arg string, target byte) bool {
	if len(arg) < 2 || arg[0] != '-' || arg[1] == '-' {
		return false
	}

	return strings.IndexByte(arg[1:], target) >= 0
}

func scriptCandidateFromCommand(cmd ParsedCommand) string {
	curr := &cmd
	for curr.SubCommand != nil {
		curr = curr.SubCommand
	}

	execName := strings.TrimSpace(curr.Executable)
	if execName == "" || curr.HasCmdSubst || curr.execIsDynamic {
		return ""
	}

	if execName == "." || execName == "source" {
		if len(curr.Args) == 0 {
			return ""
		}

		if len(curr.ArgsIsDynamic) > 0 && curr.ArgsIsDynamic[0] {
			return ""
		}

		return curr.Args[0]
	}

	execName, base := normalizeScriptExec(execName)

	if isSystemBinaryPath(execName) {
		if !scriptInterpreters[base] {
			return ""
		}
	} else if hasPathSep(execName) || strings.HasPrefix(execName, ".") {
		return execName
	}

	if !scriptInterpreters[base] {
		return ""
	}

	switch base {
	case "awk":
		return awkScriptCandidate(curr)
	case "bun", "deno":
		return runtimeScriptCandidate(curr)
	case "pwsh", "powershell":
		return pwshScriptCandidate(curr)
	case "sh", "bash", "zsh", "dash", "ksh":
		return shellScriptCandidate(curr)
	case "python", "python2", "python3":
		return pythonScriptCandidate(curr)
	case "node", "nodejs":
		return nodeScriptCandidate(curr)
	case "ruby", "perl":
		return rubyPerlScriptCandidate(curr)
	default:
		return ""
	}
}

func pwshScriptCandidate(curr *ParsedCommand) string {
	for i := 0; i < len(curr.Args); i++ {
		arg := curr.Args[i]
		dyn := i < len(curr.ArgsIsDynamic) && curr.ArgsIsDynamic[i]

		if after, ok := strings.CutPrefix(arg, "-"); ok {
			low := strings.ToLower(after)
			if isPowerShellAbbrev(low, "file") && i+1 < len(curr.Args) {
				if i+1 < len(curr.ArgsIsDynamic) && curr.ArgsIsDynamic[i+1] {
					return ""
				}

				return curr.Args[i+1]
			}

			if isPwshCommandParam(arg) || isPwshEncodedCommandParam(arg) {
				return ""
			}

			continue
		}

		if dyn {
			return ""
		}

		return arg
	}

	return ""
}

func awkScriptCandidate(curr *ParsedCommand) string {
	for i := 0; i < len(curr.Args); i++ {
		arg := curr.Args[i]
		if arg == "-f" && i+1 < len(curr.Args) {
			if i+1 < len(curr.ArgsIsDynamic) && curr.ArgsIsDynamic[i+1] {
				return ""
			}

			return curr.Args[i+1]
		}
	}

	return ""
}

func shellScriptCandidate(curr *ParsedCommand) string {
	afterDoubleDash := false

	for i := 0; i < len(curr.Args); i++ {
		arg := curr.Args[i]
		dyn := i < len(curr.ArgsIsDynamic) && curr.ArgsIsDynamic[i]

		if !afterDoubleDash {
			if arg == "--" {
				afterDoubleDash = true
				continue
			}

			if arg == "-" {
				return ""
			}

			if strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "+") {
				if isShortFlagBundleWith(arg, 'c') || isShortFlagBundleWith(arg, 's') {
					return ""
				}

				if arg == "+o" ||
					(isShortFlagBundleWith(arg, 'o') && strings.HasSuffix(arg, "o")) ||
					arg == "--rcfile" ||
					arg == "--init-file" {
					i++
				}

				continue
			}
		}

		if dyn {
			return ""
		}

		return arg
	}

	return ""
}

func pythonScriptCandidate(curr *ParsedCommand) string {
	afterDoubleDash := false

	for i := 0; i < len(curr.Args); i++ {
		arg := curr.Args[i]
		dyn := i < len(curr.ArgsIsDynamic) && curr.ArgsIsDynamic[i]

		if !afterDoubleDash {
			if arg == "--" {
				afterDoubleDash = true
				continue
			}

			if arg == "-" {
				return ""
			}

			if strings.HasPrefix(arg, "-") {
				if arg == "-c" || arg == "-m" ||
					isShortFlagBundleWith(arg, 'c') || isShortFlagBundleWith(arg, 'm') {
					return ""
				}

				if arg == "-W" || arg == "-X" || arg == "--check-hash-based-pycs" {
					i++
				}

				continue
			}
		}

		if dyn {
			return ""
		}

		return arg
	}

	return ""
}

func nodeScriptCandidate(curr *ParsedCommand) string {
	afterDoubleDash := false

	for i := 0; i < len(curr.Args); i++ {
		arg := curr.Args[i]
		dyn := i < len(curr.ArgsIsDynamic) && curr.ArgsIsDynamic[i]

		if !afterDoubleDash {
			if arg == "--" {
				afterDoubleDash = true
				continue
			}

			if arg == "-" {
				return ""
			}

			if strings.HasPrefix(arg, "-") {
				if arg == "-e" || arg == "--eval" || arg == "-p" || arg == "--print" ||
					isShortFlagBundleWith(arg, 'e') || isShortFlagBundleWith(arg, 'p') {
					return ""
				}

				if nodeValueFlag(arg) {
					i++
				}

				continue
			}
		}

		if dyn {
			return ""
		}

		return arg
	}

	return ""
}

func nodeValueFlag(arg string) bool {
	switch arg {
	case "-r", "--require", "--import", "--loader", "--experimental-loader",
		"-C", "--conditions", "--env-file", "--env-file-if-exists",
		"--input-type", "--title", "--max-old-space-size",
		"--diagnostic-dir", "--heapsnapshot-signal", "--inspect", "--inspect-brk",
		"--watch-path":
		return true
	default:
		return false
	}
}

func runtimeScriptCandidate(curr *ParsedCommand) string {
	afterRun := false

	for i := 0; i < len(curr.Args); i++ {
		arg := curr.Args[i]
		dyn := i < len(curr.ArgsIsDynamic) && curr.ArgsIsDynamic[i]

		if arg == "--" {
			break
		}

		if strings.HasPrefix(arg, "-") {
			if arg == "-e" || arg == "--eval" || arg == "-p" || arg == "--print" {
				return ""
			}

			if arg == "-c" || arg == "--config" || arg == "--cwd" || arg == "--env-file" {
				i++
			}

			continue
		}

		if dyn {
			return ""
		}

		if !afterRun && (arg == "run" || arg == "r") {
			afterRun = true
			continue
		}

		if !afterRun && nonScriptRuntimeSubcommands[arg] {
			return ""
		}

		if looksLikeScriptFile(arg) {
			return arg
		}

		return ""
	}

	return ""
}

func looksLikeScriptFile(arg string) bool {
	if strings.Contains(arg, "://") {
		return false
	}

	if hasPathSep(arg) || strings.HasPrefix(arg, ".") {
		return true
	}

	return scriptFileExtensions[strings.ToLower(filepath.Ext(arg))]
}

func rubyPerlScriptCandidate(curr *ParsedCommand) string {
	afterDoubleDash := false

	for i := 0; i < len(curr.Args); i++ {
		arg := curr.Args[i]
		dyn := i < len(curr.ArgsIsDynamic) && curr.ArgsIsDynamic[i]

		if !afterDoubleDash {
			if arg == "--" {
				afterDoubleDash = true
				continue
			}

			if arg == "-" {
				return ""
			}

			if strings.HasPrefix(arg, "-") {
				if arg == "-e" || arg == "-E" ||
					isShortFlagBundleWith(arg, 'e') || isShortFlagBundleWith(arg, 'E') {
					return ""
				}

				if arg == "-I" || arg == "-r" || arg == "-F" || arg == "-M" || arg == "-m" || arg == "-C" {
					i++
				}

				continue
			}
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
