package components_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/kite/wind"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
)

func completionEngine(t *testing.T, complete autocomplete.Completer) *autocomplete.Engine {
	t.Helper()

	engine := autocomplete.New()
	if err := engine.Register(autocomplete.Source{Name: "files", Trigger: "@", Complete: complete}); err != nil {
		t.Fatal(err)
	}

	return engine
}

func mountAutocomplete(
	t *testing.T,
	initial components.AutocompleteOptions,
) (*trail.Instance, func() components.AutocompleteState, func(components.AutocompleteOptions)) {
	t.Helper()
	var latest components.AutocompleteState
	var update func(components.AutocompleteOptions)
	CompletionTest := kx.FC("CompletionTest", func(_ kx.NoProps) kx.Node {
		opts, setOpts := kx.UseState(initial)
		update = setOpts
		latest = components.UseAutocomplete(opts())

		return components.Autocomplete.Props(components.AutocompleteProps{State: latest})
	})
	cache := wind.NewClient()
	cache.GcTime = time.Millisecond

	inst, err := trail.New(
		wind.Provider(wind.ProviderProps{Client: cache}, CompletionTest()),
		trail.WithBackend(headless.New(80, 24)),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(inst.Unmount)
	inst.Frame()

	return inst, func() components.AutocompleteState { return latest }, func(opts components.AutocompleteOptions) {
		update(opts)
	}
}

func awaitCompletion(t *testing.T, inst *trail.Instance, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		inst.Frame()

		if ready() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for autocomplete")
}

func TestUseAutocompleteSelectionAndDismissal(t *testing.T) {
	engine := completionEngine(t, autocomplete.Static(
		autocomplete.Candidate{Value: "alpha"},
		autocomplete.Candidate{Value: "alpine"},
	))
	opts := components.AutocompleteOptions{Engine: engine, Value: "@a", Cursor: 2}
	inst, latest, update := mountAutocomplete(t, opts)
	awaitCompletion(t, inst, func() bool { return latest().IsOpen && !latest().IsLoading })

	if !latest().Down() {
		t.Fatal("Down did not consume navigation")
	}
	inst.Frame()

	if latest().Selected != 1 {
		t.Fatalf("selection = %d, want 1", latest().Selected)
	}

	edit, err := latest().Accept()
	if err != nil || edit.Value != "@alpine" || edit.Cursor != len(edit.Value) {
		t.Fatalf("Accept = %+v, %v", edit, err)
	}
	opts.Value, opts.Cursor = edit.Value, edit.Cursor
	update(opts)
	inst.Frame()

	if latest().IsOpen {
		t.Fatal("accepted suggestions reopened")
	}

	opts.Value, opts.Cursor = "@al", 3
	update(opts)
	awaitCompletion(t, inst, func() bool { return latest().IsOpen && !latest().IsLoading })

	if latest().Selected != 0 {
		t.Errorf("new context retained selection %d", latest().Selected)
	}

	if !latest().Dismiss() {
		t.Fatal("Dismiss did not consume Escape")
	}
	inst.Frame()

	if latest().IsOpen || latest().Dismiss() {
		t.Fatal("dismissed suggestions reopened or consumed Escape again")
	}
	opts.Value, opts.Cursor = "text", 4
	update(opts)
	inst.Frame()
	opts.Value, opts.Cursor = "@al", 3
	update(opts)
	awaitCompletion(t, inst, func() bool { return latest().IsOpen && !latest().IsLoading })
	opts.Value, opts.Cursor = "@z", 2
	update(opts)
	awaitCompletion(t, inst, func() bool { return !latest().IsLoading })

	if latest().IsOpen || latest().Dismiss() {
		t.Fatal("no-match results consumed Escape")
	}
}

func TestUseAutocompleteCancelsOutdatedWork(t *testing.T) {
	started := make(chan context.Context, 1)
	release := make(chan struct{})
	engine := completionEngine(
		t,
		func(ctx context.Context, req autocomplete.Request) ([]autocomplete.Candidate, error) {
			if req.Query == "a" {
				started <- ctx
				<-release

				return []autocomplete.Candidate{{Value: "alpha"}}, nil
			}

			return []autocomplete.Candidate{{Value: "beta"}}, nil
		},
	)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	opts := components.AutocompleteOptions{Engine: engine, Value: "@a", Cursor: 2}
	inst, latest, update := mountAutocomplete(t, opts)
	var oldContext context.Context
	awaitCompletion(t, inst, func() bool {
		select {
		case oldContext = <-started:
			return true
		default:
			return false
		}
	})

	if !latest().IsLoading || !latest().IsOpen {
		t.Fatalf("pending state = %+v", latest())
	}
	opts.Value = "@b"
	update(opts)
	awaitCompletion(t, inst, func() bool {
		return !latest().IsLoading && len(latest().Result.Candidates) == 1 &&
			latest().Result.Candidates[0].Value == "beta"
	})

	select {
	case <-oldContext.Done():
	default:
		t.Fatal("changing the draft did not cancel the previous request")
	}
	close(release)
	inst.Frame()

	if latest().Result.Candidates[0].Value != "beta" {
		t.Fatal("outdated work replaced the active result")
	}

	replacement := completionEngine(t, autocomplete.Static(autocomplete.Candidate{Value: "bravo"}))
	opts.Engine = replacement
	update(opts)
	inst.Frame()

	if candidates := latest().Result.Candidates; len(candidates) > 0 && candidates[0].Value != "bravo" {
		t.Fatalf("new engine snapshot exposed old candidates: %+v", candidates)
	}
	awaitCompletion(t, inst, func() bool {
		return !latest().IsLoading && len(latest().Result.Candidates) == 1 &&
			latest().Result.Candidates[0].Value == "bravo"
	})
}

func TestUseAutocompleteErrorsAndInactiveInput(t *testing.T) {
	wantErr := errors.New("source unavailable")
	var calls atomic.Int32
	engine := completionEngine(t, func(context.Context, autocomplete.Request) ([]autocomplete.Candidate, error) {
		calls.Add(1)
		return nil, wantErr
	})
	opts := components.AutocompleteOptions{Engine: engine, Value: "ordinary text", Cursor: len("ordinary text")}

	inst, latest, update := mountAutocomplete(t, opts)
	if latest().IsOpen || calls.Load() != 0 {
		t.Fatal("ordinary text activated completion")
	}
	opts.Value, opts.Cursor, opts.Disabled = "@", 1, true
	update(opts)
	inst.Frame()

	if latest().IsOpen || calls.Load() != 0 {
		t.Fatal("disabled input activated completion")
	}
	opts.Disabled = false
	update(opts)
	awaitCompletion(t, inst, func() bool { return latest().Error != nil })

	if !errors.Is(latest().Error, wantErr) || !latest().IsOpen {
		t.Fatalf("error state = %+v", latest())
	}

	if latest().Up() || latest().Down() {
		t.Fatal("error state consumed list navigation")
	}
	opts.Engine = completionEngine(t, autocomplete.Static(autocomplete.Candidate{Value: "available"}))
	update(opts)
	inst.Frame()

	if latest().Error != nil {
		t.Fatal("old error leaked into a new engine snapshot")
	}
	awaitCompletion(t, inst, func() bool { return len(latest().Result.Candidates) == 1 && !latest().IsLoading })
	opts.Value, opts.Cursor = "text", 4
	update(opts)
	inst.Frame()

	if latest().Error != nil || latest().IsOpen {
		t.Fatal("old error leaked into inactive input")
	}
}

func TestUseAutocompleteUnmountCancellation(t *testing.T) {
	started := make(chan context.Context, 1)
	engine := completionEngine(t, func(ctx context.Context, _ autocomplete.Request) ([]autocomplete.Candidate, error) {
		started <- ctx
		<-ctx.Done()

		return nil, ctx.Err()
	})
	inst, _, _ := mountAutocomplete(t, components.AutocompleteOptions{Engine: engine, Value: "@", Cursor: 1})
	var requestContext context.Context
	awaitCompletion(t, inst, func() bool {
		select {
		case requestContext = <-started:
			return true
		default:
			return false
		}
	})
	inst.Unmount()

	select {
	case <-requestContext.Done():
	case <-time.After(time.Second):
		t.Fatal("unmount did not cancel completion")
	}
}

func TestAutocompleteDescriptionUsesRemainingWidth(t *testing.T) {
	result := autocomplete.Result{Candidates: []autocomplete.Candidate{{
		Value:       "mode",
		Label:       "/mode [default|accept_edits|plan|ask|auto]",
		Description: "Read or update the session permission mode",
	}}}
	out := testutils.Render(t, components.Autocomplete.Props(components.AutocompleteProps{
		State: components.AutocompleteState{IsOpen: true, Result: result},
	}), 80, 5)

	row := strings.TrimRight(strings.Split(out, "\n")[0], " ")
	if !strings.Contains(row, "…") || !strings.Contains(row, "Read or update") {
		t.Fatalf("fixed label overlapped or hid the description: %q", row)
	}
}

func TestAutocompleteAlignsSelectedAndUnselectedRows(t *testing.T) {
	result := autocomplete.Result{Candidates: []autocomplete.Candidate{
		{Label: "/help", Description: "Show available"},
		{Label: "/cli-customizations", Description: "Configure and operate"},
		{Label: "/mode [default|accept_edits|plan|ask|auto]", Description: "Read or update"},
	}}
	out := testutils.Render(t, components.Autocomplete.Props(components.AutocompleteProps{
		State: components.AutocompleteState{IsOpen: true, Result: result},
	}), 100, 8)
	rows := strings.Split(out, "\n")

	column := func(row, text string) int {
		before, _, found := strings.Cut(row, text)
		if !found {
			t.Fatalf("%q missing from row %q", text, row)
		}

		return utf8.RuneCountInString(before)
	}

	want := column(rows[0], "Show available")
	for i, text := range []string{"Configure and operate", "Read or update"} {
		if got := column(rows[i+1], text); got != want {
			t.Errorf("row %d description at column %d, want %d:\n%s", i+1, got, want, out)
		}
	}

	if !strings.HasPrefix(rows[1], "  /cli-customizations") {
		t.Errorf("unselected row lost its prefix indent: %q", rows[1])
	}
}

func TestAutocompletePresentation(t *testing.T) {
	type fileData struct{ Prefix, Kind, Path string }
	for _, test := range []struct {
		name  string
		state components.AutocompleteState
		want  string
	}{
		{name: "closed", want: ""},
		{name: "loading", state: components.AutocompleteState{IsOpen: true, IsLoading: true}, want: "Completing..."},
		{
			name:  "error",
			state: components.AutocompleteState{IsOpen: true, Error: errors.New("source unavailable")},
			want:  "source unavailable",
		},
		{
			name: "default", want: "fallback-label",
			state: components.AutocompleteState{IsOpen: true, Result: autocomplete.Result{
				Candidates: []autocomplete.Candidate{{Value: "fallback-label"}},
			}},
		},
		{
			name: "columns", want: "source.go",
			state: components.AutocompleteState{IsOpen: true, Result: autocomplete.Result{
				Request: autocomplete.Request{Source: "files"},
				Candidates: []autocomplete.Candidate{{
					Value: "source.go", Data: fileData{Prefix: "src", Kind: "Go", Path: "source.go"},
				}},
			}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := headless.New(80, 24)
			PresentationTest := kx.FC("PresentationTest", func(_ kx.NoProps) kx.Node {
				return components.Autocomplete.Props(components.AutocompleteProps{
					State: test.state,
					Views: map[string]components.AutocompleteView{
						"files": func(result autocomplete.Result, selected int) kx.Node {
							data := result.Candidates[0].Data.(fileData)

							return components.OptionList.Props(components.OptionListProps{
								Options: []components.Option{{Cells: []string{data.Prefix, data.Kind, data.Path}}},
								Columns: []components.Column{{Width: 8}, {Width: 8}, {}}, Selected: selected,
							})
						},
					},
				})
			})

			inst, err := trail.New(PresentationTest(), trail.WithBackend(backend))
			if err != nil {
				t.Fatal(err)
			}
			defer inst.Unmount()
			inst.Frame()
			var output strings.Builder

			frame := backend.LastFrame().Surface
			if frame != nil {
				for y := 0; y < frame.Height; y++ {
					for x := 0; x < frame.Width; x++ {
						output.WriteString(frame.CellAt(x, y).Content)
					}
				}
			}

			if !strings.Contains(output.String(), test.want) {
				t.Errorf("output %q does not contain %q", output.String(), test.want)
			}

			if test.name == "columns" &&
				(!strings.Contains(output.String(), "src") || !strings.Contains(output.String(), "Go")) {
				t.Errorf("missing file columns in %q", output.String())
			}
		})
	}
}

func TestUseAutocompleteNoFlickerWhileRefining(t *testing.T) {
	gate := make(chan struct{})
	inFlight := make(chan struct{}, 2)

	engine := autocomplete.New()
	if err := engine.Register(autocomplete.Source{
		Name:        "files",
		Trigger:     "@",
		Passthrough: true,
		Complete: func(_ context.Context, req autocomplete.Request) ([]autocomplete.Candidate, error) {
			switch req.Query {
			case "a":
				return []autocomplete.Candidate{{Value: "alpha.go"}, {Value: "alpine.go"}}, nil
			case "ap":
				inFlight <- struct{}{}
				<-gate

				return []autocomplete.Candidate{{Value: "alpine.go"}}, nil
			case "z":
				return nil, nil
			case "zz":
				inFlight <- struct{}{}
				<-gate

				return nil, nil
			default:
				return nil, nil
			}
		},
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})

	var renders atomic.Int32
	var latest components.AutocompleteState
	var update func(components.AutocompleteOptions)
	backend := headless.New(80, 24)
	NoFlickerTest := kx.FC("NoFlickerTest", func(_ kx.NoProps) kx.Node {
		renders.Add(1)
		opts, setOpts := kx.UseState(components.AutocompleteOptions{Engine: engine, Value: "h", Cursor: 1})
		update = setOpts
		latest = components.UseAutocomplete(opts())

		return components.Autocomplete.Props(components.AutocompleteProps{State: latest})
	})
	cache := wind.NewClient()

	inst, err := trail.New(
		wind.Provider(wind.ProviderProps{Client: cache}, NoFlickerTest()),
		trail.WithBackend(backend),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(inst.Unmount)
	inst.Frame()

	surfaceString := func() string {
		var out strings.Builder

		frame := backend.LastFrame().Surface
		if frame != nil {
			for y := 0; y < frame.Height; y++ {
				for x := 0; x < frame.Width; x++ {
					out.WriteString(frame.CellAt(x, y).Content)
				}
			}
		}

		return out.String()
	}

	// 1. Typing ordinary text triggers a single render per edit with no extra effect re-render.
	before := renders.Load()
	update(components.AutocompleteOptions{Engine: engine, Value: "he", Cursor: 2})
	inst.Frame()

	if got := renders.Load() - before; got != 1 {
		t.Fatalf("ordinary text edit caused %d renders, want 1", got)
	}

	// 2. Resolve "@a" first so candidates are visible.
	update(components.AutocompleteOptions{Engine: engine, Value: "@a", Cursor: 2})
	awaitCompletion(t, inst, func() bool { return latest.IsOpen && !latest.IsLoading })

	if s := surfaceString(); !strings.Contains(s, "alpha.go") {
		t.Fatalf("expected alpha.go in initial completion, got %q", s)
	}

	// 3. Refine to "@ap" (blocked in flight): previous candidates stay mounted with no "Completing..." flash.
	update(components.AutocompleteOptions{Engine: engine, Value: "@ap", Cursor: 3})
	awaitCompletion(t, inst, func() bool { return len(inFlight) > 0 })
	<-inFlight
	inst.Frame()

	mid := surfaceString()
	if strings.Contains(mid, "Completing...") {
		t.Fatalf("autocomplete flashed Completing... while refining search: %q", mid)
	}

	if !strings.Contains(mid, "alpha.go") || !strings.Contains(mid, "alpine.go") {
		t.Fatalf("previous candidates disappeared while refining search: %q", mid)
	}

	// Release "@ap" and verify updated candidates take over cleanly.
	close(gate)
	awaitCompletion(t, inst, func() bool { return !latest.IsLoading && len(latest.Result.Candidates) == 1 })
	inst.Frame()

	if after := surfaceString(); strings.Contains(after, "alpha.go") || !strings.Contains(after, "alpine.go") {
		t.Fatalf("updated candidates did not render cleanly: %q", after)
	}

	// 4. After "@z" resolves to 0 matches (closed), typing "@zz" stays closed while in flight.
	gate = make(chan struct{})
	update(components.AutocompleteOptions{Engine: engine, Value: "@z", Cursor: 2})
	awaitCompletion(t, inst, func() bool { return !latest.IsLoading })

	if latest.IsOpen {
		t.Fatalf("expected @z with 0 matches to close autocomplete")
	}

	update(components.AutocompleteOptions{Engine: engine, Value: "@zz", Cursor: 3})
	awaitCompletion(t, inst, func() bool { return len(inFlight) > 0 })
	<-inFlight
	inst.Frame()

	if latest.IsOpen || strings.Contains(surfaceString(), "Completing...") {
		t.Fatalf("0-match refinement popped open Completing... flash")
	}
	close(gate)
	awaitCompletion(t, inst, func() bool { return !latest.IsLoading })
}

func TestAutocompleteFirstColumnUsesTerminalDefaultColor(t *testing.T) {
	result := autocomplete.Result{Candidates: []autocomplete.Candidate{
		{Label: "/help", Description: "Show available"},
		{Label: "/plan", Description: "Switch to plan mode"},
	}}

	backend := headless.New(80, 8)

	inst, err := trail.New(components.Autocomplete.Props(components.AutocompleteProps{
		State: components.AutocompleteState{IsOpen: true, Result: result},
	}), trail.WithBackend(backend))
	if err != nil {
		t.Fatal(err)
	}

	defer inst.Unmount()
	inst.Frame()

	frame := backend.LastFrame().Surface
	label := frame.CellAt(3, 1)
	description := frame.CellAt(0, 1)

	for x := 4; x < 80; x++ {
		if frame.CellAt(x, 1).Content == "S" {
			description = frame.CellAt(x, 1)

			break
		}
	}

	if label.Content != "p" || description.Content != "S" {
		t.Fatalf("unexpected cells %q, %q", label.Content, description.Content)
	}

	if label.Fg == description.Fg {
		t.Fatalf("first column shares the description color %v", label.Fg)
	}
}
