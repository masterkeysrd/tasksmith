package permissions

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/shellguard"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

// SessionManager manages permission evaluation, permission modes, and
// session-scoped permission rules.
type SessionManager interface {
	Mode() api.PermissionMode
	SetMode(mode api.PermissionMode)
	Permissions() api.Permissions
	Policies() *warp.Policies
	SetPolicies(p *warp.Policies)
	AgentPolicies() *warp.Policies
	SetAgentPolicies(p *warp.Policies)
	// SetSafeWriteDirs registers session-private directories (the session's
	// plans and scratchpad directories) where safe file reads, writes, edits,
	// and removals are auto-allowed across all modes — including restricted
	// workspaces — while explicit deny rules still win. It never auto-allows
	// shell command execution (ActionExec).
	SetSafeWriteDirs(dirs ...string)
	// SetSafeReadDirs registers session-private directories (for example a
	// delegated subagent's read-only view of its parent's scratchpad and
	// plans) where safe read-only file operations are auto-allowed across all
	// modes — including restricted workspaces — while writes and deletions
	// remain denied or prompted.
	SetSafeReadDirs(dirs ...string)
	// SetRuntimePolicy installs the live sandbox posture consulted while
	// evaluating bash plans (autoAllowBash). A nil policy clears it, which
	// disables autoAllowBash widening.
	SetRuntimePolicy(p *RuntimePolicy)
	// RuntimePolicy returns the live sandbox posture, or nil when unset.
	RuntimePolicy() *RuntimePolicy
	// SetWorkspace binds permission and restriction checks to ws.
	SetWorkspace(ws workspace.View)
	ForSubagent() SessionManager
	AddAllow(rule string) error
	AddDeny(rule string) error
	Clear() error
	ApplyDecision(req *api.PermissionRequest, decision api.PermissionDecision) error
	// RecordApproval notes one allow-once approval of req by source so later
	// exact repeats can cite it as evidence. It never creates or widens a
	// permission rule, and the record is discarded with the session.
	RecordApproval(req *api.PermissionRequest, source ApprovalSource)
	// PriorApprovals reports earlier allow-once approvals of an exact repeat
	// of req in this session.
	PriorApprovals(req *api.PermissionRequest) PriorApprovals
	Evaluate(plan *tools.Plan) (tools.AccessDecision, *api.PermissionRequest, error)
}

// RuntimePolicy carries the live, per-session posture the permission engine
// consults beyond static permission files. It is refreshed whenever sandbox
// settings change so edits apply to running sessions without recreation.
type RuntimePolicy struct {
	// AutoAllowBash auto-approves safe, sandboxed bash plans in default and
	// accept_edits modes. It never widens plan/ask modes, unsandboxed plans,
	// or anything unsafe, outside, denied, or rule-asked.
	AutoAllowBash bool
	// SandboxNative reports whether the session's enforced backend is the
	// kernel sandbox; autoAllowBash only applies when it is.
	SandboxNative bool
}

type sessionState struct {
	mutationMu  sync.Mutex
	mu          sync.RWMutex
	manager     Manager
	ws          workspace.View
	mode        api.PermissionMode
	permissions api.Permissions
	policies    *warp.Policies
	runtime     *RuntimePolicy
	onUpdate    func(api.Permissions) error
	approvals   approvalLedger
}

// safeDirs carries the session-private directories whose safe file operations
// auto-allow. It lives on each sessionManager (not the shared sessionState) so
// a delegated subagent registering its own scratchpad never clobbers the
// parent session's directories.
type safeDirs struct {
	mu    sync.RWMutex
	write []string
	read  []string
}

type sessionManager struct {
	*sessionState
	agentMu       sync.RWMutex
	agentPolicies *warp.Policies
	safe          safeDirs
}

var _ SessionManager = (*sessionManager)(nil)

// NewSession constructs a detached [SessionManager] without an underlying root manager.
func NewSession(mode api.PermissionMode, initial api.Permissions, onUpdate func(api.Permissions) error) SessionManager {
	if mode == "" {
		mode = api.ModeDefault
	}

	return &sessionManager{
		sessionState: &sessionState{
			mode:        mode,
			permissions: initial.Clone(),
			onUpdate:    onUpdate,
		},
	}
}

// Mode returns the active [api.PermissionMode].
func (s *sessionManager) Mode() api.PermissionMode {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.mode == "" {
		return api.ModeDefault
	}

	return s.mode
}

