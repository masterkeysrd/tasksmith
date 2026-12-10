package command

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/backend"
	"github.com/masterkeysrd/kite/backend/mock"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

// modelsTransport answers the daemon endpoints the model picker touches, so the
// picker can be rendered without a live daemon. defaultModel is the workspace
// default, which is the model a draft session runs before anyone chooses one.
type modelsTransport struct {
	models       []api.Model
	defaultModel *api.Model
}

func (tr *modelsTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	body := "{}"

	switch r.URL.Path {
	case "/v1/models":
		data, err := json.Marshal(tr.models)
		if err != nil {
			return nil, err
		}
		body = string(data)
	case "/v1/workspace/model-aliases":
		body = `[{"alias":"fast","provider":"test","model":"assigned"}]`
	case "/v1/workspace":
		data, err := json.Marshal(
			api.Workspace{Name: "test", RootDir: "/workspace", DefaultAgent: "main", DefaultModel: tr.defaultModel},
		)
		if err != nil {
			return nil, err
		}
		body = string(data)
	}

	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func modelListing() []api.Model {
	return []api.Model{
		{ID: "openai/gpt-5.5", Provider: "openai", Name: "GPT-5.5", Description: "Frontier reasoning model",
			Aliases: []string{"fast", "default"}, ContextLimit: 400000,
			Pricing: &api.ModelPricing{Input: 3, Output: 15}},
		{
			ID:           "openai/embed-model",
			Provider:     "openai",
			Name:         "Embeddings",
			Capabilities: api.ModelCapabilities{Completion: new(false)},
		},
		{ID: "local/plain", Name: "Plain"},
	}
}

func TestModelPickerOptionsSkipsNonCompletionModels(t *testing.T) {
	opts := modelPickerOptions(modelListing(), "openai/gpt-5.5")
	if len(opts) != 2 {
		t.Fatalf("options = %+v, want the two chat-capable models", opts)
	}
	// Rows are grouped by provider, so the unnamed local provider sorts first.
	if opts[0].Value != "local/plain" || opts[0].Label != "Plain" {
		t.Fatalf("first option = %+v", opts[0])
	}

	if opts[0].Description != "" || opts[0].Current {
		t.Fatalf("second listing option = %+v, want no description and no current mark", opts[0])
	}

	if opts[1].Value != "openai/gpt-5.5" || opts[1].Label != "GPT-5.5" {
		t.Fatalf("option = %+v", opts[1])
	}

	if opts[1].Description != "@fast @default" {
		t.Fatalf("aliases = %q, want @-prefixed aliases for search", opts[1].Description)
	}

	want := []string{"GPT-5.5", "400.0k ctx · @fast, @default", "$3/$15 /M"}
	if strings.Join(opts[1].Cells, "|") != strings.Join(want, "|") {
		t.Fatalf("cells = %q, want %q", opts[1].Cells, want)
	}

	if !opts[1].Current {
		t.Fatal("resolved active model should be marked current")
	}
}

func TestModelPickerBillingCells(t *testing.T) {
	models := []api.Model{
		{ID: "quota/model", Provider: "pool", Name: "Pool", QuotaBilled: true},
		{ID: "free/model", Provider: "zzz", Name: "Free"},
	}

	opts := modelPickerOptions(models, "")
	if opts[0].Cells[2] != "quota" {
		t.Fatalf("quota-billed cell = %q, want \"quota\"", opts[0].Cells[2])
	}

	if opts[1].Cells[2] != "" {
		t.Fatalf("unpriced cell = %q, want blank rather than a claim of free", opts[1].Cells[2])
	}

	if cell := modelBillingCell(
		api.Model{Pricing: &api.ModelPricing{Input: 0.1, Output: 0.4}},
	); cell != "$0.1/$0.4 /M" {
		t.Fatalf("fractional price cell = %q", cell)
	}
}

func TestModelPickerColumnsFitCells(t *testing.T) {
	opts := modelPickerOptions(modelListing(), "openai/gpt-5.5")

	cols := modelPickerColumns(opts, 100)
	if len(cols) != 3 {
		t.Fatalf("columns = %d, want 3", len(cols))
	}
	// Capacity must fit the widest cell plus its two-cell padding, and the
	// billing column must fit the widest cell plus the " • current" suffix
	// OptionList appends to the highlighted row.
	longestCap, longestBill := 0, 0
	for _, opt := range opts {
		longestCap = max(longestCap, len([]rune(opt.Cells[1])))

		bill := len([]rune(opt.Cells[2]))
		if opt.Current {
			if bill == 0 {
				bill = len([]rune("current"))
			} else {
				bill += len([]rune(" • current"))
			}
		}
		longestBill = max(longestBill, bill)
	}

	if cols[1].Width < longestCap+2 {
		t.Fatalf("capacity width %d clips a %d-cell", cols[1].Width, longestCap)
	}

	if cols[2].Width < longestBill {
		t.Fatalf("billing width %d clips %d-cell + current suffix", cols[2].Width, longestBill)
	}

	// A narrow terminal shrinks capacity to its floor while keeping billing
	// fixed so pricing and the current suffix stay visible.
	narrow := modelPickerColumns(opts, 44)
	if narrow[1].Width != 12 {
		t.Fatalf("narrow capacity width = %d, want 12", narrow[1].Width)
	}

	if narrow[2].Width != longestBill {
		t.Fatalf("narrow billing width = %d, want %d", narrow[2].Width, longestBill)
	}
}

func TestModelPickerNarrowLabel(t *testing.T) {
	model := api.Model{Name: strings.Repeat("long model ", 8), QuotaBilled: true}
	opts := modelPickerOptions([]api.Model{model}, "active")
	out := testutils.Render(t, uicomponents.OptionList.Props(uicomponents.OptionListProps{
		Options: opts,
		Columns: modelPickerColumns(opts, 60),
	}), 60, 10)

	if !strings.Contains(out, "long model") || !strings.Contains(out, "…") || !strings.HasSuffix(out, "quota") {
		t.Fatalf("expected abbreviated label and visible billing, got %q", out)
	}
}

func TestModelPickerUnpricedAndNarrowCurrentLayout(t *testing.T) {
	unpricedName := "Local Llama 3.3 70B Instruct Quantized"
	unpriced := modelPickerOptions([]api.Model{
		{ID: "ollama/llama", Provider: "ollama", Name: unpricedName, ContextLimit: 128000},
	}, "")

	cols := modelPickerColumns(unpriced, 80)
	if len(cols) != 2 {
		t.Fatalf("unpriced columns = %d, want 2", len(cols))
	}

	out := testutils.Render(t, uicomponents.OptionList.Props(uicomponents.OptionListProps{
		Options: unpriced,
		Columns: cols,
	}), 80, 10)
	if !strings.Contains(out, unpricedName) || strings.Contains(out, "…") {
		t.Fatalf("expected full unpriced label at 80 cols without truncation, got %q", out)
	}

	priced := modelPickerOptions([]api.Model{
		{
			ID:           "anthropic/claude-opus",
			Provider:     "anthropic",
			Name:         "Claude Opus Extended Thinking",
			ContextLimit: 200000,
			Pricing:      &api.ModelPricing{Input: 5, Output: 15},
		},
	}, "anthropic/claude-opus")

	narrowOut := testutils.Render(t, uicomponents.OptionList.Props(uicomponents.OptionListProps{
		Options: priced,
		Columns: modelPickerColumns(priced, 48),
	}), 48, 10)
	if !strings.Contains(narrowOut, "$5/$15 /M • current") {
		t.Fatalf("expected full billing and current suffix on 48-col terminal, got %q", narrowOut)
	}
}

func TestModelPickerGroupAndFooter(t *testing.T) {
	models := modelListing()

	group := modelPickerGroupLabel(models)
	if got := group(uicomponents.Option{Value: "openai/gpt-5.5"}); got != "openai" {
		t.Fatalf("group = %q, want provider name", got)
	}

	if got := group(uicomponents.Option{Value: "missing"}); got != "" {
		t.Fatalf("group of unknown option = %q, want empty", got)
	}

	footer := modelPickerFooter(models)
	if got := footer(uicomponents.Option{Value: "openai/gpt-5.5"}); got != "Frontier reasoning model" {
		t.Fatalf("footer = %q, want the model description", got)
	}

	if got := footer(uicomponents.Option{Value: "local/plain"}); got != "" {
		t.Fatalf("footer without description = %q, want empty", got)
	}
}

func TestModelPickerOptionsWithoutCurrentModel(t *testing.T) {
	for _, current := range []string{"", "openai/unknown", "@fast"} {
		for _, opt := range modelPickerOptions(modelListing(), current) {
			if opt.Current {
				t.Fatalf("current model %q must not match a model id, got %+v", current, opt)
			}
		}
	}
}

// modelPickerFixture drives the picker on a synchronous engine, so frames are only
// painted when the test asks for them.
type modelPickerFixture struct {
	inst *trail.Instance
	b    *mock.Backend
}

// mountModelPicker renders ModelPicker against a stub daemon. With no default
// model the session is a draft that has nothing resolved yet.
func mountModelPicker(
	t *testing.T,
	st *controller.Controller,
	models []api.Model,
	defaultModel *api.Model,
) *modelPickerFixture {
	t.Helper()

	c, err := client.New("test.sock", client.WithCWD("."),
		client.WithHTTPClient(&http.Client{Transport: &modelsTransport{models: models, defaultModel: defaultModel}}))
	if err != nil {
		t.Fatal(err)
	}
	st.InitSession(t.Context(), c, controller.InitSessionOptions{})

	app := ModelPicker.Props(SlotProps{SlotID: "slot-model"})
	b := mock.New(100, 24)

	inst, err := trail.New(
		controller.Provider(st, wind.Provider(wind.ProviderProps{Client: wind.NewClient()}, app)),
		trail.WithBackend(b),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(inst.Unmount)

	return &modelPickerFixture{inst: inst, b: b}
}

// awaitText paints frames until cond accepts the screen, since the model listing
// arrives asynchronously. It never fails, so callers assert with their own message.
func (f *modelPickerFixture) awaitText(cond func(string) bool) string {
	var text string
	testutil.WaitUntil(3*time.Second, func() bool {
		f.inst.Frame()
		text = testutils.SurfaceText(f.b)

		return cond(text)
	})

	return text
}

// typeText delivers printable characters one at a time and returns the last frame.
func (f *modelPickerFixture) typeText(s string) string {
	for _, r := range s {
		f.inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Code: r, Text: string(r)})
	}

	return f.awaitText(func(string) bool { return true })
}

