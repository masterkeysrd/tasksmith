package components

import (
	"fmt"
	"image/color"
	"path"
	"path/filepath"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type MessageToolStyles struct {
	Agents                                            [8]style.Style
	Fixed, Verb, Primary, Secondary, Info             style.Style
	Success, Running, Error, Added, Removed           style.Style
	ErrorDetail, WarningDetail, TargetDetail, Command style.Style
	TargetName, WrappedDetail                         style.Style
	Row, ClippedRow, Column                           style.Style
}

func NewMessageToolStyles(s *theme.Scheme) *MessageToolStyles {
	common := styles.NewCommon(s)
	fixed := style.S().
		Flex(0, 0).
		WhiteSpace(style.WhiteSpacePre)
	detail := style.S().
		Flex(0, 1).
		MinWidth(style.Cells(0)).
		WhiteSpace(style.WhiteSpacePre).
		Overflow(style.OverflowHidden).
		TextOverflow(style.TextOverflowEllipsis)
	row := common.Row.
		Display(style.DisplayFlex).
		Width(style.Pct(100)).
		MaxWidth(style.Pct(100)).
		MinWidth(style.Cells(0))

	verb := fixed.
		Bold(true).
		Foreground(s.Color.Text.Accent)

	var agents [8]style.Style
	for i, c := range subagentPalette(s) {
		agents[i] = verb.Foreground(c)
	}

	return &MessageToolStyles{
		Agents:        agents,
		Fixed:         fixed,
		Verb:          verb,
		Primary:       fixed.Foreground(s.Color.Text.Primary),
		Secondary:     fixed.Foreground(s.Color.Text.Secondary),
		Info:          fixed.Foreground(s.Color.Text.Info),
		Success:       fixed.Foreground(s.Color.Text.Success),
		Running:       fixed.Foreground(s.Color.Icon.Primary),
		Error:         fixed.Foreground(s.Color.Text.Error),
		Added:         fixed.Foreground(s.Color.Diff.AddedText),
		Removed:       fixed.Foreground(s.Color.Diff.RemovedText),
		ErrorDetail:   detail.Foreground(s.Color.Text.Error),
		WarningDetail: detail.Foreground(s.Color.Text.Warning),
		TargetDetail:  detail.Foreground(s.Color.Text.Primary),
		TargetName:    detail.WhiteSpace(style.WhiteSpaceNoWrap).Foreground(s.Color.Text.Primary),
		WrappedDetail: common.Secondary.
			Flex(1, 1).
			MinWidth(style.Cells(0)).
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		Command:    detail.Foreground(s.Color.Text.Secondary),
		Row:        row,
		ClippedRow: row.Overflow(style.OverflowHidden),
		Column: common.Column.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			MinWidth(style.Cells(0)),
	}
}

type ToolWidgetFrameProps struct {
	Tool     state.ToolPart
	Sublines []*ToolSublineData
}

var ToolWidgetFrame = kx.FCC("ToolWidgetFrame", func(
	props ToolWidgetFrameProps,
	headerNodes ...kx.Node,
) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	headerNodes = append(headerNodes, ToolAutoApprovedBadge.Props(MessageToolProps{Tool: props.Tool}))
	headerRow := ui.Box.Style(sheet.ClippedRow, headerNodes...)

	var activeSubs []*ToolSublineData

	for _, sub := range props.Sublines {
		if sub != nil && len(sub.Nodes) > 0 {
			activeSubs = append(activeSubs, sub)
		}
	}

	if errSubline := toolErrorSubline(props.Tool, sheet); errSubline != nil {
		activeSubs = append(activeSubs, errSubline)
	}

	if len(activeSubs) == 0 {
		return headerRow
	}

	rows := make([]kx.Node, 0, len(activeSubs)+1)
	rows = append(rows, headerRow)

	for i, sub := range activeSubs {
		prefix := toolSublineMidPrefix
		contPrefix := toolSublineMidCont

		if i == len(activeSubs)-1 {
			prefix = toolSublineLastPrefix
			contPrefix = toolSublineLastCont
		}

		rows = append(rows, ToolSubline.Props(ToolSublineProps{
			Subline:    sub,
			Prefix:     prefix,
			ContPrefix: contPrefix,
		}))
	}

	return ui.Box.Style(sheet.Column, rows...)
})

