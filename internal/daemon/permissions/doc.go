// Package permissions implements the daemon's permission gate: it evaluates
// planned tool invocations against workspace policies, the active permission
// mode, safety classifications, and allow/deny rules, minting a
// [github.com/masterkeysrd/tasksmith/api.PermissionRequest] whenever a human
// decision is required.
//
// # Core Types
//
// An [api.Permissions] value is a pair of allow and deny rule lists. Rules follow the
// "tool(pattern)" syntax produced by [FormatRule] and parsed by [ParseRule], and
// are matched against a [github.com/masterkeysrd/tasksmith/internal/daemon/tools.Plan]
// by [MatchRule].
//
// Two managers are exposed:
//   - [Manager] (created via [New]) coordinates the on-disk, cross-session
//     persistence of project- and global-scope rules and binds per-session
//     evaluators via [Manager.Attach].
//   - [SessionManager] (created via [Manager.Attach] or the detached [NewSession])
//     owns the active [github.com/masterkeysrd/tasksmith/api.PermissionMode], the
//     in-memory session rules, and the [SessionManager.Evaluate] decision logic.
//
// # Rule Syntax & Matching
//
// A rule names a tool and a glob-like pattern over the plan's target. Matching
// ([matchTarget]) supports exact equality, the wildcard "*" and "?", single-segment
// "*" and multi-segment "**" globs (via [globToRegex]), the directory-prefix
// "dir/**" form, and URL host matching when the target parses as a URL. [DeriveGrantRules]
// turns a planned invocation into candidate grant patterns for a
// [github.com/masterkeysrd/tasksmith/api.PermissionRequest.GrantPatterns] field.
//
// # Session Precedent
//
// [SessionManager.RecordApproval] and [SessionManager.PriorApprovals] keep an
// in-memory, per-session tally of exact allow-once approvals (by the user or
// the auto-mode reviewer). The tally is evidence only: it never creates a rule,
// is never persisted, and never influences an allow or deny verdict. It feeds
// the reviewer payload and the advisory RepeatInSession hint on a minted
// request.
//
// # Scopes & Persistence
//
// [api.PermissionScope] values bound where rules live:
//   - [api.ScopeSession]: in-memory only, owned by the [SessionManager].
//   - [api.ScopeProject]: persisted under the workspace data directory
//     (`<workspace-data-dir>/permissions.json`).
//   - [api.ScopeGlobal]: persisted under the user config directory
//     (`<config-dir>/permissions.json`, resolved via xdg).
//
// [Manager.Get], [Manager.Set], [Manager.AddRule], and [Manager.RemoveRule]
// operate on the project and global scopes; an [api.ScopeSession] argument is rejected
// with [ErrInvalidScope]. Writes are validated ([ValidatePermissions]) and
// deduplicated before being flushed to disk.
//
// # Evaluation Flow
//
// [SessionManager.Evaluate] resolves a [github.com/masterkeysrd/tasksmith/internal/daemon/tools.Plan]
// through a fixed precedence:
//  1. The tool policy ceiling is the stricter of the workspace tool policies
//     ([SessionManager.SetPolicies], a [warp.Policies]) and the active agent's
//     tool policies ([SessionManager.SetAgentPolicies]); the two are combined
//     with [warp.StricterToolPolicyAction] into a monotonic `allow < ask < deny`
//     ceiling. Each [warp.ToolPolicies] covers `readOnly`, `dangerous`,
//     `openWorld`, `include`, `exclude`, and `ask` (the last three match short
//     names, `namespace/name`, and fully-qualified tool patterns). A `deny`
//     ceiling denies the plan outright; an `ask` ceiling forces approval unless a
//     matching user allow rule grants it.
//  2. Deny rules take precedence: any matching deny rule (session, project, or
//     global) yields a denial.
//  3. Restricted (untrusted) workspaces deny non-read-only plans (except safe
//     operations inside the session's private safe directories).
//  4. Safe file operations inside the session's private safe directories
//     ([SessionManager.SetSafeWriteDirs], [SessionManager.SetSafeReadDirs] —
//     plans and scratchpad) are auto-allowed. Shell execution is never
//     auto-allowed by safe directories.
//  5. The active mode and matching allow rules decide auto-approval:
//     [github.com/masterkeysrd/tasksmith/api.ModeAuto] allows everything;
//     [github.com/masterkeysrd/tasksmith/api.ModeDefault],
//     [github.com/masterkeysrd/tasksmith/api.ModePlan], and
//     [github.com/masterkeysrd/tasksmith/api.ModeAsk] share the same base
//     permission gate (safe read-only plans and matching safe allow rules);
//     and [github.com/masterkeysrd/tasksmith/api.ModeAcceptEdits]
//     additionally auto-approves non-unsafe write actions.
//  6. Otherwise a UUIDv7 [github.com/masterkeysrd/tasksmith/api.PermissionRequest]
//     is minted and an "ask" decision is returned.
//
// # Decisions
//
// [SessionManager.ApplyDecision] records a user's
// [github.com/masterkeysrd/tasksmith/api.PermissionDecision]:
// [github.com/masterkeysrd/tasksmith/api.DecisionAllowOnce] is a no-op,
// [github.com/masterkeysrd/tasksmith/api.DecisionAllowSession] appends an allow
// rule at the decision's scope, and [github.com/masterkeysrd/tasksmith/api.DecisionReject]
// returns [github.com/masterkeysrd/tasksmith/internal/daemon/tools.ErrPermissionDenied].
//
// # Integration
//
// [github.com/masterkeysrd/tasksmith/internal/daemon/session.Session] holds a
// [Manager] and attaches a [SessionManager] per root session (via [Manager.Attach],
// or derives an isolated agent-policy view for delegated subagents via
// [SessionManager.ForSubagent]), which the
// [github.com/masterkeysrd/tasksmith/internal/daemon/harness] graph consumes as
// its permission gate through [SessionManager.Evaluate].
package permissions
