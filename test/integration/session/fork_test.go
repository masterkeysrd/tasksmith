package session_test

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
)

type pausedTimeline struct {
	timeline.Timeline
	entered, release chan struct{}
}

func (tl pausedTimeline) CopyTo(ctx context.Context, destination string, base time.Time) (int, error) {
	close(tl.entered)
	<-tl.release

	return tl.Timeline.CopyTo(ctx, destination, base)
}

func TestSessionForkCopiesConversationAndState(t *testing.T) {
	ctx := context.Background()
	provider := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			return []message.AssistantChunk{{
				ID:      "fork-src-reply",
				Model:   req.Model,
				Content: []message.Block{&message.TextBlock{Text: "parent reply"}},
				Done:    true,
			}}, nil
		},
	}

	db, _, _, pub, mgr := setupTestEnv(t, provider)
	defer func() { _ = mgr.Close() }()

	source, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Source"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := source.Send(ctx, api.SendRequest{Content: "hello parent"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if err := source.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}

	var count int

	err = db.QueryRowContext(ctx, `SELECT count(*) FROM checkpoints WHERE thread_id = ?`, source.ID).Scan(&count)
	if err != nil || count < 2 {
		t.Fatalf("turn lost checkpoint history: count=%d, err=%v", count, err)
	}

	forked, err := source.Fork(ctx, "")
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	defer func() { _ = forked.Close() }()

	if forked.ID == source.ID {
		t.Fatal("fork must get a fresh session ID")
	}

	if forked.ForkedFrom != source.ID {
		t.Errorf("ForkedFrom = %q, want %q", forked.ForkedFrom, source.ID)
	}

	if forked.ParentID != "" {
		t.Errorf("ParentID = %q, want empty (forks are top-level threads)", forked.ParentID)
	}

	if forked.Title != "Source (fork)" {
		t.Errorf("Title = %q, want %q", forked.Title, "Source (fork)")
	}

	if forked.Config.Model != source.Config.Model || forked.Config.Agent != source.Config.Agent {
		t.Errorf("fork config = %+v, want source config %+v", forked.Config, source.Config)
	}

	if forked.Status != api.StatusIdle || forked.Running {
		t.Errorf("fork status = %s running=%v, want idle", forked.Status, forked.Running)
	}

	// The fork's checkpoint carries the parent's full conversation verbatim.
	sourceState := loadHarnessState(t, mgr, source.ID)

	state := loadHarnessState(t, mgr, forked.ID)
	if len(state.Messages) != len(sourceState.Messages) || len(state.Messages) == 0 {
		t.Fatalf("forked messages = %d, source = %d", len(state.Messages), len(sourceState.Messages))
	}

	var forkTexts, sourceTexts []string
	for _, m := range state.Messages {
		forkTexts = append(forkTexts, msgText(m))
	}

	for _, m := range sourceState.Messages {
		sourceTexts = append(sourceTexts, msgText(m))
	}

	if !slices.Equal(forkTexts, sourceTexts) {
		t.Fatalf("forked messages = %q, want source messages %q", forkTexts, sourceTexts)
	}

	if !slices.Contains(forkTexts, "hello parent") {
		t.Fatalf("forked messages %q lack the parent's user turn", forkTexts)
	}

	// The fork's timeline mirrors the parent's conversation entries in order.
	sourceEntries, err := source.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("source Timeline.List: %v", err)
	}

	forkEntries, err := forked.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("fork Timeline.List: %v", err)
	}

	if len(forkEntries) != len(sourceEntries) || len(forkEntries) == 0 {
		t.Fatalf("fork timeline len = %d, source len = %d", len(forkEntries), len(sourceEntries))
	}

	for i := range sourceEntries {
		if i < len(sourceEntries)-1 {
			original, copied := sourceEntries[i], forkEntries[i]

			copied.ID, copied.SessionID = original.ID, original.SessionID
			if !reflect.DeepEqual(original, copied) {
				t.Fatalf("fork changed entry %d: %+v != %+v", i, original, copied)
			}
		}

		if forkEntries[i].Kind != sourceEntries[i].Kind {
			t.Errorf("entry %d kind = %s, want %s", i, forkEntries[i].Kind, sourceEntries[i].Kind)
		}

		if forkEntries[i].ID == sourceEntries[i].ID {
			t.Errorf("entry %d reused source ID %q", i, forkEntries[i].ID)
		}

		if forkEntries[i].SessionID != forked.ID {
			t.Errorf("entry %d session = %q, want %q", i, forkEntries[i].SessionID, forked.ID)
		}

		if forkEntries[i].ID <= forkEntries[0].ID && i > 0 {
			t.Errorf("entry %d ID %q sorts before first entry %q", i, forkEntries[i].ID, forkEntries[0].ID)
		}
	}

	// Both timelines end with a fork marker naming the counterpart session.
	srcMarker := sourceEntries[len(sourceEntries)-1]
	if srcMarker.Kind != api.TimelineKindForked || srcMarker.Forked == nil ||
		srcMarker.Forked.Direction != api.ForkDirectionInto ||
		srcMarker.Forked.SessionID != forked.ID || srcMarker.Forked.Title != forked.Title {
		t.Errorf("source timeline marker = %+v (%s), want forked_into %q", srcMarker.Forked, srcMarker.Kind, forked.ID)
	}

	forkMarker := forkEntries[len(forkEntries)-1]
	if forkMarker.Kind != api.TimelineKindForked || forkMarker.Forked == nil ||
		forkMarker.Forked.Direction != api.ForkDirectionFrom ||
		forkMarker.Forked.SessionID != source.ID || forkMarker.Forked.Title != source.Title {
		t.Errorf("fork timeline marker = %+v (%s), want forked_from %q", forkMarker.Forked, forkMarker.Kind, source.ID)
	}

	for _, entry := range forkEntries[:len(forkEntries)-1] {
		if entry.Kind == api.TimelineKindForked {
			t.Errorf("copied conversation carries an unexpected fork marker %q", entry.ID)
		}
	}

	// The source session's stream receives an EntryAddedEvent for forked_into.
	var sawSourceForkEvent bool

	for _, ev := range pub.recorded() {
		if eae, ok := ev.(api.EntryAddedEvent); ok &&
			eae.SessionID == source.ID &&
			eae.Entry.Kind == api.TimelineKindForked &&
			eae.Entry.Forked != nil &&
			eae.Entry.Forked.Direction == api.ForkDirectionInto &&
			eae.Entry.Forked.SessionID == forked.ID {
			sawSourceForkEvent = true
		}
	}

	if !sawSourceForkEvent {
		t.Errorf("expected EntryAddedEvent with forked_into marker on source session topic")
	}

	// A forked turn works: the fork continues from its own history while the
	// source stays untouched.
	if err := forked.Send(ctx, api.SendRequest{Content: "fork follow-up"}); err != nil {
		t.Fatalf("fork Send: %v", err)
	}

	if err := forked.Wait(ctx); err != nil {
		t.Fatalf("fork Wait: %v", err)
	}

	forkState := loadHarnessState(t, mgr, forked.ID)
	if len(forkState.Messages) <= len(sourceState.Messages) {
		t.Fatalf(
			"fork messages after turn = %d, want more than source %d",
			len(forkState.Messages),
			len(sourceState.Messages),
		)
	}

	if srcState := loadHarnessState(t, mgr, source.ID); len(srcState.Messages) != len(sourceState.Messages) {
		t.Errorf(
			"source messages = %d after fork turn, want %d (fork must not mutate the parent)",
			len(srcState.Messages),
			len(sourceState.Messages),
		)
	}
}

func TestForkBlocksSendDuringTimelineCapture(t *testing.T) {
	_, _, _, _, mgr := setupTestEnv(t, nil)
	defer closeTestResource(t, mgr)

	s, _, err := mgr.Create(t.Context(), api.CreateSessionRequest{Title: "source"})
	if err != nil {
		t.Fatal(err)
	}
	tl := pausedTimeline{s.Timeline, make(chan struct{}), make(chan struct{})}
	s.Timeline = tl
	forked := make(chan error, 1)

	go func() {
		child, err := s.Fork(t.Context(), "branch")
		if err == nil {
			err = child.Close()
		}
		forked <- err
	}()
	<-tl.entered

	sent := make(chan error, 1)
	go func() { sent <- s.Send(t.Context(), api.SendRequest{Content: "after snapshot"}) }()

	select {
	case err := <-sent:
		t.Errorf("send admitted during fork: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(tl.release)

	if err := <-forked; err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("send failed to resume")
	}
}
