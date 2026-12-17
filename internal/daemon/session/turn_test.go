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

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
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

func TestPopQueueMessagesCommandsAndInternalItems(t *testing.T) {
	ctx := t.Context()
	cfg := sessionConfig(t)
	pub := &testPublisher{}
	cfg.Publisher = pub

	var (
		mu      sync.Mutex
		drained []string
	)

	s, release := startGatedTurn(t, cfg, func(sess *session.Session) error {
		mu.Lock()
		defer mu.Unlock()

		if sess.HasLeadingCommand() {
			if _, cmd, ok := sess.PopCommand(); ok {
				drained = append(drained, "!"+cmd)
			}
		} else {
			for _, m := range sess.PopMessages() {
				drained = append(drained, m.GetContent().Text())
			}
		}

		return nil
	})

	msg1ID := uuid.NewString()
	msg2ID := uuid.NewString()
	cmdID := uuid.NewString()

	if err := s.Send(ctx, api.SendRequest{ID: msg1ID, Content: "first queued prompt"}); err != nil {
		t.Fatal(err)
	}

	// Interspersed internal task notification must be preserved untouched.
	taskMsg := message.NewUserTextMeta(
		"background task finished",
		map[string]any{harness.MetaSystemKind: harness.SystemKindTask},
	)
	taskMsg.SetID(uuid.NewString())
	s.Enqueue(taskMsg)

	if err := s.Send(ctx, api.SendRequest{ID: msg2ID, Content: "second queued prompt"}); err != nil {
		t.Fatal(err)
	}

	if err := s.Send(ctx, api.SendRequest{ID: cmdID, Command: "git status"}); err != nil {
		t.Fatal(err)
	}

	// Trailing internal subagent notification must be skipped when finding last user item.
	subMsg := message.NewUserTextMeta(
		"subagent finished",
		map[string]any{harness.MetaSystemKind: harness.SystemKindSubagent},
	)
	subMsg.SetID(uuid.NewString())
	s.Enqueue(subMsg)

	pub.reset()

	// 1. First PopQueue pops only the trailing !command.
	poppedCmd := s.PopQueue()
	if len(poppedCmd) != 1 ||
		poppedCmd[0].ID != cmdID ||
		poppedCmd[0].Kind != api.QueueKindCommand ||
		poppedCmd[0].Command != "git status" {
		t.Fatalf("first PopQueue = %+v, want single command %s", poppedCmd, cmdID)
	}

	vis := s.VisibleQueue()
	if len(vis) != 2 || vis[0].ID != msg1ID || vis[1].ID != msg2ID {
		t.Fatalf("VisibleQueue after popping command = %+v", vis)
	}

	// 2. Second PopQueue pops both contiguous messages in FIFO order, skipping internal task/subagent items.
	poppedMsgs := s.PopQueue()
	if len(poppedMsgs) != 2 ||
		poppedMsgs[0].ID != msg1ID || poppedMsgs[0].Prompt != "first queued prompt" ||
		poppedMsgs[1].ID != msg2ID || poppedMsgs[1].Prompt != "second queued prompt" {
		t.Fatalf("second PopQueue = %+v, want [msg1, msg2] in FIFO order", poppedMsgs)
	}

	if vis := s.VisibleQueue(); len(vis) != 0 {
		t.Fatalf("expected empty VisibleQueue after popping messages, got %+v", vis)
	}

	// 3. Third PopQueue finds only internal items and returns nil without publishing an event.
	if empty := s.PopQueue(); len(empty) != 0 {
		t.Fatalf("third PopQueue = %+v, want nil", empty)
	}

	var queueEvents []api.QueueUpdatedEvent

	for _, ev := range pub.recorded() {
		if qe, ok := ev.(api.QueueUpdatedEvent); ok {
			queueEvents = append(queueEvents, qe)
		}
	}

	if len(queueEvents) != 2 {
		t.Fatalf("expected 2 QueueUpdatedEvents, got %d", len(queueEvents))
	}

	if len(queueEvents[1].Queue) != 0 {
		t.Fatalf("expected final QueueUpdatedEvent.Queue to be empty, got %+v", queueEvents[1].Queue)
	}

	release()

	if err := s.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	// Internal task and subagent messages remained queued and were drained.
	if !slices.Contains(drained, "background task finished") ||
		!slices.Contains(drained, "subagent finished") {
		t.Fatalf("expected internal items to remain and drain, got %v", drained)
	}

	if slices.Contains(drained, "first queued prompt") ||
		slices.Contains(drained, "second queued prompt") ||
		slices.Contains(drained, "!git status") {
		t.Fatalf("popped user items should not have drained: %v", drained)
	}

	// PopQueue after drain is a clean no-op.
	if after := s.PopQueue(); len(after) != 0 {
		t.Fatalf("PopQueue after drain = %+v, want nil", after)
	}
}

