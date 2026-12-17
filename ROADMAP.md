# Roadmap

High-level overview of TaskSmith's direction and release milestones. Plans and priorities are tentative and subject to change as architecture and user workflows evolve.

---

## 0.0.7 — "Workspace Intelligence"

Deep workspace automation, semantic code intelligence, multimodal efficiency, and programmatic tool orchestration.

- **Lifecycle hooks**: deterministic `PreToolUse`, `PostToolUse`, `UserPromptSubmit`, `Stop`, and `SubagentStop` hooks gated by repository trust
- **LSP diagnostics & code intelligence**: automatic post-edit compiler/typecheck feedback, symbol navigation tools, and live `@sym:` mention resolution
- **Unified rewind**: `/rewind` timeline picker pairing conversation graph checkpoints with file journal snapshots
- **Workspace auto-notes**: private per-workspace notes (`MEMORY.md`, `/memory`, `/learn`) separate from git-tracked `AGENTS.md`
- **Plugin lifecycle & lockfile hardening**: `tasksmith plugin` CLI subcommands, interactive `/plugins` browser, and strict `warp.lock` digest verification
- **Programmatic tool orchestration ("Code Mode")**: embedded pure-Go JavaScript runtime (`goja`) in the daemon for single-turn tool chaining with full permission, journaling, and multi-client streaming parity
- **PDF page slicing & non-PDF model fallbacks**: physical PDF page slicing with automatic rendered-image (vision) and Markdown (text-only) conversion fallbacks
- **Permission reviewer evaluation & cross-mode expansion**: expanded `permreview` evaluation corpus and extending assistive/auto review beyond `auto` mode

---

## Future (unknown release)

- **Prepare for 1.0**: stabilize the daemon HTTP/SSE wire protocol (`api/`) and WARP manifest schemas
- **Agent memory**: episodic and semantic long-term recall across sessions so agents retain past decisions, architectural context, and learned conventions
- **Agent swarms**: coordinated multi-agent execution enabling peer and specialist agents to collaborate in parallel across isolated worktrees with shared messaging
- **Workflow orchestrator**: declarative multi-step pipelines combining prompts, tools, `decision` gates, and subagents/swarms into repeatable automated runs
- **Remote broker & daemon mesh**: control-plane relay that daemons running anywhere (Docker, EC2, ECS, remote hosts) connect to, letting clients discover, attach to, and switch across multiple remote daemons
- **Centralized agentic gateway**: broker-hosted multi-key rotation, fallback routing, and OpenAI-, Anthropic-, and Ollama-compatible API endpoints so remote daemons stay free of raw provider credentials
- **Webhook-driven dispatch**: inbound webhook receivers on the broker that trigger workflows and spin up background work across connected daemons
- **Active System 1 (`decision`) & System 3 (`embedding`) loops**: low-latency probabilistic routing/classification and local semantic codebase indexing over the Triple-Role Gateway
- **Multi-client ecosystem**: native Desktop, full-screen TUI, and Web clients backed by the shared local or remote daemon

---

## Completed

### 0.0.6 — "Cross-Platform & CLI Ergonomics"

Native Windows support alongside release packaging, update checks, TUI ergonomics, diagnostics, and steady-state efficiency improvements.

- **Native Windows support & releases**: Windows file locking (`LockFileEx`), process-tree Job Objects, Named Pipes IPC (`--socket` dual pipe/path mode), `os.Root` + handle-relative `OpenNoFollow` confinement, configurable `shell.program` with pure-Go PowerShell AST parsing, flavor-aware PowerShell syntax highlighting, Git Bash auto-detection, Windows CI (`windows-latest`), native AppContainer kernel sandbox with `tasksmith sandbox setup|status|teardown`, Windows `.zip` releases, and a lock-safe PowerShell installer (`install.ps1`)
- **Configurable commit & PR attribution**: dual-scope XDG `settings.json` preferences (`attribution.commit`, `attribution.pr`) with `/setup` opt-in/opt-out and live `bash` tool rendering
- **Interactive `/settings` & streamlined provider setup**: scoped `Project` / `Global` `/settings` editor over `settings.json`, overhauled `/setup` onboarding and `/providers` Add flows, and polished single/compound permission prompts
- **Dynamic capability discovery**: host and sandbox tool probes (`git`, `rg`, `gh`) and runtime limits exposed to WARP prompt and tool templates (`{{.Environment.*}}`, `{{.Limits.*}}`, `{{.Attribution.*}}`)
- **CLI & TUI ergonomics**: Nerd Font auto-detection with `cli.icons` (`auto`/`nerd`/`unicode`/`ascii`) fallbacks, durable subagent and background task completion chat entries (`subagent_completed`, `task_completed`), random/contextual/idle CLI tips (`/tips`), shared `Alert` callouts, editable queued messages (`Up`-arrow recall), scrollable `/changes` diffs, Mermaid terminal diagrams (`flowchart`, `sequenceDiagram`, `erDiagram`), quota fetch diagnostics, `chroma/v3` highlighting, and 12-hour cached release update notices (`tasksmith version --check`)
- **Memory & startup efficiency**: daemon and CLI `pprof` profiling, lazy subagent hydration, scrollback trimming, shared task ring buffers, and streaming SQLite usage aggregation

