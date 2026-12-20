package components_test

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestCodeBlock(t *testing.T) {
	props := components.CodeBlockProps{
		Code: "package main\nfunc main() {}",
		Lang: "go",
	}
	env := testutils.NewEnv(t, 80, 12)
	out := env.Render(components.CodeBlock.Props(props))

	for _, want := range []string{"GO", "READONLY", "package main", "func main() {}"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in rendered code:\n%s", want, out)
		}
	}

	props.ShowLineNumbers = true
	props.StartLine = 10
	out = env.Render(components.CodeBlock.Props(props))

	for _, want := range []string{"10", "11", "│", "package main", "func main() {}"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in numbered code:\n%s", want, out)
		}
	}
}
