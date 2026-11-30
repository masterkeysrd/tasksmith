package store_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestStoreIsolation(t *testing.T) {
	t.Parallel()

	instances := map[string]*store.Store{
		"left":  store.New(),
		"right": store.New(),
	}

	var mutations sync.WaitGroup

	for name, s := range instances {
		t.Cleanup(s.Close)
		mutations.Go(func() {
			s.SetHint(name)
			s.SetSession(&api.Session{ID: name})
			s.UpsertSubagent(api.Session{ID: name + "-child"})
			s.StartOnboarding(name, api.WorkspaceStatus{}, false)
			s.SetDefaultAgent(name)
			s.EnqueueSlot(state.SlotItem{Data: name})
			s.AppendNotice(name)
			s.SeedQueue([]api.QueueItem{{ID: name}})

			if _, err := s.StageClipboardMedia(name, []byte(name), "image/png", name); err != nil {
				t.Errorf("%s: staging clipboard data: %v", name, err)
			}
		})
	}
	mutations.Wait()

	for name, s := range instances {
		if s.GetApp().Hint != name || s.GetSession().Session.ID != name {
			t.Errorf("%s: hint %q, session %q", name, s.GetApp().Hint, s.GetSession().Session.ID)
		}

		if subs := s.GetSubagents(); len(subs) != 1 || subs[0].ID != name+"-child" {
			t.Errorf("%s: subagents %v", name, subs)
		}

		o := s.GetApp().Onboarding
		if o == nil || o.Workspace != name || s.GetWorkspace().DefaultAgent != name {
			t.Errorf("%s: onboarding %+v, default agent %q", name, o, s.GetWorkspace().DefaultAgent)
		}

		slot := s.GetSlot()
		if slot.Active == nil ||
			slot.Active.ID != "slot-1" ||
			slot.Active.Data != name ||
			len(slot.Queue) != 1 {
			t.Errorf("%s: unexpected slot %+v", name, slot)
		}

		items := s.GetTranscript().Items
		if len(items) != 1 || items[0].Data != (state.NoticeData{Text: name}) {
			t.Errorf("%s: transcript %v", name, items)
		}

		if q := s.GetStream().Queue; len(q) != 1 || q[0].ID != name {
			t.Errorf("%s: stream queue %v", name, q)
		}

		if n := s.StagedClipboardBytes(); n != len(name) {
			t.Errorf("%s: staged %d bytes, want %d", name, n, len(name))
		}
	}
}

func TestStoreProviderSelectors(t *testing.T) {
	t.Parallel()

	s := store.New()
	t.Cleanup(s.Close)
	s.SetHint("instance-hint")
	s.SetSession(&api.Session{ID: "instance-session"})
	s.SeedQueue([]api.QueueItem{{ID: "instance-queue"}})
	s.AppendNotice("instance-notice")

	probe := kitex.FC("StoreProbe", func(_ kitex.NoProps) kitex.Node {
		hint := state.UseApp(func(state state.AppState) string { return state.Hint })
		sess := state.UseSession(func(state state.SessionState) *api.Session { return state.Session })
		queue := state.UseStream(func(state state.StreamState) []api.QueueItem {
			return state.Queue
		})
		items := state.UseTranscript(func(state state.TranscriptState) []state.TranscriptItem { return state.Items })

		if sess == nil || len(queue) == 0 || len(items) == 0 {
			return kitex.Text("missing instance state")
		}

		notice, _ := items[0].Data.(state.NoticeData)
		parts := []string{hint, sess.ID, queue[0].ID, notice.Text}

		return kitex.Text(strings.Join(parts, " "))
	})

	outer := store.New()
	t.Cleanup(outer.Close)
	out := testutils.Render(t, store.Provider(outer, store.Provider(s, probe())), 100, 5)

	if out != "instance-hint instance-session instance-queue instance-notice" {
		t.Fatalf("unexpected provider output: %q", out)
	}
}

func TestStoreRequiresProvider(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		probe := kitex.FC("MissingStore", func(_ kitex.NoProps) kitex.Node {
			defer func() {
				if got := recover(); got != "store.Use called outside store.Provider" {
					t.Errorf("unexpected panic: %v", got)
				}
			}()
			store.Use()

			return nil
		})
		testutils.Render(t, probe(), 40, 5)
	})
	t.Run("nil", func(t *testing.T) {
		defer func() {
			if got := recover(); got != "store.Provider requires a non-nil *store.Store" {
				t.Errorf("unexpected panic: %v", got)
			}
		}()
		store.Provider(nil)
	})
}