func TestModelPickerRendersAliasesAndCurrentModel(t *testing.T) {
	st := testStore(t)

	// A draft session has no chosen model: the workspace default it resolves to is
	// still the active model, so its row must be marked current.
	picker := mountModelPicker(t, st, modelListing(), &api.Model{ID: "local/plain", Name: "Plain"})

	text := picker.awaitText(func(s string) bool { return strings.Contains(s, "GPT-5.5") })
	if strings.Contains(text, "Embeddings") {
		t.Fatalf("embedding-only model offered:\n%s", text)
	}

	if !strings.Contains(text, "@fast") {
		t.Fatalf("aliases missing from the listing:\n%s", text)
	}

	if !strings.Contains(text, "Plain") || !strings.Contains(text, "current") {
		t.Fatalf("resolved default model not highlighted:\n%s", text)
	}

	if !strings.Contains(text, "openai") {
		t.Fatalf("provider group heading missing:\n%s", text)
	}

	if !strings.Contains(text, "$3/$15 /M") {
		t.Fatalf("pricing column missing:\n%s", text)
	}

	// The muted detail line follows the cursor: Plain has no description, so the
	// frontier model's description only appears once its row is highlighted.
	picker.inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyDown})

	text = picker.awaitText(func(s string) bool { return strings.Contains(s, "Frontier reasoning model") })
	if !strings.Contains(text, "Frontier reasoning model") {
		t.Fatalf("detail footer for the highlighted model missing:\n%s", text)
	}
}

