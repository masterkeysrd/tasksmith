package components

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// SectionedKVStyles holds themed styles for [SectionedKV].
type SectionedKVStyles struct {
	Common    styles.Common
	Outer     style.Style
	Row       style.Style
	Heading   style.Style
	Secondary style.Style
	Muted     style.Style
}

// NewSectionedKVStyles constructs [SectionedKVStyles] from the active theme scheme.
func NewSectionedKVStyles(s *theme.Scheme) SectionedKVStyles {
	common := styles.NewCommon(s)
	pre := style.WhiteSpacePre

	return SectionedKVStyles{
		Common: common,
		Outer:  common.Column.Width(style.Pct(100)),
		Row:    common.Row,
		Heading: style.S().
			Foreground(s.Color.Icon.Primary).
			Bold(true).
			WhiteSpace(pre),
		Secondary: common.Secondary.WhiteSpace(pre),
		Muted:     common.Muted.WhiteSpace(pre),
	}
}

// SectionSpan renders a toned text segment within a [SectionRow].
type SectionSpan struct {
	Text string
	Tone Tone
}

// SectionRow represents one rendered line inside a [KVSection]: either a
// key-value row (Key + Value + optional Suffix), multi-span text (Spans), or a
// plain/bulleted text line (Text).
type SectionRow struct {
	Key        string
	Value      string
	Tone       Tone
	Suffix     string
	SuffixTone Tone
	Text       string
	Spans      []SectionSpan
	Indent     int
}

// KVSection groups a heading title with its rows inside [SectionedKV].
type KVSection struct {
	Title string
	Rows  []SectionRow
}

// SectionedKVProps defines the properties for the [SectionedKV] component.
type SectionedKVProps struct {
	Sections      []KVSection
	MinLabelWidth int
	MaxHeight     int
	Width         int
	EmptyText     string
	Bindings      []KeyBinding
	Standalone    bool
}

// SectionedKV renders read-only titled key-value and text sections inside a
// [ScrollViewer] with keyboard scrolling and optional [UseTabChrome] hints.
var SectionedKV = kx.FC("SectionedKV", func(props SectionedKVProps) kx.Node {
	sheet := styles.Use(NewSectionedKVStyles)
	winSize := term.UseViewportSize()
	scrollPos, setScrollPos := kx.UseState(0)

	width := resolveSettingWidth(props.Width, int(winSize.Width))
	maxHeight := resolveSectionedMaxHeight(props.MaxHeight, int(winSize.Height))
	labelWidth := computeSectionLabelWidth(props.Sections, props.MinLabelWidth)

	lines := buildSectionLines(props.Sections, labelWidth)
	totalLines := len(lines)

	var chromeActions []KeyAction
	if !props.Standalone {
		chromeActions = []KeyAction{
			{Hint: "↑/↓", Label: "Scroll"},
			{Hint: "pgup/pgdn", Label: "Page"},
		}
	}

	UseTabChrome(TabChrome{
		Actions:  chromeActions,
		LockKeys: props.Standalone,
	})

	var scrollBindings []KeyBinding
	if props.Standalone {
		scrollBindings = props.Bindings
	}

	pos := min(scrollPos(), max(0, totalLines-maxHeight))
	end := min(totalLines, pos+maxHeight)

	body := kx.Map(lines, func(spans []renderedSpan, _ int) kx.Node {
		if len(spans) == 0 {
			return term.Box(term.BoxProps{}, term.Span.Style(sheet.Muted, kx.Text(" ")))
		}

		return term.Box.Style(
			sheet.Row,
			kx.Map(truncateSectionSpans(spans, width), func(sp renderedSpan, _ int) kx.Node {
				st := sp.tone.textStyle(sheet.Common).WhiteSpace(style.WhiteSpacePre)

				switch {
				case sp.heading:
					st = sheet.Heading
				case sp.keyLabel:
					st = sheet.Secondary
				}

				return term.Span.Style(st, kx.Text(sp.text))
			}),
		)
	})

	var emptyText string
	if len(lines) == 0 {
		emptyText = props.EmptyText
	}

	return term.Box.Style(
		sheet.Outer,
		ScrollViewer.Props(ScrollViewerProps{
			MaxHeight: maxHeight,
			EmptyText: emptyText,
			OnScroll:  setScrollPos,
			Bindings:  scrollBindings,
		}, body),
		kx.If(totalLines > maxHeight, func() kx.Node {
			return term.Box(
				term.BoxProps{},
				term.Span.Style(sheet.Muted, kx.Textf("lines %d-%d of %d", pos+1, end, totalLines)),
			)
		}),
	)
})

