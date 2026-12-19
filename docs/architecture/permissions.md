# Permission & Guard Engine

The **Permission & Guard Engine** is the security enforcement subsystem in TaskSmith that controls tool execution, validates shell commands, and prevents unauthorized filesystem or network operations.

---

## 1. Architectural Overview

```mermaid
flowchart LR
    Call(["Tool Call"]) --> Mode["1. Session Mode\ndefault · plan · auto"]
    Mode --> Path["2. Path Guard\nWorkspace boundary"]
    Path --> Shell["3. Shell AST Guard\nCompound syntax check"]
    Shell --> Rules["4. Rule Engine\ndeny → allow → ask"]

    Rules -->|allow| Exec(["Execute in Sandbox"])
    Rules -->|ask| Prompt["CLI Approval Prompt"]
    Prompt -->|Approve| Exec

    Mode -.->|Restricted / readOnly| Deny(["Access Denied"])
    Path -.->|Path escape| Deny
    Shell -.->|Unsafe AST| Deny
    Rules -.->|deny| Deny
    Prompt -.->|Deny| Deny
```

---

## 2. Core Architectural Design

### 1. Layered Evaluation Pipeline
Every tool call issued by an agent passes through a multi-stage security pipeline before reaching the execution environment:
- **Session Mode & Trust Enforcement**: Separates permission gates (`default`, `accept_edits`, `auto`) from behavioral postures (`plan`, `ask`). `default`, `plan`, and `ask` share the same permission gate (safe read-only tools auto-run; mutating actions prompt), while safe file operations inside the session's own scratchpad or the top-level session's plans directory auto-allow after policy and deny checks. Restricted (untrusted) workspaces start in `default` mode and deny mutating actions outside those directories regardless of mode. Subagents can read their parent's scratchpad and plans, but those directories do not qualify for the subagent's write exception. Shell execution does not qualify for the private-directory exception. In **Auto Mode** (`auto`), workspace-safe non-destructive operations, safe reversible deletions (`Plan.Reversible`), native-sandboxed read-only `ActionRead + SafetyUnknown` plans without `ProtectedPath` (never `SafetyUnsafe` or `ActionNet`), public `web_search` calls (when not blocked by `openWorld: deny` or explicit deny rules), and non-unsafe plans matching an allow rule execute immediately, while `SafetyUnsafe`, unmatched `SafetyOutside`, unmatched non-reversible `ActionDelete`, `bypass_sandbox` retries, and unlisted proxy hosts return `AccessAsk` so the daemon's calibrated permission reviewer evaluates them once before prompting the human. Explicit `deny` rules and policy exclusions always block immediately.
- **Hierarchical Rule Engine**: Custom permission rules are evaluated in strict priority order: **`deny` → `allow` → `ask`**. A matching `deny` rule immediately terminates execution with an error, taking precedence over all other settings. For shell plans the rules match per command (see section 4).

### 2. Shell AST Inspection (`shellguard`)
Rather than relying on naive regex pattern matching, TaskSmith parses every shell command into an Abstract Syntax Tree (AST):
- **Deep Syntax Decomposition**: Pipelines (`a | b`), sequential commands (`a && b`, `a ; b`), subshells `(a)`, and command substitutions (`$(a)`, `` `a` ``) are unpacked and analyzed individually.
- **Safe Substitutions & Built-ins**: Read-only shell built-ins (`test`, `[`, `[[`, `true`, `false`, `echo`, `printf`, `dirname`, `basename`, `realpath`) and read-only CLI modes (`go doc`/`list`/`version`/`env`/`vet`, `golangci-lint run` without `--fix`, and `sqlite3 -readonly` with an explicit DB target and static SQL free of dot-commands, `ATTACH`, `-cmd`, and `-init`) classify deterministically as `ActionRead`. Output-producing commands like `git archive -o` classify as `ActionWrite` (safe when targeting the workspace or a private native-sandbox `$TMPDIR` subpath). A literal outer command containing nested `$(...)` substitutions preserves `SafetySafe` when every nested substituted command classifies as `SafetySafe` (and never `ActionNet`, `ActionDelete`, or `Dangerous`).
- **Session `$TMPDIR` Scratch Paths**: Under an active native kernel sandbox (and when `TMPDIR` is not reassigned, declared, exported, or unset in the script and the command is not running unsandboxed), clean literal `$TMPDIR/<subpath>` and `${TMPDIR}/<subpath>` targets (rejecting default fallbacks, `..` traversals, nested expansions, and command substitutions; requiring a non-empty literal subpath for `ActionDelete`) resolve as `SafetySafe` scratch operations inside the session's private temp directory.
- **Smuggling Prevention**: Attackers cannot bypass guards by hiding dangerous commands inside quoted variables, encoded subshells, or deep pipe chains.
- **Destructive Command Classification**: High-risk system patterns (such as root deletions, raw device writes, and unconfined network downloads piped into shells) are intercepted and rejected before execution.