// SetMode updates the active [api.PermissionMode].
func (s *sessionManager) SetMode(mode api.PermissionMode) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if mode == "" {
		mode = api.ModeDefault
	}
	s.mode = mode
}

// Permissions returns a deep copy of the active session [api.Permissions].
func (s *sessionManager) Permissions() api.Permissions {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.permissions.Clone()
}

// Policies returns the active workspace policies or override configured on s.
func (s *sessionManager) Policies() *warp.Policies {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.policies != nil {
		return s.policies
	}

	if s.ws != nil && s.ws.Catalog() != nil {
		return s.ws.Catalog().Policies()
	}

	return nil
}

// SetPolicies overrides the workspace policies evaluated by s.
func (s *sessionManager) SetPolicies(p *warp.Policies) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policies = p
}

// AgentPolicies returns the active agent's tool policies (ceiling) configured on s.
func (s *sessionManager) AgentPolicies() *warp.Policies {
	s.agentMu.RLock()
	defer s.agentMu.RUnlock()

	return s.agentPolicies
}

// SetAgentPolicies overrides the active agent's tool policies evaluated by s.
func (s *sessionManager) SetAgentPolicies(p *warp.Policies) {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	s.agentPolicies = p
}

// SetSafeWriteDirs registers session-private directories where safe file
// reads, writes, edits, and removals are auto-allowed. Passing no directories
// clears the set.
func (s *sessionManager) SetSafeWriteDirs(dirs ...string) {
	s.safe.mu.Lock()
	defer s.safe.mu.Unlock()
	s.safe.write = cleanSafeDirs(dirs)
}

// SetSafeReadDirs registers session-private directories where safe read-only
// file operations are auto-allowed. Passing no directories clears the set.
func (s *sessionManager) SetSafeReadDirs(dirs ...string) {
	s.safe.mu.Lock()
	defer s.safe.mu.Unlock()
	s.safe.read = cleanSafeDirs(dirs)
}

func cleanSafeDirs(dirs []string) []string {
	var out []string

	for _, dir := range dirs {
		if dir = strings.TrimSpace(dir); dir != "" {
			out = append(out, filepath.Clean(dir))
		}
	}

	return out
}

// isSafeWritePath reports whether plan's target is a safe file operation
// (read, write, or delete — never shell execution) confined inside one of the
// registered safe write directories.
func (s *sessionManager) isSafeWritePath(plan *tools.Plan) bool {
	if plan == nil || plan.Safety != api.SafetySafe || plan.Target == "" {
		return false
	}

	if plan.Action != api.ActionRead && plan.Action != api.ActionWrite && plan.Action != api.ActionDelete {
		return false
	}

	s.safe.mu.RLock()
	dirs := s.safe.write
	s.safe.mu.RUnlock()

	if len(dirs) == 0 {
		return false
	}

	return isInsideAnySafeDir(filepath.Clean(plan.Target), dirs)
}

// isSafeReadPath reports whether plan's target is a safe read-only file
// operation confined inside one of the registered safe read directories.
func (s *sessionManager) isSafeReadPath(plan *tools.Plan) bool {
	if plan == nil || plan.Safety != api.SafetySafe || plan.Target == "" {
		return false
	}

	if plan.Action != api.ActionRead || !plan.ReadOnly {
		return false
	}

	s.safe.mu.RLock()
	dirs := s.safe.read
	s.safe.mu.RUnlock()

	if len(dirs) == 0 {
		return false
	}

	return isInsideAnySafeDir(filepath.Clean(plan.Target), dirs)
}

func isInsideAnySafeDir(target string, dirs []string) bool {
	for _, dir := range dirs {
		if fsutils.IsInsideDir(target, dir) {
			return true
		}
	}

	return false
}

// SetRuntimePolicy installs the live sandbox posture consulted while
// evaluating bash plans. Subagents share the session state, so the posture
// applies to the whole session tree.
func (s *sessionManager) SetRuntimePolicy(p *RuntimePolicy) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if p == nil {
		s.runtime = nil
		return
	}
	copied := *p
	s.runtime = &copied
}

// runtimePolicy returns a copy of the live runtime posture, or nil when unset.
func (s *sessionState) runtimePolicy() *RuntimePolicy {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.runtime == nil {
		return nil
	}
	copied := *s.runtime

	return &copied
}

// RuntimePolicy returns a copy of the live sandbox posture consulted while
// evaluating bash plans, or nil when unset.
func (s *sessionManager) RuntimePolicy() *RuntimePolicy {
	return s.runtimePolicy()
}

