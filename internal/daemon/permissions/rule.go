package permissions

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/shellguard"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/warp"
)

// ParseRule parses a permission rule string in "tool(pattern)" format into its
// constituent tool name and pattern components.
func ParseRule(raw string) (toolName, pattern string, err error) {
	raw = strings.TrimSpace(raw)

	openIdx := strings.Index(raw, "(")
	if openIdx < 0 || !strings.HasSuffix(raw, ")") {
		return "", "", fmt.Errorf("%w: rule %q must be in tool(pattern) format", ErrInvalidRule, raw)
	}

	toolName = raw[:openIdx]
	if toolName == "" || strings.ContainsAny(toolName, " \t\n\r()") {
		return "", "", fmt.Errorf("%w: invalid tool name in %q", ErrInvalidRule, raw)
	}

	if strings.Index(raw, ")") != len(raw)-1 || strings.Count(raw, "(") != 1 {
		return "", "", fmt.Errorf("%w: invalid rule format %q", ErrInvalidRule, raw)
	}

	pattern = strings.TrimSpace(raw[openIdx+1 : len(raw)-1])
	if pattern == "" || strings.ContainsAny(pattern, "()") {
		return "", "", fmt.Errorf("%w: invalid pattern in %q", ErrInvalidRule, raw)
	}

	return toolName, pattern, nil
}

// FormatRule builds a normalized "tool(pattern)" rule string, defaulting an empty
// pattern to "*".
func FormatRule(toolName, pattern string) string {
	toolName = strings.TrimSpace(toolName)

	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		pattern = "*"
	}

	return fmt.Sprintf("%s(%s)", toolName, pattern)
}

const unsandboxedSuffix = "_unsandboxed"

// UnsandboxedToolName maps a regular tool name to the rule namespace its
// unsandboxed bypass plans are matched and granted under. Keeping unsandboxed
// execution in a separate namespace means a regular bash(git *) allow rule can
// never auto-approve a bypass_sandbox retry; users must grant
// bash_unsandboxed(git *) explicitly.
func UnsandboxedToolName(toolName string) string {
	return toolName + unsandboxedSuffix
}

// IsUnsandboxedToolName reports whether rule tool names target the
// unsandboxed execution namespace.
func IsUnsandboxedToolName(name string) bool {
	return strings.HasSuffix(name, unsandboxedSuffix)
}

// shellToolName is the plan tool name whose targets are shell scripts. Both
// rule namespaces (bash and bash_unsandboxed) match plans carrying this name.
const shellToolName = "bash"

// MatchRule reports whether a single allow rule covers the planned invocation.
// For shell plans the rule must match every executed command (see
// [planMatcher]); use [Evaluate] for the full allow/deny semantics across rules.
func MatchRule(rule string, plan *tools.Plan) bool {
	return newPlanMatcher(plan).allowedBy([]string{rule})
}

// ruleAppliesToTool reports whether a rule's tool part covers planTool inside
// one rule namespace. Unsandboxed-namespace rules only cover bypass plans and
// sandboxed rules never cover them, so granting one never widens the other.
func ruleAppliesToTool(ruleTool, planTool string, unsandboxedNamespace bool) bool {
	if unsandboxedNamespace {
		return ruleTool == "*" || ruleTool == UnsandboxedToolName(planTool)
	}

	if IsUnsandboxedToolName(ruleTool) {
		return false
	}

	return ruleTool == "*" || matchPattern(ruleTool, planTool)
}

// isWildcardPattern reports whether pattern matches every target.
func isWildcardPattern(pattern string) bool {
	return strings.Trim(strings.TrimSpace(pattern), "*") == ""
}

// planMatcher evaluates permission rules against one plan. A shell plan is
// parsed once into the programs it executes, and rules match each program
// rather than the whole command line:
//
//   - Allow: every executed program must be matched by some allow rule (the
//     rules may differ), and the script must be statically understood. cd, set,
//     and assignments are plumbing and need no rule. A script that does not
//     parse, runs eval, source, a "-c" string, or a dynamically named command,
//     or pipes a download into a shell or interpreter, is never matched by an
//     allow rule.
//   - Deny: any single program, or the whole command line, matching a deny rule
//     is enough, so a deny can never be weaker than whole-string matching.
//   - The "*" pattern, and every non-shell tool (paths, URLs, globs), keep
//     whole-target matching.
type planMatcher struct {
	plan   *tools.Plan
	shell  bool
	script shellguard.Script
}

