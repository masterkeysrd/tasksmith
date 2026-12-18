# Sandbox & Permissions in the Interactive CLI

Four interactive surfaces control isolation and authorization from inside the REPL. Drive them
rather than editing the underlying JSON with file tools — TaskSmith's own stores are write-denied
to tools, so a file-tool edit fails by design.

## `/sandbox` — three-tab sandbox editor

Backed by the daemon's `/v1/sandbox` API. Project-scope edits persist to
`$XDG_DATA_HOME/tasksmith/workspaces/<hash>/sandbox.json`; Global-scope edits to
`~/.config/tasksmith/sandbox.json` (on Windows without `XDG_*` overrides, both scopes live under
`%LOCALAPPDATA%\tasksmith\`). Saving through `/sandbox` immediately live-refreshes open
sessions' runtime sandbox policies (filesystem paths, network posture and proxy allowlist/denylist,
`allowUnsandboxed`, `autoAllowBash`, and `excludedCommands`) — a hand-edit to `sandbox.json` on
disk instead needs `/workspace reload`. Only the `mode` backend (`native` vs `local`) is fixed per
session at creation, so the currently active session keeps the backend shown on the status banner
and `mode` changes apply to sessions created afterwards. On Windows, `native` AppContainer isolation
requires a local NTFS volume with `WRITE_DAC` and one-time host preparation via `tasksmith sandbox setup`
(from an elevated Administrator terminal; `tasksmith sandbox status` inspects readiness and
`tasksmith sandbox teardown` removes the two machine-level capability ACEs). Before host setup is run,
default sessions fall back cleanly to `local`, and FAT32, exFAT, or SMB volumes fail closed.

| Tab | Content |
| --- | --- |
| `1 Policy` | Live status banner (active session backend, host kernel backend health with remediation, workspace trust) above a `Setting / Effective / <Scope> override` table. The `mode` row cycles `native → local → inherit`; `failIfUnavailable`, `allowUnsandboxed`, `autoAllowBash` show effective values plus the scope's own override. Knobs pinned by the *other* scope or the trust floor show a lock and refuse edits; a scope is never locked by its own settings, and Global is never locked. |
| `2 Exclusions (<n>)` | The scope's `excludedCommands` patterns: add (`a`), edit in place (`e`), remove (`d` / `Backspace` / `Delete`) via guided inline input. Project scope also shows a read-only `Inherited from Global (<n>)` section. Warns when effective `allowUnsandboxed` is off (excluded commands still run sandboxed then). |
| `3 Effective` | Read-only scrollable effective merge: posture (mode, fail-if-unavailable, allow-unsandboxed, auto-allow bash, network mode with allowed/denied domains, union of excluded commands) plus canonical filesystem path rules (home-shortened). |

Keybindings:

| Key | Where | Action |
| --- | --- | --- |
| `Tab` / `Shift+Tab` / `←` / `→` / `1` `2` `3` | Editor | Switch tab. |
| `s` | Policy / Exclusions | Switch edited scope (`Project` ↔ `Global`). |
| `↑` / `↓` / `k` / `j` / `Ctrl+P` / `Ctrl+N` | Policy / Exclusions | Move the row cursor. |
| `Space` / `Enter` / `t` | Policy | Cycle default mode (`native → local → inherit`) or toggle the highlighted knob (an unset knob toggles from its effective value). |
| `x` / `Backspace` / `Delete` | Policy | Clear the mode or knob override so the scope inherits again. |
| `a` / `e` / `d` (`Backspace`, `Delete`) | Exclusions | Add / edit / remove a pattern (`Enter` submits, `Esc` cancels input). |
| `↑` / `↓` / `k` / `j` / `PgUp` / `PgDn` / `Space` / `g` / `G` | Effective | Scroll the viewport. |
| `Esc` | Editor | Close and return to the composer. |

The scope selector renders inline in the tab strip (`scope: [Project] · Global`) on the two
editable tabs; an in-flight write shows `· saving…`.

**When to edit `sandbox.json` directly instead**: the editor covers `mode`, the three posture
knobs, and `excludedCommands`. The `filesystem.{allowWrite,denyWrite,denyRead,allowRead}` and
`network.{mode,allowedDomains,deniedDomains}` lists are edited in the JSON file (hand the user the
exact snippet; see the `tasksmith-customizations` skill's `sandbox-and-permissions.md` for the
full schema and merge semantics). After a hand-edit, run `/workspace reload` (or `/ws`). With
conversation history, a change to the system prompt or tool definitions can invalidate the provider
prompt cache and cause cached input tokens to be billed at the uncached rate next turn. Use ↑/↓ and
Enter to choose **Reload workspace** or **Cancel**, or press Esc to cancel. Drafts and zero-turn
sessions reload immediately. Use `--force` or `-y` (e.g. `/ws -y`) to skip confirmation.

## `--sandbox native|local` startup flag

Selects the isolation backend for sessions this client *creates*, persisted with the session
config. It is resolved per session at creation — one daemon serves native and local sessions side
by side — and cannot change afterwards (resuming a session with a differing request warns instead).
`native` degrades to `local` with a warning when the host probe shows kernel sandboxing is
unusable. Changing `Default mode` in `/sandbox` only affects new sessions for the same reason:
backends are immutable per session, so the active REPL keeps its startup backend.

## `!command` shell mode

Type `!` on an empty composer line to enter bash mode (`! ` prompt, `esc` cancels); submitted
commands run directly through the daemon. In trusted workspaces with `allowUnsandboxed` enabled
they run **unsandboxed** — they are explicit human-initiated host actions. In restricted
workspaces `allowUnsandboxed` is forced off, so `!` commands run inside the kernel sandbox (and
the workspace itself is kernel read-only). The agent's `bypass_sandbox` retries and
`excludedCommands` exclusions share the same `allowUnsandboxed` gate.

## `/permissions` — rule browser (`/perm`, `/perms`)

Two steps: pick a scope (`Project` / `Global`), then browse one of two lists (`allowlist` /
`denylist`) of rules like `bash(git *)` or `edit(internal/**)`.

| Key | Where | Action |
| --- | --- | --- |
| `↑` / `↓` | Scope step | Choose `Project` or `Global`. |
| `Enter` | Scope step | Enter the rule lists. |
| `Tab` / `Shift+Tab` / `→` / `←` / `1` `2` | Rules | Switch between allowlist and denylist. |
| `a` | Rules | Add a rule (inline input; `Enter` submits, `Esc` cancels). |
| `e` | Rules | Edit the highlighted rule in place. |
| `d` / `Backspace` / `Delete` | Rules | Delete the highlighted rule. |
| `Esc` | Rules / Scope | Back one step / close. |

Rules persist to `permissions.json` in the selected scope (Global: `~/.config/tasksmith/`,
Project: `$XDG_DATA_HOME/tasksmith/workspaces/<hash>/`). Deny beats allow; a plain `bash(...)`
deny also blocks unsandboxed variants, while `bash_unsandboxed(...)` covers only bypass retries.
At an approval prompt, highlight **Always allow** to inspect the full pattern and scope before
confirming. `Tab` changes scope. From another row, `a` selects the first persistent rule;
`Enter` or `a` confirms the inspected rule. Patterns for compound shell commands name the first
meaningful command (`cd dir && go test ./...` offers `bash(go test *)`); when no safe pattern
exists (assignments only, `sudo`/`bash -c` wrappers, bare interpreters) the prompt offers only
allow once and deny. Unsandboxed retries offer the subcommand pattern only (`bash_unsandboxed(go test *)`).
If the same exact request was already allowed once in the session, the card
adds an "Already allowed … this session" hint pointing at `[session]` scope; allow once stays the
default and nothing is granted automatically.

Shell rules match each command of a compound script (allow needs every command covered; deny fires on
any command; unparsable, `eval`, `sh -c`, and dynamic commands never match an allow). When some commands
are already covered, the prompt covers only the uncovered ones, with patterns from those alone: with one to
three uncovered commands, the card steps through one uncovered command at a time while collapsing covered
commands into a `✓ N already allowed` badge and keeping the full compound command in the subtitle (`↑`/`↓`
navigate, `Tab` cycles `[session]`/`[project]`/`[global]`, `y` allows once, `a` inspects/confirms a
pattern, `Y` allows all remaining uncovered commands once when 2+ remain, `Esc`/`Backspace` steps back on
step 2+, `n` denies immediately, `r` rejects with feedback); the call runs only if every step is
approved, and a persistent grant saves only that step's rule. Four or more uncovered commands, a dangerous
combination (a download piped into a shell, always `unsafe`), an unparsable script, `eval`/`sh -c`, or a
dynamic command get the single whole-command card with no partial standing rules (`v` toggles the full
per-command breakdown on 4+ uncovered commands). Editor (ACP) clients always get the whole-command card.

## `/tools` & `/mcp` — tool and MCP availability

`permissions.json` holds only approval rules; tool and MCP **availability** is deterministic from
manifests, and the two browsers are where users toggle it:

- `/tools` lists every tool with its agent status; a `[Disabled]` tool (its manifest's
  `spec.enabled: false` or a `WORKSPACE.md` `spec.policies.tools.exclude` entry) stays listed and
  `Space` toggles it.
- In `/mcp` → **Built-in (opt-in)**, select `browser` for web tests or `mobile` for
  iOS Simulator or Android Emulator tests (never physical devices). Both run outside the
  `bash` sandbox. Mobile offers `--headless` and `--enable-diagnostics` (sanitized logs
  and crashes; leave off unless requested). For either server,
  choose **Workspace** or **Global**, and select only the flags you need. Workspace requires
  review and approval in `/trust` before connecting. Global connects immediately for the user.
- `/mcp` marks disabled servers `disabled (spec.enabled)` or `disabled (WORKSPACE.md policy)`;
  `e` (or `Space`) toggles, and restart/auth on a disabled server are refused until enabled.
- Background MCP health changes update [`/warnings` and the status-line count](./appearance.md#inspecting-active-warnings-warnings)
  without adding transcript announcements. Explicit `/mcp` actions still report their outcomes.

A toggle is a manifest write: `spec.enabled` is patched into the resource's own workspace-scope
manifest when it has one, otherwise the name is added to (or removed from) `WORKSPACE.md`
`spec.policies.tools.exclude` / `spec.policies.mcps.exclude`. Never hand-edit `permissions.json`
to disable a tool or server — those keys are ignored — and never propose deleting the legacy
`disabledTools`/`disabledMcps` keys as urgent; they decode harmlessly.
