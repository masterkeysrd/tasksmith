package components

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/ui/controller"

	"github.com/charmbracelet/x/ansi"
	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/kite/core/mouse"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func createQuestionInstance(
	t *testing.T,
	st *controller.Controller,
	props QuestionPromptProps,
) (*trail.Instance, *headless.Backend) {
	t.Helper()
	b := headless.New(100, 35)
	app := kx.FC("QuestionTest", func(_ kx.NoProps) kx.Node { return QuestionPrompt.Props(props) })

	inst, err := trail.New(controller.Provider(st, app()), trail.WithBackend(b))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(inst.Unmount)
	inst.Frame()

	return inst, b
}

func questionCell(t *testing.T, b *headless.Backend, text string) (backend.Cell, int) {
	t.Helper()
	frame := b.LastFrame().Surface
	for y := 0; y < frame.Height; y++ {
		var row strings.Builder
		var positions []int
		for x := 0; x < frame.Width; x++ {
			content := frame.CellAt(x, y).Content
			row.WriteString(content)

			for range []byte(content) {
				positions = append(positions, x)
			}
		}

		index := strings.Index(row.String(), text)
		if index >= 0 {
			return frame.CellAt(positions[index], y), y
		}
	}
	t.Fatalf("missing %q in surface:\n%s", text, testutils.SurfaceText(b))

	return backend.Cell{}, 0
}

func TestQuestionPresentation(t *testing.T) {
	st := testStore(t)

	req := api.QuestionRequest{Questions: []api.Question{
		{
			Type:        "multi",
			Label:       "Providers",
			Question:    "Which providers?",
			Description: "Select providers",
			Options: []api.QuestionOption{
				{ID: "github", Label: "GitHub (Recommended)", Description: "Use GitHub OAuth"},
				{ID: "google", Label: "Google"},
			},
		},
		{Type: "confirm", Label: "Ready", Question: "Proceed?", Description: "Confirm"},
	}}
	inst, b := createQuestionInstance(t, st, QuestionPromptProps{Request: req})
	scheme := theme.Get()
	title, _ := questionCell(t, b, "Question")
	active, tabY := questionCell(t, b, "● Providers")
	inactive, _ := questionCell(t, b, "○ Ready")

	_, questionY := questionCell(t, b, "Which providers?")
	if title.Style&backend.CellBold == 0 || active.Style&backend.CellBold == 0 ||
		active.Fg != scheme.Color.Icon.Primary ||
		inactive.Fg != scheme.Color.Text.Secondary {
		t.Fatalf("unexpected title/tab styles: title=%+v active=%+v inactive=%+v", title, active, inactive)
	}

	if questionY-tabY < 2 {
		t.Fatalf("question needs space below tabs: tab=%d question=%d", tabY, questionY)
	}

	// Focused option is bold while unfocused option is regular weight.
	focusedOpt, _ := questionCell(t, b, "GitHub")

	unfocusedOpt, _ := questionCell(t, b, "Google")
	if focusedOpt.Style&backend.CellBold == 0 || unfocusedOpt.Style&backend.CellBold != 0 {
		t.Fatalf("expected focused bold and unfocused regular: focused=%+v unfocused=%+v", focusedOpt, unfocusedOpt)
	}

	if !strings.Contains(testutils.SurfaceText(b), "󰄱 GitHub") {
		t.Fatalf("missing unselected checkbox icon: %s", testutils.SurfaceText(b))
	}

	if !strings.Contains(testutils.SurfaceText(b), "    Use GitHub OAuth") {
		t.Fatalf("expected option description indented by 4 columns:\n%s", testutils.SurfaceText(b))
	}
	pressKey(inst, key.KeySpace, 0)

	if !strings.Contains(testutils.SurfaceText(b), "󰄲 GitHub") {
		t.Fatalf("missing selected checkbox icon: %s", testutils.SurfaceText(b))
	}
	pressKey(inst, key.KeyEnter, 0)
	activeNext, _ := questionCell(t, b, "● Ready")
	donePrev, _ := questionCell(t, b, "✔ Providers")

	if activeNext.Fg != scheme.Color.Icon.Primary || activeNext.Style&backend.CellBold == 0 ||
		donePrev.Fg != scheme.Color.Text.Success {
		t.Fatalf("tab highlighting did not advance: active=%+v done=%+v", activeNext, donePrev)
	}
	pressKey(inst, key.KeyEnter, 0)
	review, reviewY := questionCell(t, b, "Review your answers")
	label, answerY := questionCell(t, b, "Providers:")
	answer, _ := questionCell(t, b, "GitHub")
	submit, submitY := questionCell(t, b, "Submit answers")
	borderCell, _ := questionCell(t, b, "╭")

	activeReview, _ := questionCell(t, b, "● Review")
	if review.Style&backend.CellBold == 0 || activeReview.Style&backend.CellBold == 0 ||
		activeReview.Fg != scheme.Color.Icon.Primary {
		t.Fatalf("review styles missing: review=%+v tab=%+v", review, activeReview)
	}

	if borderCell.Fg != scheme.Color.Border.Focus {
		t.Fatalf("expected high-contrast focus border %v, got %v", scheme.Color.Border.Focus, borderCell.Fg)
	}

	if strings.Contains(testutils.SurfaceText(b), "(Recommended)") {
		t.Fatalf("expected (Recommended) stripped from review summary:\n%s", testutils.SurfaceText(b))
	}

	if answer.Style&backend.CellBold != 0 || answer.Fg != scheme.Color.Text.Primary ||
		label.Fg != scheme.Color.Text.Secondary || submit.Style&backend.CellBold == 0 {
		t.Fatalf("answer/submit styles unexpected: label=%+v answer=%+v submit=%+v", label, answer, submit)
	}

	if answerY-reviewY < 2 || submitY-answerY < 3 {
		t.Fatalf("review spacing missing: review=%d answer=%d submit=%d", reviewY, answerY, submitY)
	}

	// Navigating up on Review highlights a specific question and Enter jumps straight to it.
	pressKey(inst, key.KeyUp, 0)
	pressKey(inst, key.KeyUp, 0)

	if out := testutils.SurfaceText(b); !strings.Contains(out, "Edit answer") {
		t.Fatalf("expected Edit answer hint when a review row is focused:\n%s", out)
	}

	pressKey(inst, key.KeyEnter, 0)

	if out := testutils.SurfaceText(b); !strings.Contains(out, "Which providers?") {
		t.Fatalf("expected Enter on first review row to jump back to question 1:\n%s", out)
	}
}

