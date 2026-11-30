package components

import (
	"encoding/json"
	"fmt"
	"image/color"
	"path/filepath"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type messageToolStyles struct {
	agents                                            [8]style.Style
	Fixed, Verb, Primary, Secondary, Info             style.Style
	Success, Running, Error, Added, Removed           style.Style
	ErrorDetail, WarningDetail, TargetDetail, Command style.Style
	TargetName, WrappedDetail                         style.Style
	Row, ClippedRow, Column                           style.Style
}

func newMessageToolStyles(s *theme.Scheme) *messageToolStyles {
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
		Width(style.Percent(100)).
		MaxWidth(style.Percent(100)).
		MinWidth(style.Cells(0))

	verb := fixed.
		Bold(true).
		Foreground(s.Color.Text.Accent)

	var agents [8]style.Style
	for i, c := range subagentPalette(s) {
		agents[i] = verb.Foreground(c)
	}

	return &messageToolStyles{
		agents:        agents,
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
			Width(style.Percent(100)).
			MinWidth(style.Cells(0)),
	}
}

type ToolRenderer func(tool state.ToolPart) kitex.Node

func parseToolInput[T any](call *api.ToolCall) T {
	var input T

	if call != nil && len(call.Args) > 0 {
		data, err := json.Marshal(call.Args)
		if err == nil {
			_ = json.Unmarshal(data, &input)
		}
	}

	return input
}

func parseToolOutput[T any](resp *api.Message) T {
	var output T
	if resp != nil && len(resp.StructuredContent) > 0 {
		_ = json.Unmarshal(resp.StructuredContent, &output)
	}

	return output
}

func toolHeaderNodes(
	sheet *messageToolStyles,
	status state.ToolStatus,
	verb string,
	hasTarget bool,
) []kitex.Node {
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

	dotNode := kitex.Span.Style(dotStyle, kitex.Text(dotChar+" "))

	verbNode := kitex.Span.Style(sheet.Verb, kitex.Text(verbText))

	return []kitex.Node{dotNode, verbNode}
}

func toolTargetHeader(
	sheet *messageToolStyles,
	status state.ToolStatus,
	verb, target string,
	face style.Style,
) []kitex.Node {
	nodes := toolHeaderNodes(sheet, status, verb, target != "")
	if target != "" {
		nodes = append(nodes, kitex.Span.Style(face, kitex.Text(target)))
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

const (
	toolSublineMidPrefix  = "  ├  "
	toolSublineLastPrefix = "  ⎿  "
)

type toolSubline struct {
	prefixColor color.Color
	nodes       []kitex.Node
	wrap        bool
}

type toolSublineProps struct {
	sub    *toolSubline
	prefix string
}

var toolSublineView = kitex.FC("ToolSubline", func(props toolSublineProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	sub := props.sub

	prefixStyle := sheet.Secondary
	if sub.prefixColor != nil {
		prefixStyle = sheet.Fixed.Foreground(sub.prefixColor)
	}

	rowStyle := sheet.ClippedRow
	if sub.wrap {
		rowStyle = sheet.Row
	}
	children := make([]kitex.Node, 0, len(sub.nodes)+1)
	children = append(children, kitex.Span.Style(
		prefixStyle, kitex.Text(props.prefix)))
	children = append(children, sub.nodes...)

	return kitex.Box.Style(rowStyle, children...)
})

func toolErrorSubline(tool state.ToolPart, sheet *messageToolStyles) *toolSubline {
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

	return &toolSubline{

		nodes: []kitex.Node{
			kitex.Span.Style(sheet.ErrorDetail, kitex.Text("✗ "+firstLine)),
		},
	}
}

func toolPathNodes(sheet *messageToolStyles, rawPath string, isDir bool) []kitex.Node {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return nil
	}
	clean := filepath.Clean(trimmed)

	iconBox := kitex.Span.Style(
		sheet.Fixed,
		icon.FileIcon(icon.FileIconProps{Path: clean, IsDir: isDir}),
		kitex.Text(" "))

	nodes := []kitex.Node{iconBox}

	dir := filepath.Dir(clean)
	if dir != "." && dir != "/" {
		dirSpan := kitex.Span.Style(sheet.TargetDetail, kitex.Text(dir))

		baseSpan := kitex.Span.Style(sheet.Primary, kitex.Text("/"+filepath.Base(clean)))

		nodes = append(nodes, dirSpan, baseSpan)
	} else {
		fileSpan := kitex.Span.Style(sheet.Primary, kitex.Text(clean))

		nodes = append(nodes, fileSpan)
	}

	return nodes
}

var toolSuffixView = kitex.FC("ToolSuffix", func(text string) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)

	if text == "" {
		return nil
	}

	return kitex.Span.Style(sheet.Secondary, kitex.Text(text))
})