const (
	toolSublineMidPrefix  = "  ├  "
	toolSublineLastPrefix = "  ⎿  "
	toolSublineMidCont    = "  │  "
	toolSublineLastCont   = "     "
)

type ToolSublineData struct {
	PrefixColor color.Color
	Nodes       []kx.Node
	ExtraLines  [][]kx.Node
	Wrap        bool
}

type ToolSublineProps struct {
	Subline    *ToolSublineData
	Prefix     string
	ContPrefix string
}

var ToolSubline = kx.FC("ToolSubline", func(props ToolSublineProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	sub := props.Subline

	prefixStyle := sheet.Secondary
	if sub.PrefixColor != nil {
		prefixStyle = sheet.Fixed.Foreground(sub.PrefixColor)
	}

	rowStyle := sheet.ClippedRow
	if sub.Wrap {
		rowStyle = sheet.Row
	}

	children := make([]kx.Node, 0, len(sub.Nodes)+1)
	children = append(children, ui.Span.Style(
		prefixStyle, kx.Text(props.Prefix)))
	children = append(children, sub.Nodes...)

	firstRow := ui.Box.Style(rowStyle, children...)
	if len(sub.ExtraLines) == 0 {
		return firstRow
	}

	rows := make([]kx.Node, 0, len(sub.ExtraLines)+1)
	rows = append(rows, firstRow)

	for _, line := range sub.ExtraLines {
		lineChildren := make([]kx.Node, 0, len(line)+1)
		lineChildren = append(lineChildren, ui.Span.Style(prefixStyle, kx.Text(props.ContPrefix)))
		lineChildren = append(lineChildren, line...)
		rows = append(rows, ui.Box.Style(rowStyle, lineChildren...))
	}

	return ui.Box.Style(sheet.Column, rows...)
})

type ToolSuffixProps struct {
	Text string
}

var ToolSuffix = kx.FC("ToolSuffix", func(props ToolSuffixProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)

	if props.Text == "" {
		return nil
	}

	return ui.Span.Style(sheet.Secondary, kx.Text(props.Text))
})

type ToolDiffStatsProps struct {
	Additions    int
	Deletions    int
	Replacements int
}

var ToolDiffStats = kx.FC("ToolDiffStats", func(props ToolDiffStatsProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)

	hasLines := props.Additions > 0 || props.Deletions > 0

	hasRepl := props.Replacements > 1
	if !hasLines && !hasRepl {
		return nil
	}

	showAdd := props.Additions > 0 || (props.Deletions > 0 && props.Replacements > 0)
	showDel := props.Deletions > 0 || (props.Additions > 0 && props.Replacements > 0)

	return kx.Fragment(
		ui.Span.Style(sheet.Secondary, kx.Text(" (")),
		kx.If(showAdd, func() kx.Node {
			return ui.Span.Style(sheet.Added, kx.Textf("+%d", props.Additions))
		}),
		kx.If(showAdd && showDel, func() kx.Node {
			return ui.Span.Style(sheet.Secondary, kx.Text(" "))
		}),
		kx.If(showDel, func() kx.Node {
			return ui.Span.Style(sheet.Removed, kx.Textf("-%d", props.Deletions))
		}),
		kx.If(hasLines && hasRepl, func() kx.Node {
			return ui.Span.Style(sheet.Secondary, kx.Text(", "))
		}),
		kx.If(hasRepl, func() kx.Node {
			return ui.Span.Style(sheet.Secondary, kx.Textf("%d replacements", props.Replacements))
		}),
		ui.Span.Style(sheet.Secondary, kx.Text(")")),
	)
})

var ToolAutoApprovedBadge = kx.FC("ToolAutoApprovedBadge", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)

	if toolPermissionReview(props.Tool) == nil {
		return nil
	}

	return ui.Span.Style(sheet.Info, kx.Text(" [Auto-approved]"))
})