func TestQuestionMultiWriteInAndReview(t *testing.T) {
	st := testStore(t)

	req := api.QuestionRequest{Title: "Configure", Description: "Choose settings", Questions: []api.Question{
		{
			Type:        "multi",
			Label:       "Providers",
			Question:    "Which providers?",
			Description: "Select providers",
			Options:     []api.QuestionOption{{ID: "github", Label: "GitHub"}, {ID: "google", Label: "Google"}},
		},
		{Type: "confirm", Label: "Ready", Question: "Proceed?", Description: "Confirm"},
	}}
	var got api.QuestionResponse

	inst, b := createQuestionInstance(t,
		st,
		QuestionPromptProps{
			Request:  req,
			OnSubmit: func(_ api.QuestionRequest, response api.QuestionResponse, done func(error)) { got = response },
		},
	)
	if text := testutils.SurfaceText(
		b,
	); !strings.Contains(text, "Configure") ||
		!strings.Contains(text, "Select providers") {
		t.Fatalf("missing question: %s", text)
	}
	pressKey(inst, key.KeySpace, 0)
	pressKey(inst, key.KeyDown, 0)
	pressKey(inst, key.KeyDown, 0)
	pressKey(inst, key.KeySpace, 0)
	typeText(inst, "GitLab")
	pressKey(inst, key.KeyEnter, 0)
	pressKey(inst, key.KeyEnter, 0)
	pressKey(inst, key.KeyDown, 0)
	pressKey(inst, key.KeyEnter, 0)

	if text := testutils.SurfaceText(
		b,
	); !strings.Contains(text, "Review your answers") || !strings.Contains(text, "GitHub, GitLab") ||
		!strings.Contains(text, "No") {
		t.Fatalf("unexpected review: %s", text)
	}
	pressKey(inst, key.KeyEnter, 0)

	if len(got.Answers) != 2 || !reflect.DeepEqual(got.Answers[0].Selected, []string{"github"}) ||
		got.Answers[0].Text != "GitLab" ||
		got.Answers[1].Confirmed == nil ||
		*got.Answers[1].Confirmed {
		t.Fatalf("unexpected answer: %+v", got)
	}
}

