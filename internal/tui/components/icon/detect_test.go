package icon_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
)

func TestDetectModePublicAPI(t *testing.T) {
	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })

	t.Run("SSH_CONNECTION falls back to unicode", func(t *testing.T) {
		t.Setenv("SSH_CONNECTION", "10.0.0.1 22 10.0.0.2 22")
		t.Setenv("TERM_PROGRAM", "ghostty")

		if got := icon.DetectMode(); got != icon.ModeUnicode {
			t.Fatalf("DetectMode() under SSH = %q, want %q", got, icon.ModeUnicode)
		}

		icon.SetMode(icon.ModeAuto)

		if got := icon.ResolvedMode(); got != icon.ModeUnicode {
			t.Fatalf("ResolvedMode() after SetMode(ModeAuto) under SSH = %q, want %q", got, icon.ModeUnicode)
		}
	})

	t.Run("Ghostty fast-path returns nerd", func(t *testing.T) {
		t.Setenv("SSH_CONNECTION", "")
		t.Setenv("SSH_TTY", "")
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("TERM_PROGRAM", "ghostty")

		if got := icon.DetectMode(); got != icon.ModeNerd {
			t.Fatalf("DetectMode() in Ghostty = %q, want %q", got, icon.ModeNerd)
		}
	})

	t.Run("Windows Terminal Cascadia Mono returns unicode", func(t *testing.T) {
		localAppData := t.TempDir()
		wtDir := filepath.Join(localAppData, "Microsoft", "Windows Terminal")

		if err := os.MkdirAll(wtDir, 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(
			filepath.Join(wtDir, "settings.json"),
			[]byte(`{"profiles":{"defaults":{"font":{"face":"Cascadia Mono"}}}}`),
			0o644,
		); err != nil {
			t.Fatal(err)
		}

		t.Setenv("SSH_CONNECTION", "")
		t.Setenv("SSH_TTY", "")
		t.Setenv("TERM", "xterm-256color")
		t.Setenv("TERM_PROGRAM", "")
		t.Setenv("WT_SESSION", "session-1")
		t.Setenv("LOCALAPPDATA", localAppData)

		if got := icon.DetectMode(); got != icon.ModeUnicode {
			t.Fatalf("DetectMode() in Windows Terminal Cascadia Mono = %q, want %q", got, icon.ModeUnicode)
		}
	})
}
