package components

import (
	"cmp"
	"fmt"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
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
	Update, UpdateIcon, UpdateText         style.Style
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
		Update: row.
			Width(style.Pct(100)).
			MinWidth(style.Cells(0)).
			MarginTop(1),
		UpdateIcon: style.S().
			Foreground(s.Color.Text.Info).
			Flex(0, 0).
			WhiteSpace(style.WhiteSpacePre),
		UpdateText: common.Secondary.
			Flex(1, 1).
			MinWidth(style.Cells(0)).
			WhiteSpace(style.WhiteSpacePreWrap),
		Row:    row,
		Column: column,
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
		ui.Span.Style(sheet.Workspace, kx.Text(workspace)),
	}

	if props.Branch != "" {
		branch, _ := strutils.TruncateLine(props.Branch, 40, "…")
		line3 = append(line3, ui.Span.Style(sheet.Meta, kx.Text(" · "+branch)))
	}

	if sandboxLabel != "" {
		line3 = append(line3, ui.Span.Style(sandboxStyle, kx.Text(sandboxLabel)))
	}

	if props.IsRestricted {
		line3 = append(line3, ui.Span.Style(
			sheet.Warning,
			kx.Text(" · restricted (read-only)")))
	}

	mascot := MascotMark.Props(MascotMarkProps{Pose: mascotReady})
	if props.AnimateMascot {
		mascot = AnimatedMascot.Props(AnimatedMascotProps{IdleWait: mascotIdleWait})
	}
	bannerContent := []kx.Node{
		mascot,
		ui.Box.Style(
			sheet.Column,
			// Line 1: TaskSmith (bold purple) + <version> (secondary)
			ui.Box.Style(
				sheet.Row,
				ui.Span.Style(
					sheet.Title, kx.Text("TaskSmith")),
				ui.Span.Style(
					sheet.Meta, kx.Text(" "+version)),
			),
			// Line 2: <model> with <thinking> effort (secondary)
			ui.Box.Style(
				sheet.Row,
				ui.Span.Style(
					sheet.Meta, kx.Text(modelThinking)),
			),
			// Line 3: <shortened workspace path> (tertiary) + sandbox backend
			ui.Box.Style(sheet.Row, line3...),
		),
	}

	updateNotice := strings.TrimSpace(props.UpdateNotice)
	if updateNotice == "" && len(props.Warnings) == 0 {
		return ui.Box.Style(sheet.Banner, bannerContent...)
	}

	return ui.Box.Style(
		sheet.Stack,
		ui.Box.Style(sheet.Row, bannerContent...),
		kx.If(updateNotice != "", func() kx.Node {
			return ui.Box.Style(
				sheet.Update,
				ui.Span.Style(sheet.UpdateIcon, icon.Info(), kx.Text(" ")),
				ui.Span.Style(sheet.UpdateText, kx.Text(updateNotice)),
			)
		}),
		kx.If(len(props.Warnings) > 0, func() kx.Node {
			return ui.Box.Style(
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
						ui.Span.Style(sheet.WarningTitle, kx.Text(title)),
						ui.Span.Style(sheet.WarningMessage, kx.Text(message)),
					)
				}),
			)
		}),
	)
})

// NormalizeVersion ensures a version string starts with 'v' and defaults to build info or "v0.0.0-dev".
func NormalizeVersion(version string) string {
	return tsversion.Normalize(version)
}