### 0.0.5 — "Hardening & TUI Modernization"

Stabilization, security hardening, and architectural cleanup of the `0.0.4` daemon and reactive CLI ahead of major new workspace features.

- **Security, trust & sandbox hardening**: executable-config trust binding, fail-closed permission policies, explicit grant inspection before persistent rules, stricter sandbox path and `shellguard` checks, and origin-confined provider credentials
- **Daemon reliability & runtime architecture**: extracted workspace runtime management, explicit service interfaces, hardened concurrent session lifecycles, restart-safe shutdown handoffs, and opt-in Unix-socket profiling (`daemon serve --pprof`)
- **Structured errors & multi-client resilience**: unified API error envelopes across daemon, TUI, `exec`, and ACP, resilient SSE replay and stream-gap recovery, and subagent plan reviews in `/subagents`
- **Reactive TUI & Kite overhaul**: decoupled UI state, cached query hooks, and daemon coordination; shared stylesheets, stateful tab views (`/usage`, `/stats`, `/permissions`, `/sandbox`), form-based `/providers` creation, and improved narrow-terminal and clipboard/scroll handling
- **Three-tier verification & Go 1.27**: dedicated unit, in-process integration, and compiled-binary E2E test suites, Go 1.27 stdlib adoption, and managed verification hooks (`make check`, `lefthook`)
- **Provider & daemon diagnostics**: structured upstream provider API errors with live OAuth credential reload, and stuck `brain.lock` holder diagnostics and recovery
- **Permission prompts & provider fixes**: compound shell commands split into per-command grants with step-through approval in the TUI and ACP, assistant citations preserved across clients, native Gemini decisions, persistent Copilot sign-in in isolated profiles, and re-streamed Claude tool calls no longer corrupting arguments

### 0.0.4 — "The Daemon Rewrite"

Ground-up architectural rewrite around a headless local daemon, OS-level sandboxing, and a scrollback-native reactive CLI.

