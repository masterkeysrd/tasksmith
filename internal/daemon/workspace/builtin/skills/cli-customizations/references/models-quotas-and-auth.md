# Model Billing, Quota Windows, & Provider Sign-In

## `/model` picker layout

The borderless `/model` picker starts with its filter, then a standard-alias table on terminals at
least 80 columns wide, followed by models grouped by provider. Rows show label, description, context
window, aliases, and billing. A `✓` marks the active model. Billing is `"quota"`, a per-million
input/output pair such as `"$3/$15 /M"`, or blank when unknown.

The footer shows effort levels for the highlighted model and identifies the model default. `←`/`→`
previews effort when the active model is highlighted, and `Enter` applies it; other rows are read-only. Live
filtering matches labels, descriptions, aliases, IDs, provider names, context, and billing. When
typing `/model ` in the composer, autocomplete inserts full IDs from matching labels, IDs, and
unique `@alias` values. Shared aliases are skipped while their models remain selectable by ID.

`Enter` remains an ephemeral session model switch, while `F2` opens the shared alias editor below
and printable keys keep feeding the filter. The alias table always includes unassigned standard
tiers so `@default`, `@fast`, `@balanced`, `@smart`, and `@flagship` state is visible before editing.
Alias rows share the picker cursor: `Enter` selects an assigned target and `F2` edits it.

## `/providers` browser & provider management

`/providers` (alias `/provider`) manages the workspace's `ModelProvider` manifests (`.agents/providers/*.provider.yaml` and `~/.config/tasksmith/agents/providers/*.provider.yaml`) through the daemon — there is no sidecar state, and every action patches YAML and hot-reloads:

- **Browser** (unfiltered, so single-letter keys act on the highlighted provider): `space`/`e` toggle `spec.enabled`; `l` opens OAuth sign-in for the highlighted OAuth provider and refreshes its row status on completion; `enter`/`m` open the model manager; `a`/`n` add a provider (the empty no-providers screen accepts `a`/`n` too); `esc` exits (`Exited /providers command`). Rows show a colored status icon, the provider name, status (`Ready`, `Local`, `Needs sign-in`, `Session expired`, `Invalid key`, `Invalid config`, or `Disabled`), and configured model count when available, with the footer showing the adapter type, signed-in account email (when present), and endpoint. `Disabled (shadow)` marks a workspace override that mutes an inherited provider.
- **Disabling semantics**: patching writes the owning manifest when it is workspace/project tier; muting an inherited user-tier provider instead writes a workspace shadow `.agents/providers/<name>.provider.yaml` carrying only `enabled: false`, so `~/.config/tasksmith/` stays untouched and the mute is repository-scoped. Re-enabling removes a mute-only shadow when the inherited manifest is enabled, clears the flag in place when a full hand-authored workspace override shares the name (never deleting it), and copies a disabled inherited manifest into a full workspace override otherwise.
- **Model manager** (`Models · <name>`, label, ID, and context plus aliases in separate columns, with `(default)` beside the default completion model): `space` marks a model for removal, `d` stages a new default, `s` saves, `n` adds a custom model id (for OpenAI-compatible/local endpoints), `c` opens the configured provider's catalog, `f2` opens the alias editor, `esc` goes back. Catalog/model editing is only offered for writable manifests. New model entries inherit available metadata from the gateway profile or preset, including when a custom ID matches a known model.
- **Catalog source**: The gateway uses a live list when supported, then the provider's known profiles when it offers profiles alone. The bundled preset supplies the catalog when the gateway has none.
- **Model catalog** (`Catalog · <name>`): filter-first — every printable key types into the filter, `enter` toggles an entry, `ctrl+s` adds the selected entries in one write, `esc` goes back.
- **Add provider**: filterable preset list (with auth descriptions, model counts, and `✓ configured` badges) plus `Custom provider…`, followed by a borderless form with a moving `❯` focus indicator. `←/→` switches `Scope` (Workspace/User) and custom `Provider type` (`openai`, `anthropic`, `google-genai`, `ollama`, `typesafe`); `tab`/`shift+tab` move between fields; `API key` masks characters as `•`; `enter` validates slug/URL and creates (showing an animated spinner while locking inputs); `esc` steps back. Supplied API keys are written **only** to the scope's `.env` (`~/.config/tasksmith/.env` or `<workspace-root>/.env`, with `.env` gitignored in workspace scope) and referenced from the manifest as `${env:<NAME>_API_KEY}` — never paste secrets into YAML or ask the user to. After creation, OAuth providers needing sign-in open directly into the sign-in screen, while regular/custom providers open directly in the model manager with the catalog verdict notice. A preset-backed create keeps the preset's auth scheme and env var; a custom provider (name different from its type) never inherits the preset's auth, config, defaults, or models.
- **Browser-only presets** (Codex, Claude Code, GitHub Copilot): choose a scope and create the preset; `/providers` immediately opens sign-in when unauthenticated. These presets have fixed names, types, and OAuth settings, with no endpoint, auth env var, or API key field. Adding the preset does not verify live connectivity.

Installing a preset through `/setup` or `/providers` keeps all preset models but skips aliases already assigned to other models. The transcript names each skipped alias and its owner. Use `F2` for intentional provider alias moves; for a workspace override, edit `spec.modelAliases` in `WORKSPACE.md`.

## Model alias editor (`F2` in `/model` and `/providers`)

One checklist card shared by both commands, persisting directly to the owning `*.provider.yaml`:

- **Standard aliases** always render: `@default` (primary session & main agent), `@fast`, `@balanced`, `@smart`, `@flagship`, each with live state (`assigned to this model`, `unassigned`, `currently <p>/<m>`, staged `moves from <p>/<m>`, or `⚠ duplicate on …` when manual YAML edits collided).
- **Custom aliases**: existing per-model aliases plus `n` to add a new lowercase `@name` (letters, digits, `-`, `_`). Typing an alias owned by another model stages the move (`moves from <p>/<m>`) instead of rejecting it.
- **Keys**: `space` toggle, `n` add, `enter` save, `esc` cancel.
- **Atomic move**: saving sends the exact set the model should own; each reassigned alias is stripped from every other model across writable manifests before being added, keeping bare aliases 1-to-1. Checking `@default` writes the owning manifest's `spec.defaultModels.completion` instead of a model alias.
- **Boundaries**: `WORKSPACE.md` `spec.modelAliases` (and a `spec.defaultModels.completion` for `@default`) shadow per-model aliases and are never rewritten — the editor wins over duplicate-manifest warnings with `⚠ WORKSPACE.md overrides @default`. `@inherit` is reserved and rejected.

## Subscription quota windows & `/usage`

For subscription-billed (`QuotaBilled`) models:

- **Status line `cost` segment**: switches from dollar cost to the bottleneck quota bucket (`Quota 94% (↻ 3h12m)`, or `Quota ∞` when unlimited), or shows `Quota auth !` / `Quota err` when fetching quota fails until a valid reading arrives. Input and output totals appear separately in `tokens` — see [Status line & theme appearance](./appearance.md).
- **Turn & exit summaries**: omit dollar cost automatically; the REPL exit summary surfaces a concise `Quota unavailable (...)` diagnostic when the active quota-billed model has no reading or failed authentication.
- **`/usage` `4 Quotas` tab** (also reachable via `/usage quotas`): lists each provider's multi-bucket quota snapshots with aligned two-tone bars showing percent remaining, optional `used/limit unit`, day/time-aware reset countdown, or `unlimited`. Failed quota-capable providers render their sanitized error and TUI-native recovery hint derived from `api.QuotaError.Action` (`sign_in` → `/login <provider>`, `configure` → `/providers`, `retry` → network/refresh guidance) alongside any healthy providers. Gauges color-code remaining capacity:
  - `< 20%`: red
  - `< 50%`: yellow
  - `>= 50%`: green
  Shared quota pools are grouped by bucket ID with the active model's pool prioritized first (`● Current pool`); press `m` to expand or collapse the full model list, and `r` to refresh. Readings update live from daemon SSE events.
- **Accuracy rules**: never claim a dollar cost for a quota-billed call, and never invent a reset countdown that the provider did not report.

## Provider OAuth sign-in (`tasksmith auth` & `/login`)

OAuth model providers authenticate through the daemon. Choose the provider in `/setup`, or add the preset through `/providers` and use `/login <provider>`.

- **Codex** (`codex`): finish Sign in with ChatGPT in the browser on the daemon host.
- **Claude Code** (`claudecode`) and **GitHub Copilot** (`github-copilot`): install `claude` or `copilot`, respectively, where the daemon can run it. Copilot needs a CLI that speaks protocol 4, such as `1.0.114`. Finish the vendor's browser sign-in on the daemon host. There is no pasted callback, `--no-browser`, or headless device login. Do not ask for vendor tokens or direct users to reuse a vendor CLI profile. In `/providers`, use the model manager's catalog when choosing models for the signed-in account; aliases in the preset are suggestions. These providers show quota instead of dollar costs and report windows only when exposed by the vendor.
- **`tasksmith auth login [provider]`**: starts the provider's browser sign-in and waits for it to settle; for example, `tasksmith auth login claudecode` or `tasksmith auth login github-copilot`.
  - `--no-browser` (Antigravity): prints the URL without launching a browser.
  - `--paste` (Antigravity): reads the final redirect URL from `stdin` — use this on SSH or headless hosts where the browser cannot reach the daemon's loopback callback.
- **`tasksmith auth status [provider] [--json]`**: shows provider, auth type and status, plus account, scope, default model, model count and error when available. Omit the name for the `PROVIDER / AUTH / STATUS / ACCOUNT / SCOPE` table. Use `--json` for an indented status object or the full array of provider summaries.
- **`tasksmith auth logout [provider]`**: deletes stored credentials for that provider and cancels any in-flight sign-in flow.
- **REPL `/login [provider]`** (aliases `/auth`, `/signin`): opens the interactive sign-in screen (also reachable via `l` in `/providers`, or from the inline re-authentication prompt shown automatically when an interactive turn fails due to an expired OAuth session):
  - `Ctrl+Y` (Antigravity): copy the authorization URL to clipboard.
  - `Enter` (Antigravity): submit a pasted redirect URL (full address-bar URL, query string, or bare code).
  - `Esc`: dismiss the screen while the daemon's flow continues; the settled result posts to the conversation timeline.
- **Provider resolution & daemon requirement**:
  - Omitting `[provider]` auto-selects only when **exactly one** OAuth-capable provider is configured; otherwise the command lists the candidates and asks you to specify one.
  - All `tasksmith auth` subcommands require a running daemon and never auto-spawn one — instruct users to run `tasksmith daemon start` first if the daemon is stopped.
- **Credential boundary**: never read, write, or print OAuth token files or vendor CLI profiles under `~/.local/share/tasksmith/credentials/`; manage credentials strictly via `tasksmith auth` or `/login`.
