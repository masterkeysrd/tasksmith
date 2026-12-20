package icon_test

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestFileIconDirectory(t *testing.T) {
	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })

	got := testutils.Render(t, icon.FileIcon.Props(icon.FileIconProps{Path: "src", IsDir: true}), 8, 2)
	want := testutils.Render(t, icon.Directory(), 8, 2)

	if got == "" || got != want {
		t.Fatalf("directory icon = %q, want %q", got, want)
	}
}

func TestFileIconFallbackModes(t *testing.T) {
	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })

	icon.SetMode(icon.ModeUnicode)

	dirProps := icon.FileIconProps{Path: "src", IsDir: true}

	gotDir := strings.TrimSpace(testutils.Render(t, icon.FileIcon.Props(dirProps), 8, 2))
	if gotDir != "▸" {
		t.Fatalf("ModeUnicode dir = %q, want %q", gotDir, "▸")
	}

	gotFile := strings.TrimSpace(testutils.Render(t, icon.FileIcon.Props(icon.FileIconProps{Path: "main.go"}), 8, 2))
	if gotFile != "▪" {
		t.Fatalf("ModeUnicode file = %q, want %q", gotFile, "▪")
	}

	icon.SetMode(icon.ModeASCII)

	gotDir = strings.TrimSpace(testutils.Render(t, icon.FileIcon.Props(dirProps), 8, 2))
	if gotDir != "d" {
		t.Fatalf("ModeASCII dir = %q, want %q", gotDir, "d")
	}

	gotFile = strings.TrimSpace(testutils.Render(t, icon.FileIcon.Props(icon.FileIconProps{Path: "main.go"}), 8, 2))
	if gotFile != "-" {
		t.Fatalf("ModeASCII file = %q, want %q", gotFile, "-")
	}
}