func newPlanMatcher(plan *tools.Plan) *planMatcher {
	m := &planMatcher{plan: plan}

	if plan != nil && plan.ToolName == shellToolName {
		m.shell = true
		if plan.ShellScript != nil {
			m.script = *plan.ShellScript
		} else {
			m.script = shellguard.ParseScriptForShell(plan.ShellFlavor, "", plan.Target)
		}
	}

	return m
}

// applicablePatterns returns the patterns of every rule that applies to the
// plan's tool and rule namespace. wildcard is true when one of them matches
// every target, which covers the whole plan regardless of its shape.
func (m *planMatcher) applicablePatterns(rules []string) (patterns []string, wildcard bool) {
	for _, rule := range rules {
		toolName, pattern, err := ParseRule(rule)
		if err != nil || !ruleAppliesToTool(toolName, m.plan.ToolName, m.plan.BypassSandbox) {
			continue
		}

		if isWildcardPattern(pattern) {
			return nil, true
		}

		patterns = append(patterns, pattern)
	}

	return patterns, false
}

// allowedBy reports whether rules together permit the plan.
func (m *planMatcher) allowedBy(rules []string) bool {
	if m.plan == nil {
		return false
	}

	patterns, wildcard := m.applicablePatterns(rules)
	if wildcard {
		return true
	}

	if !m.shell {
		return matchesAnyPattern(patterns, m.plan.Target)
	}

	return m.allCommandsMatched(patterns)
}

func (m *planMatcher) allCommandsMatched(patterns []string) bool {
	if len(patterns) == 0 || m.script.Opaque || m.script.Dangerous {
		return false
	}

	if m.script.Whole != "" && matchesAnyPattern(patterns, m.script.Whole) {
		return true
	}

	if len(m.script.Particles) == 0 {
		return false
	}

	for _, particle := range m.script.Particles {
		if !matchesAnyPattern(patterns, particle.Text) {
			return false
		}
	}

	return true
}

func matchesAnyPattern(patterns []string, target string) bool {
	for _, pattern := range patterns {
		if matchTarget(pattern, target) {
			return true
		}
	}

	return false
}

// deniedBy reports whether a deny rule blocks the plan. Unlike allow matching,
// deny spans both rule namespaces: bash(git *) denies sandboxed and unsandboxed
// git alike, while bash_unsandboxed(git *) denies only the variant that skips
// the kernel sandbox (an explicit bypass or an excluded-command match).
func (m *planMatcher) deniedBy(rule string) bool {
	if m.plan == nil {
		return false
	}

	toolName, pattern, err := ParseRule(rule)
	if err != nil {
		return false
	}

	unsandboxedPlan := m.plan.Unsandboxed || m.plan.BypassSandbox
	if !ruleAppliesToTool(toolName, m.plan.ToolName, unsandboxedPlan && IsUnsandboxedToolName(toolName)) {
		return false
	}

	if isWildcardPattern(pattern) || matchTarget(pattern, m.plan.Target) {
		return true
	}

	if !m.shell {
		return false
	}

	return m.anyCommandMatches(pattern)
}

func (m *planMatcher) anyCommandMatches(pattern string) bool {
	for _, command := range m.script.DenyTexts() {
		if matchTarget(pattern, command) {
			return true
		}
	}

	return false
}