type renderedSpan struct {
	text     string
	tone     Tone
	heading  bool
	keyLabel bool
}

func resolveSectionedMaxHeight(propHeight, viewportHeight int) int {
	if propHeight > 0 {
		return propHeight
	}

	if viewportHeight > 0 {
		return max(viewportHeight-8, 4)
	}

	return 20
}

func computeSectionLabelWidth(sections []KVSection, minWidth int) int {
	w := minWidth

	for _, sec := range sections {
		for _, r := range sec.Rows {
			if r.Key == "" {
				continue
			}

			keyText := formatSectionKey(r.Key)
			w = max(w, ansi.StringWidth(keyText)+2)
		}
	}

	return w
}

func formatSectionKey(key string) string {
	if key == "" || strings.HasSuffix(key, ":") {
		return key
	}

	return key + ":"
}

func buildSectionLines(sections []KVSection, labelWidth int) [][]renderedSpan {
	var lines [][]renderedSpan

	for i, sec := range sections {
		if i > 0 {
			lines = append(lines, nil)
		}

		if sec.Title != "" {
			lines = append(lines, []renderedSpan{{text: sec.Title, heading: true}})
		}

		for _, r := range sec.Rows {
			lines = append(lines, buildSectionRowSpans(r, labelWidth))
		}
	}

	return lines
}

func buildSectionRowSpans(r SectionRow, labelWidth int) []renderedSpan {
	indent := ""
	if r.Indent > 0 {
		indent = strings.Repeat(" ", r.Indent)
	}

	if r.Key != "" {
		keyText := formatSectionKey(r.Key)
		spans := []renderedSpan{
			{text: indent + padCell(keyText, labelWidth), keyLabel: true},
			{text: r.Value, tone: r.Tone},
		}

		if r.Suffix != "" {
			spans = append(spans, renderedSpan{text: r.Suffix, tone: r.SuffixTone})
		}

		return spans
	}

	if len(r.Spans) > 0 {
		spans := make([]renderedSpan, 0, len(r.Spans)+1)
		if indent != "" {
			spans = append(spans, renderedSpan{text: indent, tone: ToneMuted})
		}

		for _, sp := range r.Spans {
			spans = append(spans, renderedSpan{text: sp.Text, tone: sp.Tone})
		}

		return spans
	}

	return []renderedSpan{{text: indent + r.Text, tone: r.Tone}}
}

func truncateSectionSpans(spans []renderedSpan, maxBytes int) []renderedSpan {
	if maxBytes <= 0 {
		return spans
	}

	total := 0
	for _, sp := range spans {
		total += len(sp.text)
	}

	if total <= maxBytes {
		return spans
	}

	out := make([]renderedSpan, 0, len(spans))
	used := 0

	for _, sp := range spans {
		if used+len(sp.text) <= maxBytes {
			out = append(out, sp)
			used += len(sp.text)

			continue
		}

		rem := maxBytes - used
		if rem <= 0 {
			sp.text = "…"
		} else {
			prefix, _ := strutils.TruncateBytes(sp.text, rem)
			sp.text = fmt.Sprintf("%s…", prefix)
		}

		out = append(out, sp)

		break
	}

	return out
}
