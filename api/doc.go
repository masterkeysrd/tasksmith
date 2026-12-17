// Package api defines the public, wire-level JSON data transfer objects,
// enumerations, error types, and Server-Sent Event (SSE) envelopes exchanged
// between the TaskSmith Brain Daemon and stateless clients (TUI, CLI, and
// external integrations). It also includes the generated built-in tool input
// and output types (tools.go).
//
// # Real-Time Server-Sent Events (SSE)
//
// The daemon publishes structured events over `/v1/events` encapsulated by [Event].
// Each event carries an optional monotonic UUIDv7 ID, a typed [EventType], an optional
// broker topic (see [TopicSessions] and [SessionStreamTopic]), and a typed [EventPayload]
// conforming to the daemon-wide event broker:
//   - [ConnectedEvent] ([EventConnected]): echoes initial subscription topics and client subscriber ID.
//   - [SessionCreatedEvent] ([EventSessionCreated]): broadcast when a new session is created.
//   - [SessionUpdatedEvent] ([EventSessionUpdated]): broadcast when session metadata (title, agent, model) changes.
//   - [SessionDeletedEvent] ([EventSessionDeleted]): broadcast when a session is removed.
//   - [EntryAddedEvent] ([EventEntryAdded]): broadcast when a new [TimelineEntry] is recorded in a session.
//   - [ChunkEvent] ([EventChunk]): streaming assistant token or delta blocks.
//   - [PermissionRequestedEvent] ([EventPermissionRequested]): pending tool approvals.
//   - [PlanReviewRequestedEvent] ([EventPlanReviewRequested]): pending exit_plan_mode reviews.
//   - [CompletedEvent] ([EventCompleted]): signal concluding a turn.
//   - [ErrorEvent] ([EventError]): terminal turn errors.
//
// Dynamic topic subscriptions and cursor-based event replays are managed via [SubscriptionRequest]
// (with optional Since cursor) and [SubscriptionResponse] addressing the daemon's internal event broker.
// When a subscriber's cursor is older than the broker's retained ring buffer, the daemon responds
// with [ErrCodeNeedSync] indicating that a full snapshot reload is required.
//
// # Chronological Session Timeline
//
// Chronological session event transcripts are structured as [TimelineEntry] items
// classified by [TimelineKind]:
//   - [TimelineKindMessage]: chat turns ([Message]).
//   - [TimelineKindModel]: model transitions ([ModelChange]).
//   - [TimelineKindEffort]: reasoning effort changes ([EffortChange]).
//   - [TimelineKindAgent]: active agent updates ([AgentChange]).
//   - [TimelineKindMode]: permission mode transitions ([ModeChange]).
//   - [TimelineKindPermission]: tool permission resolutions ([PermissionRecord]).
//   - [TimelineKindPlanReview]: exit_plan_mode review resolutions ([PlanReviewRecord]).
//   - [TimelineKindForked]: session fork markers ([ForkRecord]).
//   - [TimelineKindSubagentCompleted]: child subagent terminal state markers ([SubagentCompletedRecord]).
//   - [TimelineKindTaskCompleted]: background task terminal state markers ([TaskCompletedRecord]).
//
// This package is a pure protocol contract and depends exclusively on the Go
// standard library with zero internal or third-party dependencies.
package api