### 3. Path Confinement & Boundary Guards (`guard`)
File manipulation tools (`view`, `edit`, `write`, `glob`) use workspace boundaries and explicit read-only directories:
- **Built-in resources**: Reads in `$XDG_DATA_HOME/tasksmith/builtin/` are classified safe; writes and deletes are unsafe, including when the directory overlaps the workspace. Permission modes and explicit rules still apply.
- **Path Canonicalization**: Evaluates relative paths and resolves symlinks to ensure targets remain within the workspace root directory.
- **Boundary Validation**: Traversal attempts (`../../etc/passwd`) or symlinks resolving to external files are immediately blocked at the guard layer before reaching the sandbox filesystem capability.

### 4. Scoped Approvals & Persistence

```mermaid
flowchart LR
    Prompt["CLI Approval Prompt"] -->|once| Once["Single In-Flight Call"]
    Prompt -->|session| Sess["In-Memory Session Store"]
    Prompt -->|workspace| WS["Workspace State\nworkspaces/<hash>/permissions.json"]
    Prompt -->|global| Glob["Global Config\n~/.config/tasksmith/permissions.json"]
```

When a tool invocation requires explicit user approval, the interactive prompt allows the user to scope their decision:
- **`once`**: Applies exclusively to the single in-flight tool call.
- **`session`**: Stored in-memory for the duration of the active CLI session, auto-approving matching invocations until exit.
- **`workspace`**: Persisted to the workspace's local state directory (`~/.local/share/tasksmith/workspaces/<hash>/permissions.json`), automatically allowing matching operations in future sessions for that project.
- **`global`**: Configured globally in `~/.config/tasksmith/permissions.json` across all projects on the workstation.

**Session precedent ledger.** `SessionManager` also keeps an in-memory tally of exact allow-once approvals
(`RecordApproval` / `PriorApprovals`), keyed by a hash of tool, action, sandbox posture, and whitespace-trimmed
target and capped at 4,096 distinct requests. The harness records a human `allow_once` when it resumes a prompt and
a reviewer `approve_once` when the verdict survives its liveness re-check; the host-approval path records the same
two cases. Rejections, `allow_session` decisions, and untargeted requests are never recorded. The ledger is shared
with subagents of the session, is discarded with it, is never persisted, and is only read as evidence: `Evaluate`
never consults it for an allow/deny verdict. It feeds two read-only hints: the reviewer payload (see section 8) and
`PermissionRequest.repeat_in_session` / `suggested_scope`, which `Evaluate` sets only when the request also has a
grant pattern to choose. Clients may highlight the session grant but must not choose it for the user.

**Per-command rule matching.** For shell plans (`bash` and `bash_unsandboxed`), `newPlanMatcher` parses the target once
with `shellguard.ParseScript` into `Script.Particles`: every executed simple command in source order, flattened across
`&&`, `||`, `;`, `&`, pipelines, newlines, subshells, groups, loop/`if`/function bodies, and command, backtick, and
process substitutions (including inside here-documents and redirect targets). Text is normalized (quotes removed;
a dynamic argument keeps its literal prefix plus `$`, so a pattern never matches text the script does not contain).
`cd`, `set`, assignments, loop keywords, and redirects are plumbing, recorded for deny matching only. The matcher then
applies three rules:

- **Allow** needs every particle matched by some allow rule across the session, workspace, and global scopes (the
  rules may differ per particle), or the one-simple-command whole line (`Script.Whole`) matching exactly. A script
  with `Script.Opaque` (does not parse; runs `eval`/`source`/`.`, a `sh -c` string, or a command with a dynamic
  name) or `Script.Dangerous` never matches an allow rule. The `*` pattern and every non-shell tool keep
  whole-target matching.
- **Deny** applies when the whole-line match fires (the legacy behavior, never removed), or any particle, skipped
  plumbing, or command recovered from a `sudo`/`npx` argument or a `sh -c` string matches. A deny is therefore never
  weaker than whole-string matching, and it still runs on opaque scripts. Deny spans both rule namespaces.
- **Namespaces** are unchanged: a bypass plan only consults `*_unsandboxed` and `*` allow rules.

Existing rules change meaning: allows are stricter on compound commands and denies are stronger.

**Dangerous combinations.** `shellguard.HasDangerousCombination` marks a script that feeds a network fetcher's output
(`curl`, `wget`, `nc`, `ssh`, ...) to a shell, interpreter, `eval`/`source`, `xargs`, or a dynamically named program
through a pipeline, command or process substitution, or redirect. The classifier adds an `unsafe` operation for it, so
the plan is unsafe as a combination no matter how each program classifies. Because unsafe plans ignore allow rules
(and `Script.Dangerous` also blocks the bypass path), the combination always prompts, even with every program
allowed. It is never split and offers no grant pattern.

**Grant pattern derivation.** `DeriveGrantRules` builds `GrantPatterns` for shell plans from
`shellguard.PrimaryGrantCommand`: the AST's first meaningful command, skipping `cd`/`set` plumbing, assignments, loop
keywords, and redirects. Delegating wrappers, dynamic commands, interpreters without a subcommand, and unparsable
scripts yield no pattern rather than a wildcard. The `bash` namespace offers the subcommand pattern then the bare
executable pattern; `bash_unsandboxed` offers the subcommand pattern only, because that grant drops the kernel
boundary.

**Per-part prompts and decisions.** For a shell plan that is a fully understood compound (two or more distinct
programs, not unsafe unless a bypass, not dangerous, not opaque) with at least one uncovered program, `Evaluate`
attaches `PermissionRequest.Parts` (`id`, normalized `command`, `covered`, per-part `grant_patterns`). With one to
three uncovered parts `PerPart` is true, `GrantPatterns` derives from the uncovered parts only, and clients collect
one choice per uncovered part; with four or more, `PerPart` is false, `GrantPatterns` is empty, and `Parts` is
informational so the request collapses to a single whole-command prompt (allow once or deny). The auto-mode reviewer
and the session precedent ledger still see the whole normalized request; the split only shapes the human prompt after
deferral.

`PermissionDecision.Parts` answers a per-part request with one `PermissionPartDecision` (`part_id`, `kind`,
`grant_pattern`, `scope`) per uncovered part, under a whole-call kind of `allow_once` (or `reject`). The session
validates it against the pending request before recording it (`ValidatePartDecision`: unknown, covered, duplicate, or
missing parts, a pattern that is not one of that part's own, an unknown kind or scope, or parts on a request that is
not per-part all fail with `ErrInvalidDecision`), and the harness applies it with `ApplyDecision` the same way: any
rejected row rejects the call and persists nothing; otherwise only rows that explicitly chose `allow_session` persist
their own rule at their chosen scope (`session`, `project`, or `global`), and `allow_once` rows persist nothing. A
decision without `parts` is the whole-call form and stays valid for every request, which is how clients without row
support (ACP) answer. Nothing ever widens a decision automatically.