var ViewToolWidget = kx.FC("ViewToolWidget", func(props MessageToolProps) kx.Node {
	scheme := theme.UseTheme()
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := tool.Input[api.ViewInput]()
	output := tool.Output[api.ViewOutput]()

	path := input.Path
	if output.Path != "" {
		path = output.Path
	}

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Reading"
	if tool.Status == state.ToolSucceeded || failed {
		verb = "Read"
	}

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	hasTarget := path != ""
	headerNodes := toolHeaderNodes(sheet, status, verb, hasTarget)

	if hasTarget {
		headerNodes = append(headerNodes, toolPathNodes(sheet, path, false)...)
	}

	var suffix string

	if output.MimeType != "" {
		parts := []string{output.MimeType}
		if output.ByteSize > 0 {
			parts = append(parts, format.Bytes(output.ByteSize))
		}

		if output.Pages != "" {
			parts = append(parts, "pages "+output.Pages)
		}

		if output.Omitted {
			parts = append(parts, "omitted")
		}
		suffix = " (" + strings.Join(parts, ", ") + ")"
	} else if output.StartLine > 0 &&
		output.EndLine > 0 &&
		output.TotalLines > 0 &&
		(output.StartLine > 1 ||
			output.EndLine < output.TotalLines) {
		suffix = fmt.Sprintf(" (lines %d-%d of %d)", output.StartLine, output.EndLine, output.TotalLines)
	} else if input.Offset > 0 && input.Limit > 0 {
		suffix = fmt.Sprintf(" (lines %d-%d)", input.Offset, input.Offset+input.Limit-1)
	} else if input.Offset > 0 {
		suffix = fmt.Sprintf(" (from line %d)", input.Offset)
	} else if input.Limit > 0 {
		suffix = fmt.Sprintf(" (first %d lines)", input.Limit)
	} else if output.TotalLines > 0 {
		suffix = fmt.Sprintf(" (%d lines)", output.TotalLines)
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: suffix}))

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	var warnSubline *ToolSublineData
	if toolErrorSubline(tool, sheet) == nil && output.Omitted && output.Content != "" {
		warnSubline = &ToolSublineData{
			PrefixColor: scheme.Color.Text.Warning,
			Nodes: []kx.Node{
				ui.Span.Style(sheet.WarningDetail, kx.Text(output.Content)),
			},
		}
	}

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{
		Tool:     tool,
		Sublines: []*ToolSublineData{warnSubline},
	}, headerNodes...)
})

var LsToolWidget = kx.FC("LsToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := tool.Input[api.LsInput]()
	output := tool.Output[api.LsOutput]()

	path := input.Path
	if output.Path != "" {
		path = output.Path
	}

	if strings.TrimSpace(path) == "" {
		path = "."
	}

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Listing"
	if tool.Status == state.ToolSucceeded || failed {
		verb = "Listed"
	}

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	headerNodes := toolHeaderNodes(sheet, status, verb, true)
	headerNodes = append(headerNodes, toolPathNodes(sheet, path, true)...)

	var suffix string

	if tool.Response != nil && !tool.Response.IsError {
		n := len(output.Entries)

		entryStr := fmt.Sprintf("%d entries", n)
		if n == 1 {
			entryStr = "1 entry"
		}

		parts := []string{entryStr}
		if input.Recursive {
			parts = append(parts, "recursive")
		}

		if output.Truncated {
			parts = append(parts, "truncated")
		}
		suffix = " (" + strings.Join(parts, ", ") + ")"
	} else if input.Recursive {
		suffix = " (recursive)"
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: suffix}))

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

