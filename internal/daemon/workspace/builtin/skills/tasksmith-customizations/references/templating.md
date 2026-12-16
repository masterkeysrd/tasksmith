# Instruction templates

WARP renders supported resource instructions with Go `text/template`, after expanding dollar shorthand. TaskSmith renders workspace and agent instructions for session prompts, and renders skills and commands when invoked. It can render Decision instructions through its workspace API, but does not currently evaluate Decision resources. A resource being discovered does not mean its instructions are automatically rendered or used.

## Syntax and arguments

| Syntax | Meaning |
| --- | --- |
| `$Name`, `${Name}`, `{{.Name}}` | Named value in the render context. |
| `$1`, `$2` | Positional arguments when supplied by the caller. |
| `$ticker` or `{{.ticker}}` | Named Skill, Command, or Decision argument. |
| `$$` | Literal dollar sign. |
| `{{range .Agent.Skills}}...{{end}}` | Go template control flow over available values. |

Use named arguments declared in `spec.arguments` for predictable Skill and Command invocation; defaults and required checks are described in [skills](skills.md) and [commands](commands.md). Available variables depend on the resource type and caller, and absent values should not be assumed to exist. Template parsing or execution can fail.

## Context values

Common metadata is available as `Name`, `DisplayName` (falling back to `Name`), `Description`, and `Labels`. Type-specific fields such as `Models`, `Skills`, `Commands`, `Subagents`, `Rules`, `Triggers`, `Tools`, `Arguments`, and `ArgumentHint` are exposed where the renderer supplies them; not every field exists for every resource.

| Object or shorthand | Available information when supplied |
| --- | --- |
| `.Workspace`, `$WorkspaceDir`, `$WorkspacePath` | Workspace directory and manifest path. |
| `.Project`, `$ProjectDir` | Project name, display name, and directory. |
| `.Context`, `$ContextPath` | Project context path and raw instructions when a context exists. |
| `.Agent` | Agent name, description, directory, path, and potentially resolved skills, tools, commands, subagents, and rules. |
| `.Skill`, `.Command`, `.Decision`, `.Rule` | Resource-specific metadata, directory, path, and relevant argument or routing fields. |
| `.Environment` | Non-secret host metadata, working directory, Git state, and CLI tool availability probes (see below). Distinct from `{{.Env}}`, which holds a `Tool` or `MCP` manifest's own `spec.env` map. |
| `.Limits` | Active tool output-spilling thresholds, built-in filesystem caps, and active model context/output token limits (see below). |
| `.Attribution` | Resolved git commit trailer (`.Attribution.Commit`) and PR body footer (`.Attribution.PR`) merged from `$XDG_CONFIG_HOME/tasksmith/settings.json` and `$XDG_DATA_HOME/tasksmith/workspaces/<hash>/settings.json` (empty strings when disabled or unconfigured). |

TaskSmith passes the active workspace, project, `.Environment`, `.Limits`, and `.Attribution` to its Agent, Tool (built-in and custom), Skill, Command, Rule, and Workspace renderers. Only agent rendering supplies a resolved agent (`HasTool`, `DeferredTools`, `ConditionalRules`); do not assume a skill or command receives the invoking agent's resolved capabilities. Context exists only when the project has one. Template `Path` values for resource objects may be constructed from a resource name and directory rather than the original manifest filename; use the skill directory returned by `load_skill` when accessing supporting files. Workspace rendering receives workspace context but not a project from TaskSmith.

### `.Environment` fields

Binary probes inspect the effective subprocess `PATH` (falling back to the sandbox default `PATH`) without spawning processes. In restricted (untrusted) workspaces, Git repository probing is skipped so untrusted repositories cannot trigger external `git` execution.

