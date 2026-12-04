package controller_test

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/masterkeysrd/kite/extras/kites"
	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testStore(t *testing.T) *controller.Controller {
	t.Helper()

	st := controller.New()
	t.Cleanup(st.Close)

	return st
}

func TestStoreIsolation(t *testing.T) {
	t.Parallel()

	instances := map[string]*controller.Controller{
		"left":  controller.New(),
		"right": controller.New(),
	}

	var mutations sync.WaitGroup

	for name, s := range instances {
		t.Cleanup(s.Close)
		mutations.Go(func() {
			s.App.Update(kites.Bind((*state.AppState).SetHint, name))
			s.SetSession(&api.Session{ID: name})
			s.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, api.Session{ID: name + "-child"}))
			s.StartOnboarding(name, api.WorkspaceStatus{}, false)
			s.Workspace.Update(kites.Bind((*state.WorkspaceState).SetDefaultAgent, name))
			s.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{Data: name}))
			s.AppendNotice(name)
			s.SeedQueue([]api.QueueItem{{ID: name}})

			if _, err := s.StageClipboardMedia(name, []byte(name), "image/png", name); err != nil {
				t.Errorf("%s: staging clipboard data: %v", name, err)
			}
		})
	}
	mutations.Wait()

	for name, s := range instances {
		if s.App.Get().Hint != name || s.Session.Get().Session.ID != name {
			t.Errorf("%s: hint %q, session %q", name, s.App.Get().Hint, s.Session.Get().Session.ID)
		}

		if subs := s.Session.Get().Subagents; len(subs) != 1 || subs[0].ID != name+"-child" {
			t.Errorf("%s: subagents %v", name, subs)
		}

		o := s.App.Get().Onboarding
		if o == nil || o.Workspace != name || s.Workspace.Get().DefaultAgent != name {
			t.Errorf("%s: onboarding %+v, default agent %q", name, o, s.Workspace.Get().DefaultAgent)
		}

		slot := s.Slot.Get()
		if slot.Active == nil ||
			slot.Active.ID != "slot-1" ||
			slot.Active.Data != name ||
			len(slot.Queue) != 1 {
			t.Errorf("%s: unexpected slot %+v", name, slot)
		}

		items := s.Transcript.Get().Items
		if len(items) != 1 || items[0].Data != (state.NoticeData{Text: name}) {
			t.Errorf("%s: transcript %v", name, items)
		}

		if q := s.FlushStreamSnapshot().Queue; len(q) != 1 || q[0].ID != name {
			t.Errorf("%s: stream queue %v", name, q)
		}

		if n := s.StagedClipboardBytes(); n != len(name) {
			t.Errorf("%s: staged %d bytes, want %d", name, n, len(name))
		}
	}
}

func TestStoreProviderSelectors(t *testing.T) {
	t.Parallel()

	s := controller.New()
	t.Cleanup(s.Close)
	s.App.Update(kites.Bind((*state.AppState).SetHint, "instance-hint"))
	s.SetSession(&api.Session{ID: "instance-session"})
	s.SeedQueue([]api.QueueItem{{ID: "instance-queue"}})
	s.AppendNotice("instance-notice")

	StoreProbe := kx.FC("StoreProbe", func(_ kx.NoProps) kx.Node {
		hint := state.UseApp(func(state state.AppState) string { return state.Hint })
		sess := state.UseSession(func(state state.SessionState) *api.Session { return state.Session })
		queue := state.UseStream(func(state state.StreamState) []api.QueueItem {
			return state.Queue
		})
		items := state.UseTranscript(func(state state.TranscriptState) []state.TranscriptItem { return state.Items })

		if sess == nil || len(queue) == 0 || len(items) == 0 {
			return kx.Text("missing instance state")
		}

		notice, _ := items[0].Data.(state.NoticeData)
		parts := []string{hint, sess.ID, queue[0].ID, notice.Text}

		return kx.Text(strings.Join(parts, " "))
	})

	outer := controller.New()
	t.Cleanup(outer.Close)
	out := testutils.Render(t, controller.Provider(outer, controller.Provider(s, StoreProbe())), 100, 5)

	if out != "instance-hint instance-session instance-queue instance-notice" {
		t.Fatalf("unexpected provider output: %q", out)
	}
}

func TestStoreRequiresProvider(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		MissingStore := kx.FC("MissingStore", func(_ kx.NoProps) kx.Node {
			defer func() {
				if got := recover(); got != "controller.Use called outside controller.Provider" {
					t.Errorf("unexpected panic: %v", got)
				}
			}()
			controller.Use()

			return nil
		})
		testutils.Render(t, MissingStore(), 40, 5)
	})
	t.Run("nil", func(t *testing.T) {
		defer func() {
			if got := recover(); got != "controller.Provider requires a non-nil *controller.Controller" {
				t.Errorf("unexpected panic: %v", got)
			}
		}()
		controller.Provider(nil)
	})
}
