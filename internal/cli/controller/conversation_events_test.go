package controller_test

import (
	"testing"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

// turnTokens returns the spinner's tokens for the current turn the same way
// the status components compute them.
func turnTokens(uiStore *controller.Controller) (input, output int64) {
	st := uiStore.FlushStreamSnapshot()
	totals := uistate.UsageTotals{}
	u := uiStore.Session.Get().Usage.Totals
	totals.InputTokens, totals.OutputTokens = u.Tokens.Input, u.Tokens.Output
	input = max(0, totals.InputTokens-st.BaseInput) + st.CallInput
	output = max(0, totals.OutputTokens-st.BaseOutput) + st.CallOutput

	return input, output
}

// TestTurnTokensSumFullInputOfEveryCall replays five model calls of a 20k
// prompt each: the turn's input must be 100k, the sum of the full inputs.
func TestTurnTokensSumFullInputOfEveryCall(t *testing.T) {
	st := testStore(t)

	st.SetSession(&api.Session{ID: "sess-1"})

	// Earlier turns already used 40k input / 1k output.
	st.Session.Update(kites.Bind((*uistate.SessionState).SetUsage,
		api.SessionUsage{
			SessionID: "sess-1",
			Totals:    api.UsageGroup{Calls: 2, Tokens: api.UsageTokens{Input: 40_000, Output: 1_000}},
		},
	))

	// The turn starts: the user message is pending and the stream is running.
	st.ApplyEvent(
		api.Event{
			Type:    api.EventStatusChanged,
			Payload: api.StatusChangedEvent{SessionID: "sess-1", Status: api.StatusThinking},
		},
	)

	if in, out := turnTokens(st); in != 0 || out != 0 {
		t.Fatalf("turn start = %d/%d, want 0/0", in, out)
	}

	calls, totalIn, totalOut := int64(2), int64(40_000), int64(1_000)
	for i := 1; i <= 5; i++ {
		id := "asst-" + string(rune('0'+i))
		// Mid-call chunks carry the call's cumulative usage.
		for _, outSoFar := range []int{100, 300} {
			st.ApplyEvent(api.Event{Type: api.EventChunk, Payload: api.ChunkEvent{
				SessionID: "sess-1",
				Chunk: api.Chunk{
					ID:      id,
					Content: []api.Block{{Type: api.BlockText, Text: "x"}},
					Usage:   &api.ChunkUsage{Input: 20_000, Output: outSoFar},
				},
			}})
			in, out := turnTokens(st)
			wantIn := int64(i) * 20_000

			wantOut := int64(i-1)*300 + int64(outSoFar)
			if in != wantIn || out != wantOut {
				t.Fatalf("call %d mid-stream (out %d) = %d/%d, want %d/%d", i, outSoFar, in, out, wantIn, wantOut)
			}
		}
		// The call finishes: its full 20k input joins the session totals.
		calls++
		totalIn += 20_000
		totalOut += 300
		st.Session.Update(kites.Bind((*uistate.SessionState).SetUsage,
			api.SessionUsage{
				SessionID: "sess-1",
				Totals:    api.UsageGroup{Calls: calls, Tokens: api.UsageTokens{Input: totalIn, Output: totalOut}},
			},
		))
		st.ApplyEvent(api.Event{Type: api.EventUsageUpdated, Payload: api.UsageUpdatedEvent{
			SessionID: "sess-1",
			Usage: api.SessionUsage{
				SessionID: "sess-1",
				Totals:    api.UsageGroup{Calls: calls, Tokens: api.UsageTokens{Input: totalIn, Output: totalOut}},
			},
		}})

		in, out := turnTokens(st)
		if in != int64(i)*20_000 || out != int64(i)*300 {
			t.Fatalf("call %d finished = %d/%d, want %d/%d", i, in, out, int64(i)*20_000, int64(i)*300)
		}
	}

	if in, _ := turnTokens(st); in != 100_000 {
		t.Fatalf("five 20k calls summed to %d, want 100000", in)
	}
}

func TestLastActivityAtLifecycle(t *testing.T) {
	st := testStore(t)

	// Loading a resumed session initializes LastActivityAt from UpdatedAt.
	past := time.Now().Add(-20 * time.Minute).Truncate(time.Second)
	st.SetSession(&api.Session{
		ID:        "sess-resumed",
		UpdatedAt: past,
	})

	if got := st.Session.Get().LastActivityAt; !got.Equal(past) {
		t.Fatalf("LastActivityAt after SetSession = %v, want %v", got, past)
	}

	// Settling a turn updates LastActivityAt to a recent timestamp.
	beforeTurn := time.Now()
	st.ApplyEvent(api.Event{
		Type: api.EventStatusChanged,
		Payload: api.StatusChangedEvent{
			SessionID: "sess-resumed",
			Status:    api.StatusThinking,
		},
	})
	st.ApplyEvent(api.Event{
		Type: api.EventCompleted,
		Payload: api.CompletedEvent{
			SessionID: "sess-resumed",
		},
	})

	settledAt := st.Session.Get().LastActivityAt
	if settledAt.Before(beforeTurn) {
		t.Fatalf("LastActivityAt after turn settled = %v, expected >= %v", settledAt, beforeTurn)
	}

	// Starting a new draft clears LastActivityAt and increments DraftGen.
	prevGen := st.Session.Get().DraftGen
	st.NewDraftSession("")

	afterClear := st.Session.Get()
	if !afterClear.LastActivityAt.IsZero() {
		t.Fatalf("expected zero LastActivityAt after NewDraftSession, got %v", afterClear.LastActivityAt)
	}

	if afterClear.DraftGen != prevGen+1 {
		t.Fatalf("DraftGen = %d, want %d", afterClear.DraftGen, prevGen+1)
	}
}

func TestFailedPreSessionSendDoesNotArmLastActivityAt(t *testing.T) {
	st := testStore(t)

	// Send with no active client/session freezes the transcript and cancels the
	// pending user message; this must not record a settled turn or arm idle nudges.
	st.Send("hello before session exists")

	if !st.Transcript.Get().Frozen {
		t.Fatal("expected transcript to be frozen after Send")
	}

	if got := st.Session.Get(); got.Session != nil || !got.LastActivityAt.IsZero() {
		t.Fatalf(
			"expected nil Session and zero LastActivityAt after failed Send, got session=%v lastActivity=%v",
			got.Session,
			got.LastActivityAt,
		)
	}

	// Even a direct turn completion event while no session exists must not arm LastActivityAt.
	st.ApplyEvent(api.Event{
		Type: api.EventStatusChanged,
		Payload: api.StatusChangedEvent{
			SessionID: "orphan",
			Status:    api.StatusThinking,
		},
	})
	st.ApplyEvent(api.Event{
		Type: api.EventCompleted,
		Payload: api.CompletedEvent{
			SessionID: "orphan",
		},
	})

	if got := st.Session.Get().LastActivityAt; !got.IsZero() {
		t.Fatalf("expected zero LastActivityAt when Session is nil, got %v", got)
	}
}
