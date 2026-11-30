package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
)

func TestNewRegistryRequiresStore(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected NewRegistry(nil) to panic")
		}
	}()

	_ = NewRegistry(nil)
}

func TestRegistryBuiltinsAndLookup(t *testing.T) {
	st := testStore(t)

	r := NewRegistry(st)

	cmds := []string{
		"help",
		"mode",
		"model",
		"agent",
		"effort",
		"budget",
		"thinking",
		"theme",
		"new",
		"clear",
		"fork",
		"sessions",
		"changes",
		"revert",
		"exit",
		"permissions",
		"tasks",
		"daemon",
		"compact",
		"context",
		"workspace",
	}
	for _, name := range cmds {
		cmd, ok := r.Lookup(name)
		if !ok {
			t.Fatalf("expected command /%s to be registered", name)
		}

		if cmd.Name != name {
			t.Errorf("expected cmd.Name=%q, got %q", name, cmd.Name)
		}
	}

	// Test aliases
	aliases := map[string]string{
		"h":       "help",
		"?":       "help",
		"session": "sessions",
		"ls":      "sessions",
		"quit":    "exit",
		"q":       "exit",
		"perm":    "permissions",
		"perms":   "permissions",
		"ws":      "workspace",
	}
	for alias, expectedName := range aliases {
		cmd, ok := r.Lookup(alias)
		if !ok {
			t.Errorf("expected alias /%s to be registered", alias)
			continue
		}

		if cmd.Name != expectedName {
			t.Errorf("alias %q resolved to %q, expected %q", alias, cmd.Name, expectedName)
		}
	}
}

