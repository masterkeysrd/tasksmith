# Gateway Architecture

The provider gateway is the daemon boundary between workspace model configuration and upstream AI
providers. It shares connections across workspaces without sharing their model overrides. For setup,
see [Models and Providers](../guides/models-and-providers.md); for manifest fields, see the
[Providers reference](../reference/providers.md).

## Architectural overview

![TaskSmith provider gateway architecture: workspaces and worktrees share pooled gateways by configuration and credential fingerprint, routing completion, decision, and embedding roles with daemon-owned credentials through per-vendor drivers to hosted APIs, local servers, and isolated vendor CLIs](../../assets/diagrams/gateway-architecture.svg)

## Boundaries

The workspace catalog reads manifests, resolves model aliases and role defaults, and supplies the
selected model's effective profile. The gateway receives provider types, endpoints, authentication,
headers, vendor options, and an isolated workspace environment; it does not read manifests. Each
vendor driver owns its protocol, request middleware, header policy, and interpretation of upstream
errors. Consumers depend on operations rather than drivers: permission review needs only decision
evaluation; sessions need completion, decisions, and quota, not provider browsing or sign-in.

## Connection pooling and invalidation

The daemon pools gateways by a deterministic SHA-256 fingerprint of effective provider configuration,
not by workspace or session ID. Worktrees and unrelated workspaces with identical settings share
provider clients and HTTP connection pools. Credential inputs are limited to referenced environment
values, content digests of referenced credential files, and applicable managed registration revisions.
Changing an unrelated environment variable does not invalidate a gateway.

After a reload, changed settings or rotated static credentials select a new gateway for new turns;
in-flight requests can finish on the old one. Signing in, replacing a registration, or signing out
changes its revision and invalidates clients bound to the retired registration. Refreshing a token
within the same registration leaves the fingerprint stable.

## Model discovery and caching

Provider browsing asks the configured client for a live catalog, then falls back to its known model
profiles. If neither is available, the manifest browser uses the bundled preset. Automatic profile
discovery caches successful catalogs, including the fact that a requested model was absent. An error
triggers a brief backoff rather than a cached miss. Canceling a workspace load or reload also cancels
its discovery work. Subscription `.provider.yaml` presets declare verified tool and input capabilities
so an unavailable catalog does not erase them.

## Authentication and credential isolation

### HTTP credentials

