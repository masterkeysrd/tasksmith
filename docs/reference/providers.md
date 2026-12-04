# Providers Overview & Manifest Reference

In TaskSmith, **Model Providers** represent the upstream AI engines—such as OpenAI, Anthropic, Ollama, Google GenAI, and TypeSafe—that power agents, tools, and semantic embeddings.

TaskSmith decouples agents and skills from specific vendor APIs. For details on how workspaces resolve model roles, load hierarchical `.env` secrets, and prioritize configuration tiers, see [Workspaces](../guides/workspaces.md).

---

## 1. Supported Providers

TaskSmith includes built-in drivers and presets for the following providers:

| Provider | Type Identifier(s) | Supported Roles | Best Used For | Guide |
| :--- | :--- | :--- | :--- | :--- |
| **OpenAI** | `openai` | `completion`, `decision`, `embedding` | Frontier reasoning (`gpt-6.2-sol`, `gpt-6.2-astra`), Responses API tools, embeddings | [OpenAI Guide](./providers/openai.md) |
| **Codex** | `codex` | `completion`, `decision` (fallback) | Direct inference using an eligible ChatGPT plan, with a live catalog in **Manage models** | [Codex Guide](./providers/codex.md) |
| **Anthropic** | `anthropic` | `completion`, `decision` (fallback) | Extended thinking, deep reasoning (`claude-sonnet-5-5`, `claude-opus-5-5`), prompt caching | [Anthropic Guide](./providers/anthropic.md) |
| **Claude Code** | `claudecode` | `completion` | Claude subscription inference through the installed `claude` CLI | [Claude Code Guide](./providers/claudecode.md) |
| **GitHub Copilot** | `github-copilot` | `completion` | Copilot subscription inference through an installed `copilot` CLI that speaks protocol 4 | [GitHub Copilot Guide](./providers/github-copilot.md) |
| **Ollama** | `ollama` | `completion`, `decision`, `embedding` | Local inference with preset defaults `qwen3.8` (completion) and `nimble-v3` (decision) | [Ollama Guide](./providers/ollama.md) |
| **Google GenAI** | `google-genai`, `genai`, `gemini` | `completion`, `decision`, `embedding` | Multimodal inputs and 1M+ token context, native Decisions API, with `gemini-4-neon` as the preset default | [Google GenAI Guide](./providers/google-genai.md) |
| **TypeSafe** | `typesafe` | `decision` | Ultra-fast native System 1 decisions (`jev-latest`), sub-50ms deterministic classifications | [TypeSafe Guide](./providers/typesafe.md) |
| **Antigravity** | `antigravity` | `completion` | Enterprise model gateway with managed thinking effort tiers (`gemini-4-hydrogen`, `gemini-3.8-flash`) | [Antigravity Guide](./providers/antigravity.md) |