var GlobToolWidget = kx.FC("GlobToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := tool.Input[api.GlobInput]()
	output := tool.Output[api.GlobOutput]()

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Matching"
	if tool.Status == state.ToolSucceeded || failed {
		verb = "Matched"
	}

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	hasTarget := input.Pattern != "" || (input.Path != "" && input.Path != ".")
	headerNodes := toolHeaderNodes(sheet, status, verb, hasTarget)

	if input.Pattern != "" {
		patternSpan := ui.Span.Style(sheet.Primary, kx.Text(input.Pattern))
		headerNodes = append(headerNodes, patternSpan)
	}

	if input.Path != "" && input.Path != "." {
		inSpan := ui.Span.Style(sheet.Secondary, kx.Text(" in "))
		headerNodes = append(headerNodes, inSpan)
		headerNodes = append(headerNodes, toolPathNodes(sheet, input.Path, true)...)
	}

	var suffix string

	if tool.Response != nil && !tool.Response.IsError {
		n := len(output.Matches)

		fileStr := fmt.Sprintf("%d files", n)
		if n == 1 {
			fileStr = "1 file"
		}

		if output.Truncated {
			fileStr += ", truncated"
		}
		suffix = " (" + fileStr + ")"
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: suffix}))

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

var GrepToolWidget = kx.FC("GrepToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := tool.Input[api.GrepInput]()
	output := tool.Output[api.GrepOutput]()

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Searching"
	if tool.Status == state.ToolSucceeded || failed {
		verb = "Searched"
	}

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	hasTarget := input.Pattern != "" || input.Include != "" || (input.Path != "" && input.Path != ".")
	headerNodes := toolHeaderNodes(sheet, status, verb, hasTarget)

	if input.Pattern != "" {
		quotedPattern := fmt.Sprintf("%q", input.Pattern)
		patternSpan := ui.Span.Style(sheet.Primary, kx.Text(quotedPattern))
		headerNodes = append(headerNodes, patternSpan)
	}

	if input.Include != "" {
		includeSpan := ui.Span.Style(sheet.Secondary, kx.Text(" ("+input.Include+")"))
		headerNodes = append(headerNodes, includeSpan)
	}

	if input.Path != "" && input.Path != "." {
		inSpan := ui.Span.Style(sheet.Secondary, kx.Text(" in "))
		headerNodes = append(headerNodes, inSpan)
		headerNodes = append(headerNodes, toolPathNodes(sheet, input.Path, true)...)
	}

	var suffix string

	if tool.Response != nil && !tool.Response.IsError {
		n := len(output.Matches)

		matchStr := fmt.Sprintf("%d matches", n)
		if n == 1 {
			matchStr = "1 match"
		}

		if output.Truncated {
			matchStr += ", truncated"
		}
		suffix = " (" + matchStr + ")"
	}

	headerNodes = append(headerNodes,
		ToolSuffix.Props(ToolSuffixProps{Text: suffix}),
		ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}),
	)

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

var ToolDefaultWidget = kx.FC("ToolDefaultWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool

	name := tool.ID
	if tool.Call != nil {
		name = tool.Call.Name
	} else if tool.Response != nil && tool.Response.Name != "" {
		name = tool.Response.Name
	}
	verbs := [2]string{"Calling " + name, "Called " + name}

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := verbs[0]
	if tool.Status == state.ToolSucceeded || failed {
		verb = verbs[1]
	}

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	arg := toolPrimaryArg(tool.Call)
	hasArg := arg != ""

	headerNodes := toolHeaderNodes(sheet, status, verb, hasArg)

	if hasArg {
		argSpan := ui.Span.Style(sheet.Secondary, kx.Text("("+arg+")"))
		headerNodes = append(headerNodes, argSpan)
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{
		Tool:     tool,
		Sublines: generatedImageSublines(sheet, tool),
	}, headerNodes...)
})