func TestModelPickerViewportAfterLoading(t *testing.T) {
	st := testStore(t)

	picker := mountModelPicker(t, st, modelListing(), nil)
	want := modelAliasStatusLine([]api.AliasAssignment{{Alias: "fast", Provider: "test", Model: "assigned"}}, 100)

	out := picker.awaitText(func(s string) bool { return strings.Contains(s, want) })
	if !strings.Contains(out, want) {
		t.Fatalf("missing viewport-sized alias report %q:\n%s", want, out)
	}
}

func TestModelPickerMarksAliasSelectionCurrent(t *testing.T) {
	st := testStore(t)

	picker := mountModelPicker(t, st, modelListing(), nil)

	// An active session configured with an alias still runs the resolved model, so
	// the resolved id is what the picker has to highlight.
	st.SetSession(&api.Session{
		Config: api.SessionConfig{Model: "@fast"},
		Model:  &api.Model{ID: "openai/gpt-5.5"},
	})

	text := picker.awaitText(func(s string) bool {
		return strings.Contains(s, "GPT-5.5") && strings.Contains(s, "current")
	})
	if !strings.Contains(text, "current") {
		t.Fatalf("alias-backed model not highlighted:\n%s", text)
	}
}

func TestModelPickerFiltersOnAliases(t *testing.T) {
	st := testStore(t)

	picker := mountModelPicker(t, st, modelListing(), nil)
	picker.awaitText(func(s string) bool { return strings.Contains(s, "GPT-5.5") })

	// The picker's search box only sees what a row displays, so an alias has to be
	// part of the row for `/model` to be searchable by the name users type.
	text := picker.typeText("fast")
	if strings.Contains(text, "Plain") {
		t.Fatalf("filter left a non-matching model:\n%s", text)
	}

	if !strings.Contains(text, "GPT-5.5") {
		t.Fatalf("alias search dropped the aliased model:\n%s", text)
	}
}

