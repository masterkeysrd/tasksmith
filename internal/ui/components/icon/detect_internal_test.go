package icon

import (
	"os"
	"path/filepath"
	"testing"
)

func testDetectEnv(envMap map[string]string, fontDirs ...string) detectEnv {
	return detectEnv{
		getenv:   func(k string) string { return envMap[k] },
		homeDir:  func() string { return envMap["HOME"] },
		readFile: os.ReadFile,
		readDir:  os.ReadDir,
		glob:     filepath.Glob,
		fontDirs: func() []string { return fontDirs },
	}
}

func TestDetectModeRemoteAndMinimalShortCircuit(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{
			name: "SSH_CONNECTION forces unicode even on ghostty",
			env:  map[string]string{"SSH_CONNECTION": "1.2.3.4 22 5.6.7.8 22", "TERM_PROGRAM": "ghostty"},
		},
		{
			name: "SSH_TTY forces unicode even on WezTerm",
			env:  map[string]string{"SSH_TTY": "/dev/pts/0", "TERM_PROGRAM": "WezTerm"},
		},
		{
			name: "TERM=dumb forces unicode",
			env:  map[string]string{"TERM": "dumb", "TERM_PROGRAM": "ghostty"},
		},
		{
			name: "TERM=linux forces unicode",
			env:  map[string]string{"TERM": "linux", "TERM_PROGRAM": "WezTerm"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := detectModeWithEnv(testDetectEnv(tc.env)); got != ModeUnicode {
				t.Fatalf("detectModeWithEnv() = %q, want %q", got, ModeUnicode)
			}
		})
	}
}

func TestDetectModeBuiltInTerminalsFastPath(t *testing.T) {
	for _, termProg := range []string{"ghostty", "Ghostty", "WezTerm", "wezterm"} {
		t.Run(termProg, func(t *testing.T) {
			env := testDetectEnv(map[string]string{"TERM_PROGRAM": termProg})
			if got := detectModeWithEnv(env); got != ModeNerd {
				t.Fatalf("TERM_PROGRAM=%q -> %q, want %q", termProg, got, ModeNerd)
			}
		})
	}
}

func TestDetectModeWindowsTerminalSettings(t *testing.T) {
	t.Run("Cascadia Mono default returns unicode and skips OS font scan", func(t *testing.T) {
		localAppData := t.TempDir()
		fontDir := t.TempDir()

		// Even with an installed Nerd Font in OS fontDirs, Windows Terminal's
		// explicit non-NF Cascadia Mono config must return ModeUnicode.
		if err := os.WriteFile(filepath.Join(fontDir, "JetBrainsMonoNerdFont-Regular.ttf"), nil, 0o644); err != nil {
			t.Fatal(err)
		}

		wtDir := filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminal_8wekyb3d8bbwe", "LocalState")
		if err := os.MkdirAll(wtDir, 0o755); err != nil {
			t.Fatal(err)
		}

		wtJSONC := `{
  // Windows Terminal settings with JSONC comments & trailing commas
  "defaultProfile": "{61c54bbd-c2c6-5271-96e7-009a87ff44bf}",
  "profiles": {
    "defaults": {
      "font": {
        "face": "Cascadia Mono",
      },
    },
    "list": [
      {
        "guid": "{61c54bbd-c2c6-5271-96e7-009a87ff44bf}",
        "name": "Windows PowerShell",
      },
    ],
  },
}
`
		if err := os.WriteFile(filepath.Join(wtDir, "settings.json"), []byte(wtJSONC), 0o644); err != nil {
			t.Fatal(err)
		}

		env := testDetectEnv(map[string]string{
			"WT_SESSION":   "wt-1",
			"LOCALAPPDATA": localAppData,
		}, fontDir)

		if got := detectModeWithEnv(env); got != ModeUnicode {
			t.Fatalf("Windows Terminal Cascadia Mono -> %q, want %q", got, ModeUnicode)
		}
	})

	t.Run("JetBrainsMono NF in default profile returns nerd", func(t *testing.T) {
		localAppData := t.TempDir()
		wtDir := filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminalPreview_8wekyb3d8bbwe", "LocalState")

		if err := os.MkdirAll(wtDir, 0o755); err != nil {
			t.Fatal(err)
		}

		wtJSONC := `{
  /* Block comment */
  "defaultProfile": "{574e775e-4f2a-5b96-ac1e-a2962a402336}",
  "profiles": {
    "defaults": { "font": { "face": "Cascadia Mono" } },
    "list": [
      {
        "guid": "{574e775e-4f2a-5b96-ac1e-a2962a402336}",
        "font": { "face": "JetBrainsMono NF" }
      }
    ]
  }
}`
		if err := os.WriteFile(filepath.Join(wtDir, "settings.json"), []byte(wtJSONC), 0o644); err != nil {
			t.Fatal(err)
		}

		env := testDetectEnv(map[string]string{
			"WT_SESSION":   "wt-2",
			"LOCALAPPDATA": localAppData,
		})

		if got := detectModeWithEnv(env); got != ModeNerd {
			t.Fatalf("Windows Terminal JetBrainsMono NF -> %q, want %q", got, ModeNerd)
		}
	})

	t.Run("Unpackaged Windows Terminal config with Symbols Nerd Font returns nerd", func(t *testing.T) {
		localAppData := t.TempDir()
		wtDir := filepath.Join(localAppData, "Microsoft", "Windows Terminal")

		if err := os.MkdirAll(wtDir, 0o755); err != nil {
			t.Fatal(err)
		}

		wtJSON := `{"profiles":{"defaults":{"font":{"face":"Symbols Nerd Font Mono"}}}}`
		if err := os.WriteFile(filepath.Join(wtDir, "settings.json"), []byte(wtJSON), 0o644); err != nil {
			t.Fatal(err)
		}

		env := testDetectEnv(map[string]string{
			"WT_SESSION":   "wt-3",
			"LOCALAPPDATA": localAppData,
		})

		if got := detectModeWithEnv(env); got != ModeNerd {
			t.Fatalf("Windows Terminal unpackaged Symbols Nerd Font -> %q, want %q", got, ModeNerd)
		}
	})
}