// generatedImageSublines announces each image a finished tool returned, one
// subline per image. Images the daemon did not tag as produced by the agent are
// skipped, so tools that merely read media stay quiet.
func generatedImageSublines(sheet *MessageToolStyles, tool state.ToolPart) []*ToolSublineData {
	if tool.Response == nil || tool.Response.IsError {
		return nil
	}

	var sublines []*ToolSublineData

	for _, block := range tool.Response.Content {
		image, ok := format.GeneratedImageOf(block)
		if !ok {
			continue
		}

		name := image.Name
		if name == "" {
			name = "image.png"
		}

		image.Path = format.ShortenHomePath(image.Path)
		subline := &ToolSublineData{
			Wrap: true,
			Nodes: []kx.Node{
				ui.Span.Style(sheet.Secondary, kx.Text(image.Header())),
			},
		}

		if savedLine := image.SavedLine(); savedLine != "" {
			subline.ExtraLines = [][]kx.Node{
				{
					icon.FileIcon.Props(icon.FileIconProps{Path: name}),
					ui.Span.Style(sheet.Secondary, kx.Text("  "+savedLine)),
				},
			}
		}

		sublines = append(sublines, subline)
	}

	return sublines
}

var WriteToolWidget = kx.FC("WriteToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := tool.Input[api.WriteInput]()
	output := tool.Output[api.WriteOutput]()

	path := input.Path
	if output.Path != "" {
		path = output.Path
	}

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Writing"
	if tool.Status == state.ToolSucceeded || failed {
		verb = "Wrote"
	}

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	hasTarget := path != ""
	headerNodes := toolHeaderNodes(sheet, status, verb, hasTarget)

	if hasTarget {
		headerNodes = append(headerNodes, toolPathNodes(sheet, path, false)...)
	}

	if tool.Response != nil && !tool.Response.IsError {
		headerNodes = append(headerNodes, ToolDiffStats.Props(ToolDiffStatsProps{
			Additions: output.Additions,
			Deletions: output.Deletions,
		}))
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

var EditToolWidget = kx.FC("EditToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := tool.Input[api.EditInput]()
	output := tool.Output[api.EditOutput]()

	path := input.Path
	if output.Path != "" {
		path = output.Path
	}

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Editing"
	if tool.Status == state.ToolSucceeded || failed {
		verb = "Edited"
	}

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	hasTarget := path != ""
	headerNodes := toolHeaderNodes(sheet, status, verb, hasTarget)

	if hasTarget {
		headerNodes = append(headerNodes, toolPathNodes(sheet, path, false)...)
	}

	if tool.Response != nil && !tool.Response.IsError {
		headerNodes = append(headerNodes, ToolDiffStats.Props(ToolDiffStatsProps{
			Additions:    output.Additions,
			Deletions:    output.Deletions,
			Replacements: output.Replacements,
		}))
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

var RemoveToolWidget = kx.FC("RemoveToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := tool.Input[api.RemoveInput]()
	output := tool.Output[api.RemoveOutput]()

	path := input.Path
	if output.Path != "" {
		path = output.Path
	}

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Removing"
	if tool.Status == state.ToolSucceeded || failed {
		verb = "Removed"
	}

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	hasTarget := path != ""
	headerNodes := toolHeaderNodes(sheet, status, verb, hasTarget)

	if hasTarget {
		headerNodes = append(headerNodes, toolPathNodes(sheet, path, false)...)
	}

	if tool.Response != nil && !tool.Response.IsError {
		headerNodes = append(headerNodes, ToolDiffStats.Props(ToolDiffStatsProps{
			Deletions: output.Deletions,
		}))
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

const maxBashCommandRunes = 160

var BashToolWidget = kx.FC("BashToolWidget", func(props MessageToolProps) kx.Node {
	scheme := theme.UseTheme()
	sheet := styles.Use(NewMessageToolStyles)
	shellFlavor := state.UseWorkspace(state.WorkspaceState.SelectShellFlavor)
	tool := props.Tool
	input := tool.Input[api.BashInput]()
	output := tool.Output[api.BashOutput]()

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError) ||
		output.ExitCode != 0 ||
		output.Status == "failed"

	status := tool.Status
	if output.TaskID != "" && (output.Status == "running" || tool.Status == state.ToolRunning) {
		status = state.ToolRunning
	} else if failed {
		status = state.ToolFailed
	}

	verb := "Running"
	if status == state.ToolSucceeded || status == state.ToolFailed {
		verb = "Ran"
	}

	desc := strings.TrimSpace(strings.ReplaceAll(input.Description, "\n", " "))
	hasTarget := desc != ""
	headerNodes := toolHeaderNodes(sheet, status, verb, hasTarget)

	if hasTarget {
		descSpan := ui.Span.Style(sheet.TargetDetail, kx.Text(desc))
		headerNodes = append(headerNodes, descSpan)
	}

	if output.TaskID != "" && (output.Status == "running" || tool.Status == state.ToolRunning) {
		suffix := fmt.Sprintf(" (background: %s)", output.TaskID)
		headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: suffix}))
	} else if tool.Response != nil {
		durStr := ""
		if output.DurationMs > 0 {
			durStr = format.DurationMilis(output.DurationMs)
		}

		if output.ExitCode != 0 {
			secStyle := sheet.Secondary
			errStyle := sheet.Error

			headerNodes = append(headerNodes,
				ui.Span.Style(secStyle, kx.Text(" (")),
				ui.Span.Style(errStyle, kx.Textf("exit %d", output.ExitCode)),
			)
			if durStr != "" {
				headerNodes = append(headerNodes,
					ui.Span.Style(secStyle, kx.Text(", "+durStr)),
				)
			}
			headerNodes = append(headerNodes,
				ui.Span.Style(secStyle, kx.Text(")")),
			)
		} else if durStr != "" {
			headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: " (" + durStr + ")"}))
		}
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	cmd := format.CompactSingleLine(input.Command, maxBashCommandRunes)
	var cmdSubline *ToolSublineData

	if cmd != "" {
		line2Nodes := []kx.Node{
			ui.Span.Style(sheet.Secondary, icon.FontAwesomeTerminal(), kx.Text(" ")),
			components.ShellHighlight.Props(components.ShellHighlightProps{
				Command: cmd,
				Flavor:  shellFlavor,
				Style:   sheet.Command,
				Base:    scheme.Color.Text.Secondary,
			}),
		}
		if input.Dir != "" && input.Dir != "." {
			line2Nodes = append(line2Nodes, ui.Span.Style(sheet.Secondary, kx.Text(" (in "+input.Dir+")")))
		}
		cmdSubline = &ToolSublineData{

			Nodes: line2Nodes,
		}
	}

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{
		Tool:     tool,
		Sublines: []*ToolSublineData{cmdSubline},
	}, headerNodes...)
})

