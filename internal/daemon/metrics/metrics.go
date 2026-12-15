package metrics

import (
	"context"
	"time"

	"github.com/masterkeysrd/tasksmith/api"

	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
)

// Recorder persists metric records. Implementations must not block the caller.
type Recorder interface {
	Record(ctx context.Context, r Record) error
}

// Record is one observed occurrence and its measurements.
type Record struct {
	Kind         Kind
	Status       Status
	Attrs        []Attr
	Measurements []Measurement
}

// Kind identifies what a record describes (free-form).
type Kind string

// Status is the outcome of the recorded occurrence.
type Status string

// Status values.
const (
	StatusOK       Status = "ok"
	StatusError    Status = "error"
	StatusCanceled Status = "canceled"
	StatusDenied   Status = "denied" // tool calls rejected by permissions
)

// Attr is a descriptive string dimension of a record.
type Attr struct {
	Key   string
	Value string
}

// Metric is the name of a measurement (free-form).
type Metric string

// Measurement is a single integer value of a metric.
type Measurement struct {
	Metric Metric
	Value  int64
}

// Purpose identifies why an LLM call was made.
type Purpose string

// Billing modes recorded on llm_call records. A quota-billed call has no price
// by design rather than a missing one, which is why it is recorded separately
// from an unpriced per-token call.
const (
	BillingToken = "token"
	BillingQuota = "quota"
)

// Review outcomes recorded on permission_review records. Everything other
// than ReviewOutcomeApproved fell back to the human permission flow.
const (
	ReviewOutcomeApproved        = "approved"
	ReviewOutcomeDeferred        = "deferred"
	ReviewOutcomeBelowThreshold  = "below_threshold"
	ReviewOutcomeNoModel         = "no_model"
	ReviewOutcomeOversize        = "oversize"
	ReviewOutcomeInvalidManifest = "invalid_manifest"
	ReviewOutcomeTimeout         = "timeout"
	ReviewOutcomeCanceled        = "canceled"
	ReviewOutcomeError           = "error"
)

// PermissionReview describes one auto-mode permission-reviewer outcome for
// [RecordPermissionReview]. Only bounded classification attributes are
// recorded; raw commands, paths, summaries, and diffs never are.
type PermissionReview struct {
	Outcome      string // one of the ReviewOutcome* constants
	SubReason    string // optional granular deferral detail (e.g. script_unreadable)
	RequestClass string // bypass_sandbox | net | unsafe | outside | delete
	Model        string // "<provider>/<model>" when inference ran
	Decision     string // decision manifest scope (system/user/workspace/local)
	RubricDigest string // short rubric fingerprint
	Duration     time.Duration
}

// RecordPermissionReview records a permission_review outcome. A nil recorder
// disables recording.
func RecordPermissionReview(ctx context.Context, r Recorder, c PermissionReview) error {
	if r == nil {
		return nil
	}

	return r.Record(ctx, Record{
		Kind:   api.KindPermissionReview,
		Status: StatusOK,
		Attrs: attrs(
			api.AttrOutcome, c.Outcome,
			api.AttrSubReason, c.SubReason,
			api.AttrRequestClass, c.RequestClass,
			api.AttrModel, c.Model,
			api.AttrDecision, c.Decision,
			api.AttrRubricDigest, c.RubricDigest,
		),
		Measurements: []Measurement{{Metric: api.LatencyDuration, Value: c.Duration.Milliseconds()}},
	})
}

// Entry is a [Record] after attribution: it carries the identity, timestamp
// and scope fields that the [Recorder] fills in. Callers never construct it.
type Entry struct {
	ID              string
	CreatedAt       time.Time
	WorkspaceRoot   string
	SessionID       string
	ParentSessionID string
	TurnID          string
	MessageID       string
	Agent           string
	Record
}

// NewEntry attributes r using the [scope.Scope] in ctx.
func NewEntry(ctx context.Context, r Record) Entry {
	s, _ := scope.From(ctx)

	return Entry{
		ID:              uuid.NewString(),
		CreatedAt:       time.Now().UTC(),
		WorkspaceRoot:   s.WorkspaceRoot,
		SessionID:       s.SessionID,
		ParentSessionID: s.ParentSessionID,
		TurnID:          s.TurnID,
		MessageID:       s.MessageID,
		Agent:           s.Agent,
		Record:          r,
	}
}

// Value returns the value of metric m on the record, or zero.
func (r Record) Value(m Metric) int64 {
	for _, ms := range r.Measurements {
		if ms.Metric == m {
			return ms.Value
		}
	}

	return 0
}

// Attr returns the value of the attribute with key, or "".
func (r Record) Attr(key string) string {
	for _, a := range r.Attrs {
		if a.Key == key {
			return a.Value
		}
	}

	return ""
}