func TestQuestionSingleRetryAndCancel(t *testing.T) {
	st := testStore(t)

	req := api.QuestionRequest{
		Questions: []api.Question{
			{
				Type:        "single",
				Question:    "Choose?",
				Description: "Details",
				Options:     []api.QuestionOption{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}},
			},
		},
	}
	var responses []api.QuestionResponse
	inst, b := createQuestionInstance(t,
		st,
		QuestionPromptProps{
			Request: req,
			OnSubmit: func(_ api.QuestionRequest, response api.QuestionResponse, done func(error)) {
				responses = append(responses, response)
				done(errors.New("send failed"))
			},
		},
	)
	pressKey(inst, key.KeyEnter, 0)

	if !strings.Contains(testutils.SurfaceText(b), "send failed") {
		t.Fatalf("missing error: %s", testutils.SurfaceText(b))
	}
	pressKey(inst, key.KeyEnter, 0)

	if len(responses) != 2 || responses[1].Answers[0].Selected[0] != "a" {
		t.Fatalf("retry lost answer: %+v", responses)
	}
	pressKey(inst, key.KeyEsc, 0)

	if !strings.Contains(testutils.SurfaceText(b), "Cancel this question?") {
		t.Fatalf("missing cancellation confirmation: %s", testutils.SurfaceText(b))
	}
	pressKey(inst, key.KeyEnter, 0)

	if len(responses) != 3 || !responses[2].Canceled {
		t.Fatalf("expected cancellation: %+v", responses)
	}
}

func TestQuestionSingleWriteIn(t *testing.T) {
	st := testStore(t)

	req := api.QuestionRequest{
		Questions: []api.Question{
			{
				Type:        "single",
				Question:    "Choose?",
				Description: "Details",
				Options:     []api.QuestionOption{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}},
			},
		},
	}
	var got api.QuestionResponse
	inst, _ := createQuestionInstance(t,
		st,
		QuestionPromptProps{
			Request:  req,
			OnSubmit: func(_ api.QuestionRequest, response api.QuestionResponse, done func(error)) { got = response },
		},
	)
	pressKey(inst, key.KeyDown, 0)
	pressKey(inst, key.KeyDown, 0)
	pressKey(inst, key.KeyEnter, 0)
	typeText(inst, "Custom")
	pressKey(inst, key.KeyEnter, 0)

	if len(got.Answers) != 1 || got.Answers[0].Text != "Custom" || len(got.Answers[0].Selected) != 0 {
		t.Fatalf("unexpected answer: %+v", got)
	}
}

func TestQuestionBackFromText(t *testing.T) {
	st := testStore(t)

	req := api.QuestionRequest{
		Questions: []api.Question{
			{Type: "confirm", Question: "Proceed?", Description: "Confirm"},
			{Type: "text", Question: "Why?", Description: "Explain"},
		},
	}
	inst, b := createQuestionInstance(t, st, QuestionPromptProps{Request: req})
	pressKey(inst, key.KeyEnter, 0)
	typeText(inst, "draft")
	pressKey(inst, key.KeyTab, key.ModShift)

	if !strings.Contains(testutils.SurfaceText(b), "Proceed?") {
		t.Fatalf("did not navigate back: %s", testutils.SurfaceText(b))
	}
	pressKey(inst, key.KeyEnter, 0)

	if !strings.Contains(testutils.SurfaceText(b), "draft") {
		t.Fatalf("lost draft: %s", testutils.SurfaceText(b))
	}
}