After a user widens the session mode, the daemon rechecks the original tool plans behind pending
prompts in the session and its subagents. It records eligible approvals as `once`, without changing
any rules, and resumes a paused turn only after all of its pending interactions are resolved. Unsafe
requests, explicit sandbox bypasses, and proxy host approvals are not resolved by mode changes.
Tightening the mode does not reject existing prompts.

### 5. Trust Gate & Restricted Mode Boundary
Before any session initializes or executes agent instructions, the directory passes through the **Trust Gate**:
- **Trust Verification (`trust.json`)**: Machine-wide trust records are evaluated from `~/.local/share/tasksmith/trust.json`. Trust can be granted with `folder` scope (exact directory) or `parent` scope (all subdirectories).
- **Executable configuration fingerprinting**: TaskSmith hashes executable manifests across workspace and project roots and the repository `.env` layers, even when that set is empty. A changed digest or failed scan prevents a new unrestricted snapshot. Trust grants and revocations reload affected resident runtimes; an ordinary reload also rechecks the digest.
- **Restricted Mode**: When trust has not been granted or is declined:
  - Custom project tools, project MCP servers, and project `Decision` overrides are omitted or ignored.
  - Workspace `.env` files are ignored, preventing untrusted repositories from harvesting or exfiltrating local environment variables.
  - All file mutations require interactive authorization, and shell execution is strictly restricted.

### 6. Deterministic Context Exclusion
Tool and MCP availability is resolved entirely from workspace manifests before a session assembles any prompt — there is no runtime disabled-list in `permissions.json` (legacy `disabledTools`/`disabledMcps` keys decode but are ignored):
- A resource is unavailable when its own manifest declares `spec.enabled: false` or when `WORKSPACE.md` `spec.policies.tools.exclude` / `spec.policies.mcps.exclude` matches it; a disabled MCP server's discovered tools ride the server's verdict.
- Unavailable tools and servers are pruned from the agent's tool definitions during catalog population, so they never enter the model's token context and the model cannot attempt to invoke them, eliminating hallucinated calls and execution denials.
- Because the verdict is a pure function of checked-in manifests, toggling availability is a manifest write (`spec.enabled` patch or `WORKSPACE.md` exclusion edit), and every client observing the same workspace resolves the same tool set.

### 7. Unsandboxed Execution Namespace
Per-command kernel-sandbox bypasses live in a dedicated permission namespace so ordinary approvals can never authorize them:
- **Namespace isolation**: an unsandboxed bypass plan only matches `bash_unsandboxed(...)` allow rules (or the `*` catch-all), each command of a compound script individually, and grants for it are subcommand-level only (`bash_unsandboxed(go test *)`, never `bash_unsandboxed(go *)`); sandboxed plans never match `*_unsandboxed` rules, so granting one variant never widens the other. Deny rules span both namespaces: `bash(git *)` blocks sandboxed and unsandboxed git alike, while `bash_unsandboxed(git *)` denies only the kernel-bypassing variant.
- **Prompt-always**: bypass plans require an explicit matching allow rule in every permission mode, including `auto`; mode-based auto-approval never covers them, and the sandbox backend rejects them outright in read-only posture (`ErrReadOnly`).
- **Excluded commands** (`sandbox.json` `excludedCommands`) take the opposite route: strict AST matching (accepting static stdin heredocs, pure `$(cat <<'EOF'...)` literals, descriptor duplications, and `/dev/null` sinks while rejecting file redirects, dynamic substitutions/expansions, subshells, `cd`/`eval`, and background operators) marks a plan unsandboxed at execution time while ordinary `bash(...)` rules and modes still decide approval.
- **Runtime posture**: the session pushes a live `RuntimePolicy` (autoAllowBash plus whether the enforced backend is native) into the permission engine on startup and workspace reload, so `autoAllowBash` widens exactly safe, sandboxed bash plans in `default`/`accept_edits` and nothing else.