| Field | Type | Meaning |
| --- | --- | --- |
| `.Environment.Date` | string | Current calendar date (`YYYY-MM-DD`, day-granularity for prompt-cache stability). |
| `.Environment.OS` | string | Operating system (`runtime.GOOS`, e.g. `darwin`, `linux`). |
| `.Environment.Arch` | string | CPU architecture (`runtime.GOARCH`, e.g. `arm64`, `amd64`). |
| `.Environment.User` | string | Effective user name. |
| `.Environment.Host` | string | Hostname. |
| `.Environment.Shell` | string | Resolved shell path/display name (or `SHELL` when `auto` on Unix). |
| `.Environment.ShellFlavor` | string | Resolved shell command syntax flavor (`"posix"` or `"powershell"`). |
| `.Environment.Home` | string | User home directory. |
| `.Environment.CWD` | string | Active session working directory (reflects linked worktree paths when running in a worktree session) or workspace CWD. |
| `.Environment.Terminal` | string | Terminal identifier (`TERM_PROGRAM`, falling back to `TERM`). |
| `.Environment.GitRepo` | bool | `true` when `.Environment.CWD` is inside a Git repository (always `false` in restricted workspaces). |
| `.Environment.GitBranch` | string | Active Git branch name or detached short commit (`HEAD@<sha>`), empty when not in a Git repo. |
| `.Environment.GitAvailable` | bool | `true` when `git` is executable on the subprocess `PATH`. |
| `.Environment.RgAvailable` | bool | `true` when `rg` (ripgrep) is executable on the subprocess `PATH`. |
| `.Environment.GhAvailable` | bool | `true` when `gh` (GitHub CLI) is executable on the subprocess `PATH`. |

### `.Limits` fields

| Field | Type | Meaning |
| --- | --- | --- |
| `.Limits.OutputMaxBytes` | int | Active tool output spill threshold in bytes (default `32768`). |
| `.Limits.OutputMaxLines` | int | Active tool output spill threshold in lines (default `500`). |
| `.Limits.OutputHeadLines` | int | Leading lines kept in a spilled output preview (default `100`). |
| `.Limits.OutputTailLines` | int | Trailing lines kept in a spilled output preview (default `100`). |
| `.Limits.ViewDefaultLines` | int | Default `view` line limit (`500`). |
| `.Limits.ViewMaxLines` | int | Maximum `view` line limit (`2000`). |
| `.Limits.ViewMaxBytes` | int | Maximum `view` byte budget (`32768`). |
| `.Limits.GrepDefaultLimit` | int | Default `grep` match limit (`100`). |
| `.Limits.GrepMaxLimit` | int | Maximum `grep` match limit (`500`). |
| `.Limits.GlobDefaultLimit` | int | Default `glob` match limit (`200`). |
| `.Limits.GlobMaxLimit` | int | Maximum `glob` match limit (`500`). |
| `.Limits.ListDefaultLimit` | int | Default `ls` entry limit (`200`). |
| `.Limits.ListMaxLimit` | int | Maximum `ls` entry limit (`500`). |
| `.Limits.ContextTokens` | int | Active session model context window in tokens (`0` when unresolved). |
| `.Limits.OutputTokens` | int | Active session model max output tokens (`0` when unresolved). |

### `.Attribution` fields

Configured in user-owned XDG `settings.json` files (`$XDG_CONFIG_HOME/tasksmith/settings.json` globally, optionally overridden per workspace in `$XDG_DATA_HOME/tasksmith/workspaces/<hash>/settings.json`, never in WARP manifests). Unconfigured fields default to `""` (disabled); setting a field to `""` in a project override disables a globally configured value.

| Field | Type | Meaning |
| --- | --- | --- |
| `.Attribution.Commit` | string | Resolved git commit trailer line (e.g. `Co-Authored-By: TaskSmith <tasksmith-agentic[bot]@users.noreply.github.com>`), or `""` when disabled. |
| `.Attribution.PR` | string | Resolved pull request body footer line (e.g. `*Generated with [TaskSmith](https://github.com/masterkeysrd/tasksmith)*`), or `""` when disabled. |

A caller can supply additional globals through render options, but they are not universally available. For example, a custom agent or tool can adapt instructions to available CLI tools and active limits:

```markdown
{{if .Context}}{{.Context.Instructions}}{{end}}
{{if .Environment.GitAvailable}}Use `git` for repository history checks.{{end}}
{{if .Limits.OutputMaxLines}}Keep command output under {{.Limits.OutputMaxLines}} lines.{{end}}
{{range .Agent.Skills}}
- {{.Name}}: {{.Description}}
{{end}}
```

These templates are instructions, not a mechanism to grant tool permissions or activate unsupported resource kinds.