func matchTarget(pattern, target string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || pattern == "*" {
		return true
	}

	if pattern == target {
		return true
	}

	// URL host matching when url.Parse(target) has a non-empty u.Host.
	if u, err := url.Parse(target); err == nil && u.Host != "" {
		if pattern == u.Host || pattern == u.Hostname() || matchPattern(pattern, u.Host) ||
			matchPattern(pattern, u.Hostname()) {
			return true
		}
	}

	// Directory prefix /** glob matching.
	if before, ok := strings.CutSuffix(pattern, "/**"); ok {
		prefix := strings.TrimSuffix(before, "/")
		if prefix == "" || prefix == "." {
			return true
		}

		if target == prefix || strings.HasPrefix(target, prefix+"/") {
			return true
		}
	}

	// Command / string prefix * matching (without **).
	if strings.HasSuffix(pattern, "*") && !strings.Contains(pattern, "**") {
		prefix := strings.TrimSuffix(pattern, "*")
		if strings.HasPrefix(target, prefix) || strings.TrimSpace(prefix) == target {
			return true
		}
	}

	return matchPattern(pattern, target)
}

func matchPattern(pattern, target string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "*" {
		return true
	}

	if pattern == target {
		return true
	}

	if ok, err := path.Match(pattern, target); err == nil && ok {
		return true
	}

	reStr := globToRegex(pattern)
	if re, err := regexp.Compile(reStr); err == nil {
		return re.MatchString(target)
	}

	return false
}

func globToRegex(glob string) string {
	var sb strings.Builder
	sb.WriteString("^")
	for i := 0; i < len(glob); i++ {
		ch := glob[i]
		switch ch {
		case '*':
			if i+1 < len(glob) && glob[i+1] == '*' {
				sb.WriteString(".*")

				i++
				if i+1 < len(glob) && glob[i+1] == '/' {
					i++
				}
			} else {
				sb.WriteString("[^/]*")
			}
		case '?':
			sb.WriteString("[^/]")
		case '.', '+', '(', ')', '|', '^', '$', '{', '}', '\\':
			sb.WriteByte('\\')
			sb.WriteByte(ch)
		default:
			sb.WriteByte(ch)
		}
	}
	sb.WriteString("$")

	return sb.String()
}

func isEnvAssignment(f string) bool {
	return !strings.HasPrefix(f, "-") && strings.Contains(f, "=")
}

func isShellOperator(s string) bool {
	switch s {
	case "&&", "||", ";", "|", "&", ">", ">>", "<":
		return true
	default:
		return false
	}
}

// isShellTool reports whether toolName is the shell tool in either rule
// namespace, so bypass plans (bash_unsandboxed) derive the same patterns as
// sandboxed ones.
func isShellTool(toolName string) bool {
	return strings.TrimSuffix(toolName, unsandboxedSuffix) == "bash"
}

// deriveShellGrantRules derives patterns from the primary command of a shell
// script, skipping plumbing such as "cd dir &&", "set -eu;", variable
// assignments, and loop keywords. When no meaningful, safe pattern exists it
// returns none rather than a broad one. The unsandboxed namespace gets the
// subcommand-level pattern only.
func deriveShellGrantRules(toolName, script string) []string {
	cmd, ok := shellguard.PrimaryGrantCommand(script)
	if !ok {
		return nil
	}

	return grantRulesFor(toolName, cmd)
}

// grantRulesFor formats the patterns a grant for cmd offers, most specific
// first. An unsandboxed grant removes the kernel boundary, so only the
// subcommand-level pattern is ever offered for it, never a tool-wide one.
func grantRulesFor(toolName string, cmd shellguard.GrantCommand) []string {
	var rules []string

	if cmd.Subcommand != "" {
		rules = append(rules, FormatRule(toolName, cmd.Executable+" "+cmd.Subcommand+" *"))
	}

	if cmd.AllowBare && !IsUnsandboxedToolName(toolName) {
		rules = append(rules, FormatRule(toolName, cmd.Executable+" *"))
	}

	return rules
}