var WebFetchToolWidget = kx.FC("WebFetchToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := tool.Input[api.WebFetchInput]()
	output := tool.Output[api.WebFetchOutput]()

	rawURL := input.URL
	if output.URL != "" {
		rawURL = output.URL
	}
	rawURL = strings.TrimSpace(rawURL)

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError) ||
		output.StatusCode >= 400

	verb := "Fetching"
	if tool.Status == state.ToolSucceeded || failed {
		verb = "Fetched"
	}

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	hasTarget := rawURL != ""
	headerNodes := toolHeaderNodes(sheet, status, verb, hasTarget)

	if hasTarget {
		iconBox := ui.Span.Style(sheet.Fixed, icon.Globe(), kx.Text(" "))

		urlSpan := ui.Span.Style(sheet.TargetDetail, kx.Text(rawURL))

		headerNodes = append(headerNodes, iconBox, urlSpan)
	}

	var suffix string

	if output.StatusCode > 0 {
		ct, _, _ := strings.Cut(output.ContentType, ";")

		ct = strings.TrimSpace(ct)
		if ct != "" {
			suffix = fmt.Sprintf(" (%d, %s)", output.StatusCode, ct)
		} else {
			suffix = fmt.Sprintf(" (%d)", output.StatusCode)
		}
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: suffix}))

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

