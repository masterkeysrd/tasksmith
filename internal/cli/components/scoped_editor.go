package components

import (
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// ScopedEditorShellStyles holds themed styles for [ScopedEditorShell] and [ScopedFileHeader].
type ScopedEditorShellStyles struct {
	Title style.Style
	Muted style.Style
}

// NewScopedEditorShellStyles constructs [ScopedEditorShellStyles] from the active theme scheme.
func NewScopedEditorShellStyles(s *theme.Scheme) ScopedEditorShellStyles {
	common := styles.NewCommon(s)
	pre := style.WhiteSpacePre

	return ScopedEditorShellStyles{
		Title: style.S().
			Foreground(s.Color.Icon.Primary).
			Bold(true).
			WhiteSpace(pre),
		Muted: common.Muted.WhiteSpace(pre),
	}
}

// ScopedEditorContext passes the active scope and layout metrics to each tab in [ScopedEditorShell].
type ScopedEditorContext struct {
	Scope       api.PermissionScope
	ScopeTitle  string
	Width       int
	Height      int
	SwitchScope func()
}

// ScopedTab defines one tab inside [ScopedEditorShell].
type ScopedTab struct {
	Label     string
	LabelFunc func(ScopedEditorContext) string
	HideScope bool
	Content   func(ScopedEditorContext) kx.Node
}

// ScopedEditorShellProps defines the properties for [ScopedEditorShell].
type ScopedEditorShellProps struct {
	Title        string
	Saving       bool
	ErrorMessage string
	Tabs         []ScopedTab
	OnClearError func()
	OnClose      func()
}

// ScopedEditorShell renders a tabbed Project/Global configuration editor
// inside [uicomponents.Tabs] with scope state, tab meta badges, error banner,
// and close footer bindings.
var ScopedEditorShell = kx.FC("ScopedEditorShell", func(props ScopedEditorShellProps) kx.Node {
	sheet := styles.Use(NewScopedEditorShellStyles)
	winSize := term.UseViewportSize()
	scopeIndex, setScopeIndex := kx.UseState(0)

	activeScope := api.ScopeProject
	scopeTitle := "Project"

	if scopeIndex() == 1 {
		activeScope = api.ScopeGlobal
		scopeTitle = "Global"
	}

	var contentWidth int
	if winSize.Width > 0 {
		contentWidth = max(int(winSize.Width)-6, 24)
	}

	clearError := func() {
		if props.OnClearError != nil {
			props.OnClearError()
		}
	}

	ctx := ScopedEditorContext{
		Scope:      activeScope,
		ScopeTitle: scopeTitle,
		Width:      contentWidth,
		Height:     int(winSize.Height),
		SwitchScope: func() {
			setScopeIndex(1 - scopeIndex())
			clearError()
		},
	}

	tabs := make([]uicomponents.Tab, len(props.Tabs))
	for i, t := range props.Tabs {
		tab := t

		label := tab.Label
		if tab.LabelFunc != nil {
			label = tab.LabelFunc(ctx)
		}

		tabs[i] = uicomponents.Tab{
			Label: label,
			Meta:  ScopedTabMeta(!tab.HideScope, scopeTitle, props.Saving),
			Content: func() kx.Node {
				if tab.Content == nil {
					return nil
				}

				return tab.Content(ctx)
			},
		}
	}

	title := props.Title
	if contentWidth > 0 {
		title, _ = strutils.TruncateLine(title, contentWidth, "…")
	}

	return uicomponents.Tabs.Props(uicomponents.TabsProps{
		Header:      term.Box(term.BoxProps{}, term.Span.Style(sheet.Title, kx.Text(title))),
		Error:       props.ErrorMessage,
		ArrowKeys:   true,
		SwitchHint:  "←/→",
		SwitchLabel: "Tab",
		Numbered:    true,
		OnChange: func(int) {
			clearError()
		},
		FooterActions: []uicomponents.KeyAction{
			{Keys: []string{"esc", "escape"}, Label: "Close", OnPress: props.OnClose},
		},
		Tabs: tabs,
	})
})

// ScopedFileHeader renders a home-shortened "File: <path>" line when path is non-empty.
func ScopedFileHeader(path string, width int) kx.Node {
	if path == "" {
		return nil
	}

	return scopedFileHeaderView.Props(scopedFileHeaderProps{
		Path:  path,
		Width: width,
	})
}

type scopedFileHeaderProps struct {
	Path  string
	Width int
}

var scopedFileHeaderView = kx.FC("ScopedFileHeader", func(props scopedFileHeaderProps) kx.Node {
	sheet := styles.Use(NewScopedEditorShellStyles)
	line := "File: " + format.ShortenHomePath(props.Path)

	if props.Width > 0 {
		line, _ = strutils.TruncateLine(line, props.Width, "…")
	}

	return term.Box(term.BoxProps{}, term.Span.Style(sheet.Muted, kx.Text(line)))
})

// ScopedTabMeta formats the tab-strip metadata showing the active scope and
// saving indicator.
func ScopedTabMeta(showScope bool, scopeTitle string, saving bool) string {
	var parts []string

	if showScope {
		projectLabel := "Project"
		globalLabel := "[Global]"

		if scopeTitle == "Project" {
			projectLabel = "[Project]"
			globalLabel = "Global"
		}

		parts = append(parts, "scope: "+projectLabel+" · "+globalLabel)
	}

	if saving {
		parts = append(parts, "saving…")
	}

	return strings.Join(parts, "  · ")
}
