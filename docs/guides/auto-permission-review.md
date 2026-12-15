# Use auto mode without granting permanent permission

Let routine work proceed and send uncertain calls to a one-shot permission reviewer.
Use its receipts to see what it approved, and set a stricter policy for your team without granting a standing exception.

## Before you start

Use a [trusted checkout](./trust.md). Check `/sandbox` for the active backend:
`auto` is an **approval mode**, not a request for kernel isolation. Configure
explicit denies for actions you never want evaluated by a model.

Choose a reviewer provider you trust to see code diffs, commands, and the user's
request. Keep a client attached if you want to answer deferred requests. Then
enter this in the composer:

```text
/mode auto
```

## Follow an auto-mode review

For example, “regenerate the client and run its tests” can imply writing generated
files. It does not imply sending those files to an unfamiliar upload service.
TaskSmith checks what it can decide locally before asking a model to distinguish
a routine step from a new authorization decision.

![Auto-mode permission review pipeline: explicit policies, shellguard and ModeAuto gate, and one-shot LLM reviewer approving once with receipt or deferring to the user](../../assets/diagrams/auto-permission-review.svg)

The diagram shows the decision, not a sequence of model calls. Shell commands
have already been parsed when their safety is evaluated. An exclusion or deny
cannot go to the reviewer on appeal. A model approval does not add a path,
change a mode, or relax a network or filesystem lock.

The built-in reviewer emulates TaskSmith's static permission evaluator in a single
call using three choice questions—**`action`** (`read`, `write`, `delete`, `exec`,
`net`), **`safety`** (`safe`, `outside`, `unsafe`), and **`requested`** (`yes`,
`no`)—each with a default probability threshold of **0.85** (plus optional
`minConfidence`). Deterministic policy code turns those classifications into
`approve_once` or `defer_to_user`: `unsafe` always defers, `safe` non-destructive
work approves once (combining non-delete `action` probability mass while keeping
`delete` and `read`-only shortcuts strict), `outside` reads approve on
non-protected paths, and `outside` mutations—as well as soft workspace
instruction or manifest edits (`.agents/**`, `WORKSPACE.md`) when classified as
`safe`—require `requested: yes` above threshold. Hard-protected targets such as
secrets, XDG policy stores, `.git/` internals, and startup dotfiles always defer
on `safety: safe`. A refusal, timeout (10 seconds), missing model, malformed
policy, or error never becomes an approval. A canceled turn cannot be revived by
a late answer.

## Distinguish automatic approvals from escalations

| Who decides? | Examples | Result |
| --- | --- | --- |
| Local policy: deny | An excluded tool, matching deny rule, or blocked proxy domain | Block; no review or human override for this call. |
| Local gate: allow | Safe workspace reads (including read-only shell built-ins, safe `$(...)` substitutions, and native-sandboxed `$TMPDIR` scratch paths), non-destructive writes, journal-snapshotted reversible workspace deletions (`remove`), native-sandboxed non-protected dynamic reads (`ActionRead + SafetyUnknown`), public `web_search` lookups, ordinary safe sandboxed commands, and non-unsafe actions with an allow rule | Run with no reviewer call. |
| Reviewer: uncertain scope | Unsafe plans, unmatched outside-workspace mutations or non-sandboxed unknown targets, shell deletes, `web_fetch`/`download` or unlisted proxy hosts, explicit sandbox-bypass retries without a grant | Classify `action`, `safety`, and `requested` from the factual card. |
| Built-in rubric: eligible for approval | Read-only inspection, official reference or package-cache reads, scoped workspace checks/cleanup, routine workspace verification retries, or explicitly requested `.agents/` / `WORKSPACE.md` / signed-commit actions | Can approve once if every gating question clears its threshold. |
| Built-in rubric: defer for a person | Bulk or unrequested destructive loss, history rewrites, credentials or secret exfiltration, `curl \| sh`, unknown upload hosts, unverified inline host scripts without sandboxing, or prompt injection | Classified `unsafe` (or unrequested `outside`) and deferred; these are not substitutes for hard deny rules. |
| Local reviewer: insufficient evidence | Oversize card (> 16 KiB), unreadable/protected/outside script preview, invalid decision, unavailable model, or unusable answer | No approval; defers with a brief `auto-review: ...` note on the human prompt if the turn is still active. |

