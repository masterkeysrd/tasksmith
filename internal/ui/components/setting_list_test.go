package components_test

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/components"
)

func TestSettingListNavigationToggleResetAndLock(t *testing.T) {
	var toggled, reset, switched int

	items := []components.SettingItem{
		{
			ID:            "mode",
			Label:         "Default mode",
			Description:   "Default isolation backend.",
			Key:           "mode",
			Effective:     "● native",
			EffectiveTone: components.ToneSuccess,
			Override:      "native",
			Preview:       "effective: native",
			OnToggle:      func() { toggled++ },
			OnReset:       func() { reset++ },
		},
		{
			ID:           "locked",
			Label:        "Fail if unavailable",
			Description:  "Require native backend.",
			Key:          "failIfUnavailable",
			Effective:    "● on",
			Override:     "🔒 locked (global pins it)",
			LockedReason: "locked: global pins it",
			OnToggle:     func() { toggled++ },
			OnReset:      func() { reset++ },
		},
	}

	app := testutils.NewApp(t, components.SettingList.Props(components.SettingListProps{
		HeaderLabel:     "Setting",
		HeaderEffective: "Effective",
		HeaderOverride:  "Project override",
		Items:           items,
		ResetHint:       "x",
		OnSwitchScope:   func() { switched++ },
		Standalone:      true,
	}), 100, 20)

	out := app.Text()

	for _, want := range []string{
		"Setting",
		"Effective",
		"Project override",
		"❯ Default mode",
		"● native",
		"Default isolation backend.",
		"effective: native",
		"key: mode",
		"s Scope",
		"space Toggle",
		"x Reset",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}

	app.Press(key.Key{Code: ' ', Text: " "})
	app.Press(key.Key{Code: 'x', Text: "x"})
	app.Press(key.Key{Code: 's', Text: "s"})

	if toggled != 1 || reset != 1 || switched != 1 {
		t.Fatalf("unexpected counts toggled=%d reset=%d switched=%d", toggled, reset, switched)
	}

	// Move to locked item: toggle/reset must not fire.
	app.Press(key.Key{Code: key.KeyDown})
	out = app.Text()

	if !strings.Contains(out, "key: failIfUnavailable · locked: global pins it") {
		t.Fatalf("expected locked footer:\n%s", out)
	}

	app.Press(key.Key{Code: key.KeyEnter})
	app.Press(key.Key{Code: 'x', Text: "x"})

	if toggled != 1 || reset != 1 {
		t.Fatalf("locked item should not fire toggle/reset: toggled=%d reset=%d", toggled, reset)
	}
}

func TestSettingListInlineEditAndEmptyState(t *testing.T) {
	var edited string

	app := testutils.NewApp(t, components.SettingList.Props(components.SettingListProps{
		Items: []components.SettingItem{
			{
				ID:           "commit",
				Label:        "Commit attribution",
				Description:  "Git commit trailer.",
				Key:          "attribution.commit",
				Effective:    "● custom",
				Override:     "custom",
				CanEdit:      true,
				EditTitle:    "Edit Commit attribution (Project):",
				InitialValue: "Seed",
				EditHelper:   "Leave blank to disable.",
				Validate: func(v string) string {
					if strings.Contains(v, "bad") {
						return "Invalid value"
					}

					return ""
				},
				OnEdit: func(v string) { edited = v },
			},
		},
		Standalone: true,
	}), 100, 20)

	app.Press(key.Key{Code: 'e', Text: "e"})
	out := app.Text()

	if !strings.Contains(out, "Edit Commit attribution (Project):") || !strings.Contains(out, "Seed") {
		t.Fatalf("expected inline input:\n%s", out)
	}

	app.Type("bad")
	app.Press(key.Key{Code: key.KeyEnter})
	out = app.Text()

	if !strings.Contains(out, "Invalid value") || edited != "" {
		t.Fatalf("expected validation error and no edit commit:\n%s", out)
	}

	app.Press(key.Key{Code: key.KeyEscape})
	out = app.Text()

	if strings.Contains(out, "Edit Commit attribution (Project):") {
		t.Fatalf("expected inline input closed on Esc:\n%s", out)
	}

	app.Press(key.Key{Code: 'e', Text: "e"})
	app.Type("!")
	app.Press(key.Key{Code: key.KeyEnter})

	if edited != "Seed!" {
		t.Fatalf("expected edited=%q, got %q", "Seed!", edited)
	}

	emptyOut := testutils.Render(t, components.SettingList.Props(components.SettingListProps{
		EmptyText:  "No configurable settings.",
		Standalone: true,
	}), 60, 8)

	if !strings.Contains(emptyOut, "No configurable settings.") {
		t.Fatalf("expected empty text, got:\n%s", emptyOut)
	}
}