var WebSearchToolWidget = kx.FC("WebSearchToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := tool.Input[api.WebSearchInput]()
	output := tool.Output[api.WebSearchOutput]()

	query := strings.TrimSpace(input.Query)
	if output.Query != "" {
		query = strings.TrimSpace(output.Query)
	}

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Searching"
	if tool.Status == state.ToolSucceeded || failed {
		verb = "Searched"
	}

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	hasTarget := query != ""
	headerNodes := toolHeaderNodes(sheet, status, verb, hasTarget)

	if hasTarget {
		iconBox := ui.Span.Style(sheet.Fixed, icon.Globe(), kx.Text(" "))

		querySpan := ui.Span.Style(sheet.TargetDetail, kx.Text(query))

		headerNodes = append(headerNodes, iconBox, querySpan)
	}

	var suffix string
	if tool.Response != nil && !tool.Response.IsError {
		suffix = fmt.Sprintf("(%d results)", len(output.Results))
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: suffix}))

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

var DownloadToolWidget = kx.FC("DownloadToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := tool.Input[api.DownloadInput]()
	output := tool.Output[api.DownloadOutput]()

	path := input.Path
	if output.Path != "" {
		path = output.Path
	}

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError) ||
		output.StatusCode >= 400

	verb := "Downloading"
	if tool.Status == state.ToolSucceeded || failed {
		verb = "Downloaded"
	}

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	hasTarget := path != ""
	headerNodes := toolHeaderNodes(sheet, status, verb, hasTarget)

	if hasTarget {
		headerNodes = append(headerNodes, toolPathNodes(sheet, path, false)...)
	}

	var suffix string
	if tool.Response != nil && !tool.Response.IsError && output.BytesWritten > 0 {
		suffix = fmt.Sprintf(" (%s)", format.Bytes(int64(output.BytesWritten)))
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: suffix}))

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

var TasksToolWidget = kx.FC("TasksToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := tool.Input[api.TasksInput]()
	output := tool.Output[api.TasksOutput]()

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError)
	isDone := tool.Status == state.ToolSucceeded || failed

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	var verb string
	var target string
	var suffix string

	switch input.Action {
	case "list":
		verb = "Listing tasks"
		if isDone {
			verb = "Listed tasks"
		}

		if tool.Response != nil && !tool.Response.IsError {
			n := len(output.Tasks)
			if n == 1 {
				suffix = " (1 task)"
			} else {
				suffix = fmt.Sprintf(" (%d tasks)", n)
			}
		}
	case "status":
		verb = "Checking task"
		if isDone {
			verb = "Checked task"
		}
		target = input.TaskID

		if tool.Response != nil && !tool.Response.IsError && output.Status != "" {
			suffix = fmt.Sprintf(" (%s)", output.Status)
		}
	case "kill":
		verb = "Killing task"
		if isDone {
			verb = "Killed task"
		}
		target = input.TaskID

		if tool.Response != nil && !tool.Response.IsError && output.Status != "" {
			suffix = fmt.Sprintf(" (%s)", output.Status)
		}
	case "send_input":
		verb = "Sending input"
		if isDone {
			verb = "Sent input"
		}

		if input.TaskID != "" {
			target = "to " + input.TaskID
		}
	default:
		verb = "Managing tasks"
		if isDone {
			verb = "Managed tasks"
		}
		target = input.TaskID
	}

	hasTarget := target != ""
	headerNodes := toolHeaderNodes(sheet, status, verb, hasTarget)

	if hasTarget {
		targetSpan := ui.Span.Style(sheet.Primary, kx.Text(target))
		headerNodes = append(headerNodes, targetSpan)
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: suffix}))

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

var TodosToolWidget = kx.FC("TodosToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	status := tool.Status
	isDone := status == state.ToolSucceeded || status == state.ToolFailed

	input := tool.Input[api.TodosInput]()
	output := tool.Output[api.TodosOutput]()

	verb := "Updating todos"
	if isDone {
		verb = "Updated todos"
	}

	done := output.Completed
	inProgress := output.InProgress

	pending := output.Pending
	if output.Total == 0 && len(input.Todos) > 0 {
		for _, item := range input.Todos {
			switch item.Status {
			case "completed":
				done++
			case "in_progress":
				inProgress++
			case "pending":
				pending++
			}
		}
	}

	suffix := ""
	if done > 0 || inProgress > 0 || pending > 0 || output.Total > 0 || len(input.Todos) > 0 {
		suffix = fmt.Sprintf(" (%d done, %d in progress, %d pending)", done, inProgress, pending)
	}

	headerNodes := toolHeaderNodes(sheet, status, verb, false)

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: suffix}))

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