type toolDiffStatsProps struct {
	additions    int
	deletions    int
	replacements int
}

var toolDiffStatsView = kitex.FC("ToolDiffStats", func(props toolDiffStatsProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)

	hasLines := props.additions > 0 || props.deletions > 0

	hasRepl := props.replacements > 1
	if !hasLines && !hasRepl {
		return nil
	}

	showAdd := props.additions > 0 || (props.deletions > 0 && props.replacements > 0)
	showDel := props.deletions > 0 || (props.additions > 0 && props.replacements > 0)

	return kitex.Fragment(
		kitex.Span.Style(sheet.Secondary, kitex.Text(" (")),
		kitex.If(showAdd, func() kitex.Node {
			return kitex.Span.Style(sheet.Added, kitex.Textf("+%d", props.additions))
		}),
		kitex.If(showAdd && showDel, func() kitex.Node {
			return kitex.Span.Style(sheet.Secondary, kitex.Text(" "))
		}),
		kitex.If(showDel, func() kitex.Node {
			return kitex.Span.Style(sheet.Removed, kitex.Textf("-%d", props.deletions))
		}),
		kitex.If(hasLines && hasRepl, func() kitex.Node {
			return kitex.Span.Style(sheet.Secondary, kitex.Text(", "))
		}),
		kitex.If(hasRepl, func() kitex.Node {
			return kitex.Span.Style(sheet.Secondary, kitex.Textf("%d replacements", props.replacements))
		}),
		kitex.Span.Style(sheet.Secondary, kitex.Text(")")),
	)
})

func toolPermissionReview(tool state.ToolPart) *api.PermissionReview {
	if tool.PermissionReview != nil {
		return tool.PermissionReview
	}

	if tool.Response != nil {
		return tool.Response.PermissionReview
	}

	return nil
}

var toolAutoApprovedBadgeView = kitex.FC("ToolAutoApprovedBadge", func(tool state.ToolPart) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)

	if toolPermissionReview(tool) == nil {
		return nil
	}

	return kitex.Span.Style(sheet.Info, kitex.Text(" [Auto-approved]"))
})

type toolFrameProps struct {
	tool     state.ToolPart
	sublines []*toolSubline
}

var toolWidgetFrame = kitex.FCC("ToolWidgetFrame", func(props toolFrameProps, headerNodes ...kitex.Node) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	headerNodes = append(headerNodes, toolAutoApprovedBadgeView.Props(props.tool))
	headerRow := kitex.Box.Style(sheet.ClippedRow, headerNodes...)

	var activeSubs []*toolSubline

	for _, sub := range props.sublines {
		if sub != nil && len(sub.nodes) > 0 {
			activeSubs = append(activeSubs, sub)
		}
	}

	if errSubline := toolErrorSubline(props.tool, sheet); errSubline != nil {
		activeSubs = append(activeSubs, errSubline)
	}

	if len(activeSubs) == 0 {
		return headerRow
	}

	rows := make([]kitex.Node, 0, len(activeSubs)+1)
	rows = append(rows, headerRow)

	for i, sub := range activeSubs {
		prefix := toolSublineMidPrefix
		if i == len(activeSubs)-1 {
			prefix = toolSublineLastPrefix
		}
		rows = append(rows, toolSublineView.Props(toolSublineProps{sub: sub, prefix: prefix}))
	}

	return kitex.Box.Style(sheet.Column, rows...)
})

type ViewToolWidgetProps struct {
	Tool state.ToolPart
}

func ViewToolWidget(props ViewToolWidgetProps) kitex.Node {
	return viewToolWidgetFC.Props(props)
}

var viewToolWidgetFC = kitex.FC("ViewToolWidget", func(props ViewToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.ViewInput](tool.Call)
	output := parseToolOutput[api.ViewOutput](tool.Response)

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

	headerNodes = append(headerNodes, toolSuffixView.Props(suffix))

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	var warnSubline *toolSubline
	if toolErrorSubline(tool, sheet) == nil && output.Omitted && output.Content != "" {
		warnSubline = &toolSubline{
			prefixColor: scheme.Color.Text.Warning,
			nodes: []kitex.Node{
				kitex.Span.Style(sheet.WarningDetail, kitex.Text(output.Content)),
			},
		}
	}

	return toolWidgetFrame.Props(toolFrameProps{tool: tool, sublines: []*toolSubline{warnSubline}}, headerNodes...)
})

