package components

import (
	"image/color"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// AlertToneStyles holds themed styles for a single Alert tone.
type AlertToneStyles struct {
	Row     style.Style
	Column  style.Style
	IconRow style.Style
	Icon    style.Style
	Title   style.Style
}

// AlertStyles holds themed styles for Alert across all tones.
type AlertStyles struct {
	Default       AlertToneStyles
	Muted         AlertToneStyles
	Accent        AlertToneStyles
	Success       AlertToneStyles
	Warning       AlertToneStyles
	Error         AlertToneStyles
	Message       style.Style
	ContentColumn style.Style
	ContentRow    style.Style
}

// NewAlertStyles constructs AlertStyles from the active theme scheme.
func NewAlertStyles(s *theme.Scheme) AlertStyles {
	common := styles.NewCommon(s)
	base := style.S().
		Display(style.DisplayFlex).
		Width(style.Pct(100)).
		MinWidth(style.Cells(0)).
		PaddingLeft(1)
	row := base.FlexDirection(style.FlexRow)
	col := base.FlexDirection(style.FlexColumn)
	iconRow := row.AlignItems(style.AlignStart)
	contentBase := style.S().
		Display(style.DisplayFlex).
		Flex(1).
		MinWidth(style.Cells(0))

	return AlertStyles{
		Default:       newAlertToneStyles(row, col, iconRow, s.Color.Border.Default, common.Primary),
		Muted:         newAlertToneStyles(row, col, iconRow, s.Color.Border.Subtle, common.Muted),
		Accent:        newAlertToneStyles(row, col, iconRow, s.Color.Border.Accent, common.Accent),
		Success:       newAlertToneStyles(row, col, iconRow, s.Color.Border.Success, common.Success),
		Warning:       newAlertToneStyles(row, col, iconRow, s.Color.Border.Warning, common.Warning),
		Error:         newAlertToneStyles(row, col, iconRow, s.Color.Border.Error, common.Error),
		Message:       common.Secondary,
		ContentColumn: contentBase.FlexDirection(style.FlexColumn),
		ContentRow:    contentBase.FlexDirection(style.FlexRow),
	}
}

// ForTone returns the themed styles for tone, defaulting to Default.
func (s AlertStyles) ForTone(tone Tone) AlertToneStyles {
	switch tone {
	case ToneMuted:
		return s.Muted
	case ToneAccent:
		return s.Accent
	case ToneSuccess:
		return s.Success
	case ToneWarning:
		return s.Warning
	case ToneError:
		return s.Error
	default:
		return s.Default
	}
}

func newAlertToneStyles(
	row, col, iconRow style.Style,
	border color.Color,
	text style.Style,
) AlertToneStyles {
	return AlertToneStyles{
		Row:     row.BorderLeft(true, style.BorderThick, border),
		Column:  col.BorderLeft(true, style.BorderThick, border),
		IconRow: iconRow.BorderLeft(true, style.BorderThick, border),
		Icon: text.
			WhiteSpace(style.WhiteSpacePre).
			Flex(0, 0),
		Title: text.Bold(true),
	}
}

// AlertProps configures the Alert container and optional icon/title/message content.
type AlertProps struct {
	Tone         Tone
	Icon         string
	Title        string
	Message      string
	Inline       bool
	MarginBottom int
}

// Alert renders a thick left-bordered callout container for notices, errors, tips,
// and status banners. Custom children replace Title and Message when provided.
var Alert = kx.FCC("Alert", func(props AlertProps, children ...kx.Node) kx.Node {
	sheet := styles.Use(NewAlertStyles)
	tone := sheet.ForTone(props.Tone)

	body := children
	if len(body) == 0 {
		body = alertBodyNodes(props, tone, sheet)
	}

	if props.Icon != "" {
		container := tone.IconRow
		if props.MarginBottom > 0 {
			container = container.MarginBottom(props.MarginBottom)
		}

		contentStyle := sheet.ContentColumn
		if props.Inline && len(children) > 0 {
			contentStyle = sheet.ContentRow
		}

		return term.Box.Style(
			container,
			term.Span.Style(tone.Icon, kx.Text(props.Icon+" ")),
			term.Box.Style(contentStyle, body...),
		)
	}

	container := tone.Column
	if props.Inline && len(children) > 0 {
		container = tone.Row
	}

	if props.MarginBottom > 0 {
		container = container.MarginBottom(props.MarginBottom)
	}

	return term.Box.Style(container, body...)
})

func alertBodyNodes(props AlertProps, tone AlertToneStyles, sheet AlertStyles) []kx.Node {
	if props.Inline {
		titleText := props.Title
		if titleText != "" && props.Message != "" {
			titleText += ": "
		}

		return []kx.Node{
			term.Span(
				term.SpanProps{},
				kx.If(titleText != "", func() kx.Node {
					return term.Span.Style(tone.Title, kx.Text(titleText))
				}),
				kx.If(props.Message != "", func() kx.Node {
					return term.Span.Style(sheet.Message, kx.Text(props.Message))
				}),
			),
		}
	}

	return []kx.Node{
		kx.If(props.Title != "", func() kx.Node {
			return term.Span.Style(tone.Title, kx.Text(props.Title))
		}),
		kx.If(props.Message != "", func() kx.Node {
			return kx.Map(strings.Split(props.Message, "\n"), func(line string, _ int) kx.Node {
				return term.Span.Style(sheet.Message, kx.Text(line))
			})
		}),
	}
}
