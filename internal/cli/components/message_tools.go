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
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type ToolRenderer func(tool store.ToolPart) kitex.Node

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

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	units := []string{"KB", "MB", "GB", "TB"}

	val := float64(b) / float64(div)
	if val == float64(int64(val)) {
		return fmt.Sprintf("%.0f %s", val, units[exp])
	}

	return fmt.Sprintf("%.1f %s", val, units[exp])
}

func formatDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}

	sec := float64(ms) / 1000.0
	if sec < 60 {
		if sec == float64(int64(sec)) {
			return fmt.Sprintf("%.0fs", sec)
		}

		return fmt.Sprintf("%.1fs", sec)
	}
	min := int(sec / 60)
	remainingSec := int(sec) % 60

	return fmt.Sprintf("%dm%02ds", min, remainingSec)
}

func toolHeaderLeading(status store.ToolStatus, verb string, hasTarget bool, scheme *theme.Scheme) []kitex.Node {
	var (
		dotChar  string
		dotColor color.Color
	)

	switch status {
	case store.ToolSucceeded:
		dotChar = "●"
		dotColor = scheme.Color.Text.Success
	case store.ToolRunning, store.ToolReceiving:
		dotChar = "○"
		dotColor = scheme.Color.Icon.Primary
	case store.ToolFailed:
		dotChar = "●"
		dotColor = scheme.Color.Text.Error
	case store.ToolPending, store.ToolWaitingPermission, store.ToolInterrupted:
		fallthrough
	default:
		dotChar = "○"
		dotColor = scheme.Color.Text.Secondary
	}

	verbColor := scheme.Color.Text.Accent

	verbText := verb
	if hasTarget {
		verbText += " "
	}

	dotNode := kitex.Span.Style(
		style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre).Foreground(dotColor), kitex.Text(dotChar+" "))

	verbNode := kitex.Span.Style(
		style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre).Bold(true).Foreground(verbColor), kitex.Text(verbText))

	return []kitex.Node{dotNode, verbNode}
}

func toolStateSuffix(status store.ToolStatus, scheme *theme.Scheme) kitex.Node {
	var suffixText string

	switch status {
	case store.ToolWaitingPermission:
		suffixText = " (waiting for permission)"
	case store.ToolInterrupted:
		suffixText = " (interrupted)"
	default:
		return nil
	}

	return kitex.Span.Style(
		style.S().
			Flex(0, 0).
			WhiteSpace(style.WhiteSpacePre).
			Foreground(scheme.Color.Text.Secondary), kitex.Text(suffixText))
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

func renderToolSubline(sub *toolSubline, prefix string) kitex.Node {
	if sub == nil || len(sub.nodes) == 0 {
		return nil
	}

	rowStyle := style.S().
		Display(style.DisplayFlex).
		FlexDirection(style.FlexRow).
		Width(style.Percent(100)).
		MaxWidth(style.Percent(100)).
		MinWidth(style.Cells(0))
	if !sub.wrap {
		rowStyle = rowStyle.Overflow(style.OverflowHidden)
	}
	children := make([]kitex.Node, 0, len(sub.nodes)+1)
	children = append(children, kitex.Span.Style(
		style.S().
			Flex(0, 0).
			WhiteSpace(style.WhiteSpacePre).
			Foreground(sub.prefixColor), kitex.Text(prefix)))
	children = append(children, sub.nodes...)

	return kitex.Box.Style(rowStyle, children...)
}

func toolErrorSubline(tool store.ToolPart, scheme *theme.Scheme) *toolSubline {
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
		prefixColor: scheme.Color.Text.Secondary,
		nodes: []kitex.Node{
			kitex.Span.Style(
				style.S().
					Flex(0, 1).
					MinWidth(style.Cells(0)).
					WhiteSpace(style.WhiteSpacePre).
					Overflow(style.OverflowHidden).
					TextOverflow(style.TextOverflowEllipsis).
					Foreground(scheme.Color.Text.Error), kitex.Text("✗ "+firstLine)),
		},
	}
}

