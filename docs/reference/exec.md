# Headless Execution Reference (`exec` / `-p`)

`tasksmith exec` runs TaskSmith without a terminal UI: one prompt in, one answer out, with exit codes and machine-readable output a script or CI job can branch on. This page documents every flag, the NDJSON wire protocol for bidirectional sessions, the daemon events you'll receive, and the exit-code contract. For workflow-oriented walkthroughs, see the [Headless Execution & CI guide](../guides/headless-exec.md).

Headless runs are **not** a second implementation. They drive the same daemon, sessions, permission engine, and sandbox as the REPL — `exec` is just another client. Anything the REPL can do to a session (send prompts, answer permission prompts, switch models mid-session), `exec` can do too.

---

## 1. Two Ways to Invoke

| Invocation | Form | Best for |
| :--- | :--- | :--- |
| **`exec` subcommand** | `tasksmith exec [flags] [prompt...]` | Full flag set; explicit headless automation. |
| **Root shorthand** | `tasksmith -p [flags] [prompt...]` (`--print`) | Quick one-liners. Reuses the REPL's session flags plus the headless flags below. |

Both start the Brain daemon automatically when none is reachable, so the same command works over SSH or inside Docker (`ssh host tasksmith -p "..."`, `docker exec -i ctr tasksmith exec ...`).

```bash
tasksmith -p "Summarize what this project does"
git diff | tasksmith -p "Review this diff for bugs"
```

---

## 2. Flags

### Headless Flags (`exec` and `-p`)