// SetWorkspace binds permission and restriction checks to ws.
func (s *sessionManager) SetWorkspace(ws workspace.View) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ws = ws
}

func (s *sessionState) workspace() workspace.View {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.ws
}

// ForSubagent returns a child [SessionManager] that shares the receiver's
// permission mode, workspace policies, and session-scoped allow/deny rules
// while isolating its active agent tool policy ceiling.
func (s *sessionManager) ForSubagent() SessionManager {
	return &sessionManager{
		sessionState: s.sessionState,
	}
}

func (s *sessionManager) addRule(effect api.PermissionEffect, rule string) error {
	if _, _, err := ParseRule(rule); err != nil {
		return err
	}

	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()

	candidate := s.Permissions()

	rules := &candidate.Allow
	if effect == api.EffectDeny {
		rules = &candidate.Deny
	}

	if slices.Contains(*rules, rule) {
		return nil
	}
	*rules = append(*rules, rule)

	return s.persist(candidate)
}

func (s *sessionManager) persist(candidate api.Permissions) error {
	if s.onUpdate != nil {
		if err := s.onUpdate(candidate.Clone()); err != nil {
			return err
		}
	}

	s.mu.Lock()
	s.permissions = candidate
	s.mu.Unlock()

	return nil
}

// AddAllow validates rule and adds it to the session allow rules.
func (s *sessionManager) AddAllow(rule string) error {
	return s.addRule(api.EffectAllow, rule)
}

// AddDeny validates rule and adds it to the session deny rules.
func (s *sessionManager) AddDeny(rule string) error {
	return s.addRule(api.EffectDeny, rule)
}

// Clear removes all session-scoped allow and deny rules.
func (s *sessionManager) Clear() error {
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()

	return s.persist(api.Permissions{})
}

// ApplyDecision processes a user's [api.PermissionDecision] for req.
func (s *sessionManager) ApplyDecision(req *api.PermissionRequest, decision api.PermissionDecision) error {
	if len(decision.Parts) > 0 {
		return s.applyPartDecisions(req, decision)
	}

	switch decision.Kind {
	case api.DecisionAllowOnce:
		return nil
	case api.DecisionAllowSession:
		if req != nil {
			// Only an explicit bypass request grants into the
			// tool_unsandboxed(...) namespace; an excludedCommands match
			// keeps granting ordinary tool(...) rules.
			grantTool := req.ToolName
			if req.BypassSandbox {
				grantTool = UnsandboxedToolName(req.ToolName)
			}
			raw := strings.TrimSpace(decision.GrantPattern)
			var rule string

			if raw == "" {
				switch {
				case len(req.GrantPatterns) > 0:
					rule = req.GrantPatterns[0]
				case req.Target != "":
					rule = FormatRule(grantTool, req.Target)
				default:
					rule = FormatRule(grantTool, "*")
				}
			} else {
				switch toolName, pattern, err := ParseRule(raw); {
				case err != nil:
					rule = FormatRule(grantTool, raw)
				case req.BypassSandbox:
					// A bypass grant must never widen the sandboxed namespace:
					// keep wildcard/unsandboxed rules verbatim, re-key plain
					// same-tool rules into the unsandboxed namespace, and reject
					// patterns for unrelated tools.
					switch toolName {
					case "*", UnsandboxedToolName(req.ToolName):
						rule = raw
					case req.ToolName:
						rule = FormatRule(grantTool, pattern)
					default:
						return fmt.Errorf(
							"%w: grant pattern %q does not apply to unsandboxed %s requests",
							ErrInvalidRule,
							raw,
							req.ToolName,
						)
					}
				case IsUnsandboxedToolName(toolName):
					// A sandboxed or excludedCommands request must never mint an
					// unsandboxed-namespace rule behind the user's back.
					return fmt.Errorf(
						"%w: grant pattern %q requires an unsandboxed bypass request",
						ErrInvalidRule,
						raw,
					)
				default:
					rule = raw
				}
			}

			scope := api.PermissionScope(strings.TrimSpace(string(decision.Scope)))
			if scope == "" {
				scope = api.ScopeSession
			}

			if err := s.grant(scope, rule); err != nil {
				return err
			}
		}

		return nil
	case api.DecisionReject:
		if strings.TrimSpace(decision.Feedback) != "" {
			return fmt.Errorf("%w: %s", tools.ErrPermissionDenied, strings.TrimSpace(decision.Feedback))
		}

		return tools.ErrPermissionDenied
	default:
		return fmt.Errorf("%w: unknown decision kind %q", tools.ErrPermissionDenied, decision.Kind)
	}
}