func TestCommandExecute(t *testing.T) {
	t.Run("exit", func(t *testing.T) {
		st := testStore(t)
		r := NewRegistry(st)

		if err := r.Execute("/exit"); err != nil {
			t.Fatalf("Execute /exit: %v", err)
		}

		if !st.App.Get().ExitRequested {
			t.Errorf("expected ExitRequested=true")
		}
	})

	t.Run("mode with arg", func(t *testing.T) {
		st := testStore(t)
		r := NewRegistry(st)

		if err := r.Execute("/mode auto"); err != nil {
			t.Fatalf("Execute /mode auto: %v", err)
		}

		if st.Session.Get().Config.Mode != api.ModeAuto {
			t.Errorf("expected mode to be auto, got %q", st.Session.Get().Config.Mode)
		}

		// Invalid mode returns error
		if err := r.Execute("/mode invalid_mode"); err == nil {
			t.Errorf("expected error for invalid mode")
		}
	})

	t.Run("plan without prompt switches mode", func(t *testing.T) {
		st := testStore(t)
		r := NewRegistry(st)

		if err := r.Execute("/plan"); err != nil {
			t.Fatalf("Execute /plan: %v", err)
		}

		if st.Session.Get().Config.Mode != api.ModePlan {
			t.Errorf("expected mode to be plan, got %q", st.Session.Get().Config.Mode)
		}
	})

	t.Run("plan with prompt switches mode and sends", func(t *testing.T) {
		st := testStore(t)
		r := NewRegistry(st)

		if err := r.Execute("/plan design auth middleware"); err != nil {
			t.Fatalf("Execute /plan <prompt>: %v", err)
		}

		if st.Session.Get().Config.Mode != api.ModePlan {
			t.Errorf("expected mode to be plan, got %q", st.Session.Get().Config.Mode)
		}

		items := st.Transcript.Get().Items
		if len(items) == 0 {
			t.Fatalf("expected pending user prompt in transcript after /plan <prompt>")
		}
	})

	t.Run("help enqueues slot", func(t *testing.T) {
		st := testStore(t)
		r := NewRegistry(st)

		if err := r.Execute("/help"); err != nil {
			t.Fatalf("Execute /help: %v", err)
		}

		if st.Slot.Get().Active == nil {
			t.Fatalf("expected slot to be enqueued for /help")
		}
	})

	t.Run("permissions", func(t *testing.T) {
		st := testStore(t)
		r := NewRegistry(st)

		if err := r.Execute("/permissions"); err != nil {
			t.Fatalf("Execute /permissions without client: %v", err)
		}

		if st.Slot.Get().Active != nil {
			t.Errorf("expected no active slot when client is nil")
		}

		cli, _ := client.New("/tmp/dummy.sock")
		st.SetClient(cli)

		if err := r.Execute("/permissions"); err != nil {
			t.Fatalf("Execute /permissions: %v", err)
		}

		if st.Slot.Get().Active == nil || st.Slot.Get().Active.Kind != state.SlotKindPicker {
			t.Fatalf("expected SlotKindPicker active slot after /permissions, got %+v", st.Slot.Get().Active)
		}
		st.Slot.Reset()

		if err := r.Execute("/perm"); err != nil {
			t.Fatalf("Execute /perm: %v", err)
		}

		if st.Slot.Get().Active == nil || st.Slot.Get().Active.Kind != state.SlotKindPicker {
			t.Fatalf("expected SlotKindPicker active slot after /perm, got %+v", st.Slot.Get().Active)
		}
		st.Slot.Reset()

		if err := r.Execute("/perms"); err != nil {
			t.Fatalf("Execute /perms: %v", err)
		}

		if st.Slot.Get().Active == nil || st.Slot.Get().Active.Kind != state.SlotKindPicker {
			t.Fatalf("expected SlotKindPicker active slot after /perms, got %+v", st.Slot.Get().Active)
		}
	})

	t.Run("new session", func(t *testing.T) {
		st := testStore(t)
		r := NewRegistry(st)

		state.SetHeaderMeta(st.App, "v1.0.0", "/ws")
		st.Session.Update(kites.Bind((*state.SessionState).SetModelInfo, state.ModelInfo{
			Label:    "test-model-1",
			Thinking: "auto",
		}))

		epoch0 := st.Transcript.Get().Epoch

		// 1. /new on clean transcript with same model should NOT increment epoch
		if err := r.Execute("/new test-model-1"); err != nil {
			t.Fatalf("Execute /new: %v", err)
		}

		if st.Transcript.Get().Epoch != epoch0 {
			t.Errorf(
				"expected epoch to remain %d on clean transcript with same model, got %d",
				epoch0,
				st.Transcript.Get().Epoch,
			)
		}

		if st.Session.Get().Config.Model != "test-model-1" {
			t.Errorf("expected model test-model-1, got %q", st.Session.Get().Config.Model)
		}

		// 2. /new on draft transcript clears items without incrementing epoch
		st.AppendNotice("dirty notice")

		if err := r.Execute("/new test-model-1"); err != nil {
			t.Fatalf("Execute /new on draft transcript: %v", err)
		}

		if st.Transcript.Get().Epoch != epoch0 {
			t.Errorf("expected epoch to remain %d on draft transcript, got %d", epoch0, st.Transcript.Get().Epoch)
		}

		if st.Transcript.Get().Items != nil {
			t.Errorf("expected nil items after /new in draft, got %v", st.Transcript.Get().Items)
		}

		// 3. /new on frozen transcript increments epoch and transitions to draft
		st.FreezeTranscript()
		st.AppendNotice("frozen notice")
		epochFrozenBefore := st.Transcript.Get().Epoch

		if err := r.Execute("/new test-model-1"); err != nil {
			t.Fatalf("Execute /new on frozen transcript: %v", err)
		}

		if st.Transcript.Get().Epoch != epochFrozenBefore+1 {
			t.Errorf(
				"expected epoch to increment on frozen transcript, was %d now %d",
				epochFrozenBefore,
				st.Transcript.Get().Epoch,
			)
		}

		if st.Transcript.Get().Frozen {
			t.Errorf("expected Frozen=false after /new")
		}

		if st.Transcript.Get().Items != nil {
			t.Errorf("expected nil items after /new, got %v", st.Transcript.Get().Items)
		}

		// 4. /new with different model updates live header without incrementing epoch
		epoch1 := st.Transcript.Get().Epoch

		if err := r.Execute("/new diff-model"); err != nil {
			t.Fatalf("Execute /new diff-model: %v", err)
		}

		if st.Transcript.Get().Epoch != epoch1 {
			t.Errorf("expected epoch to remain %d on clean transcript, got %d", epoch1, st.Transcript.Get().Epoch)
		}

		if st.Session.Get().Config.Model != "diff-model" {
			t.Errorf("expected model diff-model, got %q", st.Session.Get().Config.Model)
		}

		if st.CurrentHeaderData().Model != "default" {
			t.Errorf("expected unresolved model to remain default, got %q", st.CurrentHeaderData().Model)
		}
	})

	t.Run("tasks command", func(t *testing.T) {
		st := testStore(t)
		r := NewRegistry(st)

		// Always enqueues slot
		if err := r.Execute("/tasks"); err != nil {
			t.Fatalf("Execute /tasks: %v", err)
		}

		if slot := st.Slot.Get().Active; slot == nil || slot.Kind != state.SlotKindPicker {
			t.Fatalf("expected SlotKindPicker slot active, got %+v", slot)
		}
	})
}

