package shellguard

import "github.com/masterkeysrd/tasksmith/api"

// CommandChain represents a sequence of commands grouped by ;, &&, ||, or &.
type CommandChain struct {
	Pipelines      []Pipeline
	IsCompound     bool // True if the AST contains control flow or multi-statement inline scripts
	Opaque         bool // True if the AST contains non-static / unsafe constructs that cannot be granted
	excludeBlocked bool // True when AST constructs disqualify excludedCommands exemption
}

// Pipeline represents commands piped together (cmd1 | cmd2) or chained.
type Pipeline struct {
	Commands []ParsedCommand
	Operator string // "&&", "||", ";", "|", "&", or "" (empty string for last command)
}

// ParsedCommand represents a single command invocation or subshell block.
type ParsedCommand struct {
	precedingOperator string
	negated           bool
	group             *CommandChain
	Env               []EnvVar // Environment variable assignments, e.g. PORT=8080
	Executable        string   // Normalized command executable for policy lookup, e.g. "git", "get-content"
	DisplayExecutable string   // Optional original executable spelling, e.g. "git.exe", "Get-Content"
	Args              []string // Arguments, e.g. ["commit", "-m", "hello"]
	ArgsIsDynamic     []bool   // Indicates if the corresponding argument contains variables/subshells
	ArgsUnquotedGlob  []bool   // Indicates if the corresponding argument contained unquoted glob chars
	argsIsArrayCont   []bool   // Indicates the arg is a subsequent element of a comma-separated array literal
	argsTmpDir        []tmpDirArg
	execIsDynamic     bool
	forceUnsafe       bool
	opaque            bool
	taintsTmpDir      bool
	Redirects         []Redirect     // Parsed redirects, e.g. > out.log
	SubCommand        *ParsedCommand // Recursive sub-command (if executable is a wrapper like sudo, npx, bash -c)
	// Full parsed sub-chain for multi-command wrapper invocations (e.g., bash -c "a && b")
	SubChain      *CommandChain
	Subshell      *CommandChain   // Isolated subshell command chain for (...) nodes
	SubstCommands []ParsedCommand // Commands extracted from command substitutions $(...) or `...`
	HasCmdSubst   bool            // True if the command uses $(...) or `...`
	Raw           string          // Raw command string (populated for collapsed compound summary commands)
}

func (c ParsedCommand) displayName() string {
	if c.DisplayExecutable != "" {
		return c.DisplayExecutable
	}

	return c.Executable
}

// EnvVar represents a shell variable assignment prefixing a command.
type EnvVar struct {
	Name  string
	Value string
}

// Redirect represents an I/O redirection attached to a command.
type Redirect struct {
	Op        string // ">", ">>", "<", "<&", ">&"
	Fd        int    // Source file descriptor (1 for stdout, 2 for stderr)
	Target    string // Target file path or stream
	IsDynamic bool   // True if target contains variables or command substitution
	isTmpDir  bool
}

// TargetMode specifies how positional arguments of a command are extracted as
// filesystem paths during safety analysis.
type TargetMode uint8

const (
	TargetsAll  TargetMode = iota // All positional args are paths (default)
	TargetsNone                   // Positional args are never paths (echo, printf, sleep, etc.)
	// First positional arg is pattern/script/mode; rest are paths (grep, rg, sed, chmod, chown, jq, yq)
	TargetsSkipFirst
	TargetsLast          // Only the last positional arg is the destination path (cp)
	TargetsFirst         // Only the first positional arg is a path (sqlite3, set-content)
	TargetsAfterDashDash // Only positional args after "--" are paths (git ref commands)
	// When "--" is present, only args after "--" are paths; otherwise positional
	// args except git revision ranges (a..b) are paths (git diff).
	TargetsAfterDashDashOrPaths
	TargetsPredicateStop  // Positional args before the first "-" predicate/operator are paths (find)
	TargetsTestPredicates // File predicate targets for test / [
	// Source paths checked as ActionRead and destination (-Destination or last positional) as ActionWrite
	TargetsReadSourcesWriteDest
	// Only positional args that syntactically resemble paths are checked (compare-object, unknown)
	TargetsPathLike
)

// Policy defines the declarative ruleset for command classification and argument
// target extraction.
type Policy struct {
	DefaultCategory api.ActionType
	Rules           map[string]CommandRule
}

// CommandRule defines classification and target extraction rules for a specific executable.
type CommandRule struct {
	DefaultCategory api.ActionType
	DefaultSafety   api.SafetyLevel // Optional minimum safety floor (e.g., SafetyUnsafe for iex/start-process)
	TargetMode      TargetMode
	CaseInsensitive bool     // Match flags and subcommands case-insensitively
	SlashFlags      bool     // Treat leading "/" tokens as Windows-style flags (e.g. icacls /remove)
	SwitchFlags     []string // Boolean/switch flags that consume zero following arguments
	ValueFlags      []string // Flags that consume the next arg as a non-path value (e.g. "-m", "-e", "-n")
	// Flags that consume the next arg as a path target (e.g. "-C", "-f", "--file")
	PathFlags           []string
	SubcommandModes     map[string]TargetMode // Optional per-subcommand TargetMode override (e.g. for git subcommands)
	SubcommandPathFlags map[string][]string   // Optional per-subcommand PathFlags override (e.g. git archive -o)
	ArgRules            []ArgRule
}

// ArgRule defines conditional classification based on command arguments.
type ArgRule struct {
	Category           api.ActionType
	Safety             api.SafetyLevel // Optional minimum safety floor when this rule matches
	Subcommands        []string        // Matches if the subcommand matches any of these
	SubActions         []string        // Matches the positional arg immediately after Subcommand
	HasExtraPositional bool            // Matches if at least one positional arg follows Subcommand
	ContainsAny        []string        // Matches if args contain any of these flags/words
	ContainsAll        []string        // Matches if args contain all of these flags/words
	NotContainsAny     []string        // Fails to match if args contain any of these flags/words
}

// TargetArg represents an extracted target file or directory argument.
type TargetArg struct {
	Path           string
	IsDynamic      bool
	isTmpDir       bool
	isArrayCont    bool
	actionOverride api.ActionType
}

type tmpDirArg struct {
	whole     string
	afterEq   string
	afterFlag string
}