func TestDetectModeKittyAndAlacrittyConfigs(t *testing.T) {
	t.Run("kitty font_family and symbol_map", func(t *testing.T) {
		xdgCfg := t.TempDir()
		kittyDir := filepath.Join(xdgCfg, "kitty")

		if err := os.MkdirAll(kittyDir, 0o755); err != nil {
			t.Fatal(err)
		}

		conf := "# font_family IgnoredComment Nerd Font\nsymbol_map U+e000-U+e00a Symbols Nerd Font Mono\n"
		if err := os.WriteFile(filepath.Join(kittyDir, "kitty.conf"), []byte(conf), 0o644); err != nil {
			t.Fatal(err)
		}

		env := testDetectEnv(map[string]string{
			"KITTY_WINDOW_ID": "1",
			"XDG_CONFIG_HOME": xdgCfg,
		})

		if got := detectModeWithEnv(env); got != ModeNerd {
			t.Fatalf("kitty symbol_map -> %q, want %q", got, ModeNerd)
		}
	})

	t.Run("kitty without explicit NF falls through to OS font scan", func(t *testing.T) {
		xdgCfg := t.TempDir()
		kittyDir := filepath.Join(xdgCfg, "kitty")
		fontDir := t.TempDir()

		if err := os.MkdirAll(kittyDir, 0o755); err != nil {
			t.Fatal(err)
		}

		kittyConf := filepath.Join(kittyDir, "kitty.conf")
		if err := os.WriteFile(kittyConf, []byte("font_family monospace\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		env := testDetectEnv(map[string]string{
			"KITTY_WINDOW_ID": "1",
			"XDG_CONFIG_HOME": xdgCfg,
		}, fontDir)

		if got := detectModeWithEnv(env); got != ModeUnicode {
			t.Fatalf("kitty monospace without OS fonts -> %q, want %q", got, ModeUnicode)
		}

		if err := os.WriteFile(filepath.Join(fontDir, "SymbolsNerdFont-Regular.ttf"), nil, 0o644); err != nil {
			t.Fatal(err)
		}

		if got := detectModeWithEnv(env); got != ModeNerd {
			t.Fatalf("kitty monospace with OS SymbolsNerdFont -> %q, want %q", got, ModeNerd)
		}
	})

	t.Run("alacritty family Nerd Font", func(t *testing.T) {
		home := t.TempDir()
		alacrittyDir := filepath.Join(home, ".config", "alacritty")

		if err := os.MkdirAll(alacrittyDir, 0o755); err != nil {
			t.Fatal(err)
		}

		tomlCfg := "[font.normal]\nfamily = \"FiraCode Nerd Font\" # comment\n"
		if err := os.WriteFile(filepath.Join(alacrittyDir, "alacritty.toml"), []byte(tomlCfg), 0o644); err != nil {
			t.Fatal(err)
		}

		env := testDetectEnv(map[string]string{
			"ALACRITTY_SOCKET": "/tmp/alacritty.sock",
			"HOME":             home,
		})

		if got := detectModeWithEnv(env); got != ModeNerd {
			t.Fatalf("alacritty Nerd Font -> %q, want %q", got, ModeNerd)
		}
	})
}

func TestDetectModeOSFontScan(t *testing.T) {
	fontDir := t.TempDir()
	subDir := filepath.Join(fontDir, "NerdFonts")

	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(fontDir, "Roboto-Regular.ttf"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	env := testDetectEnv(map[string]string{}, fontDir)
	if got := detectModeWithEnv(env); got != ModeUnicode {
		t.Fatalf("only Roboto installed -> %q, want %q", got, ModeUnicode)
	}

	for _, name := range []string{
		"JetBrainsMonoNerdFontMono-Regular.ttf",
		"CaskaydiaCoveNFM-Regular.otf",
		"MesloLGS NF Regular.ttf",
		"HackNFP-Bold.ttf",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
				t.Fatal(err)
			}

			if got := detectModeWithEnv(testDetectEnv(map[string]string{}, dir)); got != ModeNerd {
				t.Fatalf("font file %q -> %q, want %q", name, got, ModeNerd)
			}
		})
	}
}