// grant persists an allow rule at scope: in memory for the session, or in the
// project or global permissions file.
func (s *sessionManager) grant(scope api.PermissionScope, rule string) error {
	switch scope {
	case api.ScopeSession:
		return s.AddAllow(rule)
	case api.ScopeProject, api.ScopeGlobal:
		if s.manager == nil {
			return ErrInvalidConfig
		}

		return s.manager.AddRule(scope, api.EffectAllow, rule)
	default:
		return fmt.Errorf("%w: %q", ErrInvalidScope, scope)
	}
}

// Evaluate checks plan against workspace policies, active permission mode,
// safety classification, and deny/allow permission rules.
func (s *sessionManager) Evaluate(plan *tools.Plan) (tools.AccessDecision, *api.PermissionRequest, error) {
	if plan == nil {
		return tools.AccessDeny, nil, fmt.Errorf("%w: plan cannot be nil", tools.ErrPermissionDenied)
	}

	// 1. Evaluate the workspace and active-agent tool policy ceiling.
	ws := s.workspace()

	policyAction := evaluatePolicy(plan, s.Policies(), s.AgentPolicies(), ws)
	if policyAction == warp.ToolPolicyDeny {
		return tools.AccessDeny, nil, nil
	}

	// 2. Load current rules for Session (in-memory), Project, and Global.
	sessPerms := s.Permissions()
	var projPerms, globPerms api.Permissions

	if s.manager != nil {
		var err error

		projPerms, err = s.manager.Get(api.ScopeProject)
		if err != nil {
			return tools.AccessDeny, nil, err
		}

		globPerms, err = s.manager.Get(api.ScopeGlobal)
		if err != nil {
			return tools.AccessDeny, nil, err
		}
	}

	// 3. Deny check first: if any deny rule matches, return AccessDeny.
	// Deny spans both namespaces and, for shell plans, matches any single
	// executed command or the whole line (see planMatcher.deniedBy).
	matcher := newPlanMatcher(plan)

	for _, scopeDeny := range [][]string{sessPerms.Deny, projPerms.Deny, globPerms.Deny} {
		if slices.ContainsFunc(scopeDeny, matcher.deniedBy) {
			return tools.AccessDeny, nil, nil
		}
	}

	// 4. Check mode and Allow rules.
	// Allow rules from every scope are combined: a compound shell plan is
	// covered when each executed command is matched by some rule.
	allowRules := slices.Concat(sessPerms.Allow, projPerms.Allow, globPerms.Allow)
	hasMatchingAllow := func() bool {
		return matcher.allowedBy(allowRules)
	}
	hasExplicitMCPAllow := func() bool {
		return matcher.allowedByExplicitMCP(allowRules)
	}

	mode := s.Mode()

	// Restricted (untrusted) workspaces deny all mutating or side-effecting
	// actions regardless of mode, while keeping the session-private safe
	// write directories (plans, scratchpad) writable.
	if ws != nil && ws.IsRestricted() && !plan.ReadOnly && !s.isSafeWritePath(plan) {
		return tools.AccessDeny, nil, fmt.Errorf(
			"%w: workspace is in restricted (read-only) mode because it is untrusted "+
				"or its executable configuration changed; approve workspace trust to allow writes",
			tools.ErrPermissionDenied,
		)
	}

	// Safe file operations inside the session's private safe directories
	// (plans, scratchpad) are session-scoped, so they auto-allow without
	// prompting (unless blocked above by policy or an explicit deny rule).
	// Shell execution (ActionExec) is never auto-allowed by safe directories:
	// a script living in the scratchpad still passes through shellguard and
	// normal permission evaluation.
	if s.isSafeWritePath(plan) || s.isSafeReadPath(plan) {
		return tools.AccessAllow, nil, nil
	}

	// A policy "ask" ceiling forces user confirmation unless the mode is auto or
	// an explicit allow rule already matches the plan.
	switch {
	case policyAction == warp.ToolPolicyAsk && mode != api.ModeAuto && !hasMatchingAllow():
		// Fall through to minting an AccessAsk request.
	case plan.BypassSandbox:
		// An unsandboxed bypass retry lives in its own rule namespace: only a
		// matching bash_unsandboxed(...) (or wildcard) allow rule can approve
		// it, and every other mode — including auto and accept_edits — still
		// prompts, because the kernel boundary disappears for this command.
		if hasMatchingAllow() {
			return tools.AccessAllow, nil, nil
		}
	case plan.Action == api.ActionNet && plan.ToolName == "net":
		// A synthetic host-approval plan from the sandbox network proxy:
		// sandbox.json's allowlist is the boundary, so no permission mode,
		// including auto, may silently open an unlisted host. Only an explicit
		// net(host) (or wildcard) allow rule auto-approves; everything else
		// falls through to a prompt.
		if hasMatchingAllow() {
			return tools.AccessAllow, nil, nil
		}
	default:
		switch mode {
		case api.ModeAuto:
			// Auto mode auto-allows plans the deterministic engine can vouch for:
			// workspace-safe non-destructive operations, workspace-safe
			// reversible deletions (e.g. journal-snapshotted remove), or
			// non-unsafe plans covered by an explicit allow rule. Unsafe,
			// unmatched outside-workspace, and non-reversible delete plans mint
			// an AccessAsk for the calibrated reviewer.
			if (plan.Safety == api.SafetySafe && (plan.Action != api.ActionDelete || plan.Reversible)) ||
				(plan.Safety != api.SafetyUnsafe && hasMatchingAllow()) ||
				hasExplicitMCPAllow() {
				return tools.AccessAllow, nil, nil
			}

			if rt := s.runtimePolicy(); rt != nil &&
				rt.SandboxNative &&
				!plan.Unsandboxed &&
				!plan.BypassSandbox &&
				!plan.ProtectedPath &&
				plan.ReadOnly &&
				plan.Action == api.ActionRead &&
				plan.Safety == api.SafetyUnknown {
				return tools.AccessAllow, nil, nil
			}

			if plan.ToolName == "web_search" &&
				plan.ReadOnly &&
				plan.Safety != api.SafetyUnsafe {
				return tools.AccessAllow, nil, nil
			}
		default: // ModeDefault, ModeAcceptEdits, ModePlan, ModeAsk
			if plan.ReadOnly && plan.Safety == api.SafetySafe {
				return tools.AccessAllow, nil, nil
			}

			if mode == api.ModeAcceptEdits && plan.Action == api.ActionWrite && plan.Safety != api.SafetyUnsafe {
				return tools.AccessAllow, nil, nil
			}
			// autoAllowBash widens exactly one case: a safe, sandboxed bash
			// command inside a native kernel sandbox in default or accept_edits
			// modes. Unsafe, outside, unsandboxed, denied, and policy-asked plans
			// still prompt, and plan/ask modes keep standard prompting.
			if mode == api.ModeDefault || mode == api.ModeAcceptEdits {
				if rt := s.runtimePolicy(); rt != nil && rt.AutoAllowBash && rt.SandboxNative &&
					plan.ToolName == "bash" && !plan.Unsandboxed && plan.Safety == api.SafetySafe {
					return tools.AccessAllow, nil, nil
				}
			}

			if (plan.Safety != api.SafetyUnsafe && hasMatchingAllow()) || hasExplicitMCPAllow() {
				return tools.AccessAllow, nil, nil
			}
		}
	}

	// 5. Mint UUIDv7 and return AccessAsk with PermissionRequest.
	grantToolName := plan.ToolName
	if plan.BypassSandbox {
		// Granting an unsandboxed approval persists a bash_unsandboxed(...)
		// rule so the regular sandboxed namespace is never widened.
		grantToolName = UnsandboxedToolName(plan.ToolName)
	}

	grantPatterns := DeriveGrantRules(grantToolName, plan.Action, plan.Target)
	if isShellTool(grantToolName) && (plan.ShellScript != nil || plan.ShellFlavor != "") {
		if cmd, ok := shellguard.PrimaryGrantCommandFromScript(matcher.script, plan.Target); ok {
			grantPatterns = grantRulesFor(grantToolName, cmd)
		} else {
			grantPatterns = nil
		}
	}

	req := &api.PermissionRequest{
		ID:            uuid.NewString(),
		ToolCallID:    plan.ToolCallID,
		ToolName:      plan.ToolName,
		Action:        plan.Action,
		Safety:        plan.Safety,
		Target:        plan.Target,
		Summary:       plan.Summary,
		Diff:          plan.Diff,
		GrantPatterns: grantPatterns,
		Unsandboxed:   plan.Unsandboxed,
		BypassSandbox: plan.BypassSandbox,
	}

	if matcher.script.Dangerous {
		// No rule can make a download piped into a shell safe, so a standing
		// grant for one of its programs would only mislead.
		req.GrantPatterns = nil
	}

	if split, ok := matcher.splitPrompt(allowRules, grantToolName); ok {
		req.Parts = split.parts
		req.PerPart = split.perPart
		req.GrantPatterns = split.patterns
	}

	if prior := s.PriorApprovals(req).Total(); prior > 0 && len(req.GrantPatterns) > 0 {
		req.RepeatInSession = prior
		req.SuggestedScope = api.ScopeSession
	}

	return tools.AccessAsk, req, nil
}

