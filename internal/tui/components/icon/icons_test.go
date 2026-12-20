package icon_test

import (
	"strings"
	"testing"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func allIconComponents() []struct {
	name string
	comp kx.Component[kx.NoProps]
} {
	return []struct {
		name string
		comp kx.Component[kx.NoProps]
	}{
		{"Check", icon.Check},
		{"Info", icon.Info},
		{"Warning", icon.Warning},
		{"Error", icon.Error},
		{"Sync", icon.Sync},
		{"CircleOutline", icon.CircleOutline},
		{"CircleFilled", icon.CircleFilled},
		{"TodoPending", icon.TodoPending},
		{"TodoActive", icon.TodoActive},
		{"TodoDone", icon.TodoDone},
		{"ChevronRight", icon.ChevronRight},
		{"ChevronDown", icon.ChevronDown},
		{"Calendar", icon.Calendar},
		{"History", icon.History},
		{"Robot", icon.Robot},
		{"Pencil", icon.Pencil},
		{"File", icon.File},
		{"Wrench", icon.Wrench},
		{"Package", icon.Package},
		{"Network", icon.Network},
		{"Folder", icon.Folder},
		{"AppleKeyboardCommand", icon.AppleKeyboardCommand},
		{"Plugin", icon.Plugin},
		{"Cog", icon.Cog},
		{"Shield", icon.Shield},
		{"Lock", icon.Lock},
		{"Fire", icon.Fire},
		{"Exit", icon.Exit},
		{"Checkmark", icon.Checkmark},
		{"Alert", icon.Alert},
		{"Database", icon.Database},
		{"GitBranch", icon.GitBranch},
		{"Server", icon.Server},
		{"CPU", icon.CPU},
		{"User", icon.User},
		{"MoveDown", icon.MoveDown},
		{"MoveUp", icon.MoveUp},
		{"Lightning", icon.Lightning},
		{"Plus", icon.Plus},
		{"Search", icon.Search},
		{"Directory", icon.Directory},
		{"DirectoryOpen", icon.DirectoryOpen},
		{"FontAwesomeTerminal", icon.FontAwesomeTerminal},
		{"Globe", icon.Globe},
	}
}

func isPUARune(r rune) bool {
	return (r >= 0xE000 && r <= 0xF8FF) || r >= 0xF0000
}

func TestIconsAllModes(t *testing.T) {
	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })

	for _, ic := range allIconComponents() {
		t.Run(ic.name, func(t *testing.T) {
			icon.SetMode(icon.ModeNerd)

			nerdOut := strings.TrimSpace(testutils.Render(t, ic.comp(), 4, 1))
			if nerdOut == "" {
				t.Fatalf("%s rendered empty in ModeNerd", ic.name)
			}

			icon.SetMode(icon.ModeUnicode)

			uniOut := strings.TrimSpace(testutils.Render(t, ic.comp(), 4, 1))
			if uniOut == "" {
				t.Fatalf("%s rendered empty in ModeUnicode", ic.name)
			}

			for _, r := range uniOut {
				if isPUARune(r) || r > unicode.MaxLatin1 && r > 0xFFFF {
					t.Fatalf("%s ModeUnicode rune %U is PUA or non-BMP", ic.name, r)
				}
			}

			if strings.Contains(nerdOut, "⚠") || strings.Contains(uniOut, "⚠") {
				t.Fatalf("%s rendered warning emoji: nerd=%q unicode=%q", ic.name, nerdOut, uniOut)
			}

			if w := ansi.StringWidth(uniOut); w != 1 {
				t.Fatalf("%s ModeUnicode %q display width = %d, want 1", ic.name, uniOut, w)
			}

			icon.SetMode(icon.ModeASCII)

			asciiOut := strings.TrimSpace(testutils.Render(t, ic.comp(), 4, 1))
			if asciiOut == "" {
				t.Fatalf("%s rendered empty in ModeASCII", ic.name)
			}

			for _, r := range asciiOut {
				if r > 0x7F {
					t.Fatalf("%s ModeASCII rune %U is non-ASCII", ic.name, r)
				}
			}
		})
	}
}

func TestLspKindIconModes(t *testing.T) {
	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })

	scheme := theme.Get()
	kinds := []string{
		"file",
		"module",
		"class",
		"method",
		"property",
		"constructor",
		"enum",
		"interface",
		"function",
		"variable",
		"constant",
		"struct",
		"typeparameter",
		"unknown",
	}

	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			node, _ := icon.LspKindIcon(kind, scheme)

			icon.SetMode(icon.ModeNerd)

			nerdOut := strings.TrimSpace(testutils.Render(t, node, 4, 1))
			if nerdOut == "" {
				t.Fatalf("LspKindIcon(%q) empty in ModeNerd", kind)
			}

			icon.SetMode(icon.ModeUnicode)

			uniOut := strings.TrimSpace(testutils.Render(t, node, 4, 1))
			if uniOut == "" {
				t.Fatalf("LspKindIcon(%q) empty in ModeUnicode", kind)
			}

			for _, r := range uniOut {
				if isPUARune(r) {
					t.Fatalf("LspKindIcon(%q) ModeUnicode contains PUA rune %U", kind, r)
				}
			}

			icon.SetMode(icon.ModeASCII)

			asciiOut := strings.TrimSpace(testutils.Render(t, node, 4, 1))
			if asciiOut == "" {
				t.Fatalf("LspKindIcon(%q) empty in ModeASCII", kind)
			}

			for _, r := range asciiOut {
				if r > 0x7F {
					t.Fatalf("LspKindIcon(%q) ModeASCII contains non-ASCII rune %U", kind, r)
				}
			}
		})
	}
}

func TestUseGlyphWarning(t *testing.T) {
	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })

	probe := kx.FC("Probe", func(_ kx.NoProps) kx.Node {
		return kx.Text(icon.UseGlyph(icon.WarningGlyph))
	})

	cases := []struct {
		mode icon.Mode
		want string
	}{
		{icon.ModeNerd, icon.WarningGlyph.Nerd},
		{icon.ModeUnicode, "!"},
		{icon.ModeASCII, "!"},
	}

	for _, tc := range cases {
		icon.SetMode(tc.mode)

		got := strings.TrimSpace(testutils.Render(t, probe(), 4, 1))
		if got != tc.want {
			t.Errorf("UseGlyph(WarningGlyph) in mode %q = %q, want %q", tc.mode, got, tc.want)
		}
	}
}