func renderPathNodes(rawPath string, isDir bool, scheme *theme.Scheme) []kitex.Node {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return nil
	}
	clean := filepath.Clean(trimmed)

	iconBox := kitex.Span.Style(
		style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre),
		icon.FileIcon(icon.FileIconProps{Path: clean, IsDir: isDir}),
		kitex.Text(" "))

	nodes := []kitex.Node{iconBox}

	dir := filepath.Dir(clean)
	if dir != "." && dir != "/" {
		dirSpan := kitex.Span.Style(
			style.S().
				Flex(0, 1).
				MinWidth(style.Cells(0)).
				Overflow(style.OverflowHidden).
				TextOverflow(style.TextOverflowEllipsis).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Primary), kitex.Text(dir))

		baseSpan := kitex.Span.Style(
			style.S().
				Flex(0, 0).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Primary), kitex.Text("/"+filepath.Base(clean)))

		nodes = append(nodes, dirSpan, baseSpan)
	} else {
		fileSpan := kitex.Span.Style(
			style.S().
				Flex(0, 0).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Primary), kitex.Text(clean))

		nodes = append(nodes, fileSpan)
	}

	return nodes
}

func renderSuffixSpan(text string, scheme *theme.Scheme) kitex.Node {
	if text == "" {
		return nil
	}

	return kitex.Span.Style(
		style.S().
			Flex(0, 0).
			WhiteSpace(style.WhiteSpacePre).
			Foreground(scheme.Color.Text.Secondary), kitex.Text(text))
}

func renderDiffStatNodes(additions int, deletions int, replacements int, scheme *theme.Scheme) []kitex.Node {
	hasLines := additions > 0 || deletions > 0
	hasRepl := replacements > 1

	if !hasLines && !hasRepl {
		return nil
	}

	secStyle := style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Secondary)
	addStyle := style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Diff.AddedText)
	delStyle := style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Diff.RemovedText)

	var nodes []kitex.Node
	nodes = append(nodes, kitex.Span.Style(secStyle, kitex.Text(" (")))

	if hasLines {
		if additions > 0 && deletions > 0 {
			nodes = append(nodes,
				kitex.Span.Style(addStyle, kitex.Textf("+%d", additions)),
				kitex.Span.Style(secStyle, kitex.Text(" ")),
				kitex.Span.Style(delStyle, kitex.Textf("-%d", deletions)),
			)
		} else if additions > 0 {
			nodes = append(nodes,
				kitex.Span.Style(addStyle, kitex.Textf("+%d", additions)),
			)
			if replacements > 0 {
				nodes = append(nodes,
					kitex.Span.Style(secStyle, kitex.Text(" ")),
					kitex.Span.Style(delStyle, kitex.Text("-0")),
				)
			}
		} else if deletions > 0 {
			if replacements > 0 {
				nodes = append(nodes,
					kitex.Span.Style(addStyle, kitex.Text("+0")),
					kitex.Span.Style(secStyle, kitex.Text(" ")),
				)
			}
			nodes = append(nodes,
				kitex.Span.Style(delStyle, kitex.Textf("-%d", deletions)),
			)
		}

		if hasRepl {
			nodes = append(
				nodes,
				kitex.Span(
					kitex.SpanProps{Style: secStyle},
					kitex.Textf(", %d replacements", replacements),
				),
			)
		}
	} else if hasRepl {
		nodes = append(
			nodes,
			kitex.Span.Style(secStyle, kitex.Textf("%d replacements", replacements)),
		)
	}

	nodes = append(nodes, kitex.Span.Style(secStyle, kitex.Text(")")))

	return nodes
}

func toolPermissionReview(tool store.ToolPart) *api.PermissionReview {
	if tool.PermissionReview != nil {
		return tool.PermissionReview
	}

	if tool.Response != nil {
		return tool.Response.PermissionReview
	}

	return nil
}