func toolHeaderNodes(
	sheet *MessageToolStyles,
	status state.ToolStatus,
	verb string,
	hasTarget bool,
) []kx.Node {
	var (
		dotChar  string
		dotStyle style.Style
	)

	switch status {
	case state.ToolSucceeded:
		dotChar = "●"
		dotStyle = sheet.Success
	case state.ToolRunning, state.ToolReceiving:
		dotChar = "○"
		dotStyle = sheet.Running
	case state.ToolFailed:
		dotChar = "●"
		dotStyle = sheet.Error
	case state.ToolPending, state.ToolWaitingPermission, state.ToolInterrupted:
		fallthrough
	default:
		dotChar = "○"
		dotStyle = sheet.Secondary
	}

	verbText := verb
	if hasTarget {
		verbText += " "
	}

	dotNode := ui.Span.Style(dotStyle, kx.Text(dotChar+" "))

	verbNode := ui.Span.Style(sheet.Verb, kx.Text(verbText))

	return []kx.Node{dotNode, verbNode}
}

func toolTargetHeader(
	sheet *MessageToolStyles,
	status state.ToolStatus,
	verb, target string,
	face style.Style,
) []kx.Node {
	nodes := toolHeaderNodes(sheet, status, verb, target != "")
	if target != "" {
		nodes = append(nodes, ui.Span.Style(face, kx.Text(target)))
	}

	return nodes
}

func stateSuffixText(status state.ToolStatus) string {
	switch status {
	case state.ToolWaitingPermission:
		return " (waiting for permission)"
	case state.ToolInterrupted:
		return " (interrupted)"
	default:
		return ""
	}
}

func toolErrorSubline(tool state.ToolPart, sheet *MessageToolStyles) *ToolSublineData {
	if tool.Response == nil || !tool.Response.IsError {
		return nil
	}
	firstLine := ""

	for _, b := range tool.Response.Content {
		for line := range strings.SplitSeq(b.Text, "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				firstLine = line
				break
			}
		}

		if firstLine != "" {
			break
		}
	}

	if firstLine == "" {
		return nil
	}

	return &ToolSublineData{
		Nodes: []kx.Node{
			ui.Span.Style(sheet.ErrorDetail, kx.Text("✗ "+firstLine)),
		},
	}
}

func toolPathNodes(sheet *MessageToolStyles, rawPath string, isDir bool) []kx.Node {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return nil
	}
	clean := filepath.Clean(trimmed)
	displayPath := filepath.ToSlash(format.ShortenHomePath(clean))

	iconBox := ui.Span.Style(
		sheet.Fixed,
		icon.FileIcon.Props(icon.FileIconProps{Path: clean, IsDir: isDir}),
		kx.Text(" "))

	nodes := []kx.Node{iconBox}

	dir := path.Dir(displayPath)
	if dir != "." && dir != "/" {
		dirSpan := ui.Span.Style(sheet.TargetDetail, kx.Text(dir))

		baseSpan := ui.Span.Style(sheet.Primary, kx.Text("/"+path.Base(displayPath)))

		nodes = append(nodes, dirSpan, baseSpan)
	} else {
		fileSpan := ui.Span.Style(sheet.Primary, kx.Text(displayPath))

		nodes = append(nodes, fileSpan)
	}

	return nodes
}

func toolPermissionReview(tool state.ToolPart) *api.PermissionReview {
	if tool.PermissionReview != nil {
		return tool.PermissionReview
	}

	if tool.Response != nil {
		return tool.Response.PermissionReview
	}

	return nil
}

func toolPrimaryArg(call *api.ToolCall) string {
	if call == nil || call.Args == nil {
		return ""
	}

	keys := []string{"path", "pattern", "command", "url", "query", "name"}
	for _, key := range keys {
		if v, ok := call.Args[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(strings.ReplaceAll(v, "\n", " "))
		}
	}

	return ""
}
