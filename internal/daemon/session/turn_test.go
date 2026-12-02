package session_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
)

type fakeTurnMetrics struct {
	ids   []string
	usage api.UsageGroup
}

func (f *fakeTurnMetrics) Record(context.Context, metrics.Record) error { return nil }

func (f *fakeTurnMetrics) TurnUsage(_ context.Context, ids ...string) (api.UsageGroup, error) {
	f.ids = ids
	return f.usage, nil
}

func turnEntries(t *testing.T, s *session.Session) []timeline.Entry {
	t.Helper()

	entries, err := s.Timeline.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []timeline.Entry

	for _, e := range entries {
		if e.Kind == api.TimelineKindTurnCompleted {
			out = append(out, e)
		}
	}

	return out
}

type pubRecord struct {
	topic string
	event broker.Event
}

type testPublisher struct {
	mu      sync.Mutex
	events  []broker.Event
	records []pubRecord
}

func (p *testPublisher) Publish(topic string, ev broker.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if _, ok := ev.(api.EventPayload); ok {
		p.events = append(p.events, ev)
		p.records = append(p.records, pubRecord{topic: topic, event: ev})
	}
}

func (p *testPublisher) DeleteTopic(_ string) {}

func (p *testPublisher) recorded() []broker.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]broker.Event, len(p.events))
	copy(out, p.events)

	return out
}

func (p *testPublisher) recordedRecords() []pubRecord {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]pubRecord, len(p.records))
	copy(out, p.records)

	return out
}

func (p *testPublisher) reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = nil
	p.records = nil
}

type streamHarness struct {
	scriptedHarness
	run func(context.Context) error
}

func (h streamHarness) Stream(ctx context.Context, input harness.Input) iter.Seq2[any, error] {
	return func(yield func(any, error) bool) {
		if input.Message != nil && !yield(input.Message, nil) {
			return
		}

		if err := h.run(ctx); err != nil {
			yield(nil, err)
			return
		}
		yield(harness.Completed{Message: message.NewAssistantText("done")}, nil)
	}
}

type cancellationHarness struct {
	scriptedHarness
	started chan struct{}
}

func (h cancellationHarness) Stream(ctx context.Context, _ harness.Input) iter.Seq2[any, error] {
	return func(yield func(any, error) bool) {
		close(h.started)
		<-ctx.Done()
		yield(nil, ctx.Err())
	}
}

func startGatedTurn(t *testing.T, cfg session.Config, run func(*session.Session) error) (*session.Session, func()) {
	t.Helper()

	started := make(chan struct{}, 1)
	gate := make(chan struct{})
	var sess *session.Session

	cfg.Harness = streamHarness{run: func(ctx context.Context) error {
		select {
		case started <- struct{}{}:
		default:
		}

		select {
		case <-gate:
			return run(sess)
		case <-ctx.Done():
			return ctx.Err()
		}
	}}

	sess = openSession(t, cfg)

	if err := sess.Send(t.Context(), api.SendRequest{Content: "Start turn"}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("harness did not start")
	}

	return sess, func() { close(gate) }
}

