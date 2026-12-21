package command

// This file holds the tool drill-down reached from a server's overview card: the
// filterable tool list and the read-only detail view for one tool.

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/tui/views"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
)

type MCPToolListProps struct {
	LivePaneProps
	Server api.MCPServer
	OnBack func()
	// onSelect opens the detail view for the chosen tool.
	OnSelect func(tool api.MCPToolSummary)
}

// MCPToolList lists one server's discovered tools. It stays filterable because a
// server can expose dozens of tools and their names are the only handle on them.
var MCPToolList = kx.FC("MCPToolList", func(props MCPToolListProps) kx.Node {
	mode := icon.UseMode()
	tools := props.Server.Tools

	pickerProps := components.NewPicker(
		fmt.Sprintf("%s — tools (%d)", props.Server.Name, len(tools)),
		nil,
		func(opt uicomponents.Option) {
			for _, tool := range tools {
				if tool.Name == opt.Value && props.OnSelect != nil {
					props.OnSelect(tool)
					return
				}
			}
		},
	)

	options := make([]uicomponents.Option, len(tools))
	for i, tool := range tools {
		policyGlyph := icon.CheckGlyph.For(mode)
		if !tool.Allowed {
			policyGlyph = icon.ErrorGlyph.For(mode)
		}

		options[i] = uicomponents.Option{
			Value:       tool.Name,
			Label:       mcpToolName(tool),
			Description: format.CompactSingleLine(tool.Description, 60),
			Cells:       []string{mcpToolName(tool), mcpToolBadge(tool)},
			Icon: MCPPolicyBadge.Props(MCPPolicyBadgeProps{
				Label:   policyGlyph,
				Allowed: tool.Allowed,
			}),
			CellNodes: []kx.Node{
				nil,
				MCPPolicyBadge.Props(MCPPolicyBadgeProps{
					Label:   mcpToolBadge(tool),
					Allowed: tool.Allowed,
				}),
			},
		}
	}
	pickerProps.Options = options
	pickerProps.Columns = []uicomponents.Column{
		{Width: 0, Align: style.TextAlignLeft},
		{Width: len("[Allowed] [ReadOnly] [Dangerous] [OpenWorld]") + 3, Align: style.TextAlignLeft},
	}
	pickerProps.Filterable = true
	pickerProps.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "type", Label: "Filter"},
		{Key: "enter", Label: "Details"},
		{Key: "esc", Label: "Back"},
	}
	pickerProps.OnCancel = func() {
		if props.OnBack != nil {
			props.OnBack()
		}
	}

	return components.Picker.Props(pickerProps)
})

type MCPToolDetailProps struct {
	LivePaneProps
	Server api.MCPServer
	Tool   api.MCPToolSummary
	// notice carries the outcome of the last action taken from this view, such as
	// a manifest edit, so the result is visible where the action was taken.
	Notice string
	// onEnable permits this tool in the server manifest. It is nil when the tool is
	// already allowed or the manifest cannot be rewritten, which is also when the
	// view withholds the `e` shortcut.
	OnEnable func()
	OnBack   func()
}

// MCPToolDetail shows everything known about one discovered tool, including
// the input schema it expects and, for a prohibited tool, the way to permit it.
var MCPToolDetail = kx.FC("MCPToolDetail", func(props MCPToolDetailProps) kx.Node {
	_ = icon.UseMode()
	common := styles.UseCommon()
	size := ui.UseViewportSize()
	width := int(size.Width) - mcpCardIndent
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Hint: "↑/↓", Label: "Scroll"},
		{Keys: []string{"e"}, Label: "Enable in manifest", OnPress: props.OnEnable, Disabled: props.OnEnable == nil},
		{Keys: []string{"esc", "escape"}, Label: "Back to tools", OnPress: props.OnBack},
	}, true)
	params := mcpToolParameters(props.Tool)
	description := strings.TrimSpace(props.Tool.Description)

	fullscreen := uicomponents.UseFullscreen()

	return uicomponents.ScrollViewer.Props(uicomponents.ScrollViewerProps{
		MaxHeight:  mcpInspectorHeight(int(size.Height), fullscreen),
		OuterStyle: &common.Panel,
		Bindings:   bindings,
	},
		MCPSectionHeading.Props(MCPSectionHeadingProps{
			Style: common.Title,
			Text:  mcpToolName(props.Tool),
		}),
		MCPSectionHeading.Props(MCPSectionHeadingProps{
			Style: common.Muted,
			Text:  props.Server.Name,
		}),
		kx.If(props.Notice != "", func() kx.Node {
			return MCPWrappedLines.Props(MCPWrappedLinesProps{
				Face:  common.Warning,
				Text:  props.Notice,
				Width: width,
			})
		}),
		MCPBlankRow(),
		uicomponents.KVList.Props(uicomponents.KVListProps{
			Indent:        mcpCardIndent,
			MinLabelWidth: len("Tool name:"),
			Items: []uicomponents.KVItem{
				mcpCardTextField("Tool name", mcpToolName(props.Tool), common.Secondary),
				mcpCardTextField("Full name", props.Tool.Name, common.Secondary),
				{Label: "Policy", ValueNode: MCPPolicyBadge.Props(MCPPolicyBadgeProps{
					Label:   mcpToolPolicyLine(props.Tool),
					Allowed: props.Tool.Allowed,
				})},
			},
		}),
		kx.If(description != "", func() kx.Node {
			return kx.Fragment(
				MCPBlankRow(), MCPSectionHeading.Props(MCPSectionHeadingProps{
					Style: common.Title,
					Text:  "Description:",
				}),
				MCPWrappedLines.Props(MCPWrappedLinesProps{
					Face:  common.Secondary,
					Text:  description,
					Width: width,
				}),
			)
		}),
		kx.If(len(params) > 0, func() kx.Node {
			return kx.Fragment(MCPBlankRow(), MCPSectionHeading.Props(MCPSectionHeadingProps{
				Style: common.Title,
				Text:  "Parameters:",
			}),
				kx.Map(params, func(param string, _ int) kx.Node {
					return MCPSectionHeading.Props(MCPSectionHeadingProps{
						Style: common.Secondary.WhiteSpace(style.WhiteSpacePre),
						Text:  param,
					})
				}))
		}),
	)
})

