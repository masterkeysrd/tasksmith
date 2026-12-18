// Package server implements the HTTP server layer for the TaskSmith Brain
// Daemon, providing pluggable modular routers, Server-Sent Events (SSE) streaming,
// and REST routes that serve the daemon to its clients.
//
// # Architecture
//
// The server package is the network-facing boundary of the daemon. It decouples
// HTTP transport and routing from the daemon's internal runtime (workspace
// management, session lifecycle, and gateway orchestration) via composed
// backend interfaces:
//
//   - Backend Abstraction: Business logic access is factored into cohesive
//     interfaces ([SystemBackend], [EventBackend], [WorkspaceBackend],
//     [MCPBackend], [SessionBackend], and [MetricsBackend]), composed into
//     [Backend]. This allows routers to be tested independently with mock
//     implementations.
//
//   - Modular Routers: Route declarations are grouped logically into router
//     constructors ([NewSystemRouter], [NewEventRouter], [NewWorkspaceRouter],
//     [NewMCPRouter], [NewSessionRouter], and [NewMetricsRouter]). Each produces
//     a [Router] containing declared [Route] definitions.
//
//   - Go 1.22+ Multiplexing: [Server.CreateMux] combines routers onto an
//     [http.ServeMux] using Go 1.22+ method-and-path patterns (e.g.
//     `"GET /v1/sessions/{id}"`, `"GET /v1/models/{id...}"`), supporting multiple
//     HTTP methods on shared path patterns natively, and attaching a fallback
//     handler returning [api.Error] with code `"route_not_found"` and
//     HTTP 404 StatusNotFound.
//
//   - SSE Event Stream: The `GET /v1/events` endpoint connects subscribers to
//     the daemon's topic-based broker. Connections emit an initial `connected`
//     frame carrying the subscriber ID and subscribed topics, stream JSON events
//     ([api.EventEntryAdded], [api.EventChunk], [api.EventPermissionRequested],
//     [api.EventCompleted], [api.EventError]), and emit periodic `: ping\n\n`
//     keep-alives.
//
// # REST Routes
//
// The daemon route table includes:
//
//   - `GET  /v1/health`                      – Liveness and initialized workspace summary.
//   - `POST /v1/shutdown`                    – Graceful shutdown trigger.
//   - `GET  /v1/events`                      – SSE stream of broker events.
//   - `POST /v1/events/subscribe`            – Add topics to an active SSE stream.
//   - `POST /v1/events/unsubscribe`          – Remove topics from an active SSE stream.
//   - `GET  /v1/workspace`                   – Workspace metadata.
//   - `GET  /v1/agents`                      – List configured agents.
//   - `GET  /v1/agents/{name}`               – Fetch a single agent.
//   - `GET  /v1/models`                      – List available models.
//   - `GET  /v1/models/{id...}`              – Fetch a single model.
//   - `GET  /v1/quotas`                     – Multi-bucket quota snapshots across all quota-capable
//     workspace providers.
//   - `GET  /v1/quotas?model=<id>`           – Remaining quota buckets for one quota-billed model (204
//     when the provider reports none).
//   - `GET  /v1/sandbox`                     – Sandbox scopes, effective settings, host backend
//     availability, and resolved paths.
//   - `PUT  /v1/sandbox`                     – Validate and overwrite one sandbox.json scope (global or project).
//   - `GET  /v1/settings`                    – Global and project settings.json scopes, effective merge,
//     defaults, and portable paths.
//   - `PATCH /v1/settings`                   – Validate and atomically patch one settings.json scope.
//   - `GET  /v1/workspace/mcps`              – List configured MCP servers with status and discoveries.
//   - `GET  /v1/workspace/mcps/builtins`     – List built-in servers, opt-in flags, and installation status.
//   - `POST /v1/workspace/mcps/builtins`     – Create a workspace or global manifest and reload MCP servers.
//   - `POST /v1/workspace/mcps/{name}/restart` – Reconnect an MCP server and re-discover its items.
//   - `POST /v1/workspace/mcps/{name}/auth`  – Start or resume an MCP server's authorization flow.
//   - `POST /v1/workspace/mcps/{name}/prompts/{prompt}` – Render an MCP prompt.
//   - `POST /v1/workspace/mcps/{name}/resources` – Read an MCP resource.
//   - `POST /v1/workspace/mcps/{name}/policies/allow` – Permit an MCP item in the server manifest.
//   - `POST /v1/sessions`                    – Create or idempotently ensure a session.
//   - `POST /v1/sessions/preview`            – Preview draft session model resolution and diagnostics.
//   - `GET  /v1/sessions`                    – List sessions.
//   - `GET  /v1/sessions/{id}`               – Fetch a session.
//   - `PATCH /v1/sessions/{id}`              – Update session metadata.
//   - `DELETE /v1/sessions/{id}`             – Delete a session.
//   - `GET  /v1/sessions/{id}/timeline`      – Chronological session timeline events.
//   - `POST /v1/sessions/{id}/send`          – Send a user message / start turn.
//   - `POST /v1/sessions/{id}/cancel`        – Cancel an active turn.
//   - `GET  /v1/sessions/{id}/changes`       – File-change tracker state.
//   - `GET  /v1/sessions/{id}/diff`          – Unified diff for a change entry.
//   - `POST /v1/sessions/{id}/revert`        – Revert file changes.
//
// # Workspace Scoping
//
// Requests identify their target workspace either via the `X-TaskSmith-CWD` header
// ([api.HeaderCWD]) or the `workspace` query parameter.
//
// # Error Handling
//
// Handlers return structured [github.com/masterkeysrd/tasksmith/api.Error]
// JSON bodies with standardized machine-readable codes (`bad_request`, `not_found`,
// `conflict`, `internal_error`) and human-readable messages.
package server
