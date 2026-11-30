package session

import (
	"time"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/journal"
)

// Sentinel errors returned by the session package.
var (
	ErrInvalidConfig        = errs.E(errs.Invalid, "session: invalid configuration")
	ErrSessionNotFound      = errs.E(errs.NotFound, "session: session not found")
	ErrEmptySessionID       = errs.E(errs.Invalid, "session: session ID must not be empty")
	ErrNilMessage           = errs.E(errs.Invalid, "session: message must not be nil")
	ErrJournalNotFound      = journal.ErrNotFound
	ErrEntryNotFound        = journal.ErrEntryNotFound
	ErrBlobNotFound         = journal.ErrBlobNotFound
	ErrRevertConflict       = journal.ErrRevertConflict
	ErrNoPendingPermissions = errs.E(errs.Invalid, "session: no pending permissions")
	ErrPermissionNotFound   = errs.E(errs.NotFound, "session: permission request not found")
	ErrInvalidDecision      = errs.E(errs.Invalid, "session: invalid permission decision")
	ErrNoPendingQuestions   = errs.E(errs.Invalid, "session: no pending questions")
	ErrQuestionNotFound     = errs.E(errs.NotFound, "session: question request not found")
	ErrInvalidQuestion      = errs.E(errs.Invalid, "session: invalid question response")
	ErrNoPendingPlanReviews = errs.E(errs.Invalid, "session: no pending plan reviews")
	ErrPlanReviewNotFound   = errs.E(errs.NotFound, "session: plan review request not found")
	ErrInvalidPlanReview    = errs.E(errs.Invalid, "session: invalid plan review decision")
	ErrInvalidSessionID     = errs.E(errs.Invalid, "session: session ID must be a canonical lowercase UUIDv7")
	ErrSessionConflict      = errs.E(errs.Conflict, "session: session already exists with different parameters")
	ErrSessionRunning       = errs.E(errs.Conflict, "session: session already has an active turn")
	ErrEmptyMessage         = errs.E(errs.Invalid, "session: message content must not be empty")
	ErrUnknownCommand       = errs.E(errs.Invalid, api.ErrCodeUnknownCommand, "session: unknown slash command")
	ErrCapabilityMismatch   = errs.E(
		errs.Conflict,
		api.ErrCodeCapabilityMismatch,
		"session: model lacks required session capabilities",
	)
)

type queueItem struct {
	ID        string
	Kind      api.QueueKind
	Message   message.Message
	Command   string
	CreatedAt time.Time
}

// Publisher broadcasts real-time session events to a topic.
type Publisher interface {
	Publish(topic string, event broker.Event)
	DeleteTopic(topic string)
}