func toolAutoApprovedBadge(tool store.ToolPart, scheme *theme.Scheme) kitex.Node {
	if toolPermissionReview(tool) == nil {
		return nil
	}

	return kitex.Span.Style(
		style.S().
			Flex(0, 0).
			WhiteSpace(style.WhiteSpacePre).
			Foreground(scheme.Color.Text.Info), kitex.Text(" [Auto-approved]"))
}

func wrapToolWidget(
	tool store.ToolPart,
	scheme *theme.Scheme,
	headerNodes []kitex.Node,
	sublines ...*toolSubline,
) kitex.Node {
	if badge := toolAutoApprovedBadge(tool, scheme); badge != nil {
		headerNodes = append(headerNodes, badge)
	}
	headerRow := kitex.Box.Style(
		style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			Width(style.Percent(100)).
			MaxWidth(style.Percent(100)).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden), headerNodes...)

	var activeSubs []*toolSubline

	for _, sub := range sublines {
		if sub != nil && len(sub.nodes) > 0 {
			activeSubs = append(activeSubs, sub)
		}
	}

	if errSubline := toolErrorSubline(tool, scheme); errSubline != nil {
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
		rows = append(rows, renderToolSubline(sub, prefix))
	}

	return kitex.Box.Style(
		style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexColumn).
			Width(style.Percent(100)).
			MinWidth(style.Cells(0)), rows...)
}

type ViewToolWidgetProps struct {
	Tool store.ToolPart
}

func ViewToolWidget(props ViewToolWidgetProps) kitex.Node {
	return viewToolWidgetFC.Props(props)
}