func TestNewClearsSessionTodos(t *testing.T) {
	st := testStore(t)

	st.SetSession(&api.Session{ID: "old-session"})
	st.SetMode(api.ModePlan)
	st.SeedTodos([]api.TodoItem{{Content: "Old task", ActiveText: "Working", Status: "in_progress"}})
	st.ApplyEvent(
		api.Event{
			Type:    api.EventStatusChanged,
			Payload: api.StatusChangedEvent{SessionID: "old-session", Status: api.StatusThinking},
		},
	)

	if st.FlushStreamSnapshot().Todos == nil {
		t.Fatal("expected existing checklist")
	}

	if err := NewRegistry(st).Execute("/new"); err != nil {
		t.Fatal(err)
	}

	if stream := st.FlushStreamSnapshot(); stream.Todos != nil || stream.Streaming || stream.Messages != nil ||
		stream.Queue != nil {
		t.Fatalf("previous session stream remained after /new: %+v", stream)
	}

	if session := st.Session.Get(); session.Session != nil || session.Config.Mode != api.ModePlan {
		t.Fatalf("expected draft session retaining mode: %+v", session)
	}
	st.ApplyEvent(
		api.Event{Type: api.EventStatusChanged, Payload: api.StatusChangedEvent{Status: api.StatusThinking}},
	)

	if st.FlushStreamSnapshot().Todos != nil {
		t.Fatal("previous checklist returned after a new event")
	}
}

func TestSources(t *testing.T) {
	st := testStore(t)

	r := NewRegistry(st)

	sources := r.Sources()
	if len(sources) == 0 {
		t.Fatalf("expected sources to be non-empty")
	}
	// First source should be root "/"
	if sources[0].Trigger != "/" {
		t.Errorf("expected first source trigger '/', got %q", sources[0].Trigger)
	}

	// Should have sub-sources for mode, model, agent, effort, theme
	foundMode := false

	for _, s := range sources {
		if s.Trigger == "/mode " {
			foundMode = true
			break
		}
	}

	if !foundMode {
		t.Errorf("expected /mode sub-source")
	}
}

func TestSkillAutocompleteOrderingAndCompletion(t *testing.T) {
	st := testStore(t)

	r := NewRegistry(st)

	baseline, err := r.Sources()[0].Complete(context.Background(), autocomplete.Request{})
	if err != nil {
		t.Fatal(err)
	}

	for i, cmd := range r.List() {
		if baseline[i].Value != cmd.Name {
			t.Fatalf("command-only ordering changed at %d: got %q, want %q", i, baseline[i].Value, cmd.Name)
		}
	}

	r.RegisterWorkspace([]api.Command{{Name: "review"}}, []api.Skill{
		{Name: "tasksmith-customizations", Namespace: "system"},
		{Name: "deploy", Arguments: []api.Argument{{Name: "env", Required: true}}},
	})

	engine := autocomplete.New()
	for _, source := range r.Sources() {
		if err := engine.Register(source); err != nil {
			t.Fatal(err)
		}
	}
	complete := func(input string) autocomplete.Result {
		t.Helper()

		result, err := engine.Complete(context.Background(), input, len(input))
		if err != nil {
			t.Fatal(err)
		}

		return result
	}

	result := complete("/")
	if len(result.Candidates) != len(r.List()) {
		t.Fatalf("got %d candidates for %d registered commands", len(result.Candidates), len(r.List()))
	}

	for i, want := range []string{baseline[0].Value, "tasksmith-customizations", baseline[1].Value, "deploy"} {
		if result.Candidates[i].Value != want {
			t.Errorf("candidate %d = %q, want %q", i, result.Candidates[i].Value, want)
		}
	}

	seen := make(map[string]int)
	for _, candidate := range result.Candidates {
		seen[candidate.Value]++
	}

	for _, cmd := range r.List() {
		if seen[cmd.Name] != 1 {
			t.Errorf("candidate %q appears %d times", cmd.Name, seen[cmd.Name])
		}
	}

	result = complete("/tasksmith")
	if len(result.Candidates) != 1 || result.Candidates[0].Value != "tasksmith-customizations" {
		t.Fatalf("unexpected filtered candidates: %+v", result.Candidates)
	}

	if text, _, err := result.Apply(0); err != nil || text != "/tasksmith-customizations" {
		t.Fatalf("applying built-in skill: text=%q err=%v", text, err)
	}

	result = complete("/deploy")
	if len(result.Candidates) != 1 {
		t.Fatalf("unexpected deploy candidates: %+v", result.Candidates)
	}

	if text, _, err := result.Apply(0); err != nil || text != "/deploy " {
		t.Fatalf("applying skill with arguments: text=%q err=%v", text, err)
	}

	result = complete("/deploy ")
	if len(result.Candidates) != 1 || result.Candidates[0].Value != "env" {
		t.Fatalf("unexpected skill argument candidates: %+v", result.Candidates)
	}
}