func TestQuestionNavigationPreservesAnswers(t *testing.T) {
	st := testStore(t)

	req := api.QuestionRequest{Questions: []api.Question{
		{
			Type:        "single",
			Question:    "Choose?",
			Description: "Pick",
			Options:     []api.QuestionOption{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}},
		},
		{Type: "text", Question: "Why?", Description: "Explain"},
	}}
	var got api.QuestionResponse
	inst, b := createQuestionInstance(t,
		st,
		QuestionPromptProps{
			Request:  req,
			OnSubmit: func(_ api.QuestionRequest, response api.QuestionResponse, _ func(error)) { got = response },
		},
	)
	pressKey(inst, key.KeyTab, 0)

	if !strings.Contains(testutils.SurfaceText(b), "Answer this question") {
		t.Fatalf("unanswered question skipped: %s", testutils.SurfaceText(b))
	}
	pressKey(inst, key.KeyDown, 0)
	pressKey(inst, key.KeyEnter, 0)
	typeText(inst, "Reason")
	pressKey(inst, key.KeyTab, key.ModShift)
	pressKey(inst, key.KeyRight, 0)

	if !strings.Contains(testutils.SurfaceText(b), "Reason") {
		t.Fatalf("text draft lost: %s", testutils.SurfaceText(b))
	}
	pressKey(inst, key.KeyTab, 0)

	if !strings.Contains(testutils.SurfaceText(b), "Review your answers") {
		t.Fatalf("tab did not advance: %s", testutils.SurfaceText(b))
	}
	pressKey(inst, key.KeyLeft, 0)
	pressKey(inst, key.KeyTab, key.ModShift)
	pressKey(inst, key.KeyTab, 0)
	pressKey(inst, key.KeyTab, 0)
	pressKey(inst, key.KeyEnter, 0)

	if len(got.Answers) != 2 || !reflect.DeepEqual(got.Answers[0].Selected, []string{"b"}) ||
		got.Answers[1].Text != "Reason" {
		t.Fatalf("navigation changed answers: %+v", got)
	}
}

func TestQuestionMultiOtherEnter(t *testing.T) {
	st := testStore(t)

	req := api.QuestionRequest{
		Questions: []api.Question{
			{
				Type:        "multi",
				Question:    "Choose?",
				Description: "Pick",
				Options:     []api.QuestionOption{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}},
			},
		},
	}
	var got api.QuestionResponse
	inst, b := createQuestionInstance(t,
		st,
		QuestionPromptProps{
			Request:  req,
			OnSubmit: func(_ api.QuestionRequest, response api.QuestionResponse, _ func(error)) { got = response },
		},
	)
	pressKey(inst, key.KeySpace, 0)
	pressKey(inst, key.KeyDown, 0)
	pressKey(inst, key.KeyDown, 0)
	pressKey(inst, key.KeyEnter, 0)

	if out := testutils.SurfaceText(b); !strings.Contains(out, "Other:") ||
		!strings.Contains(out, "Back to options") {
		t.Fatalf("custom inline input not opened: %s", out)
	}
	typeText(inst, "Custom")
	pressKey(inst, key.KeyEnter, 0)
	pressKey(inst, key.KeyEnter, 0)

	if len(got.Answers) != 1 || !reflect.DeepEqual(got.Answers[0].Selected, []string{"a"}) ||
		got.Answers[0].Text != "Custom" {
		t.Fatalf("unexpected response: %+v", got)
	}
}

func TestQuestionTextAnswer(t *testing.T) {
	st := testStore(t)

	req := api.QuestionRequest{Questions: []api.Question{{Type: "text", Question: "Why?", Description: "Explain"}}}
	var got api.QuestionResponse
	inst, _ := createQuestionInstance(t,
		st,
		QuestionPromptProps{
			Request:  req,
			OnSubmit: func(_ api.QuestionRequest, response api.QuestionResponse, done func(error)) { got = response },
		},
	)
	typeText(inst, "A reason")
	pressKey(inst, key.KeyEnter, 0)

	if len(got.Answers) != 1 || got.Answers[0].Text != "A reason" {
		t.Fatalf("unexpected response: %+v", got)
	}
}