// EvaluatePolicy computes the effective [warp.ToolPolicyAction] for plan by
// combining the workspace policy ceiling with the active agent's policy
// ceiling, returning the stricter of the two (allow < ask < deny).
func EvaluatePolicy(
	plan *tools.Plan,
	wsPolicies, agentPolicies *warp.Policies,
	ws workspace.View,
) warp.ToolPolicyAction {
	return evaluatePolicy(plan, wsPolicies, agentPolicies, ws)
}

func evaluatePolicy(
	plan *tools.Plan,
	wsPolicies, agentPolicies *warp.Policies,
	ws workspace.View,
) warp.ToolPolicyAction {
	var wsTool *warp.Tool

	if ws != nil && ws.Catalog() != nil {
		if t, ok := ws.Catalog().GetTool(plan.ToolName); ok {
			wsTool = t
		}
	}

	wsAction := warp.ToolPolicyAllow
	if wsPolicies != nil {
		wsAction = evaluateToolPolicies(wsPolicies.Tools, plan, wsTool)
	}

	agentAction := warp.ToolPolicyAllow
	if agentPolicies != nil {
		agentAction = evaluateToolPolicies(agentPolicies.Tools, plan, wsTool)
	}

	return warp.StricterToolPolicyAction(wsAction, agentAction)
}