func TestPopQueueMixedCommandStopsContiguousMessages(t *testing.T) {
	ctx := t.Context()
	cfg := sessionConfig(t)

	s, release := startGatedTurn(t, cfg, func(*session.Session) error { return nil })

	if err := s.Send(ctx, api.SendRequest{Content: "before cmd"}); err != nil {
		t.Fatal(err)
	}

	if err := s.Send(ctx, api.SendRequest{Command: "ls -la"}); err != nil {
		t.Fatal(err)
	}

	if err := s.Send(ctx, api.SendRequest{Content: "after cmd 1"}); err != nil {
		t.Fatal(err)
	}

	if err := s.Send(ctx, api.SendRequest{Content: "after cmd 2"}); err != nil {
		t.Fatal(err)
	}

	// Pops only trailing contiguous messages [after cmd 1, after cmd 2], stopping at !ls -la.
	first := s.PopQueue()
	if len(first) != 2 || first[0].Prompt != "after cmd 1" || first[1].Prompt != "after cmd 2" {
		t.Fatalf("first PopQueue = %+v", first)
	}

	// Next pops only !ls -la.
	second := s.PopQueue()
	if len(second) != 1 || second[0].Kind != api.QueueKindCommand || second[0].Command != "ls -la" {
		t.Fatalf("second PopQueue = %+v", second)
	}

	// Next pops "before cmd".
	third := s.PopQueue()
	if len(third) != 1 || third[0].Prompt != "before cmd" {
		t.Fatalf("third PopQueue = %+v", third)
	}

	release()

	if err := s.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestPopQueueConcurrentDrainRaceSafe(t *testing.T) {
	ctx := t.Context()
	cfg := sessionConfig(t)
	s, release := startGatedTurn(t, cfg, func(*session.Session) error { return nil })

	if err := s.Send(ctx, api.SendRequest{Content: "race item"}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup

	results := make(chan []api.QueueItem, 8)

	release()

	for range 8 {
		wg.Go(func() {
			results <- s.PopQueue()
		})
	}

	wg.Wait()
	close(results)

	if err := s.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	poppedCount := 0

	for items := range results {
		if len(items) > 0 {
			poppedCount++
		}
	}

	if poppedCount > 1 {
		t.Fatalf("at most one caller may pop the item, got %d", poppedCount)
	}
}

type gatedQueueProvider struct {
	llm.Provider
	started chan struct{}
	gate    chan struct{}
	once    sync.Once
}

func (p *gatedQueueProvider) Name() string                    { return "local" }
func (p *gatedQueueProvider) ListProfiles() []profile.Profile { return nil }
func (p *gatedQueueProvider) GetProfile(string) (profile.Profile, bool) {
	return profile.Profile{}, false
}
func (p *gatedQueueProvider) Stream(ctx context.Context, _ *llm.Request) (llm.StreamResponse, error) {
	p.once.Do(func() { close(p.started) })

	select {
	case <-p.gate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	return func(yield func(message.AssistantChunk, error) bool) {
		yield(message.AssistantChunk{
			Content: message.Content{&message.TextBlock{Text: "done"}},
			Done:    true,
		}, nil)
	}, nil
}

type gatedQueueGateway struct {
	session.Gateway
	provider *gatedQueueProvider
}

func (g gatedQueueGateway) LLM(_ context.Context, m models.Model, c llm.ModelConfig) (*llm.Model, error) {
	return llm.NewModel(g.provider, string(m.ID), &c)
}

func TestQueueItemAttachmentsAndSlashCommand(t *testing.T) {
	ctx := t.Context()
	baseWS := newStateWorkspace()

	reg := warp.NewRegistry(nil)
	deployCmd := &warp.Command{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindCommand,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "deploy"},
		Spec: warp.CommandSpec{
			Context:      warp.CommandContextInline,
			Instructions: "Expanded deploy: {{.RawArguments}}",
		},
	}

	reg.Set(deployCmd.QualifiedName(), deployCmd)

	ws := catalogWorkspace{
		View:    baseWS,
		catalog: workspace.NewCatalog(reg, baseWS.RootDir(), baseWS.CWD()),
	}

	prov := &gatedQueueProvider{
		started: make(chan struct{}),
		gate:    make(chan struct{}),
	}

	cfg := sessionConfig(t)
	cfg.DB = childSessionDB(t)
	cfg.Timeline = nil
	cfg.Journal = nil
	cfg.MediaStore = nil
	cfg.Harness = nil
	cfg.WorkDir = t.TempDir()
	cfg.Workspace = ws
	cfg.Catalog = testCatalog(t, ws, warp.ProviderModel{ID: "chat-model"})
	cfg.Gateway = func() session.Gateway { return gatedQueueGateway{provider: prov} }
	cfg.Session.Model = "local/chat-model"

	s := openSession(t, cfg)

	if err := s.Send(ctx, api.SendRequest{Content: "initial turn"}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-prov.started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for gated provider")
	}

	itemID := uuid.NewString()
	if err := s.Send(ctx, api.SendRequest{
		ID:      itemID,
		Content: "/deploy v1",
		Attachments: []api.Attachment{
			{Kind: api.AttachmentRule, Ref: "@rule:alpha", Target: "alpha"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	vis := s.VisibleQueue()
	if len(vis) != 1 ||
		vis[0].Prompt != "/deploy v1" ||
		len(vis[0].Attachments) != 1 ||
		vis[0].Attachments[0].Target != "alpha" ||
		len(vis[0].Message.Content) == 0 ||
		!strings.Contains(vis[0].Message.Content[0].Text, "Expanded deploy: v1") {
		t.Fatalf("unexpected queued slash command item: %+v", vis)
	}

	popped := s.PopQueue()
	if len(popped) != 1 ||
		popped[0].Prompt != "/deploy v1" ||
		len(popped[0].Attachments) != 1 ||
		popped[0].Attachments[0].Target != "alpha" {
		t.Fatalf("unexpected popped slash command item: %+v", popped)
	}

	close(prov.gate)

	if err := s.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSessionImmediateCommandDoesNotPublishQueuedItem(t *testing.T) {
	ctx := t.Context()
	cfg := sessionConfig(t)
	pub := &testPublisher{}
	cfg.Publisher = pub

	var (
		sess   *session.Session
		popped string
	)

	cfg.Harness = streamHarness{run: func(_ context.Context) error {
		if _, cmd, ok := sess.PopCommand(); ok {
			popped = cmd
		}

		return nil
	}}

	sess = openSession(t, cfg)
	pub.reset()

	cmdID := uuid.NewString()
	if err := sess.Send(ctx, api.SendRequest{ID: cmdID, Command: "echo hi"}); err != nil {
		t.Fatalf("Send command: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}

	if popped != "echo hi" {
		t.Fatalf("expected popped command 'echo hi', got %q", popped)
	}

	for _, ev := range pub.recorded() {
		if qe, ok := ev.(api.QueueUpdatedEvent); ok && len(qe.Queue) > 0 {
			t.Fatalf("immediate command on idle session must not publish non-empty QueueUpdatedEvent, got %+v", qe)
		}
	}
}
