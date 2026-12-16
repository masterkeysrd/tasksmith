package pwsh

import "context"

// Parser parses a PowerShell script into a normalized AST summary.
// The default implementation delegates to a persistent out-of-process PowerShell
// worker invoking [System.Management.Automation.Language.Parser]::ParseInput,
// behind this interface so a future pure-Go parser can replace it cleanly.
type Parser interface {
	Parse(ctx context.Context, script string) (*Script, error)
}

// Script captures the static AST summary extracted from a PowerShell script.
type Script struct {
	ParseErrors                int       `json:"parse_errors"`
	Commands                   []Command `json:"commands,omitempty"`
	HasDotNetCall              bool      `json:"has_dotnet_call,omitempty"`
	HasDynamicCall             bool      `json:"has_dynamic_call,omitempty"`
	HasScriptBlockExec         bool      `json:"has_script_block_exec,omitempty"`
	HasAssignment              bool      `json:"has_assignment,omitempty"`
	HasEnvWrite                bool      `json:"has_env_write,omitempty"`
	EnvWrites                  []string  `json:"env_writes,omitempty"`
	HasSubExpression           bool      `json:"has_sub_expression,omitempty"`
	HasControlFlow             bool      `json:"has_control_flow,omitempty"`
	ControlFlowIsExitGuardOnly bool      `json:"control_flow_is_exit_guard_only,omitempty"`
	HasNonCommandStmt          bool      `json:"has_non_command_stmt,omitempty"`
	Error                      string    `json:"error,omitempty"`
}

// Command represents a single CommandAst (or expression with redirections) in
// source order.
type Command struct {
	Raw            string        `json:"raw,omitempty"`
	Name           string        `json:"name,omitempty"`
	Operator       string        `json:"operator,omitempty"`
	NextOperator   string        `json:"next_operator,omitempty"`
	Elements       []Element     `json:"elements,omitempty"`
	Redirections   []Redirection `json:"redirections,omitempty"`
	HasDynamicName bool          `json:"has_dynamic_name,omitempty"`
	HasSplatting   bool          `json:"has_splatting,omitempty"`
}

// Element represents one element (command name, parameter, argument, or
// splatted variable) of a PowerShell command.
type Element struct {
	Text        string `json:"text,omitempty"`
	Value       string `json:"value,omitempty"`
	IsLiteral   bool   `json:"is_literal,omitempty"`
	IsParameter bool   `json:"is_parameter,omitempty"`
	IsVariable  bool   `json:"is_variable,omitempty"`
	IsSplat     bool   `json:"is_splat,omitempty"`
	IsDynamic   bool   `json:"is_dynamic,omitempty"`
	IsArrayCont bool   `json:"is_array_cont,omitempty"`
}

// Redirection represents a file or stream-merging redirection attached to a
// PowerShell command or expression.
type Redirection struct {
	Stream        string `json:"stream,omitempty"`
	Target        string `json:"target,omitempty"`
	TargetLiteral string `json:"target_literal,omitempty"`
	Append        bool   `json:"append,omitempty"`
	ToStream      string `json:"to_stream,omitempty"`
	IsDynamic     bool   `json:"is_dynamic,omitempty"`
}