func TestFailedTurnClearsQueueAndReportsError(t *testing.T) {
	ctx := t.Context()
	cfg := sessionConfig(t)
	pub := &testPublisher{}
	cfg.Publisher = pub

	var logs bytes.Buffer
	cfg.Logger = log.New(&logs, log.LevelError)
	failure := errors.New("400 Bad Request; code: invalid_model; param: model; message: Unknown model")
	s, release := startGatedTurn(t, cfg, func(*session.Session) error { return failure })

	if err := s.Send(ctx, api.SendRequest{Content: "Follow up"}); err != nil {
		t.Fatal(err)
	}

	if got := s.VisibleQueue(); len(got) != 1 {
		t.Fatalf("queue before failure = %+v, want one message", got)
	}

	pub.reset()
	release()

	if err := s.Wait(ctx); !errors.Is(err, failure) {
		t.Fatalf("Wait = %v, want %v", err, failure)
	}

	if got := s.VisibleQueue(); len(got) != 0 {
		t.Errorf("queue after failure = %+v, want empty", got)
	}

	var event string
	var cleared bool

	for _, e := range pub.recorded() {
		switch e := e.(type) {
		case api.ErrorEvent:
			if e.SessionID == s.ID {
				event = e.Error
			}
		case api.QueueUpdatedEvent:
			if e.SessionID == s.ID && len(e.Queue) == 0 {
				cleared = true
			}
		}
	}

	if !cleared {
		t.Error("missing queue-cleared event after turn failure")
	}

	for name, output := range map[string]string{"session": s.Error, "event": event, "log": logs.String()} {
		if !strings.Contains(output, failure.Error()) {
			t.Errorf("%s: missing %q in %q", name, failure, output)
		}
	}
}

func TestFinishTurnWritesSummaryEntry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := sessionConfig(t)
		pub := &testPublisher{}
		cfg.Publisher = pub

		fm := &fakeTurnMetrics{
			usage: api.UsageGroup{
				Calls:         2,
				UnpricedCalls: 1,
				CostNano:      42_000_000,
				Tokens:        api.UsageTokens{Input: 1200, Output: 300},
			},
		}
		cfg.Metrics = fm

		ids := []string{uuid.NewString(), uuid.NewString()}
		cfg.Harness = scriptedHarness{stream: func(_ context.Context, in harness.Input) iter.Seq2[any, error] {
			return func(yield func(any, error) bool) {
				if !yield(in.Message, nil) {
					return
				}
				time.Sleep(8 * time.Second)
				m := message.NewUserText("follow up")
				m.SetID(ids[1])

				if !yield(m, nil) {
					return
				}

				yield(harness.Completed{Message: message.NewAssistantText("done")}, nil)
			}
		}}

		s := openSession(t, cfg)
		if err := s.Send(t.Context(), api.SendRequest{ID: ids[0], Content: "start"}); err != nil {
			t.Fatal(err)
		}

		if err := s.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}

		entries := turnEntries(t, s)
		if len(entries) != 1 {
			t.Fatalf("entries = %d", len(entries))
		}

		rec := entries[0].TurnCompleted
		if rec.Status != api.TurnStatusDone || rec.TurnID != ids[1] || rec.ElapsedMs < 8000 ||
			rec.InputTokens != 1200 || rec.OutputTokens != 300 || rec.CostNano != 42_000_000 || !rec.Unpriced {
			t.Fatalf("record = %+v", rec)
		}

		if len(fm.ids) != 2 || fm.ids[0] != ids[0] || fm.ids[1] != ids[1] {
			t.Fatalf("usage queried for %v", fm.ids)
		}

		published := false

		for _, ev := range pub.recorded() {
			if e, ok := ev.(api.EntryAddedEvent); ok && e.Entry.Kind == api.TimelineKindTurnCompleted {
				published = true
			}
		}

		if !published {
			t.Fatal("turn summary entry was not published")
		}

		if err := s.Cancel(t.Context()); err != nil {
			t.Fatal(err)
		}

		if got := len(turnEntries(t, s)); got != 1 {
			t.Fatalf("entries after idle cancellation = %d", got)
		}
	})
}