var viewToolWidgetFC = kitex.FC("ViewToolWidget", func(props ViewToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool
	input := parseToolInput[api.ViewInput](tool.Call)
	output := parseToolOutput[api.ViewOutput](tool.Response)

	path := input.Path
	if output.Path != "" {
		path = output.Path
	}

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Reading"
	if tool.Status == store.ToolSucceeded || failed {
		verb = "Read"
	}

	status := tool.Status
	if failed {
		status = store.ToolFailed
	}

	hasTarget := path != ""
	leading := toolHeaderLeading(status, verb, hasTarget, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if hasTarget {
		headerNodes = append(headerNodes, renderPathNodes(path, false, scheme)...)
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

	if suffixNode := renderSuffixSpan(suffix, scheme); suffixNode != nil {
		headerNodes = append(headerNodes, suffixNode)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	var warnSubline *toolSubline
	if toolErrorSubline(tool, scheme) == nil && output.Omitted && output.Content != "" {
		warnSubline = &toolSubline{
			prefixColor: scheme.Color.Text.Warning,
			nodes: []kitex.Node{
				kitex.Span.Style(
					style.S().
						Flex(0, 1).
						MinWidth(style.Cells(0)).
						WhiteSpace(style.WhiteSpacePre).
						Overflow(style.OverflowHidden).
						TextOverflow(style.TextOverflowEllipsis).
						Foreground(scheme.Color.Text.Warning), kitex.Text(output.Content)),
			},
		}
	}

	return wrapToolWidget(tool, scheme, headerNodes, warnSubline)
})

func ViewToolRenderer(tool store.ToolPart) kitex.Node {
	return ViewToolWidget(ViewToolWidgetProps{Tool: tool})
}

type LsToolWidgetProps struct {
	Tool store.ToolPart
}

func LsToolWidget(props LsToolWidgetProps) kitex.Node {
	return lsToolWidgetFC.Props(props)
}

var lsToolWidgetFC = kitex.FC("LsToolWidget", func(props LsToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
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

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Listing"
	if tool.Status == store.ToolSucceeded || failed {
		verb = "Listed"
	}

	status := tool.Status
	if failed {
		status = store.ToolFailed
	}

	leading := toolHeaderLeading(status, verb, true, scheme)
	headerNodes := append([]kitex.Node{}, leading...)
	headerNodes = append(headerNodes, renderPathNodes(path, true, scheme)...)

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

	if suffixNode := renderSuffixSpan(suffix, scheme); suffixNode != nil {
		headerNodes = append(headerNodes, suffixNode)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func LsToolRenderer(tool store.ToolPart) kitex.Node {
	return LsToolWidget(LsToolWidgetProps{Tool: tool})
}

func LsRenderer(tool store.ToolPart) kitex.Node {
	return LsToolRenderer(tool)
}

type GlobToolWidgetProps struct {
	Tool store.ToolPart
}

func GlobToolWidget(props GlobToolWidgetProps) kitex.Node {
	return globToolWidgetFC.Props(props)
}

var globToolWidgetFC = kitex.FC("GlobToolWidget", func(props GlobToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool
	input := parseToolInput[api.GlobInput](tool.Call)
	output := parseToolOutput[api.GlobOutput](tool.Response)

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Matching"
	if tool.Status == store.ToolSucceeded || failed {
		verb = "Matched"
	}

	status := tool.Status
	if failed {
		status = store.ToolFailed
	}

	hasTarget := input.Pattern != "" || (input.Path != "" && input.Path != ".")
	leading := toolHeaderLeading(status, verb, hasTarget, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if input.Pattern != "" {
		patternSpan := kitex.Span.Style(
			style.S().
				Flex(0, 0).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Primary), kitex.Text(input.Pattern))
		headerNodes = append(headerNodes, patternSpan)
	}

	if input.Path != "" && input.Path != "." {
		inSpan := kitex.Span.Style(
			style.S().
				Flex(0, 0).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Secondary), kitex.Text(" in "))
		headerNodes = append(headerNodes, inSpan)
		headerNodes = append(headerNodes, renderPathNodes(input.Path, true, scheme)...)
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

	if suffixNode := renderSuffixSpan(suffix, scheme); suffixNode != nil {
		headerNodes = append(headerNodes, suffixNode)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func GlobToolRenderer(tool store.ToolPart) kitex.Node {
	return GlobToolWidget(GlobToolWidgetProps{Tool: tool})
}

type GrepToolWidgetProps struct {
	Tool store.ToolPart
}

func GrepToolWidget(props GrepToolWidgetProps) kitex.Node {
	return grepToolWidgetFC.Props(props)
}

var grepToolWidgetFC = kitex.FC("GrepToolWidget", func(props GrepToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool
	input := parseToolInput[api.GrepInput](tool.Call)
	output := parseToolOutput[api.GrepOutput](tool.Response)

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Searching"
	if tool.Status == store.ToolSucceeded || failed {
		verb = "Searched"
	}

	status := tool.Status
	if failed {
		status = store.ToolFailed
	}

	hasTarget := input.Pattern != "" || input.Include != "" || (input.Path != "" && input.Path != ".")
	leading := toolHeaderLeading(status, verb, hasTarget, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if input.Pattern != "" {
		quotedPattern := fmt.Sprintf("%q", input.Pattern)
		patternSpan := kitex.Span.Style(
			style.S().
				Flex(0, 0).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Primary), kitex.Text(quotedPattern))
		headerNodes = append(headerNodes, patternSpan)
	}

	if input.Include != "" {
		includeSpan := kitex.Span.Style(
			style.S().
				Flex(0, 0).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Secondary), kitex.Text(" ("+input.Include+")"))
		headerNodes = append(headerNodes, includeSpan)
	}

	if input.Path != "" && input.Path != "." {
		inSpan := kitex.Span.Style(
			style.S().
				Flex(0, 0).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Secondary), kitex.Text(" in "))
		headerNodes = append(headerNodes, inSpan)
		headerNodes = append(headerNodes, renderPathNodes(input.Path, true, scheme)...)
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

	if suffixNode := renderSuffixSpan(suffix, scheme); suffixNode != nil {
		headerNodes = append(headerNodes, suffixNode)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func GrepToolRenderer(tool store.ToolPart) kitex.Node {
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
	Tool store.ToolPart
}

func ToolDefaultWidget(props ToolDefaultWidgetProps) kitex.Node {
	return toolDefaultWidgetFC.Props(props)
}

var toolDefaultWidgetFC = kitex.FC("ToolDefaultWidget", func(props ToolDefaultWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool

	name := tool.ID
	if tool.Call != nil {
		name = tool.Call.Name
	} else if tool.Response != nil && tool.Response.Name != "" {
		name = tool.Response.Name
	}
	verbs := [2]string{"Calling " + name, "Called " + name}

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := verbs[0]
	if tool.Status == store.ToolSucceeded || failed {
		verb = verbs[1]
	}

	status := tool.Status
	if failed {
		status = store.ToolFailed
	}

	arg := toolPrimaryArg(tool.Call)
	hasArg := arg != ""

	leading := toolHeaderLeading(status, verb, hasArg, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if hasArg {
		argSpan := kitex.Span.Style(
			style.S().
				Flex(0, 0).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Secondary), kitex.Text("("+arg+")"))
		headerNodes = append(headerNodes, argSpan)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func DefaultToolRenderer(tool store.ToolPart) kitex.Node {
	return ToolDefaultWidget(ToolDefaultWidgetProps{Tool: tool})
}

type WriteToolWidgetProps struct {
	Tool store.ToolPart
}

func WriteToolWidget(props WriteToolWidgetProps) kitex.Node {
	return writeToolWidgetFC.Props(props)
}

var writeToolWidgetFC = kitex.FC("WriteToolWidget", func(props WriteToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool
	input := parseToolInput[api.WriteInput](tool.Call)
	output := parseToolOutput[api.WriteOutput](tool.Response)

	path := input.Path
	if output.Path != "" {
		path = output.Path
	}

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Writing"
	if tool.Status == store.ToolSucceeded || failed {
		verb = "Wrote"
	}

	status := tool.Status
	if failed {
		status = store.ToolFailed
	}

	hasTarget := path != ""
	leading := toolHeaderLeading(status, verb, hasTarget, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if hasTarget {
		headerNodes = append(headerNodes, renderPathNodes(path, false, scheme)...)
	}

	if tool.Response != nil && !tool.Response.IsError {
		headerNodes = append(headerNodes, renderDiffStatNodes(output.Additions, output.Deletions, 0, scheme)...)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func WriteToolRenderer(tool store.ToolPart) kitex.Node {
	return WriteToolWidget(WriteToolWidgetProps{Tool: tool})
}

type EditToolWidgetProps struct {
	Tool store.ToolPart
}

func EditToolWidget(props EditToolWidgetProps) kitex.Node {
	return editToolWidgetFC.Props(props)
}

var editToolWidgetFC = kitex.FC("EditToolWidget", func(props EditToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool
	input := parseToolInput[api.EditInput](tool.Call)
	output := parseToolOutput[api.EditOutput](tool.Response)

	path := input.Path
	if output.Path != "" {
		path = output.Path
	}

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Editing"
	if tool.Status == store.ToolSucceeded || failed {
		verb = "Edited"
	}

	status := tool.Status
	if failed {
		status = store.ToolFailed
	}

	hasTarget := path != ""
	leading := toolHeaderLeading(status, verb, hasTarget, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if hasTarget {
		headerNodes = append(headerNodes, renderPathNodes(path, false, scheme)...)
	}

	if tool.Response != nil && !tool.Response.IsError {
		headerNodes = append(
			headerNodes,
			renderDiffStatNodes(output.Additions, output.Deletions, output.Replacements, scheme)...)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func EditToolRenderer(tool store.ToolPart) kitex.Node {
	return EditToolWidget(EditToolWidgetProps{Tool: tool})
}

type RemoveToolWidgetProps struct {
	Tool store.ToolPart
}

func RemoveToolWidget(props RemoveToolWidgetProps) kitex.Node {
	return removeToolWidgetFC.Props(props)
}

var removeToolWidgetFC = kitex.FC("RemoveToolWidget", func(props RemoveToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool
	input := parseToolInput[api.RemoveInput](tool.Call)
	output := parseToolOutput[api.RemoveOutput](tool.Response)

	path := input.Path
	if output.Path != "" {
		path = output.Path
	}

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Removing"
	if tool.Status == store.ToolSucceeded || failed {
		verb = "Removed"
	}

	status := tool.Status
	if failed {
		status = store.ToolFailed
	}

	hasTarget := path != ""
	leading := toolHeaderLeading(status, verb, hasTarget, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if hasTarget {
		headerNodes = append(headerNodes, renderPathNodes(path, false, scheme)...)
	}

	if tool.Response != nil && !tool.Response.IsError {
		headerNodes = append(headerNodes, renderDiffStatNodes(0, output.Deletions, 0, scheme)...)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func RemoveToolRenderer(tool store.ToolPart) kitex.Node {
	return RemoveToolWidget(RemoveToolWidgetProps{Tool: tool})
}

type BashToolWidgetProps struct {
	Tool store.ToolPart
}

func BashToolWidget(props BashToolWidgetProps) kitex.Node {
	return bashToolWidgetFC.Props(props)
}

var bashToolWidgetFC = kitex.FC("BashToolWidget", func(props BashToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool
	input := parseToolInput[api.BashInput](tool.Call)
	output := parseToolOutput[api.BashOutput](tool.Response)

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError) ||
		output.ExitCode != 0 ||
		output.Status == "failed"

	status := tool.Status
	if output.TaskID != "" && (output.Status == "running" || tool.Status == store.ToolRunning) {
		status = store.ToolRunning
	} else if failed {
		status = store.ToolFailed
	}

	verb := "Running"
	if status == store.ToolSucceeded || status == store.ToolFailed {
		verb = "Ran"
	}

	desc := strings.TrimSpace(strings.ReplaceAll(input.Description, "\n", " "))
	hasTarget := desc != ""
	leading := toolHeaderLeading(status, verb, hasTarget, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if hasTarget {
		descSpan := kitex.Span.Style(
			style.S().
				Flex(0, 1).
				MinWidth(style.Cells(0)).
				Overflow(style.OverflowHidden).
				TextOverflow(style.TextOverflowEllipsis).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Primary), kitex.Text(desc))
		headerNodes = append(headerNodes, descSpan)
	}

	if output.TaskID != "" && (output.Status == "running" || tool.Status == store.ToolRunning) {
		if suffixNode := renderSuffixSpan(fmt.Sprintf(" (background: %s)", output.TaskID), scheme); suffixNode != nil {
			headerNodes = append(headerNodes, suffixNode)
		}
	} else if tool.Response != nil {
		durStr := ""
		if output.DurationMs > 0 {
			durStr = formatDuration(output.DurationMs)
		}

		if output.ExitCode != 0 {
			secStyle := style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Secondary)
			errStyle := style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Error)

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
			if suffixNode := renderSuffixSpan(" ("+durStr+")", scheme); suffixNode != nil {
				headerNodes = append(headerNodes, suffixNode)
			}
		}
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	cmd := strings.TrimSpace(strings.ReplaceAll(input.Command, "\n", " "))
	var cmdSubline *toolSubline

	if cmd != "" {
		line2Nodes := []kitex.Node{
			kitex.Span.Style(
				style.S().
					Flex(0, 0).
					WhiteSpace(style.WhiteSpacePre).
					Foreground(scheme.Color.Text.Secondary), icon.FontAwesomeTerminal, kitex.Text(" ")),
			kitex.Span.Style(
				style.S().
					Flex(0, 1).
					MinWidth(style.Cells(0)).
					Overflow(style.OverflowHidden).
					TextOverflow(style.TextOverflowEllipsis).
					WhiteSpace(style.WhiteSpacePre).
					Foreground(scheme.Color.Text.Secondary),
				components.HighlightShellSpans(cmd, scheme, scheme.Color.Text.Secondary)...),
		}
		if input.Dir != "" && input.Dir != "." {
			line2Nodes = append(line2Nodes, kitex.Span.Style(
				style.S().
					Flex(0, 0).
					WhiteSpace(style.WhiteSpacePre).
					Foreground(scheme.Color.Text.Secondary), kitex.Text(" (in "+input.Dir+")")))
		}
		cmdSubline = &toolSubline{
			prefixColor: scheme.Color.Text.Secondary,
			nodes:       line2Nodes,
		}
	}

	return wrapToolWidget(tool, scheme, headerNodes, cmdSubline)
})

func BashToolRenderer(tool store.ToolPart) kitex.Node {
	return BashToolWidget(BashToolWidgetProps{Tool: tool})
}

type WebFetchToolWidgetProps struct {
	Tool store.ToolPart
}

func WebFetchToolWidget(props WebFetchToolWidgetProps) kitex.Node {
	return webFetchToolWidgetFC.Props(props)
}

var webFetchToolWidgetFC = kitex.FC("WebFetchToolWidget", func(props WebFetchToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool
	input := parseToolInput[api.WebFetchInput](tool.Call)
	output := parseToolOutput[api.WebFetchOutput](tool.Response)

	rawURL := input.URL
	if output.URL != "" {
		rawURL = output.URL
	}
	rawURL = strings.TrimSpace(rawURL)

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError) ||
		output.StatusCode >= 400

	verb := "Fetching"
	if tool.Status == store.ToolSucceeded || failed {
		verb = "Fetched"
	}

	status := tool.Status
	if failed {
		status = store.ToolFailed
	}

	hasTarget := rawURL != ""
	leading := toolHeaderLeading(status, verb, hasTarget, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if hasTarget {
		iconBox := kitex.Span.Style(
			style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre), icon.Globe, kitex.Text(" "))

		urlSpan := kitex.Span.Style(
			style.S().
				Flex(0, 1).
				MinWidth(style.Cells(0)).
				Overflow(style.OverflowHidden).
				TextOverflow(style.TextOverflowEllipsis).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Primary), kitex.Text(rawURL))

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

	if suffixNode := renderSuffixSpan(suffix, scheme); suffixNode != nil {
		headerNodes = append(headerNodes, suffixNode)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func WebFetchToolRenderer(tool store.ToolPart) kitex.Node {
	return WebFetchToolWidget(WebFetchToolWidgetProps{Tool: tool})
}

type WebSearchToolWidgetProps struct {
	Tool store.ToolPart
}

func WebSearchToolWidget(props WebSearchToolWidgetProps) kitex.Node {
	return webSearchToolWidgetFC.Props(props)
}

var webSearchToolWidgetFC = kitex.FC("WebSearchToolWidget", func(props WebSearchToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool
	input := parseToolInput[api.WebSearchInput](tool.Call)
	output := parseToolOutput[api.WebSearchOutput](tool.Response)

	query := strings.TrimSpace(input.Query)
	if output.Query != "" {
		query = strings.TrimSpace(output.Query)
	}

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	verb := "Searching"
	if tool.Status == store.ToolSucceeded || failed {
		verb = "Searched"
	}

	status := tool.Status
	if failed {
		status = store.ToolFailed
	}

	hasTarget := query != ""
	leading := toolHeaderLeading(status, verb, hasTarget, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if hasTarget {
		iconBox := kitex.Span.Style(
			style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre), icon.Globe, kitex.Text(" "))

		querySpan := kitex.Span.Style(
			style.S().
				Flex(0, 1).
				MinWidth(style.Cells(0)).
				Overflow(style.OverflowHidden).
				TextOverflow(style.TextOverflowEllipsis).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Primary), kitex.Text(query))

		headerNodes = append(headerNodes, iconBox, querySpan)
	}

	var suffix string
	if tool.Response != nil && !tool.Response.IsError {
		suffix = fmt.Sprintf("(%d results)", len(output.Results))
	}

	if suffixNode := renderSuffixSpan(suffix, scheme); suffixNode != nil {
		headerNodes = append(headerNodes, suffixNode)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func WebSearchToolRenderer(tool store.ToolPart) kitex.Node {
	return WebSearchToolWidget(WebSearchToolWidgetProps{Tool: tool})
}

type DownloadToolWidgetProps struct {
	Tool store.ToolPart
}

func DownloadToolWidget(props DownloadToolWidgetProps) kitex.Node {
	return downloadToolWidgetFC.Props(props)
}

var downloadToolWidgetFC = kitex.FC("DownloadToolWidget", func(props DownloadToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool
	input := parseToolInput[api.DownloadInput](tool.Call)
	output := parseToolOutput[api.DownloadOutput](tool.Response)

	path := input.Path
	if output.Path != "" {
		path = output.Path
	}

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError) ||
		output.StatusCode >= 400

	verb := "Downloading"
	if tool.Status == store.ToolSucceeded || failed {
		verb = "Downloaded"
	}

	status := tool.Status
	if failed {
		status = store.ToolFailed
	}

	hasTarget := path != ""
	leading := toolHeaderLeading(status, verb, hasTarget, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if hasTarget {
		headerNodes = append(headerNodes, renderPathNodes(path, false, scheme)...)
	}

	var suffix string
	if tool.Response != nil && !tool.Response.IsError && output.BytesWritten > 0 {
		suffix = fmt.Sprintf(" (%s)", formatBytes(int64(output.BytesWritten)))
	}

	if suffixNode := renderSuffixSpan(suffix, scheme); suffixNode != nil {
		headerNodes = append(headerNodes, suffixNode)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func DownloadToolRenderer(tool store.ToolPart) kitex.Node {
	return DownloadToolWidget(DownloadToolWidgetProps{Tool: tool})
}

type TasksToolWidgetProps struct {
	Tool store.ToolPart
}

func TasksToolWidget(props TasksToolWidgetProps) kitex.Node {
	return tasksToolWidgetFC.Props(props)
}

var tasksToolWidgetFC = kitex.FC("TasksToolWidget", func(props TasksToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool
	input := parseToolInput[api.TasksInput](tool.Call)
	output := parseToolOutput[api.TasksOutput](tool.Response)

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError)
	isDone := tool.Status == store.ToolSucceeded || failed

	status := tool.Status
	if failed {
		status = store.ToolFailed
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
	leading := toolHeaderLeading(status, verb, hasTarget, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if hasTarget {
		targetSpan := kitex.Span.Style(
			style.S().
				Flex(0, 0).
				WhiteSpace(style.WhiteSpacePre).
				Foreground(scheme.Color.Text.Primary), kitex.Text(target))
		headerNodes = append(headerNodes, targetSpan)
	}

	if suffixNode := renderSuffixSpan(suffix, scheme); suffixNode != nil {
		headerNodes = append(headerNodes, suffixNode)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func TasksToolRenderer(tool store.ToolPart) kitex.Node {
	return TasksToolWidget(TasksToolWidgetProps{Tool: tool})
}

type TodosToolWidgetProps struct {
	Tool store.ToolPart
}

func TodosToolWidget(props TodosToolWidgetProps) kitex.Node {
	return todosToolWidgetFC.Props(props)
}

var todosToolWidgetFC = kitex.FC("TodosToolWidget", func(props TodosToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool
	status := tool.Status
	isDone := status == store.ToolSucceeded || status == store.ToolFailed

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

	leading := toolHeaderLeading(status, verb, false, scheme)
	headerNodes := append([]kitex.Node{}, leading...)

	if suffixNode := renderSuffixSpan(suffix, scheme); suffixNode != nil {
		headerNodes = append(headerNodes, suffixNode)
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil {
		headerNodes = append(headerNodes, stateSuffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func TodosToolRenderer(tool store.ToolPart) kitex.Node {
	return TodosToolWidget(TodosToolWidgetProps{Tool: tool})
}
