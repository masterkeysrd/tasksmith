# Claude Code

The `claudecode` provider is a completion backend for an eligible Claude account. TaskSmith uses Loom to run the installed Claude Code CLI (`claude`) on the daemon host. This is separate from the [Anthropic API provider](./anthropic.md) and does not use an Anthropic API key.

| Setting | Required value or behavior |
| :--- | :--- |
| Daemon host | Install `claude` and make it available to the daemon. First-time sign-in and reauthorization require a browser on that host. |
| `metadata.name` and `spec.type` | Both must be `claudecode`. |
| `spec.auth` | `type: oauth2` only. Do not supply credential fields, an auth header, or vendor tokens in `.env`. |
| `spec.endpoint`, `spec.headers`, `spec.config` | Managed by the integration; leave these fields unset. |
| `spec.models`, `spec.defaultModels.completion` | Configure completion models and a default your account can use. Preset aliases are [suggestions](../providers.md#tier-aliases), not account entitlements. |
| Billing | Subscription quota, not per-token dollars. TaskSmith shows remaining percentages and reset windows only when the vendor reports them. |

Choose **Claude Code** in `/setup` and complete sign-in in the browser on the daemon host. In an existing workspace, add the preset from `/providers` and use `/login claudecode` (or `tasksmith auth login claudecode` with a running daemon). This flow does not support callback paste, `--no-browser`, or headless device login. See [Provider Sign-In](../cli/slash-commands.md#provider-sign-in-login) for status and logout.

Use **Manage models** in `/providers` to browse the available catalog. Actual model access depends on the signed-in account; a preset entry is not proof of access. Use `/model` to select a configured completion model.

## Preset model limits

These are the Anthropic catalog limits Loom uses to enrich Claude Code model metadata; they are not account-specific measurements. In TaskSmith, nonzero manifest limits override live catalog values for the same fields. Removing a limit lets provider metadata supply it when available. Actual model access depends on the signed-in account.

| Model ID | Context (tokens) | Maximum output (tokens) |
| :--- | ---: | ---: |
| `claude-haiku-5-5` | 1,000,000 | 128,000 |
| `claude-sonnet-5-6` | 1,000,000 | 128,000 |
| `claude-opus-5-6` | 1,000,000 | 128,000 |
| `claude-fable-5-2` | 1,000,000 | 128,000 |
| `claude-sonnet-5-5` | 1,000,000 | 128,000 |
| `claude-opus-5-5` | 1,000,000 | 128,000 |

## Runtime and credentials

| Runtime and credentials | Behavior |
| :--- | :--- |
| Profile | TaskSmith uses a protected, isolated profile. It does not import vendor tokens from the host environment or sync auth files from the host user's `~/.claude` into this profile. |
| Runtime | Loom's `SpawnedStdio` starts `claude` directly with an explicit allowlist of child environment variables. It does not use a shell wrapper or temporary launcher. |
| Sign-out | Clears TaskSmith's active registration even if `claude` is missing or incompatible. Vendor credential cleanup is best effort; local sign-out does not guarantee vendor-side revocation. |
| Tools | Native Claude Code tools and configuration are disabled. TaskSmith tools still follow [TaskSmith permissions](../../guides/permissions.md) and its [sandbox](../../architecture/sandbox.md). |

## Media input

Images and PDFs you attach, and media that tools such as `view` return, reach the model as user-message attachments. Media inside a tool result is moved into a following user message, because this integration does not send media inside tool results.

| Media | Support |
| :--- | :--- |
| Images | `image/png`, `image/jpeg`, `image/gif`, and `image/webp`. Several images can be sent in one turn. |
| PDFs | `application/pdf`. |
| Audio and video | Not supported. |
| URL-only images or documents | Not supported; the file contents must be available to the daemon. |

When TaskSmith has to start a fresh Claude Code session (for example after compaction, a cold restore, or a conversation that mixes tool results with new media), it sends the attachments from every user message in the conversation again, which costs extra tokens. Unsupported media fails the turn with an unsupported-modality error that names the offending message.

## Protocol trace

To diagnose streaming problems, set `TASKSMITH_CLAUDECODE_TRACE` to a file path in the environment of the **daemon** (not the client), then restart the daemon. TaskSmith appends the raw `claude` protocol lines to that file, each prefixed with `[spawn]`, `[stdin]`, `[stdout]`, or `[stderr]`. The file is created with mode `0600`. Tracing is off when the variable is unset or empty.

| Behavior | Detail |
| :--- | :--- |
| Scope | Applies to every `claudecode` session started by that daemon. |
| Content | Includes prompts, tool inputs, and model output in plain text. Treat the file as sensitive and delete it when done. |
| Rotation | None. The file grows until you remove it. |
| Failure | If the file cannot be opened, the provider fails to start and reports the error. |