func TestFinishTurnSkipsShortDoneTurnsButNotFailures(t *testing.T) {
	cfg := sessionConfig(t)

	var fail bool

	cfg.Harness = streamHarness{run: func(context.Context) error {
		if fail {
			return errors.New("failed")
		}

		return nil
	}}

	s := openSession(t, cfg)

	for _, fail = range []bool{false, true} {
		if err := s.Send(t.Context(), api.SendRequest{Content: "test"}); err != nil {
			t.Fatal(err)
		}

		if err := s.Wait(t.Context()); (err != nil) != fail {
			t.Fatalf("Wait = %v", err)
		}

		if !fail && len(turnEntries(t, s)) != 0 {
			t.Fatal("short done turn wrote summary")
		}
	}

	entries := turnEntries(t, s)
	if len(entries) != 1 || entries[0].TurnCompleted.Status != api.TurnStatusFailed {
		t.Fatalf("entries = %+v", entries)
	}

	if err := s.Cancel(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got := len(turnEntries(t, s)); got != 1 {
		t.Fatalf("entries = %d", got)
	}
}

func TestUpstreamContextCanceledReportsFailureNotUserInterrupt(t *testing.T) {
	ctx := context.Background()

	cfg := sessionConfig(t)
	pub := &testPublisher{}
	cfg.Publisher = pub
	cfg.Harness = streamHarness{
		run: func(context.Context) error { return fmt.Errorf("antigravity: acquire token: %w", context.Canceled) },
	}

	sess := openSession(t, cfg)

	if err := sess.Send(ctx, api.SendRequest{Content: "Start the task"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if err := sess.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait error = %v, want wrapped context.Canceled", err)
	}

	sess.Lock()
	gotSessionErr := sess.Error
	sess.Unlock()

	if !strings.Contains(gotSessionErr, "antigravity: acquire token") {
		t.Errorf("Session.Error = %q, want substring %q", gotSessionErr, "antigravity: acquire token")
	}

	var sawErrorEvent bool

	for _, ev := range pub.recorded() {
		if errEv, ok := ev.(api.ErrorEvent); ok && strings.Contains(errEv.Error, "antigravity: acquire token") {
			sawErrorEvent = true
		}
	}

	if !sawErrorEvent {
		t.Fatal("expected api.ErrorEvent to be published for upstream context.Canceled")
	}

	entries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline.List: %v", err)
	}
	var (
		sawInterrupted bool
		sawFailedTurn  bool
	)

	for _, e := range entries {
		switch e.Kind {
		case api.TimelineKindInterrupted:
			sawInterrupted = true
		case api.TimelineKindTurnCompleted:
			if e.TurnCompleted != nil && e.TurnCompleted.Status == api.TurnStatusFailed {
				sawFailedTurn = true
			}
		}
	}

	if sawInterrupted {
		t.Error("unexpected TimelineKindInterrupted entry when user did not cancel")
	}

	if !sawFailedTurn {
		t.Error("expected TurnCompleted entry with TurnStatusFailed")
	}
}

func TestUserCancelRecordsInterruptedEntryWithoutErrorEvent(t *testing.T) {
	ctx := context.Background()

	streamStarted := make(chan struct{})
	cfg := sessionConfig(t)
	pub := &testPublisher{}
	cfg.Publisher = pub
	cfg.Harness = cancellationHarness{started: streamStarted}

	sess := openSession(t, cfg)

	if err := sess.Send(ctx, api.SendRequest{Content: "Start the task"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	<-streamStarted

	if err := sess.Cancel(ctx); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	sess.Lock()
	gotSessionErr := sess.Error
	sess.Unlock()

	if gotSessionErr != "" {
		t.Errorf("Session.Error = %q, want empty on user cancel", gotSessionErr)
	}

	for _, ev := range pub.recorded() {
		if errEv, ok := ev.(api.ErrorEvent); ok {
			t.Errorf("unexpected api.ErrorEvent on user cancel: %+v", errEv)
		}
	}

	entries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline.List: %v", err)
	}
	var sawInterrupted bool

	for _, e := range entries {
		if e.Kind == api.TimelineKindInterrupted {
			sawInterrupted = true
		}
	}

	if !sawInterrupted {
		t.Fatal("expected TimelineKindInterrupted entry on user cancel")
	}
}

func TestThoughtPreview(t *testing.T) {
	for _, tc := range []struct {
		name   string
		chunks []string
		want   string
	}{
		{
			name:   "multiline trims leading whitespace",
			chunks: []string{" \n", "look", " here\nlater"},
			want:   "look here...",
		},
		{
			name:   "crlf strips carriage return",
			chunks: []string{"check config\r\nnext line"},
			want:   "check config...",
		},
		{
			name:   "60 runes ending with dot and space avoids double ellipsis",
			chunks: []string{strings.Repeat("a", 58) + ". ", "more words"},
			want:   strings.Repeat("a", 58) + ". ...",
		},
		{
			name:   "multibyte runes truncate at 60",
			chunks: []string{strings.Repeat("界", 59), "界界"},
			want:   strings.Repeat("界", 60) + "...",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chunks := slices.Concat(tc.chunks, []string{"ignored"})

			activities := thinkingActivities(t, chunks, nil)
			for _, got := range activities[len(activities)-2:] {
				if got != tc.want {
					t.Fatalf("activity = %q, want %q", got, tc.want)
				}
			}

			activity := activities[len(activities)-1]
			if strings.Contains(activity, "\r") || strings.Contains(activity, "....") {
				t.Fatalf("malformed activity %q", activity)
			}
		})
	}

	// Switching to a distinct ThinkingBlock ID resets the preview for the new reasoning item.
	activities := thinkingActivities(t, []string{"first thought\nmore", "second thought\nmore"}, []string{"t1", "t2"})
	if activities[0] != "first thought..." || activities[1] != "second thought..." {
		t.Fatalf("activities = %q", activities)
	}
}

func thinkingActivities(t *testing.T, chunks, ids []string) []string {
	t.Helper()

	cfg := sessionConfig(t)
	cfg.ParentID = "parent"

	var activities []string
	var s *session.Session

	cfg.Harness = scriptedHarness{stream: func(context.Context, harness.Input) iter.Seq2[any, error] {
		return func(yield func(any, error) bool) {
			for i, text := range chunks {
				id := "t1"
				if ids != nil {
					id = ids[i]
				}

				chunk := &message.AssistantChunk{
					Content: message.Content{&message.ThinkingBlock{ID: id, Thinking: text}},
				}
				if !yield(chunk, nil) {
					return
				}

				activities = append(activities, s.Clone().Activity)
			}

			yield(harness.Completed{Message: message.NewAssistantText("done")}, nil)
		}
	}}
	s = openSession(t, cfg)

	if err := s.Send(t.Context(), api.SendRequest{Content: "test"}); err != nil {
		t.Fatal(err)
	}

	if err := s.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}

	return activities
}

