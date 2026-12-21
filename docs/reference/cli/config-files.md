# CLI Configuration and State Files

User settings follow the XDG base directories. Workspace policies and session records are separate from terminal appearance settings.

## State, Log, and Socket Locations

TaskSmith adheres to the XDG Base Directory Specification for state persistence, logs, and configuration on Linux and macOS. On Windows, when `XDG_*` environment variables are unset, config, data, state, and runtime directories resolve under `%LOCALAPPDATA%\tasksmith\` (`%TEMP%\tasksmith\` for cache), and daemon IPC uses owner-scoped Named Pipes (`\\.\pipe\tasksmith-...`); explicit `XDG_*` overrides remain honored on all platforms.

| Category | Path | Purpose | Persistence |
| :--- | :--- | :--- | :--- |
| **Global Config** | `~/.config/tasksmith/` | Root directory for machine-wide user configuration (`$XDG_CONFIG_HOME`). | Permanent |
| **Global Secrets** | `~/.config/tasksmith/.env` | Global fallback environment variables and upstream API credentials. | Permanent |
| **Global Resources** | `$XDG_CONFIG_HOME/tasksmith/agents/`, `~/.agents/` | User-tier manifests. When both directories define the same kind and name, the XDG definition wins. | Permanent |
| **Global Providers** | `~/.config/tasksmith/agents/providers/*.yaml` | User-tier model provider manifests available across all workspaces. | Permanent |
| **Global Agents** | `~/.config/tasksmith/agents/agents/*.agent.md` | User-tier custom agent personas and instructions. | Permanent |
| **Global Rules** | `~/.config/tasksmith/permissions.json` | Persistent machine-wide permission allow and deny rules. | Permanent |
| **Global Settings** | `~/.config/tasksmith/settings.json` | Machine-wide daemon and CLI preferences such as git commit/PR attribution trailers, prompt feature guidance/appends, and interactive CLI tips (`0600`). | Permanent |
| **Provider Credentials** | `$XDG_DATA_HOME/tasksmith/credentials/` | OAuth 2.0 PKCE credentials with restricted permissions (`0600`). | Permanent |
| **Trust Store** | `~/.local/share/tasksmith/trust.json` | Machine-wide trusted directories registry, trust scopes (`folder` / `parent`), and executable fingerprints (`$XDG_DATA_HOME`). | Permanent |
| **Workspace Metadata** | `~/.local/share/tasksmith/workspaces/<hash>/workspace.json` | Workspace schema version and binary version for automated upgrade migrations. | Permanent |
| **Workspace DB** | `~/.local/share/tasksmith/workspaces/<hash>/tasksmith.db` | SQLite database storing turn journals, messages, and session state (`$XDG_DATA_HOME`). | Permanent |
| **Project Rules** | `~/.local/share/tasksmith/workspaces/<hash>/permissions.json` | Project-scoped persistent permission allow and deny rules. | Permanent |
| **Project Settings** | `~/.local/share/tasksmith/workspaces/<hash>/settings.json` | Project-scoped daemon preference overrides (e.g., per-workspace attribution or prompt feature overrides; never committed to git). | Permanent |
| **Runtime Socket** | `$XDG_RUNTIME_DIR/tasksmith/brain.sock` | Active Unix domain IPC socket used by CLI and daemon. | Ephemeral |
| **Fallback Socket** | `~/.local/state/tasksmith/run/brain.sock` | Socket location when `XDG_RUNTIME_DIR` is unset (runtime home resolves under `$XDG_STATE_HOME`). | Ephemeral |
| **Process Lock** | `$XDG_RUNTIME_DIR/tasksmith/brain.lock` | File lock ensuring a single background daemon runs per user. | Ephemeral |
| **Daemon Logs** | `~/.local/state/tasksmith/logs/daemon.jsonl` | Structured JSON Lines log file with daily rolling rotation (`$XDG_STATE_HOME`). | Permanent |
| **Workspace Root** | `<workspace-root>/WORKSPACE.md` | Workspace declaration, project boundaries, defaults, and security policies. | Permanent |
| **Workspace Env** | `<workspace-root>/.env` | Workspace-scoped secrets and environment variables. | Permanent |
| **Workspace Agents** | `<workspace-root>/.agents/` | Workspace-tier agents, skills, commands, decisions, and tool manifests. | Permanent |

## Status Line Fields

Edit `~/.config/tasksmith/statusline.json` to configure the status line on the next REPL start, or use `/statusline` to preview changes live. The default file is:

```json
{
  "rows": [
    ["hint", "mode", "model", "effort", "warnings"],
    ["context", "cost", "tokens"]
  ],
  "compact": false
}
```

| Field | Type | Behavior |
| :--- | :--- | :--- |
| `rows` | Array of up to two ordered arrays of segment IDs | The first configured segment in each row is left-aligned; the rest are grouped on the right. The second row separates its right-hand segments with `·`. Rows with no visible segments are omitted. |
| `compact` | Boolean | Defaults to `false`. Uses shorter segment text where available without changing row assignments. |

| Segment ID | Default text | Compact text |
| :--- | :--- | :--- |
| `hint` | `Shift+Tab mode · /help`, or the Ctrl+C cancel prompt. | Unchanged. |
| `mode` | Permission mode badge, e.g. `[accept edits]`. | `[edits]` for accept edits; other modes are unchanged. |
| `model` | Active model with its provider when known, e.g. `Gemini 4 Neon (antigravity)`. | Model only; also used when space is tight. |
| `effort` | Thinking setting, or `default effort` when the provider chooses. | Unchanged. |
| `warnings` | Active workspace and MCP warning count (warning icon + `N warnings`, e.g. `! N warnings`); hidden at zero. | Warning icon + `N` (e.g. `! N`). |
| `context` | Context window usage, e.g. `Context 109.5k/400.0k (27%)`. | `27%` |
| `cost` | Session cost, e.g. `Cost $0.42`. A leading `≥` means some calls had no pricing data. For subscription-billed models, shows remaining quota with a reset countdown when available, e.g. `Quota 94% (↻ 3h40m)`. | Amount or remaining quota, without the label or countdown. |
| `tokens` | Session input and output tokens, e.g. `Tokens ↑128.4k ↓8.3k`. Input includes cached tokens. | `↑128.4k ↓8.3k` |

IDs are trimmed and matched case-insensitively. Unknown IDs, duplicates after the first occurrence, and rows beyond the second are dropped and reported. If no valid segments remain, the default rows are used. The former `segments` field and `usage` ID are not supported; use `rows` with separate `cost` and `tokens` IDs instead.

## Theme preference (`theme.json`)

`$XDG_CONFIG_HOME/tasksmith/theme.json` is optional and read at startup. Use `/theme [name]` to select a built-in or custom theme for the running REPL. Custom theme definitions live in `$XDG_CONFIG_HOME/tasksmith/themes/<name>.json`, not in the preference file.

| Field | Type | Default | Effect |
| :--- | :--- | :--- | :--- |
| `theme` | string | `dark` | Startup built-in theme name; unknown names fall back to `dark`. |
| `transparent` | boolean | `false` | Let the terminal background show through canvas, panel, hover, and active surfaces. |

## Sandbox policy files

| Scope | Path | Editor |
| :--- | :--- | :--- |
| Global | `$XDG_CONFIG_HOME/tasksmith/sandbox.json` | `/sandbox` → Global |
| Project | `$XDG_DATA_HOME/tasksmith/workspaces/<hash>/sandbox.json` | `/sandbox` → Project |

## Daemon and CLI settings (`settings.json`)

Optional JSON settings for daemon-wide runtime preferences and global CLI user preferences, read live without modifying the repository:

| Scope | Path | Precedence |
| :--- | :--- | :--- |
| Project | `$XDG_DATA_HOME/tasksmith/workspaces/<hash>/settings.json` | Highest (overrides global per daemon field; edited via `/settings`) |
| Global | `$XDG_CONFIG_HOME/tasksmith/settings.json` | User-wide default (edited via `/settings`, `/setup`, and `/tips`) |

```json
{
  "attribution": {
    "commit": "Co-Authored-By: TaskSmith <tasksmith-agentic[bot]@users.noreply.github.com>",
    "pr": "*Generated with [TaskSmith](https://github.com/masterkeysrd/tasksmith)*"
  },
  "cli": {
    "tips": true,
    "copy_on_select": true,
    "icons": "auto"
  },
  "shell": {
    "program": "auto"
  },
  "prompts": {
    "features": {
      "mermaid": true,
      "math": true
    },
    "append": [
      "Keep responses concise and prefer standard library helpers."
    ]
  }
}
```

| Field | Type | Default (unconfigured) | Behavior |
| :--- | :--- | :--- | :--- |
| `attribution.commit` | string (optional) | `""` (disabled) | Trailer appended to `git commit` guidance in the `bash` tool. Omit to inherit from global; set to `""` to explicitly disable and instruct agents not to add AI co-author trailers. |
| `attribution.pr` | string (optional) | `""` (disabled) | Footer appended below a `---` rule in `gh pr create` guidance. Omit to inherit from global; set to `""` to explicitly disable PR attribution footers. |
| `cli.tips` | boolean (optional) | `true` (enabled) | Global CLI preference controlling interactive tips above the composer (draft/streaming workflow hints plus idle-session `/compact` after 3m and `/clear` after 1h nudges). Toggled live with `/tips [on\|off]`. |
| `cli.copy_on_select` | boolean (optional) | `true` (enabled) | Global CLI preference controlling whether dragging to select transcript text automatically copies the selection to the clipboard on release, showing a transient right-aligned `copied N chars to clipboard` notice above the composer. |
| `cli.icons` | string (optional) | `"auto"` | Global CLI preference controlling terminal icon rendering: `"auto"`, `"nerd"`, `"unicode"`, or `"ascii"`. `"auto"` detects built-in Nerd Font terminals (Ghostty, WezTerm), Windows Terminal / kitty / Alacritty font configs, and locally installed Nerd Fonts, falling back to single-cell BMP Unicode over SSH, on `dumb`/`linux` terminals, or when no Nerd Font is found. |
| `cli.bell` | string (optional) | `"unfocused"` | Global CLI preference controlling terminal bell alerts on `blocked`, `done`, or `error` transitions: `"unfocused"` (only when the terminal window is unfocused), `"always"` (regardless of focus; useful in tmux without `focus-events on`), or `"off"`. |
| `shell.program` | string (optional) | `"auto"` | Shell executable preference used by the `bash` tool: `"auto"`, `"pwsh"`, `"powershell"`, `"git-bash"`, or a custom executable name/path. On Windows, `"auto"` probes `pwsh.exe` → `powershell.exe` → Git Bash (excluding WSL `System32\bash.exe`); on Unix, `"auto"` uses `sh -c`. Can be overridden per process with `TASKSMITH_SHELL`. |
| `prompts.features` | `map[string]bool` (optional) | `{"mermaid": true, "math": true}` | Per-feature toggles for built-in `<output_capabilities>` guidance injected into top-level human-facing session system prompts (`mermaid` fenced diagrams and `math` LaTeX notation). Omitted keys inherit from global or built-in defaults; set a key to `false` to disable it. Unknown keys are ignored. |
| `prompts.append` | `string[]` (optional) | `[]` | Extra user-supplied instructions injected into top-level human-facing session system prompts inside `<user_instructions>`. Blank entries are skipped; global and project entries are trimmed and concatenated in scope order (global then project). |

During first-run onboarding and `/setup`, the **Git & PR Attribution** step defaults to enabled (showing the exact commit trailer and PR footer preview) and writes the user's choice to `$XDG_CONFIG_HOME/tasksmith/settings.json`. Unconfigured headless runs default to disabled.

## See Also

- [CLI reference index](../cli.md)
- [Appearance guide](../../guides/appearance.md)
- [Permissions guide](../../guides/permissions.md)
- [Sandbox guide](../../guides/sandbox.md)
- [Trust guide](../../guides/trust.md)
