package components

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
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
		Meta:      common.Secondary.WhiteSpace(style.WhiteSpacePre),
		Workspace: common.Secondary,
		Local:     common.Muted.WhiteSpace(style.WhiteSpacePre),
		Warning:   common.Warning.WhiteSpace(style.WhiteSpacePre),
		Row:       row,
		Column:    column,
		Banner: row.
			MarginTop(1).
			MarginBottom(1),
		Stack: column.
			MarginTop(1).
			MarginBottom(1),
		Warnings: column.MarginTop(1),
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
// 3. <ShortenHomePath(workspace)>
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
	workspace := ShortenHomePath(props.Workspace)
	sandboxLabel, sandboxStyle := sheet.sandboxBannerSuffix(props.SandboxMode)

	line3 := []kx.Node{
		kx.Span.Style(sheet.Workspace, kx.Text(workspace)),
	}

	if props.Branch != "" {
		branch, _ := strutils.TruncateLine(props.Branch, 40, "…")
		line3 = append(line3, kx.Span.Style(sheet.Meta, kx.Text(" · "+branch)))
	}

	if sandboxLabel != "" {
		line3 = append(line3, kx.Span.Style(sandboxStyle, kx.Text(sandboxLabel)))
	}

	if props.IsRestricted {
		line3 = append(line3, kx.Span.Style(
			sheet.Warning,
			kx.Text(" · restricted (read-only)")))
	}

	mascot := MascotMark.Props(MascotMarkProps{Pose: mascotReady})
	if props.AnimateMascot {
		mascot = AnimatedMascot.Props(AnimatedMascotProps{IdleWait: mascotIdleWait})
	}
	bannerContent := []kx.Node{
		mascot,
		kx.Box.Style(
			sheet.Column,
			// Line 1: TaskSmith (bold purple) + <version> (secondary)
			kx.Box.Style(
				sheet.Row,
				kx.Span.Style(
					sheet.Title, kx.Text("TaskSmith")),
				kx.Span.Style(
					sheet.Meta, kx.Text(" "+version)),
			),
			// Line 2: <model> with <thinking> effort (secondary)
			kx.Box.Style(
				sheet.Row,
				kx.Span.Style(
					sheet.Meta, kx.Text(modelThinking)),
			),
			// Line 3: <shortened workspace path> (tertiary) + sandbox backend
			kx.Box.Style(sheet.Row, line3...),
		),
	}

	if len(props.Warnings) == 0 {
		return kx.Box.Style(sheet.Banner, bannerContent...)
	}

	warningNodes := make([]kx.Node, 0, len(props.Warnings))
	for _, w := range props.Warnings {
		warningNodes = append(warningNodes, kx.Box.Style(
			sheet.Row,
			kx.Span.Style(sheet.Warning, icon.Warning, kx.Text(" "+w)),
		))
	}

	return kx.Box.Style(
		sheet.Stack,
		kx.Box.Style(sheet.Row, bannerContent...),
		kx.Box.Style(sheet.Warnings, warningNodes...),
	)
})

// NormalizeVersion ensures a version string starts with 'v' and defaults to build info or "v0.0.0-dev".
func NormalizeVersion(version string) string {
	return tsversion.Normalize(version)
}

// ShortenHomePath replaces a leading user home directory with "~".
func ShortenHomePath(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	home = filepath.Clean(home)

	cleaned := filepath.Clean(path)
	if cleaned == home {
		return "~"
	}

	if strings.HasPrefix(cleaned, home+string(filepath.Separator)) {
		return "~" + cleaned[len(home):]
	}

	return path
}