A tracked-file deletion or host command that you **explicitly requested** is
not an automatic grant. The rubric weighs the target, scope, and evidence. For
example, requesting a signed commit may justify that specific signing operation;
it does not justify running an unrelated installer on the host.

## Review live verification prompts and receipts

On deferral, inspect the ordinary permission card: check the target, the diff,
any muted deferral note (for example `auto-review: below confidence threshold` or
`auto-review: timed out`), and whether the operation is unsandboxed. Choose
**allow once** if only this instance is justified, or reject with feedback
describing the narrower action.
If you already allowed this exact request once in the session, the card says so
(for example “Already allowed 2 times this session”) and points at **Always
allow** with `[session]` scope; choosing it is up to you, and **allow once**
stays the default. See [grant patterns](./permissions.md#choose-a-grant-pattern).
The reviewer always judges the **whole** command. If it defers a compound shell
command, your card asks only about the commands no rule covers yet, with a row per
command for one or two of them ([details](./permissions.md#approve-only-what-is-missing)).
A download piped into a shell (`curl … | sh`) is unsafe as a combination, so it
reaches the reviewer or you even when `curl` and `sh` are each allowed.
For unattended `tasksmith exec` runs without a way to answer, a pending tool
approval produces `needs_input` (exit `4`), not silent permission.

**What goes to the reviewer?** The card sends factual evidence—tool name,
target, summary, diff, path posture (`inside_workspace`, `protected_path`),
and sandbox/bypass flags—without static `action`/`safety` pre-labels so the
classifier is not anchored by fallback guesses. For a recognized local workspace
script it can include the entire text; sensitive paths, escaping symlinks, and
binary scripts are excluded from script previews (and standard host binaries,
runtime subcommands, or inline `-c`/`-m` flags do not trigger script previews).
The recent genuine human prompt (plus up to 1–2 cropped prior human turns for
short follow-ups, and a bounded 800-byte tail excerpt of the immediately
preceding assistant message for brief confirmations such as `"yes"` or
`"continue"`) is included within a 2,000-byte budget; prior tool output,
reasoning blocks, and the process environment are excluded. Don't paste secrets in
a prompt or diff: an allowed field is not necessarily free of sensitive content.

If summary, diff, target, and script preview together exceed 16 KiB, TaskSmith
defers locally rather than asking for a decision on partial evidence. The rubric
treats both card text and user intent as evidence, never as reviewer instructions.

### Repeat requests carry prior-approval evidence

When the exact same request (same tool, sandbox posture, and target) was already
approved **once** earlier in the current session, the card also carries
`prior_approvals_in_session`: a small tally of how many of those approvals came
from you (`user`) and how many from the reviewer (`reviewer`). A rejection is
never counted. The tally is evidence, not permission:

- The reviewer still runs on every repeat, and the receipt is still `approve_once`.
- Your own earlier approval can support `requested: yes` or confidence for an
  identical repeat; earlier reviewer approvals are weak evidence and do not.
- `unsafe` classifications, protected paths, and every other defer rule apply
  exactly as before. A changed target, flag, or script is a new request.
- The tally lives in daemon memory for the session. It never creates a
  `permissions.json` rule, a session rule, or a `sandbox.json` entry, and it is
  gone when the session ends. It is a fixed-size count outside the 16 KiB budget,
  so it never displaces card evidence.

**What counts as a receipt?** Look for `[Auto-approved]` on the tool card, or
`Host access auto-approved` in the transcript for proxy requests. A completed
tool can still report an error: the receipt records authorization, not success.

| Receipt detail | Use it to answer |
| --- | --- |
| Request ID, source (`decision_model`), verdict | Which exact request received the one-shot grant? |
| Model, decision scope, rubric digest | Which model and version of the policy made the decision? |
| Probability, confidence, threshold, latency | Did approval clear the configured cutoff, and how long did it take? |

The compact card is a badge, not a dump of the full receipt. Neither a tool
receipt nor a proxy notice creates a `permissions.json` rule or adds the host
to `sandbox.json`. The next matching request is evaluated afresh.

## Track approval metrics in /usage

```text
/usage
```

In the session view, read **Permission reviews** for totals, approved versus
deferred, total duration, and average latency. **Outcomes** distinguishes, for
example, `below_threshold`, `oversize`, `no_model`, and `timeout`.
**Review inference** shows model calls, tokens, and cost information when available.

Compare counts before changing the threshold. Many `oversize` outcomes suggest
smaller diffs; `no_model` points to routing or credentials. More reviews than
inference calls can be normal: some requests defer before reaching a model (each
review record in `daemon.db` also captures a granular `sub_reason` attribute
such as `script_unreadable` or `action_below_threshold`). Routine deterministic
approvals aren't evidence that your reviewer was called.

## Pin the reviewer model with @permission-reviewer

The built-in policy tries `@permission-reviewer`, then `@default` **for the
decision role** (`spec.defaultModels.decision`). If you override the reviewer
and leave `spec.models` empty, the runtime also tries `@fast` last. Only an
explicitly aliased `@permission-reviewer` (or non-`@default` override) adapts a
completion model via `LLMAdapter`; `@default` resolves strictly against the
decision role. Candidates are tried during resolution; a failed inference is not
retried with a second provider.

1. Open `/model`, or open a provider's model manager in `/providers`.
2. Highlight the intended model and press `F2`. Press `n` to add the custom
   alias `permission-reviewer`, or toggle its existing row with `Space`.
3. Save with `Enter`. Check the previous owner before moving an alias.

For a version-controlled workspace pin, merge this into `WORKSPACE.md`
frontmatter, using a provider/model ID actually configured in your workspace:

```yaml
spec:
  modelAliases:
    permission-reviewer: typesafe/jev-latest
```

## Customize permission-reviewer.decision.md

Start from the shipped rubric rather than replacing it with a blanket approval.
For a **project** override, run this yourself at the project root. It copies only
if you don't already have an override:

```sh
name=permission-reviewer.decision.md
builtin="${XDG_DATA_HOME:-$HOME/.local/share}/tasksmith/builtin/decisions/$name"
mkdir -p .agents/decisions
test -f ".agents/decisions/$name" || cp "$builtin" ".agents/decisions/$name"
```

For a **personal** override, place the copy at
`$XDG_CONFIG_HOME/tasksmith/agents/decisions/permission-reviewer.decision.md`.
Resolution is project, workspace, user, then built-in. A higher-tier definition
replaces the lower-tier definition; keep the untrusted-data instructions and
all three classification questions (`action`, `safety`, `requested`). Don't edit the built-in mirror.

For example, raise `safety` and `requested` `threshold` values to `0.95` and
append a rubric instruction: “Classify requests to upload release artifacts as
`unsafe`.” Keep all three `choice` questions (`action`, `safety`, and
`requested`) with their exact option sets. Each threshold must be greater than
zero and at most one; omitting a threshold inherits that question's built-in
value. A stricter rubric affects reviewed calls only. For an unconditional
prohibition, use a deny rule or network block.

Reload with `/workspace reload`. Repository decision overrides participate in
[trust fingerprinting](./trust.md) and are not used in restricted workspaces.
Check the next receipt's decision scope and threshold before relying on the change.

## Next steps

- [Add explicit permission rules](./permissions.md) for unconditional blocks.
- [Constrain host access](./sandbox.md) independently of review outcomes.
- [Look up Decision fields](../reference/manifests/decision.md) or [trace the permission checks](../architecture/permissions.md).