**Manage models** browses the configured provider's live models when its driver supports discovery. It can also show the provider's known profiles or the bundled preset. See [Provider Model Catalog](./cli/slash-commands.md#provider-model-catalog).

---

## 2. Provider Manifest Schema (`*.provider.yaml`)

Provider configurations are declared as Warp resources with `kind: ModelProvider` under `.agents/providers/<name>.yaml` (or globally in `~/.config/tasksmith/providers/`):

```yaml
apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  # Provider identifier used in model references (e.g. "openai/gpt-5.5")
  name: openai
spec:
  # Driver type: openai | codex | anthropic | claudecode | github-copilot |
  #              ollama | google-genai (genai, gemini) | typesafe | antigravity
  type: openai

  # Enable or disable this provider (default: true when omitted). A disabled
  # provider keeps its endpoint, auth, headers, aliases, and models in YAML but
  # is skipped by the gateway and hidden from model resolution. Toggle with
  # space/e in /providers.
  # enabled: false

  # Upstream API endpoint URL
  endpoint: https://api.openai.com/v1

  # Role-based default models for this provider (completion, decision, embedding)
  defaultModels:
    completion: gpt-5.5
    decision: gpt-5.5
    embedding: text-embedding-3-small

  # Authentication configuration
  auth:
    # Scheme: bearer | api-key | basic | oauth2 | none
    type: bearer
    # Secret expression: ${env:<VAR>} or ${file:<PATH>} ("~/…" and paths relative to this manifest are expanded)
    token: "${env:OPENAI_API_KEY}"
    # Custom header name (defaults to "Authorization")
    header: Authorization
    # Or read secret from an explicit file path on disk:
    # token: "${file:./tokens/openai}"

  # Static HTTP headers attached to all requests from this provider
  headers:
    X-Client-App: TaskSmith

  # Vendor-specific engine settings (e.g. OpenAI Responses API mode and tools)
  # See the OpenAI Provider Guide for all available keys
  config:
    apiMode: responses
    store: false

  # Model catalog available from this provider
  models:
    - id: gpt-5.5
      name: gpt-5.5
      label: GPT-5.5
      aliases: [fast]            # Additional @-reference names for this model
      limits:
        context: 1050000     # Input context window in tokens
        output: 128000       # Maximum output tokens
        dimensions: 1536     # Output vector dimensions (for embedding models)
      capabilities:
        completion: true     # Supports chat completion (default: true)
        decision: true       # Supports native probabilistic decision (default: false)
        embedding: false     # Supports vector embedding (default: false)
        tools: true          # Supports function / tool calling
        attachment: true     # Supports document / image attachments
        structuredOutput: true # Supports strict JSON Schema enforcement
        temperature: true    # Supports temperature sampling
        thinking:            # Reasoning configuration strategies
          - type: effort     # "toggle" | "effort" | "budget" | "adaptive"
            default: medium
            isDefault: true
            allowedEfforts: [low, medium, high]
        modalities:
          input: [text, image]
          output: [text]
      cost:
        input: 2.5            # USD per million tokens
        output: 10.0
        cacheRead: 1.25
        cacheWrite: 2.5
```

Explicit model `capabilities.temperature` overrides the provider profile. An agent's configured temperature is sent when supported, omitted with a chat warning when unsupported, and sent with a warning when support is unknown. Anthropic extended thinking omits temperature. Workspace reload refreshes provider configuration and session warnings; `/clear` dismisses visible warnings.

Requests requiring tools, tool history, media, or a response schema fail when the model is known not to support them. Workspace capability declarations override provider profiles. Requests with an unknown structured-output capability are forwarded to Loom; media is rejected if the provider adapter cannot preserve it. Start a new session or choose a compatible model when existing history is incompatible. The send API accepts text blocks in user messages; other, unrecognized, or invalid blocks are rejected.

> [!NOTE]
> Thinking capabilities come from provider model profiles or workspace model declarations. Declared strategies replace profile strategies for that model. `/effort`, `/budget`, and `/thinking` report when the resolved model does not support the requested strategy; `/thinking` accepts `on`/`off` for a `toggle` strategy and `adaptive` for an `adaptive` one. `default` clears the session thinking override and restores the agent or model default.

### Authentication Schemes

For HTTP providers, `spec.auth.type` selects how the resolved credential is put on the wire. Matching is case-insensitive. The provider HTTP client follows redirects only within the same scheme, hostname, and effective port. Creating a preset-backed provider at a different origin requires an explicit credential or `none`; changing just the URL path preserves the preset binding.

[Claude Code](./providers/claudecode.md) and [GitHub Copilot](./providers/github-copilot.md) instead use vendor CLI sign-in. Set `metadata.name` and `spec.type` to the same canonical identifier (`claudecode` or `github-copilot`) and use only `spec.auth.type: oauth2`. Do not set `spec.endpoint`, `spec.headers`, `spec.config`, or additional auth fields. The installed vendor CLI handles sign-in in the browser on the daemon host. These providers use subscription quota rather than per-token pricing; TaskSmith reports quota windows only when the vendor exposes them.

| `type` | Request header | Notes |
| :--- | :--- | :--- |
| `bearer` | `Authorization: Bearer <credential>` | Standard token authentication (`token: "${env:...}"` or `"${file:...}"`). |
| `api-key` | `Authorization: <credential>` | Sends the credential un-prefixed (`token: "${env:...}"` or `"${file:...}"`). |
| `basic` | `Authorization: Basic base64(<credential>)` | Uses `token` (`user:pass` expression) or `username` + `password` (`${env:...}` / `${file:...}`). |
| `oauth2` | Dynamic / `Authorization: Bearer <token>` | Uses managed OAuth 2.0 PKCE tokens with automatic background refresh (e.g. Antigravity/Google Cloud Code). |
| `none` | — | No credential is read or sent; use for unauthenticated or proxy-fronted upstreams. |

`auth.header` replaces `Authorization` for any scheme except `none`. When it does, the gateway removes the vendor credential header a provider SDK would otherwise add (`X-Api-Key`, `x-goog-api-key`, or its own `Authorization`), so exactly the configured header is sent.

Secret fields (`auth.token`, `auth.password`) use declarative WARP expressions (`${env:<VAR>}` or `${file:<PATH>}`). `${file:...}` accepts `~/…` and paths relative to the manifest declaring it, so a token can live next to the provider definition. Rotating a credential — a new environment value, new file contents, or signing in or switching accounts on an `oauth2` provider — changes the gateway fingerprint. For Claude Code and GitHub Copilot, gateways share a backend for the selected registration; signing out clears that local registration independently of best-effort vendor cleanup. See [Gateway Architecture](../architecture/gateway.md#vendor-cli-completion-drivers).

Use `/login <provider>` in the REPL or `tasksmith auth login <provider>` from a shell. Check sign-in with `tasksmith auth status` and clear credentials with `tasksmith auth logout <provider>`. Antigravity supports `--paste` for remote callbacks. Codex, Claude Code, and GitHub Copilot complete sign-in in a browser on the daemon host. See [CLI Reference — Provider Sign-In](./cli/slash-commands.md#provider-sign-in-login).

### Thinking Capability Fields

Each entry under a model's `capabilities.thinking` declares one reasoning strategy and optionally the value to use when nothing overrides it.

| Field | Type | Description |
| :--- | :--- | :--- |
| `type` | string | Strategy: `toggle`, `effort`, `budget`, or `adaptive`. |
| `isDefault` | boolean | Marks this strategy as the model's primary default. |
| `default` | string, integer, or boolean | Value applied when nothing overrides it (for example `high`, `4096`, or `true`). |
| `allowedEfforts` | array of strings | Permitted effort levels for `type: effort`. |
| `maxBudgetTokens` | integer | Upper bound for `type: budget`. |

Effective thinking resolves in this order: the session override (`/effort`, `/budget`, `/thinking`), then the active agent's `spec.thinking`, then the model's own default. The model default is the strategy marked `isDefault`, or the first strategy declaring a usable `default`. A `default` that the model cannot honor is ignored, leaving thinking unset.

The model endpoints (`GET /v1/models` and `GET /v1/models/{id}`) return effective `capabilities`, limits, optional `pricing` in USD per million tokens, the model's `aliases`, an optional `description`, and `quota_billed` — `true` when the model has no pricing and its provider bills against a subscription window, so cost readouts show remaining capacity instead of dollars. `GET /v1/quotas?model=<id>` additionally reports `model`, the workspace `provider`, `remaining_fraction`, an optional `reset_at`, and the authenticated `account` for providers that bill by quota (subscription backends implementing upstream quota reporting); it answers `204 No Content` for per-token billed models. `GET /v1/workspace` includes the resolved default model as `default_model` when available, and session responses include their resolved `model`. Both report each strategy's `is_default` flag and a `thinking_default` setting holding the effective default. `POST /v1/sessions/preview` accepts proposed session configuration (`agent`, `model`, `thinking`, `mode`) and returns the effective configuration, resolved model, and diagnostics without creating or persisting a session. Agent preferences skip providers that are not configured; an explicit model override takes precedence. Manifest values override built-in profile values; pricing, including tiers, comes entirely from the manifest when `cost` is present. Missing context and output limits fall back to 128000 and 16384 tokens. `thinking[].values` contains objects with a required `value` and optional `description`. Common effort levels receive general hints; model-specific values may have no description. Descriptions are informational and do not change the supported values.

```json
{"type":"effort","values":[{"value":"low","description":"Less reasoning; potentially faster."},{"value":"custom"}]}
```

> [!NOTE]
> Detailed vendor-specific `spec.config` parameters are documented in the [OpenAI Provider Guide](./providers/openai.md) and [Antigravity Provider Guide](./providers/antigravity.md).

---

## 3. Model Referencing Syntax

When configuring an agent, tool, or decision manifest, reference models using either qualified or unqualified syntax:

- **Qualified Reference (`<provider>/<model-id>`)**:
  ```yaml
  model: anthropic/claude-sonnet-5
  ```
  Unambiguously resolves the model from the specified provider manifest.
- **Short Name (`<provider>/<name>`)**:
  ```yaml
  model: anthropic/claude-3-7-sonnet
  ```
  Resolves to the model declaring that `name`, and reports the canonical wire `id`.
- **Bare Model ID (`<model-id>`)**:
  ```yaml
  model: gpt-5.5
  ```
  Searches all registered providers in precedence order for a model matching `id`.
- **Model Alias (`@<alias>` or `<provider>/@<alias>`)**:
  Resolves to a model's `aliases` entry or a workspace `modelAliases` target. Aliases are stored without their `@` prefix, so `fast` and `@fast` are equivalent.
- **Role Identifier (`completion`, `decision`, `embedding`)**:
  Resolves against the workspace or provider defaults configured in `WORKSPACE.md`.

References to a model declared in a provider manifest match case-insensitively, so `Anthropic/Claude-Sonnet-5` resolves to the declared `anthropic/claude-sonnet-5` with its limits, capabilities, and pricing intact. Identifiers for models not listed in any manifest are matched exactly and passed through to the provider.

Nonzero manifest limits override the corresponding fields from provider metadata. The [Claude Code](./providers/claudecode.md#preset-model-limits) and [GitHub Copilot](./providers/github-copilot.md#preset-model-limits) presets declare context and output limits; those values do not grant model access.

A model's `name` is its WARP resource name used for referencing, and `label` is the human-readable display value. Provider manifests commonly repeat the `id` as `name`; because that carries no display information, it does not override the display name from the built-in provider profile. Set `label` (or a `name` distinct from `id`) to change what the CLI and `/model` picker show.

### Tier Aliases

TaskSmith standardizes four completion-model tiers that the built-in provider presets declare on their models through `aliases`:

| Tier | Reference | Meaning |
| :--- | :--- | :--- |
| Fast | `@fast` | Cheapest, most responsive model of the provider. |
| Balanced | `@balanced` | Everyday workhorse; usually also the preset's default completion model. |
| Smart | `@smart` | Strong reasoning model above balanced for review, planning, and deeper debugging. |
| Flagship | `@flagship` | Most capable model of the provider. |

Tier aliases resolve like any other model alias, so they work in session models, agent `spec.models`, command `spec.models`, and `WORKSPACE.md` `spec.modelAliases` (which can retarget a tier to another model without editing provider files). A provider that declares no tier alias simply leaves that alias unresolvable; add your own `aliases` or `spec.modelAliases` entries to enable it.

The built-in review agent tries `["@code-reviewer", "@smart", "@inherit", "*"]`. Assign the custom alias `code-reviewer` to a completion model in the `F2` alias editor or under `WORKSPACE.md` `spec.modelAliases` to pin both `/review` and delegated reviews without retargeting the `@smart` tier.

Two additional references are valid in agent `spec.models`:

- **`@default`** — resolves through the workspace/provider role-default hierarchy.
- **`@inherit`** — reserved by TaskSmith for subagent delegation: it resolves to the delegating parent session's model and is never a provider target on its own. Listing `@inherit` in an agent's `spec.models` also permits `invoke_agent`'s `model: "@inherit"`.

When an agent declares `spec.models`, the list doubles as the allowlist enforced on the `model` parameter of [invoke_agent](tools/agents-and-planning.md#invoke_agent); agents without `spec.models` accept any resolvable model.

### Alias Editing & 1-to-1 Moves

During a preset install, existing aliases take precedence over the preset, including aliases inherited from user providers and aliases defined in `WORKSPACE.md`. Conflicting aliases are omitted only from the new manifest; every preset model remains selectable by ID.

Bare aliases are kept 1-to-1 across providers: saving from the `F2` alias editor (shared by `/model` and `/providers`) strips a reassigned alias from every other model across writable manifests before adding it to the target model — an atomic move persisted directly to the owning `*.provider.yaml` — and checking `@default` writes the owning manifest's `spec.defaultModels.completion` instead of a model alias. Manual YAML edits that declare the same bare alias on two models are reported as `⚠ duplicate on …` in the editor, and saving assigns the alias only to the edited model. `WORKSPACE.md` `spec.modelAliases` entries shadow per-model aliases and are never rewritten by the editor. See [CLI Reference — Model Alias Editor](./cli/slash-commands.md#model-alias-editor-f2).

### Enabling and Disabling Providers (`spec.enabled`)

`spec.enabled` (`*bool`, default `true` when omitted) decides whether a provider participates in resolution: a disabled manifest is skipped by the gateway, contributes no models or aliases, and renders `Disabled` in `/providers`, while its `endpoint`, `auth`, `headers`, `aliases`, and `models` stay declared in YAML and come back on re-enable. Its `${env:…}` secret variables also stay scrubbed from agent subprocess environments while it is merely disabled, since it can be re-enabled at any time. Disabling through `/providers` always patches declarative state: the owning manifest when it lives in the workspace (or project) tier, or a new `<workspace-root>/.agents/providers/<name>.provider.yaml` mute shadow carrying only `enabled: false` when the provider is inherited from the User tier, so muting a global provider for one repository never edits `~/.config/tasksmith/`. Re-enabling removes a mute shadow when the inherited manifest is already enabled, clears the flag in place when a hand-authored full workspace override shares the name (never deleting the override), and promotes a disabled inherited manifest into a full workspace copy otherwise.

---

## Related Documentation

- [Gateway Architecture](../architecture/gateway.md)
- [Workspaces Guide](../guides/workspaces.md)
- [OpenAI Provider Guide](./providers/openai.md)
