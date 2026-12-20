package components_test

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestInlineInputRenderAndCallbacks(t *testing.T) {
	var submitted string
	var cancelled int

	Harness := kx.FC("InlineInputHarness", func(_ kx.NoProps) kx.Node {
		val, setVal := kx.UseState("seed")
		errMsg, setErrMsg := kx.UseState("")

		return components.InlineInput.Props(components.InlineInputProps{
			Label:       "Edit value:",
			Value:       val(),
			Placeholder: "enter text...",
			Helper:      "Press Enter to save.",
			Error:       errMsg(),
			OnChange: func(next string) {
				setVal(next)
				setErrMsg("")
			},
			OnSubmit: func(v string) {
				if strings.TrimSpace(v) == "" {
					setErrMsg("Value cannot be empty")
					return
				}

				submitted = v
			},
			OnCancel: func() {
				cancelled++
			},
		})
	})

	app := testutils.NewApp(t, Harness(), 80, 10)
	out := app.Text()

	for _, want := range []string{"Edit value:", "❯", "seed", "Press Enter to save."} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}

	app.Type("-next")
	app.Press(key.Key{Code: key.KeyEnter})

	if submitted != "seed-next" {
		t.Fatalf("expected submitted=%q, got %q", "seed-next", submitted)
	}

	app.Press(key.Key{Code: key.KeyEscape})

	if cancelled != 1 {
		t.Fatalf("expected cancelled=1, got %d", cancelled)
	}
}

func TestInlineInputValidationErrorAndBindings(t *testing.T) {
	out := testutils.Render(t, components.InlineInput.Props(components.InlineInputProps{
		Label:       "Name:",
		Placeholder: "required",
		Error:       "Must not be blank",
		Width:       40,
	}), 80, 8)

	for _, want := range []string{"Name:", "required", "Must not be blank"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}

	bindings := components.InlineInputBindings()
	if len(bindings) != 2 || bindings[0].Key != "enter" || bindings[1].Key != "esc" {
		t.Fatalf("unexpected bindings: %+v", bindings)
	}
}