func ViewToolRenderer(tool state.ToolPart) kitex.Node {
	return ViewToolWidget(ViewToolWidgetProps{Tool: tool})
}

type LsToolWidgetProps struct {
	Tool state.ToolPart
}

func LsToolWidget(props LsToolWidgetProps) kitex.Node {
	return lsToolWidgetFC.Props(props)
}

var lsToolWidgetFC = kitex.FC("LsToolWidget", func(props LsToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.LsInput](tool.Call)
	output := parseToolOutput[api.LsOutput](tool.Response)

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

	headerNodes = append(headerNodes, toolSuffixView.Props(suffix))

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func LsToolRenderer(tool state.ToolPart) kitex.Node {
	return LsToolWidget(LsToolWidgetProps{Tool: tool})
}

func LsRenderer(tool state.ToolPart) kitex.Node {
	return LsToolRenderer(tool)
}

type GlobToolWidgetProps struct {
	Tool state.ToolPart
}

func GlobToolWidget(props GlobToolWidgetProps) kitex.Node {
	return globToolWidgetFC.Props(props)
}

var globToolWidgetFC = kitex.FC("GlobToolWidget", func(props GlobToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.GlobInput](tool.Call)
	output := parseToolOutput[api.GlobOutput](tool.Response)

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
		patternSpan := kitex.Span.Style(sheet.Primary, kitex.Text(input.Pattern))
		headerNodes = append(headerNodes, patternSpan)
	}

	if input.Path != "" && input.Path != "." {
		inSpan := kitex.Span.Style(sheet.Secondary, kitex.Text(" in "))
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

	headerNodes = append(headerNodes, toolSuffixView.Props(suffix))

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func GlobToolRenderer(tool state.ToolPart) kitex.Node {
	return GlobToolWidget(GlobToolWidgetProps{Tool: tool})
}

type GrepToolWidgetProps struct {
	Tool state.ToolPart
}

func GrepToolWidget(props GrepToolWidgetProps) kitex.Node {
	return grepToolWidgetFC.Props(props)
}

var grepToolWidgetFC = kitex.FC("GrepToolWidget", func(props GrepToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.GrepInput](tool.Call)
	output := parseToolOutput[api.GrepOutput](tool.Response)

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
		patternSpan := kitex.Span.Style(sheet.Primary, kitex.Text(quotedPattern))
		headerNodes = append(headerNodes, patternSpan)
	}

	if input.Include != "" {
		includeSpan := kitex.Span.Style(sheet.Secondary, kitex.Text(" ("+input.Include+")"))
		headerNodes = append(headerNodes, includeSpan)
	}

	if input.Path != "" && input.Path != "." {
		inSpan := kitex.Span.Style(sheet.Secondary, kitex.Text(" in "))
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

	headerNodes = append(headerNodes, toolSuffixView.Props(suffix))

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func GrepToolRenderer(tool state.ToolPart) kitex.Node {
	return GrepToolWidget(GrepToolWidgetProps{Tool: tool})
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

type ToolDefaultWidgetProps struct {
	Tool state.ToolPart
}

func ToolDefaultWidget(props ToolDefaultWidgetProps) kitex.Node {
	return toolDefaultWidgetFC.Props(props)
}

var toolDefaultWidgetFC = kitex.FC("ToolDefaultWidget", func(props ToolDefaultWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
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
		argSpan := kitex.Span.Style(sheet.Secondary, kitex.Text("("+arg+")"))
		headerNodes = append(headerNodes, argSpan)
	}

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func DefaultToolRenderer(tool state.ToolPart) kitex.Node {
	return ToolDefaultWidget(ToolDefaultWidgetProps{Tool: tool})
}

type WriteToolWidgetProps struct {
	Tool state.ToolPart
}

func WriteToolWidget(props WriteToolWidgetProps) kitex.Node {
	return writeToolWidgetFC.Props(props)
}

var writeToolWidgetFC = kitex.FC("WriteToolWidget", func(props WriteToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.WriteInput](tool.Call)
	output := parseToolOutput[api.WriteOutput](tool.Response)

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
		headerNodes = append(headerNodes, toolDiffStatsView.Props(toolDiffStatsProps{
			additions: output.Additions,
			deletions: output.Deletions,
		}))
	}

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func WriteToolRenderer(tool state.ToolPart) kitex.Node {
	return WriteToolWidget(WriteToolWidgetProps{Tool: tool})
}

type EditToolWidgetProps struct {
	Tool state.ToolPart
}

func EditToolWidget(props EditToolWidgetProps) kitex.Node {
	return editToolWidgetFC.Props(props)
}

var editToolWidgetFC = kitex.FC("EditToolWidget", func(props EditToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.EditInput](tool.Call)
	output := parseToolOutput[api.EditOutput](tool.Response)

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
		headerNodes = append(headerNodes, toolDiffStatsView.Props(toolDiffStatsProps{
			additions:    output.Additions,
			deletions:    output.Deletions,
			replacements: output.Replacements,
		}))
	}

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func EditToolRenderer(tool state.ToolPart) kitex.Node {
	return EditToolWidget(EditToolWidgetProps{Tool: tool})
}

type RemoveToolWidgetProps struct {
	Tool state.ToolPart
}

func RemoveToolWidget(props RemoveToolWidgetProps) kitex.Node {
	return removeToolWidgetFC.Props(props)
}

var removeToolWidgetFC = kitex.FC("RemoveToolWidget", func(props RemoveToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.RemoveInput](tool.Call)
	output := parseToolOutput[api.RemoveOutput](tool.Response)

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
		headerNodes = append(headerNodes, toolDiffStatsView.Props(toolDiffStatsProps{
			deletions: output.Deletions,
		}))
	}

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func RemoveToolRenderer(tool state.ToolPart) kitex.Node {
	return RemoveToolWidget(RemoveToolWidgetProps{Tool: tool})
}

type BashToolWidgetProps struct {
	Tool state.ToolPart
}

func BashToolWidget(props BashToolWidgetProps) kitex.Node {
	return bashToolWidgetFC.Props(props)
}

var bashToolWidgetFC = kitex.FC("BashToolWidget", func(props BashToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.BashInput](tool.Call)
	output := parseToolOutput[api.BashOutput](tool.Response)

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
		descSpan := kitex.Span.Style(sheet.TargetDetail, kitex.Text(desc))
		headerNodes = append(headerNodes, descSpan)
	}

	if output.TaskID != "" && (output.Status == "running" || tool.Status == state.ToolRunning) {
		headerNodes = append(headerNodes, toolSuffixView.Props(fmt.Sprintf(" (background: %s)", output.TaskID)))
	} else if tool.Response != nil {
		durStr := ""
		if output.DurationMs > 0 {
			durStr = format.DurationMilis(output.DurationMs)
		}

		if output.ExitCode != 0 {
			secStyle := sheet.Secondary
			errStyle := sheet.Error

			headerNodes = append(headerNodes,
				kitex.Span.Style(secStyle, kitex.Text(" (")),
				kitex.Span.Style(errStyle, kitex.Textf("exit %d", output.ExitCode)),
			)
			if durStr != "" {
				headerNodes = append(headerNodes,
					kitex.Span.Style(secStyle, kitex.Text(", "+durStr)),
				)
			}
			headerNodes = append(headerNodes,
				kitex.Span.Style(secStyle, kitex.Text(")")),
			)
		} else if durStr != "" {
			headerNodes = append(headerNodes, toolSuffixView.Props(" ("+durStr+")"))
		}
	}

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	cmd := strings.TrimSpace(strings.ReplaceAll(input.Command, "\n", " "))
	var cmdSubline *toolSubline

	if cmd != "" {
		line2Nodes := []kitex.Node{
			kitex.Span.Style(sheet.Secondary, icon.FontAwesomeTerminal, kitex.Text(" ")),
			kitex.Span.Style(
				sheet.Command,
				components.HighlightShellSpans(cmd, scheme, scheme.Color.Text.Secondary)...),
		}
		if input.Dir != "" && input.Dir != "." {
			line2Nodes = append(line2Nodes, kitex.Span.Style(sheet.Secondary, kitex.Text(" (in "+input.Dir+")")))
		}
		cmdSubline = &toolSubline{

			nodes: line2Nodes,
		}
	}

	return toolWidgetFrame.Props(toolFrameProps{tool: tool, sublines: []*toolSubline{cmdSubline}}, headerNodes...)
})

func BashToolRenderer(tool state.ToolPart) kitex.Node {
	return BashToolWidget(BashToolWidgetProps{Tool: tool})
}

type WebFetchToolWidgetProps struct {
	Tool state.ToolPart
}

func WebFetchToolWidget(props WebFetchToolWidgetProps) kitex.Node {
	return webFetchToolWidgetFC.Props(props)
}

var webFetchToolWidgetFC = kitex.FC("WebFetchToolWidget", func(props WebFetchToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.WebFetchInput](tool.Call)
	output := parseToolOutput[api.WebFetchOutput](tool.Response)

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
		iconBox := kitex.Span.Style(sheet.Fixed, icon.Globe, kitex.Text(" "))

		urlSpan := kitex.Span.Style(sheet.TargetDetail, kitex.Text(rawURL))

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

	headerNodes = append(headerNodes, toolSuffixView.Props(suffix))

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func WebFetchToolRenderer(tool state.ToolPart) kitex.Node {
	return WebFetchToolWidget(WebFetchToolWidgetProps{Tool: tool})
}

type WebSearchToolWidgetProps struct {
	Tool state.ToolPart
}

func WebSearchToolWidget(props WebSearchToolWidgetProps) kitex.Node {
	return webSearchToolWidgetFC.Props(props)
}

var webSearchToolWidgetFC = kitex.FC("WebSearchToolWidget", func(props WebSearchToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.WebSearchInput](tool.Call)
	output := parseToolOutput[api.WebSearchOutput](tool.Response)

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
		iconBox := kitex.Span.Style(sheet.Fixed, icon.Globe, kitex.Text(" "))

		querySpan := kitex.Span.Style(sheet.TargetDetail, kitex.Text(query))

		headerNodes = append(headerNodes, iconBox, querySpan)
	}

	var suffix string
	if tool.Response != nil && !tool.Response.IsError {
		suffix = fmt.Sprintf("(%d results)", len(output.Results))
	}

	headerNodes = append(headerNodes, toolSuffixView.Props(suffix))

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func WebSearchToolRenderer(tool state.ToolPart) kitex.Node {
	return WebSearchToolWidget(WebSearchToolWidgetProps{Tool: tool})
}

type DownloadToolWidgetProps struct {
	Tool state.ToolPart
}

func DownloadToolWidget(props DownloadToolWidgetProps) kitex.Node {
	return downloadToolWidgetFC.Props(props)
}

var downloadToolWidgetFC = kitex.FC("DownloadToolWidget", func(props DownloadToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.DownloadInput](tool.Call)
	output := parseToolOutput[api.DownloadOutput](tool.Response)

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

	headerNodes = append(headerNodes, toolSuffixView.Props(suffix))

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func DownloadToolRenderer(tool state.ToolPart) kitex.Node {
	return DownloadToolWidget(DownloadToolWidgetProps{Tool: tool})
}

type TasksToolWidgetProps struct {
	Tool state.ToolPart
}

func TasksToolWidget(props TasksToolWidgetProps) kitex.Node {
	return tasksToolWidgetFC.Props(props)
}

var tasksToolWidgetFC = kitex.FC("TasksToolWidget", func(props TasksToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.TasksInput](tool.Call)
	output := parseToolOutput[api.TasksOutput](tool.Response)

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
		targetSpan := kitex.Span.Style(sheet.Primary, kitex.Text(target))
		headerNodes = append(headerNodes, targetSpan)
	}

	headerNodes = append(headerNodes, toolSuffixView.Props(suffix))

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func TasksToolRenderer(tool state.ToolPart) kitex.Node {
	return TasksToolWidget(TasksToolWidgetProps{Tool: tool})
}

type TodosToolWidgetProps struct {
	Tool state.ToolPart
}

func TodosToolWidget(props TodosToolWidgetProps) kitex.Node {
	return todosToolWidgetFC.Props(props)
}

var todosToolWidgetFC = kitex.FC("TodosToolWidget", func(props TodosToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	status := tool.Status
	isDone := status == state.ToolSucceeded || status == state.ToolFailed

	input := parseToolInput[api.TodosInput](tool.Call)
	output := parseToolOutput[api.TodosOutput](tool.Response)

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

	headerNodes = append(headerNodes, toolSuffixView.Props(suffix))

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func TodosToolRenderer(tool state.ToolPart) kitex.Node {
	return TodosToolWidget(TodosToolWidgetProps{Tool: tool})
}

func toolHeaderLeading(status state.ToolStatus, verb string, hasTarget bool, scheme *theme.Scheme) []kitex.Node {
	return toolHeaderNodes(newMessageToolStyles(scheme), status, verb, hasTarget)
}

func toolStateSuffix(status state.ToolStatus, scheme *theme.Scheme) kitex.Node {
	return renderSuffixSpan(stateSuffixText(status), scheme)
}

func renderSuffixSpan(text string, _ *theme.Scheme) kitex.Node {
	if text == "" {
		return nil
	}

	return toolSuffixView.Props(text)
}

func wrapToolWidget(
	tool state.ToolPart,
	_ *theme.Scheme,
	headerNodes []kitex.Node,
	sublines ...*toolSubline,
) kitex.Node {
	return toolWidgetFrame.Props(toolFrameProps{tool: tool, sublines: sublines}, headerNodes...)
}
