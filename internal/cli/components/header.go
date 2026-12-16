package components

import (
	"cmp"
	"fmt"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
	tsversion "github.com/masterkeysrd/tasksmith/internal/version"
)

// sandboxBannerSuffix renders the sandbox backend badge shown next to the
// workspace path in the banner. Native isolation is highlighted, an explicit
// local fallback is dimmed, and no badge is shown before a session exists.
func (sheet *HeaderStyles) sandboxBannerSuffix(mode api.SandboxMode) (string, style.Style) {
	switch api.SandboxMode(strings.ToLower(strings.TrimSpace(string(mode)))) {
	case api.SandboxNative:
		return " · native sandbox", sheet.Meta
	case api.SandboxLocal:
		return " · local sandbox", sheet.Local
	default:
		return "", style.Style{}
	}
}

type HeaderStyles struct {
	Title, Meta, Workspace, Local, Warning style.Style
	WarningTitle, WarningMessage           style.Style
	Row, Column, Banner, Stack, Warnings   style.Style
}

func NewHeaderStyles(s *theme.Scheme) *HeaderStyles {
	common := styles.NewCommon(s)
	row := common.Row.Display(style.DisplayFlex)
	column := common.Column.Display(style.DisplayFlex)

	return &HeaderStyles{
		Title: style.S().
			Bold(true).
			Foreground(s.Color.Agent.Brand),
		Meta:           common.Secondary.WhiteSpace(style.WhiteSpacePre),
		Workspace:      common.Secondary,
		Local:          common.Muted.WhiteSpace(style.WhiteSpacePre),
		Warning:        common.Warning.WhiteSpace(style.WhiteSpacePre),
		WarningTitle:   common.Primary.Bold(true),
		WarningMessage: common.Secondary,
		Row:            row,
		Column:         column,
		Banner: row.
			MarginTop(1).
			MarginBottom(1),
		Stack: column.
			Width(style.Pct(100)).
			MinWidth(style.Cells(0)).
			MarginTop(1).
			MarginBottom(1),
		Warnings: column.
			Width(style.Pct(100)).
			MinWidth(style.Cells(0)).
			MarginTop(1),
	}
}

type HeaderProps struct {
	state.HeaderData
	AnimateMascot bool
}

// Header is a trail functional component rendering the startup banner:
// Left: 3-line terminal mascot
// Right: 3 session info lines:
// 1. TaskSmith <version>
// 2. <model> with <thinking> effort
// 3. <home-shortened workspace>
// Below (optional): workspace warnings
var Header = kx.FC("Header", func(props HeaderProps) kx.Node {
	sheet := styles.Use(NewHeaderStyles)

	version := NormalizeVersion(props.Version)
	model := cmp.Or(strings.TrimSpace(props.Model), "default")

	thinking := strings.TrimSpace(props.Thinking)
	if thinking == "" || thinking == state.ThinkingProviderDefault {
		thinking = "default"
	}

	modelThinking := fmt.Sprintf("%s with %s effort", model, thinking)
	if strings.HasPrefix(thinking, "budget ") || strings.HasPrefix(thinking, "thinking ") {
		modelThinking = fmt.Sprintf("%s · %s", model, thinking)
	}
	workspace := format.ShortenHomePath(props.Workspace)
	sandboxLabel, sandboxStyle := sheet.sandboxBannerSuffix(props.SandboxMode)

	line3 := []kx.Node{
		term.Span.Style(sheet.Workspace, kx.Text(workspace)),
	}

	if props.Branch != "" {
		branch, _ := strutils.TruncateLine(props.Branch, 40, "…")
		line3 = append(line3, term.Span.Style(sheet.Meta, kx.Text(" · "+branch)))
	}

	if sandboxLabel != "" {
		line3 = append(line3, term.Span.Style(sandboxStyle, kx.Text(sandboxLabel)))
	}

	if props.IsRestricted {
		line3 = append(line3, term.Span.Style(
			sheet.Warning,
			kx.Text(" · restricted (read-only)")))
	}

	mascot := MascotMark.Props(MascotMarkProps{Pose: mascotReady})
	if props.AnimateMascot {
		mascot = AnimatedMascot.Props(AnimatedMascotProps{IdleWait: mascotIdleWait})
	}
	bannerContent := []kx.Node{
		mascot,
		term.Box.Style(
			sheet.Column,
			// Line 1: TaskSmith (bold purple) + <version> (secondary)
			term.Box.Style(
				sheet.Row,
				term.Span.Style(
					sheet.Title, kx.Text("TaskSmith")),
				term.Span.Style(
					sheet.Meta, kx.Text(" "+version)),
			),
			// Line 2: <model> with <thinking> effort (secondary)
			term.Box.Style(
				sheet.Row,
				term.Span.Style(
					sheet.Meta, kx.Text(modelThinking)),
			),
			// Line 3: <shortened workspace path> (tertiary) + sandbox backend
			term.Box.Style(sheet.Row, line3...),
		),
	}

	if len(props.Warnings) == 0 {
		return term.Box.Style(sheet.Banner, bannerContent...)
	}

	return term.Box.Style(
		sheet.Stack,
		term.Box.Style(sheet.Row, bannerContent...),
		term.Box.Style(
			sheet.Warnings,
			kx.Map(props.Warnings, func(w string, i int) kx.Node {
				marginBottom := 0
				if i < len(props.Warnings)-1 {
					marginBottom = 1
				}

				title, message, hasBody := strings.Cut(w, "\n")
				if !hasBody {
					return uicomponents.Alert.Props(uicomponents.AlertProps{
						Tone:         uicomponents.ToneWarning,
						Message:      w,
						MarginBottom: marginBottom,
					})
				}

				return uicomponents.Alert.Props(
					uicomponents.AlertProps{
						Tone:         uicomponents.ToneWarning,
						MarginBottom: marginBottom,
					},
					term.Span.Style(sheet.WarningTitle, kx.Text(title)),
					term.Span.Style(sheet.WarningMessage, kx.Text(message)),
				)
			}),
		),
	)
})

// NormalizeVersion ensures a version string starts with 'v' and defaults to build info or "v0.0.0-dev".
func NormalizeVersion(version string) string {
	return tsversion.Normalize(version)
}