func TestCompactAndContextCommands(t *testing.T) {
	t.Run("compact in draft mode", func(t *testing.T) {
		st := testStore(t)
		r := NewRegistry(st)

		if err := r.Execute("/compact some focus area"); err != nil {
			t.Fatalf("Execute /compact: %v", err)
		}

		tr := st.Transcript.Get()
		if len(tr.Items) == 0 {
			t.Fatalf("expected transcript item for /compact in draft mode")
		}

		last := tr.Items[len(tr.Items)-1]
		if last.Kind != state.TranscriptKindNotice {
			t.Errorf("expected Notice transcript item, got %v", last.Kind)
		}

		if d, ok := last.Data.(state.NoticeData); !ok || d.Text != "Nothing to compact" {
			t.Errorf("expected 'Nothing to compact' notice, got %+v", last.Data)
		}
	})

	t.Run("context command", func(t *testing.T) {
		st := testStore(t)
		r := NewRegistry(st)

		if err := r.Execute("/context"); err != nil {
			t.Fatalf("Execute /context: %v", err)
		}

		tr := st.Transcript.Get()
		if len(tr.Items) == 0 {
			t.Fatalf("expected transcript item for /context")
		}

		last := tr.Items[len(tr.Items)-1]
		if last.Kind != state.TranscriptKindContextUsage {
			t.Fatalf("expected TranscriptKindContextUsage, got %v", last.Kind)
		}

		d, ok := last.Data.(state.ContextUsageData)
		if !ok {
			t.Fatalf("expected ContextUsageData, got %T", last.Data)
		}

		if d.ModelName == "" {
			t.Errorf("expected non-empty ModelName")
		}
	})
}

func TestWorkspaceCommandsAndSkillsAutocomplete(t *testing.T) {
	st := testStore(t)

	r := NewRegistry(st)
	r.RegisterWorkspace([]api.Command{{Name: "sessions"}}, []api.Skill{{Name: "ls"}})

	for _, name := range []string{"sessions", "ls"} {
		cmd, ok := r.Lookup(name)
		if !ok || cmd.Name != "sessions" || cmd.Handler == nil {
			t.Fatalf("overwritten builtin %s", name)
		}
	}

	cmds := []api.Command{
		{
			Name:        "review",
			Description: "Review a pull request",
			Arguments: []api.Argument{
				{Name: "pr_number", Required: true},
				{Name: "branch", Default: "main"},
			},
		},
		{
			Name:        "git/review",
			Description: "Plugin git review command",
			Arguments: []api.Argument{
				{Name: "target", Required: true},
			},
		},
	}
	skills := []api.Skill{
		{
			Name:        "deploy",
			Description: "Deploy application",
			Arguments: []api.Argument{
				{Name: "env", Required: true},
			},
		},
	}

	r.RegisterWorkspace(cmds, skills)

	// 1. Verify Lookups
	if _, ok := r.Lookup("review"); !ok {
		t.Fatal("expected /review command to be registered")
	}

	if _, ok := r.Lookup("/review"); !ok {
		t.Fatal("expected /review with slash prefix to resolve")
	}

	if _, ok := r.Lookup("git/review"); !ok {
		t.Fatal("expected /git/review plugin command to be registered")
	}

	if _, ok := r.Lookup("deploy"); !ok {
		t.Fatal("expected /deploy skill to be registered")
	}

	for _, line := range []string{"/review", "/git/review prod", "/deploy production"} {
		if !errors.Is(r.Execute(line), ErrUnknownCommand) {
			t.Fatalf("%q not forwarded", line)
		}
	}

	// 7. Verify Autocomplete Sources
	sources := r.Sources()
	if len(sources) == 0 {
		t.Fatal("expected autocomplete sources")
	}
	// Verify candidates contains review, git/review, deploy
	mainCandidates, err := sources[0].Complete(context.Background(), autocomplete.Request{})
	if err != nil {
		t.Fatalf("complete sources: %v", err)
	}
	var foundReview, foundPluginReview, foundDeploy bool

	for _, c := range mainCandidates {
		switch c.Value {
		case "review":
			foundReview = true
		case "git/review":
			foundPluginReview = true
		case "deploy":
			foundDeploy = true
		}
	}

	if !foundReview || !foundPluginReview || !foundDeploy {
		t.Errorf("missing candidates: review=%v, git/review=%v, deploy=%v", foundReview, foundPluginReview, foundDeploy)
	}
}