func TestQuestionSubmittingShowsSpinnerAndInputUsesFullWidth(t *testing.T) {
	st := testStore(t)

	req := api.QuestionRequest{
		Title: "Configure",
		Questions: []api.Question{
			{Type: "text", Label: "Details", Question: "Provide details", Description: "Long text test"},
			{Type: "confirm", Label: "Confirm", Question: "Proceed?", Description: "Check"},
		},
	}

	var doneFn func(error)

	inst, b := createQuestionInstance(t, st, QuestionPromptProps{
		Request: req,
		OnSubmit: func(_ api.QuestionRequest, _ api.QuestionResponse, done func(error)) {
			doneFn = done
		},
	})

	longText := "This answer spans well past twenty characters to verify full row width"
	typeText(inst, longText)

	if out := testutils.SurfaceText(b); !strings.Contains(out, longText) {
		t.Fatalf("expected input to display full width text %q, got:\n%s", longText, out)
	}

	// Advance to confirm, answer Yes, reach Review, and submit.
	pressKey(inst, key.KeyEnter, 0)
	pressKey(inst, key.KeyEnter, 0)
	pressKey(inst, key.KeyEnter, 0)

	out := testutils.SurfaceText(b)
	if !strings.Contains(out, SpinnerFrames[0]+" Submitting...") {
		t.Fatalf("expected animated submitting spinner, got:\n%s", out)
	}

	if strings.Contains(out, "Submit answers") {
		t.Fatalf("expected submit prompt hidden while submitting, got:\n%s", out)
	}

	if doneFn == nil {
		t.Fatal("expected OnSubmit callback to be invoked")
	}
}

func TestQuestionPromptIconModes(t *testing.T) {
	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })

	st := testStore(t)
	req := api.QuestionRequest{
		Questions: []api.Question{
			{
				Type:        "multi",
				Label:       "Checks",
				Question:    "Pick checks",
				Description: "ASCII fallback",
				Options:     []api.QuestionOption{{ID: "vet", Label: "Vet"}},
			},
			{Type: "confirm", Label: "Run", Question: "Run now?", Description: "Confirm"},
		},
	}

	icon.SetMode(icon.ModeASCII)

	inst, b := createQuestionInstance(t, st, QuestionPromptProps{Request: req})

	out := testutils.SurfaceText(b)
	if !strings.Contains(out, "* Checks") || !strings.Contains(out, "o Run") || !strings.Contains(out, "- Vet") {
		t.Fatalf("expected ASCII mode icons, got:\n%s", out)
	}

	pressKey(inst, key.KeySpace, 0)

	if out = testutils.SurfaceText(b); !strings.Contains(out, "+ Vet") {
		t.Fatalf("expected ASCII selected checkbox icon, got:\n%s", out)
	}
}

func TestQuestionPromptMouseClickSelectsOptionAndTab(t *testing.T) {
	st := testStore(t)
	req := api.QuestionRequest{
		ID:          "q-mouse",
		Title:       "Configure",
		Description: "Click test",
		Questions: []api.Question{
			{
				Type:        "single",
				Label:       "Store",
				Question:    "Pick store",
				Description: "Where sessions live",
				Options: []api.QuestionOption{
					{ID: "sqlite", Label: "SQLite"},
					{ID: "redis", Label: "Redis"},
				},
			},
			{
				Type:        "confirm",
				Label:       "Confirm",
				Question:    "Proceed?",
				Description: "Confirm step",
			},
		},
	}

	inst, b := createQuestionInstance(t, st, QuestionPromptProps{Request: req})

	clickLabel := func(needle string) {
		t.Helper()

		lines := strings.Split(testutils.SurfaceText(b), "\n")
		for y, line := range lines {
			if before, _, ok := strings.Cut(line, needle); ok {
				x := ansi.StringWidth(before)
				inst.App().ProcessRawEvent(&backend.RawMouseEvent{
					X:      x + 1,
					Y:      y,
					Button: mouse.ButtonLeft,
					Action: mouse.ActionDown,
				})
				inst.App().ProcessRawEvent(&backend.RawMouseEvent{
					X:      x + 1,
					Y:      y,
					Button: mouse.ButtonLeft,
					Action: mouse.ActionUp,
				})
				inst.Frame()

				return
			}
		}

		t.Fatalf("label %q not found in:\n%s", needle, testutils.SurfaceText(b))
	}

	clickLabel("Redis")

	if out := testutils.SurfaceText(b); !strings.Contains(out, "Proceed?") {
		t.Fatalf("expected clicking Redis to advance to next question:\n%s", out)
	}

	clickLabel("Store")

	if out := testutils.SurfaceText(b); !strings.Contains(out, "Pick store") {
		t.Fatalf("expected clicking Store tab to navigate back:\n%s", out)
	}
}
