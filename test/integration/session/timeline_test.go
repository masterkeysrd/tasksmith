package session_test

import (
	"context"
	"slices"
	"testing"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
)

func TestTimelineRecordEvents(t *testing.T) {
	ctx := context.Background()

	var turnCount int
	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			turnCount++
			if turnCount == 1 {
				return []message.AssistantChunk{
					{
						ID:    uuid.NewString(),
						Model: req.Model,
						Content: []message.Block{
							&message.TextBlock{Text: "I will write the test file."},
							&message.ToolCall{
								ID:   "tc-timeline-write",
								Name: "write",
								Args: map[string]any{
									"path":    "timeline_test.txt",
									"content": "sample content\n",
								},
							},
						},
						Done: true,
					},
				}, nil
			}

			return []message.AssistantChunk{
				{
					ID:    uuid.NewString(),
					Model: req.Model,
					Content: []message.Block{
						&message.TextBlock{Text: "Write completed."},
					},
					Done: true,
				},
			}, nil
		},
	}

	db, _, _, pub, mgr := setupTestEnv(t, prov)

	// 1. Create session and verify empty initial timeline
	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "Timeline Lifecycle",
		Config: api.SessionConfig{
			Agent: "main",
			Model: "sonnet",
		},
	})
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}

	initialTimeline, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline initial: %v", err)
	}

	if len(initialTimeline) != 0 {
		t.Fatalf("expected empty initial timeline, got %d entries", len(initialTimeline))
	}

	// 2. Append a user message and verify KindMessage entry
	userMsg := message.NewUserText("Please review this code")
	if err := sess.Timeline.Append(ctx, timeline.NewMessageEntry(userMsg)); err != nil {
		t.Fatalf("AppendMessage error: %v", err)
	}

	tl1, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline after message: %v", err)
	}

	if len(tl1) != 1 {
		t.Fatalf("expected 1 timeline entry, got %d", len(tl1))
	}

	if tl1[0].Kind != api.TimelineKindMessage {
		t.Errorf("tl1[0].Kind = %q, want %q", tl1[0].Kind, api.TimelineKindMessage)
	}

	if tl1[0].Message == nil || msgText(tl1[0].Message) != "Please review this code" {
		t.Errorf("tl1[0].Message text = %v, want %q", tl1[0].Message, "Please review this code")
	}

	// 3. Update Model and verify KindModel entry
	oldModel := sess.Config.Model
	newModelRaw := "claude-3-5-sonnet"

	updatedSess, err := mgr.Update(
		ctx,
		sess.ID,
		api.UpdateSessionRequest{Config: api.SessionConfig{Model: newModelRaw}},
	)
	if err != nil {
		t.Fatalf("Update model error: %v", err)
	}

	if updatedSess.Config.Model == oldModel {
		t.Fatalf("expected model to change from %q", oldModel)
	}

	tl2, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline after model update: %v", err)
	}

	if len(tl2) != 2 {
		t.Fatalf("expected 2 timeline entries, got %d", len(tl2))
	}

	if tl2[1].Kind != api.TimelineKindModel {
		t.Errorf("tl2[1].Kind = %q, want %q", tl2[1].Kind, api.TimelineKindModel)
	}

	if tl2[1].Model == nil || tl2[1].Model.From != oldModel || tl2[1].Model.To != updatedSess.Config.Model {
		t.Errorf("tl2[1].Model = %+v, want From=%q To=%q", tl2[1].Model, oldModel, updatedSess.Config.Model)
	}

	// 4. Update Agent and verify KindAgent entry
	oldAgent := updatedSess.Config.Agent
	newAgent := "general-assistant"

	_, err = mgr.Update(ctx, sess.ID, api.UpdateSessionRequest{Config: api.SessionConfig{Agent: newAgent}})
	if err != nil {
		t.Fatalf("Update agent error: %v", err)
	}

	tl3, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline after agent update: %v", err)
	}

	if len(tl3) != 3 {
		t.Fatalf("expected 3 timeline entries, got %d", len(tl3))
	}

	if tl3[2].Kind != api.TimelineKindAgent {
		t.Errorf("tl3[2].Kind = %q, want %q", tl3[2].Kind, api.TimelineKindAgent)
	}

	if tl3[2].Agent == nil || tl3[2].Agent.From != oldAgent || tl3[2].Agent.To != newAgent {
		t.Errorf("tl3[2].Agent = %+v, want From=%q To=%q", tl3[2].Agent, oldAgent, newAgent)
	}

	// 5. Change permission mode and verify KindMode entry
	if _, err := mgr.Update(
		ctx,
		sess.ID,
		api.UpdateSessionRequest{Config: api.SessionConfig{Mode: api.ModePlan}},
	); err != nil {
		t.Fatalf("Update(ModePlan) error: %v", err)
	}

	tl4, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline after mode change: %v", err)
	}

	if len(tl4) != 4 {
		t.Fatalf("expected 4 timeline entries, got %d", len(tl4))
	}

	if tl4[3].Kind != api.TimelineKindMode {
		t.Errorf("tl4[3].Kind = %q, want %q", tl4[3].Kind, api.TimelineKindMode)
	}

	if tl4[3].Mode == nil || tl4[3].Mode.From != api.ModeDefault || tl4[3].Mode.To != api.ModePlan {
		t.Errorf("tl4[3].Mode = %+v, want From=%q To=%q", tl4[3].Mode, api.ModeDefault, api.ModePlan)
	}

	// Setting the same mode again should NOT append an entry
	if _, err := mgr.Update(
		ctx,
		sess.ID,
		api.UpdateSessionRequest{Config: api.SessionConfig{Mode: api.ModePlan}},
	); err != nil {
		t.Fatalf("Update duplicate error: %v", err)
	}

	tl4Dup, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline after duplicate mode: %v", err)
	}

	if len(tl4Dup) != 4 {
		t.Fatalf("expected no new entry for duplicate mode, got %d", len(tl4Dup))
	}

	// Reset mode to default so the tool call requires approval
	if _, err := mgr.Update(
		ctx,
		sess.ID,
		api.UpdateSessionRequest{Config: api.SessionConfig{Mode: api.ModeDefault}},
	); err != nil {
		t.Fatalf("Update(ModeDefault) error: %v", err)
	}

	tl5, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline after mode reset: %v", err)
	}

	if len(tl5) != 5 {
		t.Fatalf("expected 5 timeline entries, got %d", len(tl5))
	}

	if tl5[4].Kind != api.TimelineKindMode || tl5[4].Mode.From != api.ModePlan || tl5[4].Mode.To != api.ModeDefault {
		t.Errorf("tl5[4].Mode = %+v, want From=%q To=%q", tl5[4].Mode, api.ModePlan, api.ModeDefault)
	}

	// 6. Send tool-calling turn to trigger permission interrupt
	if err := sess.Send(ctx, api.SendRequest{Content: "Write a file"}); err != nil {
		t.Fatalf("Send error: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait error: %v", err)
	}

	if sess.Status != api.StatusWaitingPermission {
		t.Fatalf("expected StatusWaitingPermission, got %v", sess.Status)
	}

	liveSess, err := mgr.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	pending := liveSess.PendingPermissions
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending permission, got %d", len(pending))
	}

	// Record decision and verify KindPermission entry
	dec := api.PermissionDecision{
		RequestID: pending[0].ID,
		Kind:      api.DecisionAllowOnce,
	}

	if err := sess.Send(ctx, api.SendRequest{Decision: &dec}); err != nil {
		t.Fatal(err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	tl6, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline after permission decision: %v", err)
	}

	// Entries in tl6 should be:
	// [0] KindMessage (user append)
	// [1] KindModel
	// [2] KindAgent
	// [3] KindMode (default -> plan)
	// [4] KindMode (plan -> default)
	// [5] KindMessage (Send user message)
	// [6] KindMessage (assistant tool-call turn)
	// [7] KindPermission (recorded decision)
	if len(tl6) != 10 {
		t.Fatalf("expected 10 timeline entries, got %d: %+v", len(tl6), tl6)
	}

	permEntry := tl6[7]
	if permEntry.Kind != api.TimelineKindPermission {
		t.Fatalf("tl6[7].Kind = %q, want %q", permEntry.Kind, api.TimelineKindPermission)
	}

	if permEntry.Permission == nil {
		t.Fatalf("expected non-nil Permission payload in entry")
	}

	if permEntry.Permission.Request.ID != pending[0].ID {
		t.Errorf("Permission.Request.ID = %q, want %q", permEntry.Permission.Request.ID, pending[0].ID)
	}

	if permEntry.Permission.Decision.Kind != api.DecisionAllowOnce {
		t.Errorf("Permission.Decision.Kind = %q, want %q", permEntry.Permission.Decision.Kind, api.DecisionAllowOnce)
	}

	// 8. Verify strict UUIDv7 ascending chronological ordering
	for i := 0; i < len(tl6)-1; i++ {
		if tl6[i].ID >= tl6[i+1].ID {
			t.Errorf("expected strictly ascending entry IDs: tl6[%d].ID=%q >= tl6[%d].ID=%q",
				i, tl6[i].ID, i+1, tl6[i+1].ID)
		}
	}

	// 9. Verify History returns only KindMessage entries
	history, err := sess.Timeline.Messages(ctx)
	if err != nil {
		t.Fatalf("History error: %v", err)
	}

	if len(history) != 5 {
		t.Fatalf(
			"expected 5 messages in History (user append, send user, send assistant), got %d: %+v",
			len(history),
			history,
		)
	}

	// Verify EntryAddedEvent published events for all appended entries
	var publishedKinds []api.TimelineKind

	for _, ev := range pub.recorded() {
		if eae, ok := ev.(api.EntryAddedEvent); ok {
			publishedKinds = append(publishedKinds, eae.Entry.Kind)
		}
	}

	for _, expectedKind := range []api.TimelineKind{
		api.TimelineKindMessage,
		api.TimelineKindModel,
		api.TimelineKindAgent,
		api.TimelineKindMode,
		api.TimelineKindPermission,
	} {
		if !slices.Contains(publishedKinds, expectedKind) {
			t.Errorf("expected EventEntryAdded with kind %q in published events: %v", expectedKind, publishedKinds)
		}
	}

	// 10. Delete session and verify timeline entries are removed
	if err := mgr.Delete(ctx, sess.ID); err != nil {
		t.Fatalf("Delete session: %v", err)
	}

	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM timeline WHERE session_id = ?`, sess.ID).
		Scan(&count); err != nil {
		t.Fatalf("count timeline entries after delete: %v", err)
	}

	if count != 0 {
		t.Errorf("expected 0 timeline entries for deleted session, got %d", count)
	}
}