func TestAgentTriggerDisplayAndRestriction(t *testing.T) {
	st := testStore(t)

	// 1. The trigger badge and agent description surface trigger info in the
	// picker and autocomplete (both AgentPicker and completeAgents use these
	// helpers to build their descriptions).
	if got := triggerBadge(nil); got != "triggers: all" {
		t.Errorf("triggerBadge(nil) = %q, want %q", got, "triggers: all")
	}

	if got := triggerBadge([]string{"agent"}); got != "triggers: agent" {
		t.Errorf("triggerBadge([agent]) = %q, want %q", got, "triggers: agent")
	}

	if got := agentDescription(
		api.Agent{Name: "main", Description: "Default coding persona"},
	); got != "Default coding persona [triggers: all]" {
		t.Errorf("agentDescription (unrestricted) = %q", got)
	}

	if got := agentDescription(
		api.Agent{Name: "explore", Description: "Fast read-only explorer", Triggers: []string{"agent"}},
	); got != "Fast read-only explorer [triggers: agent]" {
		t.Errorf("agentDescription (restricted) = %q", got)
	}

	if got := agentDescription(api.Agent{Name: "x", Triggers: []string{"agent"}}); got != "[triggers: agent]" {
		t.Errorf("agentDescription without description = %q", got)
	}

	// 2. /agent <restricted> is rejected when the agent excludes the human trigger.
	st.ResetSession()
	st.App.Update((*state.AppState).ResetApp)

	st.Workspace.Update(kites.Bind((*state.WorkspaceState).SetAgents, []api.Agent{
		{Name: "main", Description: "Default coding persona"},
		{Name: "explore", Description: "Fast read-only explorer", Triggers: []string{"agent"}},
	}))

	r := NewRegistry(st)
	if err := r.Execute(
		"/agent explore",
	); err == nil ||
		!strings.Contains(err.Error(), "cannot be triggered by human") {
		t.Fatalf("expected /agent explore to be rejected, got: %v", err)
	}

	// A human-triggerable agent is accepted and set on the draft session.
	if err := r.Execute("/agent main"); err != nil {
		t.Fatalf("expected /agent main to succeed, got: %v", err)
	}

	if st.Session.Get().Config.Agent != "main" {
		t.Errorf("expected agent main to be set, got %q", st.Session.Get().Config.Agent)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func listingBrowser[T any](
	t *testing.T,
	kind string,
	node kitex.Node,
	invalidate func(*wind.Client, *client.Client),
) (*controller.Controller, *testutils.App, func([]T)) {
	t.Helper()

	var body atomic.Value
	body.Store([]byte("[]"))
	rt := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/v1/workspace/"+kind {
			return nil, errors.New("unexpected listing: " + req.URL.Path)
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(body.Load().([]byte))),
		}, nil
	})

	st := browserStore(t, rt)

	var cache *wind.Client
	view := kitex.FC("ListingBrowser", func(kitex.NoProps) kitex.Node {
		cache = queries.UseCache()

		return node
	})
	app := testutils.NewApp(t, controller.Provider(st, view()), 100, 30)

	return st, app, func(items []T) {
		t.Helper()

		data, err := json.Marshal(items)
		if err != nil {
			t.Fatal(err)
		}
		body.Store(data)
		invalidate(cache, st.Client())
	}
}

func browserStore(t *testing.T, rt roundTripperFunc) *controller.Controller {
	t.Helper()

	c, err := client.New("test.sock", client.WithCWD(t.TempDir()), client.WithHTTPClient(&http.Client{Transport: rt}))
	if err != nil {
		t.Fatal(err)
	}

	st := controller.New()
	t.Cleanup(st.Close)
	st.SetClient(c)

	return st
}