type MCPPolicyBadgeProps struct {
	Label   string
	Allowed bool
}

var MCPPolicyBadge = kx.FC("MCPPolicyBadge", func(props MCPPolicyBadgeProps) kx.Node {
	tone := uicomponents.ToneError
	if props.Allowed {
		tone = uicomponents.ToneSuccess
	}

	return uicomponents.Badge.Props(uicomponents.BadgeProps{Label: props.Label, Tone: tone})
})

// mcpToolName renders the name a discovered tool is called by, preferring the
// server's own name over the materialized "<server>__<tool>" form.
func mcpToolName(tool api.MCPToolSummary) string {
	if raw := strings.TrimSpace(tool.RawName); raw != "" {
		return raw
	}

	return tool.Name
}

// mcpToolPolicyLine renders a tool's policy verdict followed by its safety
// annotations, e.g. `✔ Allowed · [ReadOnly]`. The verdict leads because it decides
// whether the tool can run at all; the annotations only qualify what running it
// does, so they never stand alone.
func mcpToolPolicyLine(tool api.MCPToolSummary) string {
	mode := icon.ResolvedMode()
	line := icon.CheckGlyph.For(mode) + " Allowed"

	if !tool.Allowed {
		line = icon.ErrorGlyph.For(mode) + " Prohibited"
	}

	var badges []string
	if tool.Annotations.IsReadOnly {
		badges = append(badges, "[ReadOnly]")
	}

	if tool.Annotations.IsDangerous {
		badges = append(badges, "[Dangerous]")
	}

	if tool.Annotations.IsOpenWorld {
		badges = append(badges, "[OpenWorld]")
	}

	if len(badges) > 0 {
		line += " · " + strings.Join(badges, " ")
	}

	return line
}

// mcpToolParameters renders a tool's input schema as parameter rows, required
// parameters first and then optional ones alphabetically, because the required
// ones are what the caller has to work out before a call can succeed.
func mcpToolParameters(tool api.MCPToolSummary) []string {
	properties, _ := tool.InputSchema["properties"].(map[string]any)
	if len(properties) == 0 {
		return nil
	}
	required := map[string]bool{}
	switch list := tool.InputSchema["required"].(type) {
	case []any:
		for _, entry := range list {
			if name, ok := entry.(string); ok {
				required[name] = true
			}
		}
	case []string:
		for _, name := range list {
			required[name] = true
		}
	}

	names := slices.Sorted(maps.Keys(properties))
	slices.SortStableFunc(names, func(a, b string) int {
		if ra, rb := required[a], required[b]; ra != rb {
			if ra {
				return -1
			}

			return 1
		}

		return strings.Compare(a, b)
	})

	rows := make([]string, 0, len(names))
	for _, name := range names {
		entry, _ := properties[name].(map[string]any)

		paramType, _ := entry["type"].(string)
		if paramType == "" {
			paramType = "unknown"
		}

		label := "  ● " + name
		if required[name] {
			label += " (required)"
		}

		label += ": " + paramType
		if description, _ := entry["description"].(string); strings.TrimSpace(description) != "" {
			label += " - " + strings.TrimSpace(description)
		}
		rows = append(rows, label)
	}

	return rows
}