- **Client-daemon architecture**: on-demand background daemon over Unix domain sockets with multiplexed SSE streaming, cursor-based event replay, and automatic version-skew handling
- **Inline reactive CLI**: scrollback-native REPL built on `kite` (replacing the legacy full-screen TUI), with configurable status line segments, live turn progress, `/stats` inference metrics, and session exit summaries
- **OS kernel sandboxing & `/sandbox` settings**: per-session native isolation (macOS Seatbelt, Linux Bubblewrap), host credential masking, workspace path self-protection, unsandboxed command exclusions, and interactive `/sandbox` configuration (`sandbox.json`)
- **Shell AST inspection & layered permissions**: `shellguard` command analysis, interactive permission rules (`permissions.json`), untrusted repository gating (`/setup`), and provenance-isolated subprocess environments
- **Transactional file journal & timeline**: SQLite-backed turn durability and pre-mutation file snapshots with unified diff inspection (`/changes`) and instant rollback (`/revert`)
- **Multi-provider model gateway**: OpenAI (Responses & Chat), Anthropic, Google GenAI, Ollama, TypeSafe, and Antigravity with automatic prompt caching, `@alias` catalog resolution, and browser OAuth sign-in
- **Subagent delegation & deferred tool discovery**: isolated subagent execution (`invoke_agent`, git worktrees), on-demand `tool_search`, skill-activated deferred tools, and explicit custom tool contracts
- **Declarative 4-tier WARP workspaces & MCP**: hierarchical resource resolution (`WORKSPACE.md`, `AGENTS.md`, `.agents/`), ambient and on-demand rules, skills (`/skills`), and Model Context Protocol (MCP) server integration
- **Release packaging & versioning**: cross-platform GoReleaser builds (`darwin`/`linux`, `amd64`/`arm64`), version stamping (`--version`, `tasksmith version`), and Apache 2.0 licensing
- **Subprocess network allowlisting**: per-domain outbound proxy enforcement and interactive network approvals for sandboxed child processes
- **Subscription quota tracking & enriched `/model` picker**: live SSE quota updates, adaptive status line countdowns, `/usage` quotas tab, and grouped `/model` pricing and context metadata
- **Subagent model tiers & discovery**: governed `@fast`, `@balanced`, `@smart`, `@flagship`, and `@inherit` routing enforced against `spec.models` globs, plus `manage_agents` model search
- **Resolved subagent models**: see the actual model in the activity bar, `invoke_agent` results, `/subagents` rows, and the live inspector.
- **CI/CD & `main` cutover**: GitHub Actions verification, CodeQL, docs deployment, and GoReleaser workflows alongside promotion of the `v2` architecture to `main`
- **Unified session modes & planning**: decoupled permission gates and behavioral postures (`default`, `accept_edits`, `plan`, `ask`, `auto`), safe `<session-dir>/plans/` storage, `enter_plan_mode` / `exit_plan_mode`, and `/plan`
- **Design interviews (`/grill-me`)**: verify repository facts, settle design choices in dependency order, and confirm the decision summary before planning or implementation.
- **Mode-aware pending approvals**: widening a mode resolves eligible pending permissions without granting rules or approving unsafe requests; eligible write prompts can switch directly to `accept_edits`.
- **Headless, bidirectional stdio, & SDK execution**: one-shot and bidirectional streaming `tasksmith exec` / `-p` modes (`text`, `json`, and 1:1 `api/` `jsonl` over `stdin`/`stdout`) plus Go `client` SDK lifecycle helpers for CI, pipelines, and programmatic integrations
- **Agent Client Protocol (`tasksmith acp`)**: JSON-RPC 2.0 stdio adapter over the shared local daemon for Zed, JetBrains, and Neovim with live TUI session sharing, tool diffs, and interactive permission prompts
- **Quick session resume & forking**: `-c` / `--continue` flag for resuming the latest workspace session and `/fork` conversation branching
- **Multimodal input**: content-addressed `<session-dir>/media/` storage with late gateway hydration, image/PDF/audio ingestion in `view` (with PDF `pages`), `@` media mentions, clipboard paste, and model-switch capability confirmation
- **Built-in `web_search` & CLI `auth`**: host-mediated web search tool and `tasksmith auth login|status|logout` subcommands
- **WARP-managed `/providers` & `spec.enabled`**: interactive `/providers` browser with model manager, catalog, and add flow, inline `F2` alias editor shared with `/model`, and manifest-driven `spec.enabled` for providers with workspace shadow overrides
- **Deterministic tool & MCP availability**: `spec.enabled` on Tool/MCP manifests plus `WORKSPACE.md` `spec.policies.tools.exclude` / `spec.policies.mcps.exclude` as the only availability switches (legacy `permissions.json` disabled lists removed), with `[Disabled]` listings and in-place toggling in `/tools` and `/mcp`
- **SmartReplace in `edit`**: exact-first matching with conservative fallbacks for line endings, whitespace, indentation, and minor typos; preserves diff previews and file-change checks.
- **ChatGPT Codex & live model catalogs** — Sign in with a ChatGPT plan and browse the models available to that account in `/providers`. The gateway uses live catalogs where providers expose them. OpenAI, Google GenAI, and Antigravity presets include updated models and tier aliases. [Codex setup](./docs/reference/providers/codex.md)
- **Claude Code & GitHub Copilot providers**: subscription-backed `claudecode` and `github-copilot` completion via Loom, with browser sign-in, built-in presets, four model-tier aliases, and provider-reported quota. Copilot requires a CLI that speaks protocol 4, such as `1.0.114`. [Claude Code setup](./docs/reference/providers/claudecode.md) · [Copilot setup](./docs/reference/providers/github-copilot.md)
- **Calibrated `auto`-mode permission reviewer**: one-shot static-evaluator emulation (`action`, `safety`, `requested`) backed by `permission-reviewer.decision.md` (`@permission-reviewer`), factual evidence without static anchoring, live receipts, and `/usage` review telemetry
- **Built-in `/review` workflow**: read-only `code-reviewer` subagent (`@code-reviewer` → `@smart` → `@inherit`) paired with an overridable `code-review` skill across TUI, `tasksmith exec`, and ACP
- **Terminal rendering & ergonomics**: Unicode Markdown math/LaTeX rendering (`$...$`, `$$...$$`), AST-driven shell syntax highlighting across previews, debounced resize transcript redraw, Git branch in the header banner, and `~/.agents/` user resource discovery
- **Modular user-driven docs & full-repo CI lint gate**: topic-focused guides and reference subdirectories with branded diagrams, zero-issue full-repo `golangci-lint` in CI, and hardened security boundaries across CodeQL checks

### 0.0.2 — "Workflow Polish"

- Interactive `ask_question` clarification widget and workflow agents
- Session picker modal with fuzzy search and preview, plus `<C-r>` prompt history search
- Permissions manager modal, multi-action `bash` authorization prompts, and unset environment variable checks
- Agent turn cancellation and retry for failed or interrupted runs
- Multi-line composer input, subcommand/argument autocompletion, and toggleable sidebar

### 0.0.1 — "Initial Prototype"

- Single-process terminal coding agent with full-screen chat TUI, streaming metrics sidebar, and colorscheme engine
- Core built-in toolset (`view`, `write`, `edit`, `multi_edit`, `rm`, `ls`, `glob`, `grep`, `bash`, `web_fetch`, `web_search`, `todos`)
- Initial WARP workspace discovery, trust/import onboarding, `@` file attachments, and MCP client support
- Context compaction, `:thinking` effort controls, subagent invocation, and initial LSP diagnostics