| Flag | Short | Default | Description |
| :--- | :--- | :--- | :--- |
| `--print` | `-p` | `off` | Root flag only: run the positional prompt headlessly instead of starting the REPL. |
| `--input-format <format>` | | `text` | stdin handling: `text` or `jsonl` (bidirectional control frames). See [§3](#3-input-rules). |
| `--output-format <format>` | | `text` | stdout framing: `text`, `json`, or `jsonl`. See [§4](#4-output-framing). |
| `--effort <level>` | | *(model default)* | Reasoning effort level (e.g. `low`, `medium`, `high`, or `default`). |
| `--mode <mode>` | | `default` | Permission mode: `default`, `accept_edits`, `plan`, `ask`, `auto`. |
| `--max-turns <n>` | | `0` | Stop after this many completed turns (`0` = unlimited). Enforced client-side; most useful in bidirectional runs. |
| `--ephemeral` | | `off` | Delete the session once the run settles. Ideal for throwaway CI runs. |
| `--force` | | `off` | Force a resumed session's `--model` switch even if it drops input modalities active in live context. |

### Shared Session Flags

`exec` also accepts the REPL session flags with identical meaning:

| Flag | Description |
| :--- | :--- |
| `--session <id>` | Resume an existing session (UUIDv7) instead of creating one. With a config flag (`--model`, `--mode`, `--agent`, `--effort`), overlays it onto the resumed session. |
| `--continue` (`-c`) | Resume the workspace's most recently updated top-level session. Ignored when `--session` is given; creates a fresh session when the workspace has none. |
| `--fork` | Branch the resolved session (`--session` or `-c`) and run on the fork instead of mutating the source. `--title` names the fork; a usage error when no session resolves. |
| `--agent <name>` | Agent persona for the session (new or resumed). |
| `--model <id>` | Model or `@alias` for the session (e.g. `openai/gpt-5.5`, `@fast`). |
| `--title <title>` | Human-readable title for a new session. |
| `--sandbox <mode>` | Isolation backend for a new session: `native` or `local`. Fixed at creation. |

---

## 3. Input Rules

### `text` (default)

| Situation | Behavior |
| :--- | :--- |
| Prompt argument + piped stdin | Piped content is **prepended as context** to the prompt (`git diff \| tasksmith -p "review"`). `@file`, `@rule:`, `@skill:`, and `@mcp:` mentions are resolved only from the user prompt argument, never from piped stdin. |
| No argument + piped stdin | Piped content **becomes the prompt** (sent as raw text without `@`-mention scanning). |
| No argument + interactive TTY | Usage error (exit `2`) — headless mode never blocks waiting on a terminal. |

### `jsonl` (bidirectional)

stdin is a stream of newline-delimited JSON **control frames** (`api.ExecInputFrame`, one object per line). The run stays open across turns until a `close` frame or stdin EOF. A prompt argument is optional; when present it's submitted as the first turn. Every control frame also accepts an optional `"session_id"` field when explicitly targeting a child subagent; for `permission`, `question`, and `plan_review` replies, `exec` automatically routes to the owning parent or subagent by `request_id` / `tool_call_id` when `"session_id"` is omitted.

| Frame | Payload field | Maps to | Effect |
| :--- | :--- | :--- | :--- |
| `{"type":"send","content":"..."}` | `content` (bare text) | local dispatch → `client.Send` | Start a turn. Bare content still routes local `/slash` commands and `!` shell input exactly like typing in the REPL. |
| `{"type":"send","send":{...}}` | `send` | `api.SendRequest` | Full send: `content`, `attachments`, `command`, `compact`, etc. |
| `{"type":"permission","permission":{...}}` | `permission` | `api.PermissionDecision` | Answer a live `permission_requested` prompt. |
| `{"type":"question","question":{...}}` | `question` | `api.QuestionResponse` | Answer a live `question_requested` prompt. |
| `{"type":"plan_review","plan_review":{...}}` | `plan_review` | `api.PlanReviewDecision` | Answer a live `plan_review_requested` prompt from `exit_plan_mode`. |
| `{"type":"config","config":{...}}` | `config` | `api.UpdateSessionRequest` | Change `mode`, `model`, `agent`, `title`, or `thinking` mid-session. |
| `{"type":"cancel"}` | — | `client.Cancel` | Abort the in-flight turn (`invoke_agent` subagents keep running unless `"session_id"` targets a specific subagent); the session stays open for more frames. |
| `{"type":"close"}` | — | — | Drain pending turns, print the terminal result, exit. |

Payload field names (all snake_case, from the canonical `api/` structs):

- **`send`** (`api.SendRequest`): `id`, `content`, `blocks`, `command`, `decision`, `question`, `plan_review`, `compact`, `attachments`.
- **`permission`** (`api.PermissionDecision`): `request_id` and `tool_call_id` (copy both from the request you're answering), `kind` (`allow_once` / `allow_session` / `reject`), optional `grant_pattern`, `scope` (`session` / `project` / `global`), `feedback`, and `parts[]` for per-part answers (below).
- **`question`** (`api.QuestionResponse`): `request_id`, `tool_call_id`, optional `canceled`, and `answers[]` — each `{question, confirmed?, selected?[], text?}`.
- **`plan_review`** (`api.PlanReviewDecision`): `request_id`, `tool_call_id`, `approved` (`bool`), optional `mode` (`accept_edits` / `default` / `auto` when approved), `feedback` (when keeping planning), and `canceled`.
- **`config`** (`api.UpdateSessionRequest`): `title` plus a `config` object (`agent`, `model`, `mode`, `thinking`).

Blank lines between frames are ignored; a single frame may not exceed 8 MiB. If applying a control frame fails, JSONL stdout carries a `command_result` with `ok: false`, the frame type in `command`, and an `error` message. SDK consumers can use `ExecFrameReader.NextOutputFrame()` for mixed streams of session headers, command results, daemon events, and terminal results.

### Answer a compound request per part

A `permission_requested` request with `"per_part": true` carries `parts[]` for a compound shell command. Covered parts (`"covered": true`) need no answer. Answer **every** uncovered part with one `parts[]` entry in a single `permission` frame, with whole-call `kind` set to `allow_once` (or `reject`):

```json
{"type":"permission","permission":{"request_id":"REQ","tool_call_id":"CALL","kind":"allow_once","parts":[
  {"part_id":"p2","kind":"allow_once"},
  {"part_id":"p3","kind":"allow_session","grant_pattern":"bash(git push *)","scope":"project"}]}}
```

| Part field | Meaning |
| :--- | :--- |
| `part_id` | The `id` of an uncovered `parts[]` entry. |
| `kind` | `allow_once` (this run only), `allow_session` (persist this part's rule at `scope`), or `reject`. |
| `grant_pattern` | Optional; must be one of that part's own `grant_patterns` (default: the first). A part with no patterns accepts only `allow_once` or `reject`. |
| `scope` | `session` (default), `project` (the workspace), or `global`. |

The call runs only if every part is approved; one `reject` rejects the whole call and persists nothing. Session and workspace rows persist only that part's rule. The daemon validates the frame and fails closed: unknown, covered, duplicate, or missing part IDs, a foreign pattern, an unknown kind or scope, or `parts` on a request that is not `per_part` rejects the frame with a `command_result` `ok: false` and leaves the request pending. A frame **without** `parts` is the whole-call form and answers any request: with four or more uncovered parts (`per_part` absent and `grant_patterns` empty) it is the only form (`allow_once` or `reject`). `repeat_in_session` and `suggested_scope` stay hints; no frame is ever widened for you.

### Non-Interactive Guard

In `text` input mode nothing can answer a permission, question, or plan review prompt. Rather than hang, the run terminates immediately: final status `needs_input`, exit `4`, and the in-flight turn is canceled in the background. If your automation may touch tools under `--mode ask`, use `--input-format jsonl`.

---

## 4. Output Framing

### `text` (default)

Assistant reply (or `!command` shell output) streamed to stdout. When an assistant reply includes provider citations, a deduplicated `Sources:` section (`[1] Title - URL`) is appended after the text. Diagnostics and daemon notices go to stderr, so `tasksmith -p "..." > out.txt` captures clean output. Each image the agent produces (model output or an MCP tool result) is announced once on stderr, for example `tasksmith exec: Image generated (412 KB, PNG) · Saved to <session-dir>/media/image-20261219-183208-7d08af27.png`. Files opened with `view` are not announced.

### `json`

Exactly one `api.ExecResult` envelope on stdout:

```json
{
  "session_id": "0193...",
  "status": "completed",
  "text": "Final assistant reply…",
  "usage": {
    "session_id": "0193...",
    "totals": { "calls": 3, "tokens": { "input": 8120, "output": 412 }, "cost_nano": 12400 },
    "changes": { "lines_added": 14, "lines_removed": 6, "files": 1 }
  },
  "changes": [ { "path": "src/parser.go", "kind": "modified", "additions": 14, "deletions": 6 } ],
  "error": ""
}
```

| Field | Notes |
| :--- | :--- |
| `type` | Absent in `--output-format json`; carries `"result"` when the same envelope terminates a `jsonl` stream. |
| `status` | `completed` · `failed` · `canceled` · `needs_input`. |
| `text` | Merged assistant text, including audio transcripts not already supplied as text. |
| `media` | Optional array of unchanged assistant [media blocks](./daemon-api.md#message-and-chunk-media), including streamed blocks for unconfirmed drafts. |
| `annotations` | Structured text-block annotations (such as `citation` entries with `url`, optional `title`, and optional byte `span`). Omitted when none were emitted. |
| `usage` | Full `api.SessionUsage`: `totals` (calls, `tokens.input/output/...`, `cost_nano` in nano-USD) plus per-model/tier/tool breakdowns. Omitted when unavailable. |
| `changes` | File mutations tracked for the session (`path`, `kind` = `created`/`modified`/`deleted`, `additions`, `deletions`, ...). |
| `error` | Present only on failure. |

### `jsonl` (stream)

One JSON object per line, in order:

1. **Header** — `{"type":"session", ...}` with `session_id`, `workspace`, `model`, `config`, `sandbox_mode`, `daemon_version`. Published first so a caller that never created the session (a piped one-shot) still learns its id.
2. **Daemon events** — verbatim `api.Event` envelopes for the root session **and** any child subagents it spawns, byte-identical to the SSE stream and keyed by `session_id` (plus `session_created`, `session_updated`, and `session_deleted` lifecycle events for the session tree). See [§5](#5-daemon-events-youll-receive).
3. **Command results** — `{"type":"command_result","command":"/models","ok":true,"output":"...","data":[...]}` for client-local `/slash` commands, carrying both human `output` text and typed `data` payloads (`[]api.Model`, `[]api.Agent`, `api.SessionUsage`, `*api.ThinkingSetting`). Daemon turn events never use this type, so harness output and client output are always distinguishable.
4. **Terminal result** — one `api.ExecResult` tagged `{"type":"result", ...}` (same fields as `--output-format json`) as the very last line.

stdout carries frames **only** — never interleave your own writes with `--output-format jsonl`; diagnostics go to stderr.

---

## 5. Daemon Events You'll Receive

Event frames share the SSE envelope: `{"id":..., "type":..., "topic":..., "payload":{...}}`. Events most exec consumers handle:

| `type` | Payload | When it fires |
| :--- | :--- | :--- |
| `chunk` | `chunk` (streaming delta: `id`, `content[]` blocks with optional `annotations[]`, `done`, cumulative `usage`) | Assistant text/reasoning/tool-call tokens and streaming citation annotations arrive. |
| `entry_added` | `entry` (persisted conversation entry) | A message or tool result was persisted; its text supersedes streamed chunks. |
| `status_changed` | session status (`thinking`, `executing`, `waiting_permission`, `idle`, ...) | Turn progress; `idle` also confirms a cancel finished. |
| `permission_requested` | `permissions[]` (`id`, `tool_call_id`, `tool_name`, `summary`, `diff`, `grant_patterns`, `unsandboxed`, optional `repeat_in_session`, `suggested_scope`, `parts[]`, and `per_part`) | Tool call awaiting a decision — answer with a `permission` frame. `repeat_in_session` (> 0) counts earlier exact allow-once approvals in this session, and `suggested_scope` is then `session`; both are hints only and appear only when `grant_patterns` is non-empty. `grant_patterns` is empty when no safe pattern can be derived or when four or more compound parts are uncovered. Your frame decides; the daemon never widens it. `parts[]` (`id`, `command`, `covered`, `grant_patterns`) lists the commands of a compound shell request and appears only when at least one is uncovered; `per_part: true` means one to three parts are uncovered and the frame may answer per part (see [Answer a compound request per part](#answer-a-compound-request-per-part)). Dangerous combinations, unparsable scripts, and `eval`/`sh -c`/dynamic commands never carry `parts`. |
| `question_requested` | `questions[]` | `ask_question` awaiting answers — reply with a `question` frame. |
| `plan_review_requested` | `plan_reviews[]` (`id`, `tool_call_id`, `path`, `content`) | `exit_plan_mode` awaiting approval or feedback — reply with a `plan_review` frame. |
| `usage_updated` | session usage totals | After each LLM call. |
| `quota_updated` | provider quota windows (`quota` and optional sanitized `error` `{kind, message, action}` with `action` in `sign_in`, `configure`, `retry`) | Subscription-billed providers. |
| `completed` | `session_id` | A turn (or a batch of queued turns) finished. |
| `error` | `error` message | Turn failure (e.g. `unknown slash command`); the run exits non-zero. |

Other REPL-oriented events (`task_updated`, `todos_updated`, `queue_updated`, `compaction_started`, `context_updated`, ...) also pass through; ignore what you don't render.

---

## 6. Slash Commands Without the TUI

`exec` resolves a small UI-free set **locally** (no daemon turn is started) and forwards everything else to the daemon — which owns workspace commands, skills, and `/mcp:<server>:<prompt>` exactly as in the REPL:

| Command | Arguments | Description |
| :--- | :--- | :--- |
| `/model` | `[--force] [model_id]` | Shows the active model, or switches (id or alias; unknown ids rejected without a turn). Fails on `capability_mismatch` unless `--force` is passed when switching drops active-context modalities. |
| `/models` | — | Lists chat-capable models, marking the active one. |
| `/mode` | `[mode]` | Shows or sets the permission mode. |
| `/plan` | `[prompt]` | Switches to `plan` mode and optionally submits `prompt` as a planning turn. |
| `/agent` | `[name]` | Shows or sets the session agent. |
| `/agents` | — | Lists workspace agents (`data` carries `[]api.Agent`). |
| `/effort` | `[level\|default]` | Shows or sets reasoning effort on the active model. |
| `/thinking` | `[on\|off\|adaptive\|default]` | Shows or sets the model thinking strategy. |
| `/budget` | `[tokens\|default]` | Shows or sets the thinking token budget. |
| `/usage` | `[session\|quotas]` | Prints session usage (`data` carries `api.SessionUsage`), including active quota or fetch diagnostic for quota-billed models; `quotas` prints workspace quota snapshots (`data` carries `api.QuotaSnapshotResponse`). |
| `/compact` | `[focus]` | Triggers daemon-side compaction as a turn. |
| `/fork` | `[title]` | Branches the current session and rebinds the run to the fork (`data` carries the forked `api.Session`). In `jsonl` mode the event stream follows the fork from that point on; a running source session is rejected. |
| `/login` | `/auth`, `/signin` · `[provider]` | Fails with a pointer to `tasksmith auth login [provider] [--paste]`: provider sign-in waits on a browser or a pasted redirect URL, which a headless run cannot supply. |
| `/help` | — | Lists local commands and the forwarding rule. |
| `/exit` | `/quit` | Ends the run (pending turns drain first in bidirectional mode). |

Results print as plain text in `text` output, in the result's `text` field for `json`, and as `command_result` frames in `jsonl`. `!command` shell input works in both modes. An unrecognized bare `/name` fails fast with `unknown slash command` (exit `1`) instead of being sent to the model; filesystem paths (`/etc/hosts`) and `mcp:` references are never mistaken for commands.

`/grill-me [topic]` is a forwarded workspace command. Use `--input-format jsonl` to answer its `question_requested` events with `question` control frames; a non-interactive run exits with `needs_input` at the first question.

---

## 7. Exit Codes

| Code | Meaning | Typical cause |
| :--- | :--- | :--- |
| `0` | Success. | Turn(s) completed. |
| `1` | Generic failure. | Connection, session, or turn error (including unknown slash commands). |
| `2` | Usage error. | Invalid flags, or no prompt in text-input mode from a TTY. |
| `4` | Needs input. | A permission/question came up and nothing could answer it — rerun with `--input-format jsonl`. |
| `5` | Canceled. | `{"type":"cancel"}` frame or Ctrl-C. |

CI pattern:

```bash
tasksmith -p --output-format json "Update the changelog for HEAD"
case $? in
  0) echo done ;;
  4) echo "rerun needs --input-format jsonl to approve tools" ;;
  *) echo "failed"; exit 1 ;;
esac
```

---

## 8. Recipes

**Pipe a diff through review** (stdin becomes context):

```bash
git diff main | tasksmith -p "Review this diff for bugs and security issues"
```

**Machine-readable one-shot** with status branching:

```bash
result=$(tasksmith -p --output-format json "Fix the typo in README.md")
jq -r '.status, .text' <<<"$result"
```

**Stream tokens as they generate** (`chunk` events, text blocks only):

```bash
tasksmith exec --output-format jsonl "Explain the build system" \
  | jq -rj 'select(.type=="chunk") | .payload.chunk.content[]? | select(.type=="text") | .text'
```

**Bidirectional session answering a permission prompt** — send a frame per line; the loop watches for `permission_requested`, approves it, and closes when the turn completes:

```bash
tasksmith exec --input-format jsonl --output-format jsonl > stream.ndjson <<'FRAMES'
{"type":"send","content":"Bump the version in package.json to 1.2.0"}
FRAMES
```

A driver script reads `stream.ndjson` events and writes `{"type":"permission","permission":{"request_id":"...","tool_call_id":"...","kind":"allow_once"}}` back to the process's stdin to approve, then `{"type":"close"}` to finish.

**Throwaway CI session** (nothing persisted after the run):

```bash
tasksmith -p --ephemeral --mode accept_edits "Add unit tests for internal/exec"
```

**Resume a session from a previous run** (the id came from the header or result envelope):

```bash
tasksmith exec --session 0193abcd-... "Now apply the review feedback from before"
```

**Branch a session before continuing** (the source stays untouched; `--title` optionally names the fork):

```bash
tasksmith exec --session 0193abcd-... --fork "Try the alternative approach"
```

---

## 9. Embedding (Go SDK)

The public `client` package (`github.com/masterkeysrd/tasksmith/client`) is the Go SDK surface — the same one `exec` itself uses:

- `client.ConnectOrStart(...)` — connect to the daemon on `brain.sock`, or spawn a detached healthy one and wait. `client.DefaultSocketPath()`, `client.SpawnDetached`, `client.WaitForSocketHealthy` cover custom setups.
- Session and stream calls (`CreateSession`, `Send`, `Cancel`, `Watch`, `ForkSession`, ...) mirror what the CLI does over HTTP + SSE.

Two integration styles:

1. **In-process**: import `client` and drive the daemon API directly.
2. **Subprocess**: run `tasksmith exec --output-format jsonl` and parse frames with `api.NewExecFrameReader` (`NextEvent`, `NextInputFrame`) / `api.WriteNDJSON` — the identical framing documented above, which is also the contract for thin TypeScript/Python subprocess wrappers.

---

## See Also

- [CLI Command Reference](./cli.md) — REPL flags, slash commands, keybindings, daemon subcommands.
- [Headless Execution & CI guide](../guides/headless-exec.md) — workflow walkthroughs.
- [Daemon Architecture](../architecture/daemon.md) — what runs behind `brain.sock`.