func TestWorkspaceBrowserReload(t *testing.T) {
	for _, tc := range []struct {
		kind    string
		browser func(string) kitex.Node
	}{
		{"rules", RulesBrowser},
		{"tools", ToolsBrowser},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			var reloaded atomic.Bool
			st := browserStore(t, func(req *http.Request) (*http.Response, error) {
				body := "[]"

				switch req.URL.Path {
				case "/v1/workspace/reload":
					reloaded.Store(true)
				case "/v1/workspace":
					body = `{}`
				case "/v1/workspace/" + tc.kind:
					name := "original-" + req.URL.Query().Get("agent")

					body = `[{"name":"` + name + `","enabled":true}]`
					if reloaded.Load() {
						body = `[{"name":"new-one","enabled":true},{"name":"new-two","enabled":true}]`
					}
				}

				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			st.Workspace.Update(kites.Bind((*state.WorkspaceState).SetDefaultAgent, "main"))

			app := testutils.NewApp(t, controller.Provider(st, tc.browser(tc.kind)), 110, 30)
			if tc.kind == "tools" {
				app.WaitFor(func(out string) bool { return strings.Contains(out, "original-main") })
				st.Session.Update(kites.Bind((*state.SessionState).SetAgent, "reviewer"))
				app.WaitFor(func(out string) bool { return strings.Contains(out, "original-reviewer") })
			} else {
				app.WaitFor(func(out string) bool { return strings.Contains(out, "original-") })
			}

			app.Type("r")
			want := "Workspace reloaded via registry.Reload (2 " + tc.kind + " available)."
			app.WaitFor(func(out string) bool {
				return strings.Contains(out, want) && strings.Contains(out, "new-two")
			})
		})
	}
}

func TestWorkspaceBrowserReopenAfterError(t *testing.T) {
	for _, tc := range []struct {
		kind    string
		browser func(string) kitex.Node
	}{
		{"rules", RulesBrowser},
		{"tools", ToolsBrowser},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			var fail atomic.Bool
			fail.Store(true)

			st := browserStore(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/v1/workspace/"+tc.kind {
					return nil, errors.New("unexpected path: " + req.URL.Path)
				}

				if fail.Load() {
					return nil, errors.New("temporary listing failure")
				}

				body := `[{"name":"recovered-item","enabled":true}]`

				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			})

			var setOpen func(bool)
			host := kitex.FC("ReopenHost", func(kitex.NoProps) kitex.Node {
				open, updateOpen := kitex.UseState(true)
				setOpen = updateOpen

				if !open() {
					return kitex.Text("closed")
				}

				return tc.browser(tc.kind)
			})

			app := testutils.NewApp(t, controller.Provider(st, host()), 110, 30)
			app.WaitFor(func(string) bool {
				items := st.Transcript.Get().Items
				return len(items) == 1
			})

			setOpen(false)
			app.WaitFor(func(out string) bool { return strings.Contains(out, "closed") })

			fail.Store(false)
			setOpen(true)
			app.WaitFor(func(out string) bool { return strings.Contains(out, "recovered-item") })

			items := st.Transcript.Get().Items
			if len(items) != 1 {
				t.Fatalf("expected 1 logged error after reopen recovery, got %v", items)
			}
		})
	}
}