### 8. Calibrated Decision-Model Review (`permreview`)
In `auto` mode, `AccessAsk` requests from the deterministic engine (`SafetyUnsafe`, unmatched `SafetyOutside`, unmatched `SafetyUnknown`, unmatched shell `ActionDelete`, `BypassSandbox`, and unlisted proxy `net(host)` plans) pass through `internal/daemon/permreview` before reaching a client prompt:
- **Authority & isolation**: `internal/daemon/permissions` remains synchronous and provider-free. Deterministic `AccessDeny` rules, `WORKSPACE.md` policy ceilings, and `sandbox.json` locks win with zero model calls. Safe, journal-snapshotted reversible deletions (`Plan.Reversible`), native-sandboxed `ActionRead + SafetyUnknown` plans, and `web_search` calls auto-allow deterministically in `auto` mode. A model approval applies once to that request and never persists rules or domains.
- **Outbound evidence allowlist**: Only factual `api.PermissionRequest` fields (`tool_name`, `target`, `summary`, `diff`, `inside_workspace`, `protected_path`, `sandbox_enforced`, `unsandboxed`, `bypass_sandbox`, a fixed-size `prior_approvals_in_session` tally of exact earlier one-shot approvals in the session, plus a non-secret `script_preview` when `bash` invokes an actual local workspace-confined script—excluding standard system binary paths, interpreter module/inline flags, and runtime subcommands) and a token-budgeted recent human prompt (`user_intent`, capped at 2,000 bytes including up to 1–2 cropped prior genuine user turns and, for brief replies of at most 120 runes, a bounded 800-byte tail excerpt of the immediately preceding assistant message; preserved across slash-command expansions and `invoke_agent` subagents) leave the daemon. Static `action`/`safety` pre-labels are omitted to avoid anchoring bias; secrets, `.env` files, prior tool outputs, and assistant thinking/tool blocks are excluded to block indirect prompt injection. Card evidence exceeding 16 KiB defers locally without truncation or inference; the numeric `prior_approvals_in_session` tally sits outside that budget. It is evidence only: the rubric treats it as untrusted data, it can support `requested: yes` for an identical repeat, and it never overrides `unsafe`, protected-path, or untrusted-data rules, never skips the review, and never changes the `approve_once` receipt.
- **WARP `Decision` resolution & static-evaluator emulation**: Resolves `permission-reviewer` across `local > workspace > user > system` (`internal/daemon/workspace/builtin/decisions/permission-reviewer.decision.md`, preferring `@permission-reviewer`, `@fast`, then `@default`). Go validates three choice questions—`action` (`read`/`write`/`delete`/`exec`/`net`), `safety` (`safe`/`outside`/`unsafe`), and `requested` (`yes`/`no`)—each with `threshold` in `(0, 1]` (inheriting the built-in manifest's `0.85` defaults when omitted). Deterministic Go policy evaluates the calibrated answers (`unsafe` always defers; `safe` non-destructive work approves using aggregated non-delete `action` probability mass `P(read)+P(write)+P(exec)+P(net)` while keeping `delete` and `read` shortcuts strict; `outside` reads approve on non-protected paths; `outside` mutations and soft workspace instruction/manifest edits under `.agents/**` or `WORKSPACE.md` classified as `safe` require `requested: yes` above threshold, while hard-protected targets such as secrets, XDG stores, `.git/`, and startup dotfiles always defer on `safety: safe`) across both native `decision.Provider` and `decision.LLMAdapter` models, with a 10-second review timeout.
- **Deferral surfacing & telemetry**: When `permreview` defers to the human prompt, the daemon populates `PermissionRequest.review_reason` (rendered as a muted status note on interactive prompt cards) and records both the stable `outcome` and a granular `sub_reason` attribute (such as `script_unreadable`, `script_outside_workspace`, `script_protected`, `script_oversize`, `action_below_threshold`, `safety_below_threshold`, `requested_below_threshold`, or `protected_path_safe`) in `daemon.db`.
- **Liveness & single-flight proxy concurrency**: Both harness tool execution and sandbox proxy host approval re-verify turn liveness, `ModeAuto`, and non-`AccessDeny` policy after inference completes. Proxy connections for the same `host|port` coalesce in a silent `reviewing` phase before transitioning to `StatusWaitingPermission` (`prompting`) only on deferral.