func TestModelPickerNoticesWhenNoChatCapableModels(t *testing.T) {
	st := testStore(t)

	picker := mountModelPicker(t, st, []api.Model{
		{
			ID:           "openai/embed-model",
			Provider:     "openai",
			Name:         "Embeddings",
			Capabilities: api.ModelCapabilities{Completion: new(false)},
		},
	}, nil)

	picker.awaitText(func(string) bool { return slices.Contains(noticeTexts(st), "No chat-capable models available.") })

	if !slices.Contains(noticeTexts(st), "No chat-capable models available.") {
		t.Fatalf("picker offered no explanation for an embedding-only listing, notices: %v", noticeTexts(st))
	}
}

// noticeTexts returns every notice currently in the transcript scrollback.
func noticeTexts(st *controller.Controller) []string {
	var texts []string

	transcript := st.Transcript.Get()
	if transcript.Items == nil {
		return nil
	}

	for _, item := range transcript.Items {
		if item.Kind != state.TranscriptKindNotice {
			continue
		}

		if notice, ok := item.Data.(state.NoticeData); ok {
			texts = append(texts, notice.Text)
		}
	}

	return texts
}

func TestModelCompletionWithDuplicateAliases(t *testing.T) {
	st := testStore(t)

	previous := st.Client()
	t.Cleanup(func() { st.SetClient(previous) })

	models := modelListing()
	models[0].Aliases = []string{"fast", "smart"}
	models[1].Aliases = []string{"fast"}
	models[2].Aliases = []string{" @SMART "}

	c, err := client.New("test.sock", client.WithCWD("."),
		client.WithHTTPClient(&http.Client{Transport: &modelsTransport{models: models}}))
	if err != nil {
		t.Fatal(err)
	}
	st.SetClient(c)

	engine := autocomplete.New()
	for _, source := range NewRegistry(st).Sources() {
		if err := engine.Register(source); err != nil {
			t.Fatal(err)
		}
	}

	for _, tt := range []struct {
		query string
		ids   []string
	}{
		{"", []string{"openai/gpt-5.5", "local/plain"}},
		{"openai/gpt-5.5", []string{"openai/gpt-5.5"}},
		{"local/plain", []string{"local/plain"}},
		{"@fa", []string{"openai/gpt-5.5"}},
		{"@smart", nil},
	} {
		t.Run("query="+tt.query, func(t *testing.T) {
			input := "/model " + tt.query

			result, err := engine.Complete(t.Context(), input, len(input))
			if err != nil {
				t.Fatal(err)
			}

			if result.Source != "commands:model" {
				t.Fatalf("source = %q, want commands:model", result.Source)
			}

			var ids []string
			for i, candidate := range result.Candidates {
				ids = append(ids, candidate.Value)

				text, _, err := result.Apply(i)
				if err != nil || text != "/model "+candidate.Value {
					t.Errorf("Apply(%d) = %q, %v; want /model %s", i, text, err, candidate.Value)
				}
			}

			if !slices.Equal(ids, tt.ids) {
				t.Errorf("model IDs = %v, want %v", ids, tt.ids)
			}
		})
	}
}

func TestModelCompletionMatchesMultiWordLabels(t *testing.T) {
	st := testStore(t)

	previous := st.Client()
	t.Cleanup(func() { st.SetClient(previous) })

	models := []api.Model{
		{ID: "anthropic/claude-sonnet-4", Provider: "anthropic", Name: "Claude Sonnet 4"},
		{ID: "google/gemini-4-pro", Provider: "google", Name: "Gemini 4 Pro"},
		{ID: "google/gemini-3-flash", Provider: "google", Name: "Gemini 3 Flash"},
	}

	c, err := client.New("test.sock", client.WithCWD("."),
		client.WithHTTPClient(&http.Client{Transport: &modelsTransport{models: models}}))
	if err != nil {
		t.Fatal(err)
	}
	st.SetClient(c)

	engine := autocomplete.New()
	for _, source := range NewRegistry(st).Sources() {
		if err := engine.Register(source); err != nil {
			t.Fatal(err)
		}
	}

	for _, tt := range []struct {
		input string
		ids   []string
	}{
		{"/model sonnet", []string{"anthropic/claude-sonnet-4"}},
		{"/model onnet", []string{"anthropic/claude-sonnet-4"}},
		{"/model pro gemini", []string{"google/gemini-4-pro"}},
		{"/model Gemini", []string{"google/gemini-4-pro", "google/gemini-3-flash"}},
		{"/model Gemini 4", []string{"google/gemini-4-pro"}},
		{"/model gemini 3 f", []string{"google/gemini-3-flash"}},
		{"/model Gemini 9", nil},
	} {
		t.Run(tt.input, func(t *testing.T) {
			result, err := engine.Complete(t.Context(), tt.input, len(tt.input))
			if err != nil {
				t.Fatal(err)
			}

			var ids []string
			for _, candidate := range result.Candidates {
				ids = append(ids, candidate.Value)
			}

			if !slices.Equal(ids, tt.ids) {
				t.Fatalf("model IDs = %v, want %v", ids, tt.ids)
			}
		})
	}
}
