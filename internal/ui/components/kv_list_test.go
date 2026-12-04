package components_test

import (
	"strings"
	"testing"

	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/components"
)

func TestKVList(t *testing.T) {
	props := components.KVListProps{
		Indent: 2,
		Items: []components.KVItem{
			{Label: "ID", Value: "123"},
			{Label: "名前", Value: "ignored", ValueNode: kx.Text("custom"), OmitEmpty: true},
			{Label: "not visible", OmitEmpty: true},
			{Label: "Flag"},
		},
	}

	out := testutils.Render(t, components.KVList.Props(props), 30, 8)
	for _, want := range []string{"ID:   123", "名 前 : custom", "  Flag:"} {
		if !strings.Contains(out, want) || strings.Contains(out, "not visible") {
			t.Fatalf("expected %q in:\n%s", want, out)
		}
	}
	props.MinLabelWidth = 6
	props.Items = []components.KVItem{{Label: "ID", Value: "one two three"}}

	out = testutils.Render(t, components.KVList.Props(props), 18, 8)
	if !strings.Contains(out, "ID:     one two") || !strings.Contains(out, "\n          three") {
		t.Fatalf("unexpected wrapped value:\n%s", out)
	}

	// Narrow terminal: wide label must cap at 50% so value remains visible.
	out = testutils.Render(t, components.KVList.Props(components.KVListProps{
		Indent: 2,
		Items: []components.KVItem{
			{Label: "VeryLongConfigurationLabel", Value: "ok-val"},
			{Label: "", Value: "continuation"},
		},
	}), 22, 8)
	if !strings.Contains(out, "ok-val") {
		t.Fatalf("expected value to remain visible on narrow viewport:\n%s", out)
	}

	if strings.Contains(out, ": continuation") {
		t.Fatalf("expected no stray colon on empty label:\n%s", out)
	}

	// All-empty labels omit the label column and colon completely.
	out = testutils.Render(t, components.KVList.Props(components.KVListProps{
		Items: []components.KVItem{{Value: "standalone"}},
	}), 20, 4)
	if strings.TrimSpace(out) != "standalone" {
		t.Fatalf("unexpected empty-label output: %q", out)
	}
}