A referenced variable resolves first from the [workspace's layered environment](../guides/workspaces.md#layer-secrets-with-env-files),
which can include the user's `.env` under `~/.config/tasksmith/` and trusted project or worktree
settings, then from the daemon process environment. An explicit `${file:...}` reference accepts `~`
and resolves relative paths against the declaring manifest. Resolution neither mutates process state
nor searches for undeclared credential files. Where both sources are allowed, a resolved static
credential takes precedence over managed OAuth.

The configured scheme (`bearer`, `api-key`, `basic`, `oauth2`, or `none`) determines the header and
prefix on the wire. The transport replaces conflicting SDK defaults and removes an SDK credential
header when it is not the configured one. Redirects must retain the original scheme, hostname, and
effective port: a preset's credential binding does not authorize another origin.

### Browser sign-in and runtime health

One daemon-owned credential service handles `/login`, gateway authentication, and provider status:

- **Unified validation:** Manifest checks, provider creation, and gateway setup apply the same auth-scheme and browser-OAuth restrictions. Workspaces cannot reassign canonical browser-only registrations or redirect their transport, and invalid overrides are rejected before any manifest or `.env` file is written.
- **Managed flows & atomic persistence:** The service manages loopback callbacks with PKCE, accepts manual callbacks, and times out unfinished flows after five minutes. The vendor driver completes sign-in; registration updates are serialized and saved atomically, and successful sign-in reloads active workspaces.
- **Isolated credential roots:** Token registrations and isolated CLI profiles live under `$XDG_DATA_HOME/tasksmith/credentials` by default. Daemons using different credential roots share neither accounts nor profiles.
- **Shared refresh & cross-process rotation:** An active registration has one shared token refresh source or CLI runtime. On a managed HTTP `401`, concurrent requests share a refresh and a request can retry once before emitting any stream output. Active browser token sources also detect external disk updates (such as a sign-in or refresh from another process) on the next token fetch or `401` retry without restarting the daemon, while in-process sign-in replacement or sign-out revokes prior handles.
- **Codex continuity:** Codex uses ChatGPT sign-in and retains its host ID across sign-outs. Workspace setup copies the bundled Codex preset; on a profile cache miss, the driver looks up the model in the signed-in account's catalog and caches the resulting profile.

Credential status evaluates credential-free providers (such as local Ollama or `none`), static credentials, and managed OAuth through one shared model answering whether a credential is required, present, and accepted upstream. Gateway calls, `/providers`, and `/warnings` all read the same facts:

- An unrecoverable managed sign-in failure (`expired_auth`) is distinct from a rejected static credential (`invalid_auth`).
- Health belongs to the configured provider and credential revision: a failure on one workspace's key never marks a different key unhealthy.
- A successful call clears the recorded failure; sign-in, sign-out, or key rotation supersedes the old revision. Cancellation is never classified as an authentication failure.

### Vendor CLI completion drivers

[Claude Code](../reference/providers/claudecode.md) and [GitHub Copilot](../reference/providers/github-copilot.md)
use the daemon's browser sign-in flow, but the installed vendor CLI authenticates on the daemon host.
Each registration has a protected profile under the credential root. Both drivers start the CLI
directly with an explicit allowlist of child environment variables, without a shell wrapper or
launcher script. Neither inherits vendor tokens or uses the host user's normal CLI profile.

- **Copilot:** Sign-in and inference use the same SDK launch settings. OS keyring access is disabled
  for browser login, compatibility checks, account verification, inference, and vendor logout.
- **Claude Code:** No host authentication source directory is configured. Starting `claude` does not
  copy or sync credentials from `~/.claude` into the isolated profile.

All gateways using an active registration share its driver-owned runtime, even across configuration
fingerprints. Closing a gateway stops new calls through it, not in-flight I/O or the shared runtime;
closing a pool closes only its own cached gateways. The driver releases the runtime on registration
replacement, sign-out, or daemon shutdown. Shutdown preserves saved registrations for the next start.
Local sign-out retires the registration even when the CLI is missing or incompatible. Deleting the
retired profile and cleaning up vendor credentials are best effort, not a guarantee of upstream revocation.

Native CLI tools and configuration are disabled. TaskSmith executes tools through its own
[permissions](./permissions.md) and [sandbox](./sandbox.md) layers. Requests consume subscription
quota rather than incurring per-token charges; remaining capacity and reset times are shown only
when the vendor reports them.

## Effective model configuration

The model catalog merges provider profiles with workspace overrides for capabilities, limits, input
modalities, and thinking strategies. The result applies to a single model instance, not the shared
provider client. Two settings illustrate how the gateway handles conflicting or incomplete metadata:

- **Thinking:** A session choice takes precedence over the agent setting, then the model default.
  An invalid explicit session override fails validation. An unsupported agent setting produces a
  diagnostic; an invalid model default is ignored because the user did not select it.
- **Temperature:** An explicit model declaration of support takes precedence over the provider profile.
  The configured temperature is sent when supported, sent with a warning when support is unknown,
  and omitted with a warning when unsupported. It is also omitted for Anthropic extended thinking.

Session creation, model or agent changes, and workspace reload refresh session diagnostics. Reload
stages workspace and gateway changes before publishing them. Session configuration and model
construction share that reload barrier, so a turn cannot combine new settings with the old gateway.

At the request boundary, the gateway rejects known unsupported tools, tool history, input modalities,
and response schemas. Structured output with unknown support is forwarded rather than rejected.
Media that the adapter would silently discard is rejected regardless of the model's capabilities;
input blocks that cannot be converted are rejected before they enter a session.

## Metrics accounting

For completions, the gateway measures time to first token and total duration and keeps the final
token counts reported by the stream. Cost estimates use the same effective pricing and tiers as the
model, including workspace overrides. A model without pricing is recorded as unpriced, not free.
Native decisions record duration and any provider-reported usage. Adapted decisions are counted by
the underlying completion only, so switching paths neither loses nor double-counts a call.

The [daemon metrics engine](./daemon.md) receives one `llm_call` record when a call succeeds, fails,
is canceled, or is abandoned by its consumer. The record retains call-purpose metadata such as
`permission_review`. The metrics recorder does not contribute to the gateway fingerprint.

## Errors, quota, and fault isolation

Invalid settings or missing credentials disable only the affected provider, even if it is the only
one configured. An unknown auth scheme or provider type, a malformed endpoint, or invalid vendor
options never prevent the workspace or its healthy providers from loading. Discovery skips the faulty
provider, and only operations targeting it report the failure. `/providers` distinguishes invalid
configuration (`invalid_config`) from missing or rejected authentication, while `/warnings` and
status-line warning counts surface faults without waiting for a failed model call.

Drivers normalize recognized upstream errors into diagnostics with the HTTP status and safe fields
such as the vendor error code, type, or parameter. Sensitive details—including token prefixes and
values echoed from credential headers—are redacted. Authentication errors name the configured
TaskSmith provider and point to `/login` or `/providers` rather than exposing raw SDK error dumps.

On a rate-limited completion (`429` or a vendor equivalent), the gateway can query the model's quota
and append the remaining share and reported reset time for the limiting window. A failed lookup or
unavailable quota leaves the original error intact. Reset times are never inferred, and neither
successful completions nor unrelated failures trigger a quota probe.

## Workload roles

Once the workspace resolves a provider and model, the gateway routes by the requested role:

| Role | Workload | Routing |
| --- | --- | --- |
| System 1 — `decision` | Probabilistic classification, routing, and confidence checks | Use native decision evaluation when the provider and model support it (for example, Ollama `nimble-v3`, TypeSafe `jev-latest`, OpenAI decision models, or the decision-only models a GitHub Copilot account lists alongside its chat models). Otherwise, the decision adapter wraps a completion model using structured output. |
| System 2 — `completion` | Multi-turn reasoning, coding, and tool calling | Route to a compatible completion model. Adapted decisions also execute through this path. |
| System 3 — `embedding` | Dense vector generation for semantic search and memory indexing | Route to an embedding-capable model rather than a completion or decision model. |