// deriveCommandGrantRules derives patterns for non-shell tools whose target is
// a simple "verb argument" string (for example a task-control action).
func deriveCommandGrantRules(toolName, target string) []string {
	fields := strings.Fields(target)
	for len(fields) > 0 && isEnvAssignment(fields[0]) {
		fields = fields[1:]
	}

	if len(fields) == 0 {
		return []string{FormatRule(toolName, "*")}
	}

	cmd := strings.TrimRight(fields[0], ";&|")
	if cmd == "" || strings.ContainsAny(cmd, "()\"'\n\r") || len(cmd) > 40 {
		return []string{FormatRule(toolName, "*")}
	}

	if len(fields) >= 2 {
		sub := fields[1]
		if !strings.HasPrefix(sub, "-") &&
			!isShellOperator(sub) &&
			!strings.ContainsAny(sub, "()\"'=/\\;|&<>") &&
			len(sub) <= 24 {
			return deduplicateRules([]string{
				FormatRule(toolName, cmd+" "+sub+" *"),
				FormatRule(toolName, cmd+" *"),
			})
		}
	}

	return []string{FormatRule(toolName, cmd+" *")}
}

// allowedByExplicitMCP reports whether rules contain an allow rule scoped
// specifically to this MCP tool or its server ("<server>__tool" or
// "<server>__*"). Unlike global "*(*)", an explicit MCP grant honors the user's
// decision even when an MCP annotation marks the tool destructive/unsafe.
func (m *planMatcher) allowedByExplicitMCP(rules []string) bool {
	if m.plan == nil {
		return false
	}

	server, ok := mcpServerName(m.plan.ToolName, m.plan.Target)
	if !ok {
		return false
	}

	serverWildcard := server + "__*"

	for _, rule := range rules {
		toolName, pattern, err := ParseRule(rule)
		if err != nil || (toolName != m.plan.ToolName && toolName != serverWildcard) {
			continue
		}

		if isWildcardPattern(pattern) || matchTarget(pattern, m.plan.Target) {
			return true
		}
	}

	return false
}

// mcpServerName extracts the MCP server prefix when toolName and target follow
// the materialized "<server>__<tool>" / "<server>/<tool>" contract.
func mcpServerName(toolName, target string) (string, bool) {
	server, _, ok := warp.ParseMCPToolName(toolName)
	if !ok || IsUnsandboxedToolName(toolName) {
		return "", false
	}

	if target != "" && !strings.HasPrefix(target, server+"/") {
		return "", false
	}

	return server, true
}

// DeriveGrantRules generates candidate "tool(pattern)" permission rules
// suitable for PermissionRequest.GrantPatterns based on action and target.
func DeriveGrantRules(toolName string, action api.ActionType, target string) []string {
	target = strings.TrimSpace(target)

	if isShellTool(toolName) {
		return deriveShellGrantRules(toolName, target)
	}

	if server, ok := mcpServerName(toolName, target); ok {
		serverRule := FormatRule(server+"__*", "*")

		if target == "" {
			return deduplicateRules([]string{FormatRule(toolName, "*"), serverRule})
		}

		if action == api.ActionExec {
			return deduplicateRules(append(deriveCommandGrantRules(toolName, target), serverRule))
		}

		if strings.ContainsAny(target, "()") {
			return deduplicateRules([]string{FormatRule(toolName, "*"), serverRule})
		}

		return deduplicateRules([]string{FormatRule(toolName, target), serverRule})
	}

	if target == "" {
		return []string{FormatRule(toolName, "*")}
	}

	if action == api.ActionExec {
		return deriveCommandGrantRules(toolName, target)
	}

	switch action {
	case api.ActionRead, api.ActionWrite, api.ActionDelete:
		rules := []string{FormatRule(toolName, target)}

		dir := path.Dir(target)
		if dir != "." && dir != "" && dir != "/" {
			rules = append(rules, FormatRule(toolName, dir+"/**"))
		}

		return deduplicateRules(rules)
	case api.ActionNet:
		if u, err := url.Parse(target); err == nil && u.Host != "" {
			return deduplicateRules([]string{
				FormatRule(toolName, u.Host),
				FormatRule(toolName, target),
			})
		}
		// A non-URL net target (e.g. a web_search query) cannot be narrowed
		// to a host, so always offer the tool-wide rule; the literal query is
		// only useful — and only parseable — when it carries no parentheses.
		if strings.ContainsAny(target, "()") {
			return []string{FormatRule(toolName, "*")}
		}

		return deduplicateRules([]string{
			FormatRule(toolName, target),
			FormatRule(toolName, "*"),
		})
	default:
		return []string{FormatRule(toolName, target)}
	}
}
