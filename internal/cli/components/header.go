package components

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
	tsversion "github.com/masterkeysrd/tasksmith/internal/version"
)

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

// sandboxBannerSuffix renders the sandbox backend badge shown next to the
// workspace path in the banner. Native isolation is highlighted, an explicit
// local fallback is dimmed, and no badge is shown before a session exists.
func sandboxBannerSuffix(scheme *theme.Scheme, mode api.SandboxMode) (string, style.Style) {
	switch api.SandboxMode(strings.ToLower(strings.TrimSpace(string(mode)))) {
	case api.SandboxNative:
		return " · native sandbox", style.S().WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Secondary)
	case api.SandboxLocal:
		return " · local sandbox", style.S().WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Muted)
	default:
		return "", style.S()
	}
}

type HeaderProps struct {
	store.HeaderData
	AnimateMascot bool
}

// Header is a trail functional component rendering the startup banner:
// Left: 3-line terminal mascot
// Right: 3 session info lines:
// 1. TaskSmith <version>
// 2. <model> with <thinking> effort
// 3. <ShortenHomePath(workspace)>
// Below (optional): workspace warnings
func Header(props HeaderProps) kitex.Node {
	return headerFC.Props(props)
}

var headerFC = kitex.FC("Header", func(props HeaderProps) kitex.Node {
	scheme := theme.UseTheme()

	titleStyle := style.S().Bold(true).Foreground(scheme.Color.Agent.Brand)
	metaStyle := style.S().WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Secondary)
	dimStyle := style.S().Foreground(scheme.Color.Text.Secondary)

	version := NormalizeVersion(props.Version)
	model := cmp.Or(strings.TrimSpace(props.Model), "default")

	thinking := strings.TrimSpace(props.Thinking)
	if thinking == "" || thinking == store.ThinkingProviderDefault {
		thinking = "default"
	}

	modelThinking := fmt.Sprintf("%s with %s effort", model, thinking)
	if strings.HasPrefix(thinking, "budget ") || strings.HasPrefix(thinking, "thinking ") {
		modelThinking = fmt.Sprintf("%s · %s", model, thinking)
	}
	workspace := ShortenHomePath(props.Workspace)
	sandboxLabel, sandboxStyle := sandboxBannerSuffix(scheme, props.SandboxMode)

	line3 := []kitex.Node{
		kitex.Span.Style(dimStyle, kitex.Text(workspace)),
	}

	if props.Branch != "" {
		branch, _ := strutils.TruncateLine(props.Branch, 40, "…")
		line3 = append(line3, kitex.Span.Style(metaStyle, kitex.Text(" · "+branch)))
	}

	if sandboxLabel != "" {
		line3 = append(line3, kitex.Span.Style(sandboxStyle, kitex.Text(sandboxLabel)))
	}

	if props.IsRestricted {
		line3 = append(line3, kitex.Span.Style(
			style.S().WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Warning),
			kitex.Text(" · restricted (read-only)")))
	}

	mascot := mascotMark(mascotReady)
	if props.AnimateMascot {
		mascot = animatedMascot(mascotIdleWait)
	}
	bannerContent := []kitex.Node{
		mascot,
		kitex.Box.Style(
			style.S().
				Display(style.DisplayFlex).
				FlexDirection(style.FlexColumn),
			// Line 1: TaskSmith (bold purple) + <version> (secondary)
			kitex.Box.Style(
				style.S().
					Display(style.DisplayFlex).
					FlexDirection(style.FlexRow),
				kitex.Span.Style(
					titleStyle, kitex.Text("TaskSmith")),
				kitex.Span.Style(
					metaStyle, kitex.Text(" "+version)),
			),
			// Line 2: <model> with <thinking> effort (secondary)
			kitex.Box.Style(
				style.S().
					Display(style.DisplayFlex).
					FlexDirection(style.FlexRow),
				kitex.Span.Style(
					metaStyle, kitex.Text(modelThinking)),
			),
			// Line 3: <shortened workspace path> (tertiary) + sandbox backend
			kitex.Box.Style(
				style.S().
					Display(style.DisplayFlex).
					FlexDirection(style.FlexRow), line3...),
		),
	}

	if len(props.Warnings) == 0 {
		return kitex.Box.Style(
			style.S().
				Display(style.DisplayFlex).
				FlexDirection(style.FlexRow).
				MarginTop(1).
				MarginBottom(1), bannerContent...)
	}

	warningStyle := style.S().
		Foreground(scheme.Color.Text.Warning).
		WhiteSpace(style.WhiteSpacePre)

	warningNodes := make([]kitex.Node, 0, len(props.Warnings))
	for _, w := range props.Warnings {
		warningNodes = append(warningNodes, kitex.Box.Style(
			style.S().
				Display(style.DisplayFlex).
				FlexDirection(style.FlexRow),
			kitex.Span.Style(
				warningStyle, icon.Warning, kitex.Text(" "+w)),
		))
	}

	return kitex.Box.Style(
		style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexColumn).
			MarginTop(1).
			MarginBottom(1),
		kitex.Box.Style(
			style.S().
				Display(style.DisplayFlex).
				FlexDirection(style.FlexRow), bannerContent...),
		kitex.Box.Style(
			style.S().
				Display(style.DisplayFlex).
				FlexDirection(style.FlexColumn).
				MarginTop(1), warningNodes...),
	)
})