// evaluateToolPolicies evaluates a single [warp.ToolPolicies] against plan.
//
// When a catalog tool exists for plan.ToolName it is evaluated directly via
// [warp.ToolPolicies.EvaluateTool], which natively handles ReadOnly, Include,
// Exclude, Ask, Dangerous, OpenWorld, and qualified name patterns. Otherwise a
// minimal [warp.Tool] is synthesized from the runtime plan so that dynamic
// properties (which a static manifest may not capture, or may be absent) are
// still honored.
func evaluateToolPolicies(tp *warp.ToolPolicies, plan *tools.Plan, wsTool *warp.Tool) warp.ToolPolicyAction {
	tool := wsTool
	if tool == nil {
		tool = &warp.Tool{
			Metadata: warp.Metadata{Name: plan.ToolName},
			Spec: warp.ToolSpec{
				Annotations: &warp.ToolAnnotation{
					IsReadOnly:  plan.ReadOnly,
					IsDangerous: plan.Safety == api.SafetyUnsafe || plan.Action == api.ActionDelete,
					IsOpenWorld: plan.Action == api.ActionNet,
				},
			},
		}
	}

	action := warp.ToolPolicyAllow

	if tp != nil {
		// A synthesized plan has no catalog manifest. For network plans the
		// tool name is synthetic ("net"): it represents egress requested by an
		// already-approved tool such as bash, so an explicit Include allow-list
		// must not silently deny it just because "net" is not listed. Exclude,
		// Ask, Dangerous, and OpenWorld layers still apply unchanged.
		if wsTool == nil && plan.Action == api.ActionNet && len(tp.Include) > 0 {
			relaxed := *tp
			relaxed.Include = nil
			tp = &relaxed
		}
		action = tp.EvaluateTool(tool)
	}

	if tp == nil {
		return action
	}

	// Layer dynamic runtime plan properties that a static manifest may not
	// capture (or may not have at all).
	if tp.ReadOnly && !plan.ReadOnly {
		return warp.ToolPolicyDeny
	}

	if plan.Safety == api.SafetyUnsafe || plan.Action == api.ActionDelete {
		dangerous := tp.Dangerous
		if dangerous == "" {
			dangerous = warp.ToolPolicyAsk
		}
		action = warp.StricterToolPolicyAction(action, dangerous)
	}

	if plan.Action == api.ActionNet {
		if tp.OpenWorld == warp.ToolPolicyDeny || tp.OpenWorld == warp.ToolPolicyAsk {
			action = warp.StricterToolPolicyAction(action, tp.OpenWorld)
		}
	}

	return action
}