func TestRuleAndFileAutocomplete(t *testing.T) {
	st := testStore(t)

	var lastFileQuery string
	mockHC := &http.Client{
		Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			if strings.HasPrefix(req.URL.Path, "/v1/workspace/rules") {
				rules := []api.Rule{
					{Name: "commit-hygiene", Description: "Strict commit rules"},
				}
				data, _ := json.Marshal(rules)

				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(data)),
					Header:     make(http.Header),
				}, nil
			}

			if strings.HasPrefix(req.URL.Path, "/v1/skills") {
				skills := []api.Skill{
					{Name: "release-runbook", Description: "Step-by-step release procedure"},
				}
				data, _ := json.Marshal(skills)

				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(data)),
					Header:     make(http.Header),
				}, nil
			}

			if strings.HasPrefix(req.URL.Path, "/v1/workspace/files") {
				lastFileQuery = req.URL.Query().Get("q")
				files := []api.WorkspaceFile{
					{
						Path:      "internal/cli/app.go",
						ShortPath: "cli/app.go",
						Name:      "app.go",
						Dir:       "internal/cli",
						IsDir:     false,
						Recent:    true,
						Allowed:   true,
					},
					{
						Path:      "internal/daemon/",
						ShortPath: "daemon/",
						Name:      "daemon",
						Dir:       "internal",
						IsDir:     true,
						Recent:    false,
						Allowed:   true,
					},
					{
						Path:      "secret.key",
						ShortPath: "secret.key",
						Name:      "secret.key",
						Dir:       "",
						IsDir:     false,
						Recent:    false,
						Allowed:   false,
					},
				}
				data, _ := json.Marshal(files)

				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(data)),
					Header:     make(http.Header),
				}, nil
			}

			return &http.Response{
				StatusCode: http.StatusNotFound,
				Body:       io.NopCloser(strings.NewReader("not found")),
				Header:     make(http.Header),
			}, nil
		}),
	}

	testClient, err := client.New("/tmp/test.sock", client.WithHTTPClient(mockHC), client.WithCWD("/test/ws"))
	if err != nil {
		t.Fatalf("New client: %v", err)
	}
	st.SetClient(testClient)

	r := NewRegistry(st)

	engine := autocomplete.New()
	for _, source := range r.Sources() {
		if err := engine.Register(source); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Test @rule: autocomplete
	input := "@rule:commit"

	res, err := engine.Complete(context.Background(), input, len(input))
	if err != nil {
		t.Fatalf("Complete @rule: error: %v", err)
	}

	if res.Source != "rules" {
		t.Fatalf("expected source rules, got %q", res.Source)
	}

	if len(res.Candidates) != 1 {
		t.Fatalf("expected 1 candidate, got %d", len(res.Candidates))
	}

	if res.Candidates[0].InsertText != "commit-hygiene " {
		t.Errorf("expected InsertText %q, got %q", "commit-hygiene ", res.Candidates[0].InsertText)
	}

	finalText, _, err := res.Apply(0)
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}

	if finalText != "@rule:commit-hygiene " {
		t.Errorf("expected final text %q, got %q", "@rule:commit-hygiene ", finalText)
	}

	// 1b. Test @skill: autocomplete
	skillInput := "@skill:release"

	skillRes, err := engine.Complete(context.Background(), skillInput, len(skillInput))
	if err != nil {
		t.Fatalf("Complete @skill: error: %v", err)
	}

	if skillRes.Source != "skills" {
		t.Fatalf("expected source skills, got %q", skillRes.Source)
	}

	if len(skillRes.Candidates) != 1 || skillRes.Candidates[0].InsertText != "release-runbook " {
		t.Fatalf("unexpected @skill: candidates: %+v", skillRes.Candidates)
	}

	skillFinalText, _, err := skillRes.Apply(0)
	if err != nil {
		t.Fatalf("Apply @skill: error: %v", err)
	}

	if skillFinalText != "@skill:release-runbook " {
		t.Errorf("expected final skill text %q, got %q", "@skill:release-runbook ", skillFinalText)
	}

	// 2. Test @ file autocomplete
	fileInput := "@app"

	fileRes, err := engine.Complete(context.Background(), fileInput, len(fileInput))
	if err != nil {
		t.Fatalf("Complete @app error: %v", err)
	}

	if fileRes.Source != "files" {
		t.Fatalf("expected source files, got %q", fileRes.Source)
	}

	if len(fileRes.Candidates) != 3 {
		t.Fatalf("expected 3 candidates, got %d", len(fileRes.Candidates))
	}
	// Check first candidate (app.go)
	if fileRes.Candidates[0].InsertText != "cli/app.go " {
		t.Errorf("expected InsertText %q, got %q", "cli/app.go ", fileRes.Candidates[0].InsertText)
	}

	if !strings.Contains(fileRes.Candidates[0].Description, "recent") {
		t.Errorf("expected recent in description, got %q", fileRes.Candidates[0].Description)
	}
	// Check directory candidate
	if fileRes.Candidates[1].InsertText != "daemon/ " {
		t.Errorf("expected directory InsertText %q, got %q", "daemon/ ", fileRes.Candidates[1].InsertText)
	}
	// Check prohibited candidate
	if !strings.Contains(fileRes.Candidates[2].Label, "[Prohibited]") {
		t.Errorf("expected [Prohibited] label, got %q", fileRes.Candidates[2].Label)
	}

	// Apply first candidate
	fileFinalText, _, err := fileRes.Apply(0)
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}

	if fileFinalText != "@cli/app.go " {
		t.Errorf("expected final file text %q, got %q", "@cli/app.go ", fileFinalText)
	}

	// 3. Editing an already-inserted @file:... token strips the "file:" prefix when querying
	editInput := "@file:internal/cli/ap"

	editRes, err := engine.Complete(context.Background(), editInput, len(editInput))
	if err != nil {
		t.Fatalf("Complete @file: error: %v", err)
	}

	if lastFileQuery != "internal/cli/ap" {
		t.Errorf("expected query %q, got %q", "internal/cli/ap", lastFileQuery)
	}

	editedText, _, err := editRes.Apply(0)
	if err != nil {
		t.Fatalf("Apply edited error: %v", err)
	}

	if editedText != "@cli/app.go " {
		t.Errorf("expected edited text %q, got %q", "@cli/app.go ", editedText)
	}

	// 4. Render CompletionViews["files"] via testutils.Render
	views := CompletionViews(api.ModeDefault)

	fileView, ok := views["files"]
	if !ok {
		t.Fatalf("expected files view in CompletionViews")
	}

	rendered := testutils.Render(t, controller.Provider(st, fileView(fileRes, 0)), 100, 20)
	for _, want := range []string{"app.go", "internal/cli · recent", "daemon/", "secret.key [Prohibited]"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("expected rendered file completion view to contain %q, got:\n%s", want, rendered)
		}
	}
}

