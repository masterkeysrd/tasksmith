# CLI Flags and Subcommands

Use these commands from the shell. Session flags select which conversation to open; daemon flags control the background process.

## Root Invocation: `tasksmith`

Invoking `tasksmith` without a subcommand automatically starts the interactive terminal REPL attached to the Brain daemon:

```bash
tasksmith [flags]
```

With `-p` / `--print`, the root command runs a single headless turn instead of the REPL — identical to `tasksmith exec`:

```bash
tasksmith -p "summarize this repo"
git diff | tasksmith -p "review this diff"
```

## Subcommands

| Command | Usage | Description |
| :--- | :--- | :--- |
| **`repl`** | `tasksmith repl [flags]` | Starts the [interactive terminal REPL](../../guides/cli.md) (identical to invoking `tasksmith` directly). |
| **`acp`** | `tasksmith acp [--socket <path>] [-w <workspace>]` | Serves [editor sessions](../../guides/acp.md) over JSON-RPC stdio. Each new, loaded, or resumed session uses the editor’s `cwd`; `-w` supplies the fallback workspace for listing and deleting unknown sessions. Deleting a previously closed session uses its original workspace. Load replays history; resume does not. Close detaches without deleting history. |
| **`exec`** | `tasksmith exec [flags] [prompt...]` | Runs a single headless task against the Brain daemon and exits. Prompt text comes from arguments and/or piped stdin; `--input-format jsonl` drives a bidirectional NDJSON session. See the [Headless Execution Reference](../exec.md). |
| **`mcp list`** | `tasksmith mcp list` | Lists built-in server names and descriptions, not workspace connections. |
| **`mcp serve`** | `tasksmith mcp serve <name> [flags]` | Runs `browser`, `computer`, or `mobile` over stdio. Pass [browser flags](#browser-server-flags), computer flags (`--display`, `--max-width`), or [mobile flags](../mcp/mobile.md#server-flags) after the name. |
| **`daemon serve`** | `tasksmith daemon serve [flags]` | Runs the Brain daemon in the foreground. If lock-holding shutdown teardown takes longer than 8 seconds before releasing `brain.lock`, logs `daemon: shutdown timed out; forcing exit` and exits with status `1`. |
| **`daemon start`** | `tasksmith daemon start` | Spawns and detaches the Brain daemon process in the background. |
| **`daemon stop`** | `tasksmith daemon stop` | Requests graceful shutdown and waits up to 10 seconds for `brain.lock` to be released. On lock timeout, exits with an error instead of printing `Daemon stopped.` The error gives the recorded PID and liveness when available, advises using `lsof` to verify the holder is the intended daemon before terminating it, and warns not to delete the lockfile. |
| **`daemon status`** | `tasksmith daemon status` | Checks daemon process health, build version, IPC socket connectivity, and active workspace runtimes. |
| **`sandbox status`** | `tasksmith sandbox status` | Reports native OS kernel sandbox backend availability, one-time host setup status (on Windows, whether the traverse capability ACE is installed on system root ancestors), and remediation guidance when unavailable. |
| **`sandbox setup`** | `tasksmith sandbox setup` | Performs one-time host preparation for native OS sandboxing. On Windows, grants the fixed TaskSmith traverse capability SID non-inheritable traverse metadata access on `C:\` and `C:\Users`, plus read/write access on `\\.\NUL` when not already granted to `ALL APPLICATION PACKAGES` (requires an elevated Administrator terminal once per machine; never needed per chat). |
| **`sandbox teardown`** | `tasksmith sandbox teardown` | Removes machine-level sandbox host permissions installed by `tasksmith sandbox setup` (requires an elevated Administrator terminal on Windows). |
| **`version`** | `tasksmith version [--check]` | Prints the client build version, the running daemon's version (when reachable without spawning), and any cached update notice. Pass `--check` to probe GitHub Releases immediately, bypassing the 12-hour cache. |
| **`auth login`** | `tasksmith auth login [provider] [--no-browser] [--paste]` | Starts the provider's browser sign-in and waits for it to settle. Antigravity prints the URL and supports `--no-browser` and `--paste`. Codex, Claude Code, and GitHub Copilot require browser sign-in on the daemon host and do not support those flags. Name the provider when multiple OAuth presets are available. |
| **`auth status`** | `tasksmith auth status [provider] [--json]` | With a name, shows provider, auth type, status and available account, scope, default model, model count and error details. Without a name, lists `PROVIDER / AUTH / STATUS / ACCOUNT / SCOPE`. `--json` writes an indented object for one provider or an array for the full list. |
| **`auth logout`** | `tasksmith auth logout [provider]` | Removes the daemon-stored OAuth credentials for one provider and reports `Signed out of <provider>` or `<provider> was not signed in`. |

All `auth` subcommands require a running daemon (`tasksmith daemon start`) and never spawn one.

## Browser server flags

`tasksmith mcp serve browser [flags]` runs over stdio. To enable it for an agent, use `/mcp` or an [MCP manifest](../manifests/mcp.md#built-in-browser-server). See the [Browser MCP Server Reference](../mcp/browser.md) for the complete tool catalog and runtime limits.

| Flag | Default | Effect |
| --- | --- | --- |
| `--headless` | `false` | Launch without a visible window. |
| `--cdp-url <url>` | Unset | Attach to a CDP HTTP or WebSocket endpoint instead of launching a browser. |
| `--user-data-dir <dir>` | Temporary profile | Use a specific browser profile directory. |
| `--viewport <WxH>` | `1280x800` | Set the initial viewport in CSS pixels. |
| `--chrome-path <path>` | Auto-detect | Select a Chrome, Chromium or Edge executable. |
| `--max-image-width <pixels>` | `1280` | Downscale wider screenshots. |
| `--enable-diagnostics` | `false` | Expose `read_diagnostics` for console and network logs. |
| `--enable-eval` | `false` | Expose `eval` to execute JavaScript in the page. |
| `--enable-uploads` | `false` | Expose `upload_file` to attach local files to file inputs. |

## Global Flags

Workspace and socket flags are inherited. Help is available on each command; `--version` reports the root command’s version.

| Flag | Short | Default | Description |
| :--- | :--- | :--- | :--- |
| `--workspace <path>` | `-w` | `.` (current directory) | Path to the target workspace root directory. Discovers `WORKSPACE.md` and `.agents/`. |
| `--socket <path>` | | `$XDG_RUNTIME_DIR/tasksmith/brain.sock` | Explicit path or endpoint for the Brain daemon IPC transport. On Unix, defaults to `$XDG_RUNTIME_DIR/tasksmith/brain.sock` (fallback `~/.local/state/tasksmith/run/brain.sock`). On Windows, accepts either an explicit Named Pipe (`\\.\pipe\...`) or any filesystem path (deterministically hashed to `\\.\pipe\tasksmith-<hash>` with a sibling `.lock` file), defaulting under `%LOCALAPPDATA%\tasksmith\run\`. |
| `--version` | | | Print the client build version and exit. Uses the release stamp, then Go’s embedded module version, then `v0.0.0-dev`. |
| `--help` | `-h` | | Print help and usage information for any command. |

## REPL Session Flags

The following flags are accepted by `tasksmith` and `tasksmith repl` (also shared with `exec`) — `tasksmith daemon` subcommands reject them:

| Flag | Short | Default | Description |
| :--- | :--- | :--- | :--- |
| `--session <id>` | | *(none)* | UUIDv7 of an existing session to resume immediately. |
| `--continue` | `-c` | `false` | Resume the workspace's most recently updated top-level session (including forks). Ignored when `--session` is given; starts a fresh session when the workspace has none. |
| `--fork` | | `false` | Branch the resolved session (`--session` or `-c`) and attach to the fork instead of mutating the source. `--title` names the fork. A usage error when no session resolves. |
| `--agent <name>` | | `main` | Default agent persona to activate for newly initialized sessions. |
| `--model <id>` | | Provider default | Upstream model identifier (e.g., `openai/gpt-5.5` or `ollama/qwen3.8`). |
| `--title <title>` | | *(none)* | Optional human-readable title assigned to a newly created session. |
| `--sandbox <mode>` | | `native` when available | Sandbox isolation backend for sessions this client creates: `native` (OS kernel sandboxes) or `local` (in-process confinement). The mode is resolved per session at creation — one daemon can serve native and local sessions side by side — and cannot be changed afterwards (resuming an existing session with a differing request surfaces a warning instead). `native` requests degrade to `local` with a warning when a host probe shows kernel sandboxing is unusable (`sandbox-exec`/`bwrap` missing, restricted containers, nested sandboxes). |
| `--fullscreen` | | `false` | REPL only: run the terminal UI in alt-screen fullscreen mode with a scrollable transcript viewport (`PgUp`/`PgDn`, `Ctrl+U`/`Ctrl+D`, `Ctrl+B`/`Ctrl+F`, `Home`/`End`, mouse wheel) instead of inline scrollback flushing. |
| `--pprof` | | `false` | Serve Go `net/http/pprof` endpoints for this terminal UI process on a private (`0600`) Unix socket beside the daemon socket, named `client-<pid>.pprof.sock`. A startup notice shows the path and a `curl --unix-socket` command to capture a heap profile. No TCP port is opened, and the socket is removed on exit. |

## Headless Execution Flags (`exec` / `--print`)

Headless execution has its own reference page: [Headless Execution Reference](../exec.md) — flags, input/output framing, the bidirectional NDJSON control-frame protocol, daemon events, slash commands without the TUI, exit codes, and SDK embedding. The `exec` subcommand row appears in the Subcommands table above, and the REPL session flags apply to `exec` with the same meaning.

| Flag | Short | Default | Description |
| :--- | :--- | :--- | :--- |
| `--print` | `-p` | `off` | Root flag only: run the positional prompt headlessly instead of starting the REPL. |
| `--input-format <format>` | | `text` | stdin handling: `text` or `jsonl` (bidirectional control frames). See [§3](../exec.md#3-input-rules). |
| `--output-format <format>` | | `text` | stdout framing: `text`, `json`, or `jsonl`. See [§4](../exec.md#4-output-framing). |
| `--effort <level>` | | *(model default)* | Reasoning effort level (e.g. `low`, `medium`, `high`, or `default`). |
| `--mode <mode>` | | `default` | Permission mode: `default`, `accept_edits`, `plan`, `ask`, `auto`. |
| `--max-turns <n>` | | `0` | Stop after this many completed turns (`0` = unlimited). Enforced client-side; most useful in bidirectional runs. |
| `--ephemeral` | | `off` | Delete the session once the run settles. Ideal for throwaway CI runs. |
| `--force` | | `off` | `exec` and root `-p`. Force a resumed session's `--model` switch even if it drops input modalities active in live context. |

## Daemon Flags

| Flag | Subcommand | Default | Description |
| :--- | :--- | :--- | :--- |
| `--lock <path>` | `daemon serve` | `$XDG_RUNTIME_DIR/tasksmith/brain.lock` | Override path for the daemon process lockfile. With a custom `--socket` and no `--lock`, the lock defaults to the socket path with a `.lock` extension. |
| `--pprof` | `daemon serve` | `false` | Register Go `net/http/pprof` endpoints, including `/debug/pprof/goroutineleak`, on the daemon’s existing Unix domain socket. No TCP port is opened. |

## Authentication flags

| Flag | Command | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--no-browser` | `auth login` | `false` | Print the Antigravity authorization URL instead of opening it. |
| `--paste` | `auth login` | `false` | Finish Antigravity sign-in by pasting the redirect URL. |

## Environment variables

| Variable | Default when unset | Use |
| :--- | :--- | :--- |
| `XDG_CONFIG_HOME` | `~/.config` (Unix) / `%LOCALAPPDATA%` (Windows) | User configuration and appearance. |
| `XDG_DATA_HOME` | `~/.local/share` (Unix) / `%LOCALAPPDATA%` (Windows) | Workspace data, trust, and credentials. |
| `XDG_STATE_HOME` | `~/.local/state` (Unix) / `%LOCALAPPDATA%` (Windows) | Logs and fallback runtime state. |
| `XDG_RUNTIME_DIR` | `$XDG_STATE_HOME/tasksmith/run/` (Unix) / `%LOCALAPPDATA%\tasksmith\run\` (Windows) | Socket / Named Pipe lockfiles and runtime state. |
| `XDG_CACHE_HOME` | `~/.cache` (Unix) / `%TEMP%` (Windows) | Cache base directory. |
| `TASKSMITH_APPNAME` | `tasksmith` | Application directory name under the XDG bases. |
| `TASKSMITH_SHELL` | Unset (uses `settings.json` `shell.program`, defaulting to `auto`) | Overrides the shell executable or preset (`auto`, `pwsh`, `powershell`, `git-bash`, or custom path) for the `bash` tool. |
| `TASKSMITH_NO_UPDATE_CHECK` | Unset (enabled in interactive runs; disabled when `CI=true`) | Set to `1` or `true` to disable the 12-hour cached release update check (`$XDG_CACHE_HOME/tasksmith/update-check.json`). |
| `NO_COLOR` | Unset | A nonempty value disables ANSI color in the REPL exit summary. |

## See Also

- [CLI reference index](../cli.md)
- [Cli guide](../../guides/cli.md)
- [Sessions guide](../../guides/sessions.md)
- [Headless exec guide](../../guides/headless-exec.md)
- [Acp guide](../../guides/acp.md)
