package components_test

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/components"
)

func TestButton(t *testing.T) {
	render := func(node kx.Node) kx.Node {
		return node
	}

	t.Run("Basic", func(t *testing.T) {
		node := render(components.Button.Props(components.ButtonProps{
			Children: []kx.Node{kx.Text("Click me")},
		}))
		if node == nil {
			t.Fatal("Button returned nil node")
		}
	})

	t.Run("WithIcons", func(t *testing.T) {
		node := render(components.Button.Props(components.ButtonProps{
			StartIcon: kx.Text("["),
			EndIcon:   kx.Text("]"),
			Children:  []kx.Node{kx.Text("Icons")},
		}))
		if node == nil {
			t.Fatal("Button with icons returned nil node")
		}
	})

	t.Run("Variants", func(t *testing.T) {
		variants := []components.ButtonVariant{components.ButtonOutline, components.ButtonSolid, components.ButtonText}
		for _, v := range variants {
			node := render(components.Button.Props(components.ButtonProps{
				Variant: v,
			}))
			if node == nil {
				t.Errorf("Button with variant %s returned nil node", v)
			}
		}
	})

	t.Run("Disabled", func(t *testing.T) {
		node := render(components.Button.Props(components.ButtonProps{
			Disabled: true,
		}))
		if node == nil {
			t.Fatal("Disabled button returned nil node")
		}
	})
}

func TestButtonSubmitsForm(t *testing.T) {
	t.Run("non-submit button does not submit", func(t *testing.T) {
		clicked, submits := 0, 0
		node := term.Form(
			term.FormProps{OnSubmit: func(map[string]any) { submits++ }},
			components.Button.Props(
				components.ButtonProps{Type: "button", OnClick: func() { clicked++ }},
				kx.Text("Cancel"),
			),
		)
		app := testutils.NewApp(t, node, 80, 8)
		app.Press(key.Key{Code: key.KeyTab})
		app.Press(key.Key{Code: key.KeyEnter})

		if clicked != 1 || submits != 0 {
			t.Fatalf("clicked = %d, submits = %d, want 1 and 0", clicked, submits)
		}
	})

	t.Run("submit button submits", func(t *testing.T) {
		submits := 0
		node := term.Form(term.FormProps{OnSubmit: func(map[string]any) { submits++ }},
			components.Button.Props(components.ButtonProps{Type: "submit"}, kx.Text("Create")),
		)
		app := testutils.NewApp(t, node, 80, 8)
		app.Press(key.Key{Code: key.KeyTab})
		app.Press(key.Key{Code: key.KeyEnter})

		if submits != 1 {
			t.Fatalf("submit count = %d, want 1", submits)
		}
	})
}

func TestButtonChildOrder(t *testing.T) {
	node := components.Button.Props(components.ButtonProps{
		StartIcon: kx.Text("start"),
		Children:  []kx.Node{kx.Text("first")},
		EndIcon:   kx.Text("end"),
	}, kx.Text("second"))

	out := testutils.Render(t, node, 80, 8)
	if got := strings.Join(strings.Fields(out), ""); got != "startfirstsecondend" {
		t.Fatalf("unexpected button content: %q", out)
	}
}
