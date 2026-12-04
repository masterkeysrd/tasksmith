package icon_test

import (
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
)

func TestFileIconDirectory(t *testing.T) {
	got := testutils.Render(t, icon.FileIcon.Props(icon.FileIconProps{Path: "src", IsDir: true}), 8, 2)
	want := testutils.Render(t, icon.Directory, 8, 2)

	if got == "" || got != want {
		t.Fatalf("directory icon = %q, want %q", got, want)
	}
}