func TestWaitingStatusProtectsResponseHandoff(t *testing.T) {
	cases := map[api.SessionStatus]harness.Interrupted{
		api.StatusWaitingQuestion:   {Questions: []api.QuestionRequest{{ID: "question"}}},
		api.StatusWaitingPermission: {Permissions: []api.PermissionRequest{{ID: "permission"}}},
		api.StatusWaitingPlanReview: {PlanReviews: []api.PlanReviewRequest{{ID: "plan"}}},
	}

	for status, event := range cases {
		t.Run(string(status), func(t *testing.T) {
			cfg := sessionConfig(t)
			cfg.Harness = scriptedHarness{stream: func(context.Context, harness.Input) iter.Seq2[any, error] {
				return func(yield func(any, error) bool) { yield(event, nil) }
			}}
			s := openSession(t, cfg)

			if err := s.Send(t.Context(), api.SendRequest{Content: "test"}); err != nil {
				t.Fatal(err)
			}

			if err := s.Wait(t.Context()); err != nil {
				t.Fatal(err)
			}

			err := s.Send(t.Context(), api.SendRequest{Compact: &api.CompactRequest{}})
			if !errors.Is(err, session.ErrInvalidConfig) {
				t.Fatalf("compact = %v", err)
			}

			if err := s.Send(t.Context(), api.SendRequest{Command: "pwd"}); err != nil {
				t.Fatal(err)
			}

			if state := s.Clone(); state.Running || state.Status != status {
				t.Fatalf("command started over pending interaction: %s", state.Status)
			}
		})
	}
}