func TestSessionBrowserRenderAndForkKeybinding(t *testing.T) {
	uiStore := testStore(t)

	var forkedID atomic.Value
	mockHC := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && req.URL.Path == "/v1/events" {
				<-req.Context().Done()
				return nil, req.Context().Err()
			}

			switch {
			case req.Method == http.MethodGet && req.URL.Path == "/v1/sessions":
				data, _ := json.Marshal([]api.Session{
					{
						ID:        "sess-1",
						Title:     "Primary thread",
						Config:    api.SessionConfig{Model: "anthropic/claude-sonnet-4-5"},
						UpdatedAt: time.Now().UTC(),
					},
				})

				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(data)),
					Header:     http.Header{"Content-Type": []string{"application/json"}},
				}, nil
			case req.Method == http.MethodPost && req.URL.Path == "/v1/sessions/sess-1/fork":
				forkedID.Store("sess-1")
				data, _ := json.Marshal(api.Session{
					ID:         "sess-fork",
					Title:      "Primary thread (fork)",
					ForkedFrom: "sess-1",
					Status:     api.StatusIdle,
					Config:     api.SessionConfig{Mode: api.ModeDefault},
				})

				return &http.Response{
					StatusCode: http.StatusCreated,
					Body:       io.NopCloser(bytes.NewReader(data)),
					Header:     http.Header{"Content-Type": []string{"application/json"}},
				}, nil
			case req.Method == http.MethodGet && req.URL.Path == "/v1/sessions/sess-fork":
				data, _ := json.Marshal(api.Session{
					ID:         "sess-fork",
					Title:      "Primary thread (fork)",
					ForkedFrom: "sess-1",
					Status:     api.StatusIdle,
					Config:     api.SessionConfig{Mode: api.ModeDefault},
				})

				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(data)),
					Header:     http.Header{"Content-Type": []string{"application/json"}},
				}, nil
			case req.Method == http.MethodGet && req.URL.Path == "/v1/sessions/sess-fork/timeline":
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("[]")),
					Header:     http.Header{"Content-Type": []string{"application/json"}},
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("{}")),
					Header:     http.Header{"Content-Type": []string{"application/json"}},
				}, nil
			}
		}),
	}

	testClient, err := client.New("/tmp/test-sessions.sock", client.WithHTTPClient(mockHC), client.WithCWD("/test/ws"))
	if err != nil {
		t.Fatalf("New client: %v", err)
	}
	uiStore.SetClient(testClient)
	uiStore.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		ID:   "slot-sessions",
		Kind: state.SlotKindPicker,
		Data: SessionBrowser,
	}))

	view := kitex.FC("SessionBrowserTestApp", func(_ kitex.NoProps) kitex.Node {
		return SessionBrowser("slot-sessions")
	})
	app := testutils.StartApp(t,
		controller.Provider(uiStore, wind.Provider(wind.ProviderProps{Client: wind.NewClient()}, view())),
		100, 20,
	)
	t.Cleanup(app.Stop)

	screen := app.WaitFor(func(s string) bool { return strings.Contains(s, "Primary thread") })
	for _, want := range []string{"Sessions", "Primary thread", "f2", "Rename", "f3", "Fork", "f4", "Delete"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("expected SessionBrowser to contain %q, got:\n%s", want, screen)
		}
	}

	app.Press(key.Key{Code: key.KeyF3})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := uiStore.Session.Get(); st.Session != nil && st.Session.ID == "sess-fork" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	if uiStore.Slot.Get().Active != nil {
		t.Fatalf("expected slot to close after F3 fork, got %+v", uiStore.Slot.Get().Active)
	}

	if got, _ := forkedID.Load().(string); got != "sess-1" {
		t.Fatalf("expected F3 to fork sess-1, got %q", got)
	}

	if st := uiStore.Session.Get(); st.Session == nil || st.Session.ID != "sess-fork" {
		t.Fatalf("expected active session to switch to sess-fork, got %+v", st.Session)
	}
}

func testStore(t testing.TB) *controller.Controller {
	t.Helper()
	st := controller.New()
	t.Cleanup(st.Close)

	return st
}
