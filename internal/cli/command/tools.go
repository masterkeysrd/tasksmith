package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/flight"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func (r *Registry) registerToolCommands() {
	r.Register(Command{
		Name:        "tools",
		Usage:       "/tools",
		Description: "List, inspect, and reload workspace tools",
		Handler:     r.handleTools,
	})
}

func (r *Registry) handleTools(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("/tools does not accept arguments (run /tools to browse the workspace toolset)")
	}
	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: slotView(ToolsBrowser),
	}))

	return nil
}

type ToolsStyles struct {
	Outer, Title, Scope, Secondary, Wrapped, Muted, Row, Section, Code style.Style
	Warning, Denied, Disabled, Cell, Badge, Empty                      style.Style
}

func NewToolsStyles(s *theme.Scheme) ToolsStyles {
	common := styles.NewCommon(s)
	border := style.SingleBorder().
		Top(true).
		Bottom(false).
		Left(false).
		Right(false).
		Color(s.Color.Border.Default)
	badge := style.S().
		WhiteSpace(style.WhiteSpacePre).
		MinWidth(style.Cells(0)).
		Overflow(style.OverflowHidden)

	return ToolsStyles{
		Outer: style.S().Border(border),
		Title: common.Title,
		Scope: style.S().
			Bold(true).
			Foreground(s.Color.Icon.Primary),
		Secondary: common.Secondary,
		Wrapped:   common.Secondary.WhiteSpace(style.WhiteSpacePreWrap),
		Muted:     common.Muted,
		Row:       common.Row,
		Section:   common.Row.Margin(1, 0, 0, 0),
		Code: style.S().
			Width(style.Pct(100)).
			MaxWidth(style.Pct(100)).
			MinWidth(style.Pct(0)),
		Warning:  common.Warning.Bold(true),
		Denied:   common.Error.Bold(true),
		Disabled: common.Muted.Bold(true),
		Cell: common.Row.
			Width(style.Pct(100)).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden),
		Badge: badge,
		Empty: common.Secondary.
			WhiteSpace(style.WhiteSpacePreWrap).
			MarginBottom(1),
	}
}

func (s ToolsStyles) status(status api.ToolStatus) style.Style {
	switch status {
	case api.ToolStatusEager:
		return s.Scope
	case api.ToolStatusDeferred:
		return s.Warning
	case api.ToolStatusDenied:
		return s.Denied
	case api.ToolStatusDisabled:
		return s.Disabled
	default:
		return s.Muted
	}
}

type ToolInspectorProps struct {
	Tool    api.Tool
	OnClose func()
}

type EmptyToolsViewProps struct {
	SlotID   string
	Notice   string
	OnReload func()
}

type ToolsScreenProps struct {
	SlotID string
	Route  flight.Route
}

type ToolsListProps struct {
	SlotID   string
	Title    string
	Tools    []api.Tool
	OnToggle func(uicomponents.Option)
	OnReload func()
}

type ToolDetailViewProps struct {
	Name    string
	Tools   []api.Tool
	OnClose func()
}

// ToolsBrowser renders an interactive tool table and schema inspector inside <Slot />.
var ToolsBrowser = kx.FC("ToolsBrowser", func(props SlotProps) kx.Node {
	slotID := props.SlotID

	return flight.Stack(flight.StackProps{
		InitialRoute: toolsListRoute{},
		RenderRoute: func(route flight.Route) kx.Node {
			return ToolsScreen.Props(ToolsScreenProps{SlotID: slotID, Route: route})
		},
	})
})

var ToolsScreen = kx.FC("ToolsScreen", func(props ToolsScreenProps) kx.Node {
	st := controller.Use()
	cache := queries.UseCache()
	nav := flight.UseNavigation()
	slotID := props.SlotID
	defaultAgent := state.UseWorkspace(state.WorkspaceState.SelectDefaultAgent)
	sessionAgent := state.UseSession(func(s state.SessionState) string { return s.Config.Agent })
	notice, setStatus := kx.UseState(resourceReload{})
	setNotice := func(text string) { setStatus(resourceReload{notice: text}) }

	agent := strings.TrimSpace(sessionAgent)
	if agent == "" {
		agent = strings.TrimSpace(defaultAgent)
	}

	toolsQuery := queries.UseTools(agent)
	tools := toolsQuery.Data
	kx.UseEffect(func() {
		if err := toolsQuery.Error; err != nil && !errors.Is(err, queries.ErrClientUnavailable) {
			st.AppendCommandOutput("/tools", "Failed to load workspace tools: "+err.Error())
		}
	}, toolsQuery.Error)

	c := st.Client()
	reload := queries.UseReloadWorkspace(func() {
		if c != nil {
			queries.InvalidateTools(cache, c)
		}
		setStatus(resourceReload{reloaded: true})
	}, func(err error) {
		setNotice("Failed to reload workspace: " + err.Error())
	})
	doReload := func() {
		if !reload.IsPending {
			setNotice("Reloading workspace tools via registry.Reload...")
			reload.Mutate(struct{}{})
		}
	}

	// toggleEnabled flips one tool's availability through the daemon, which
	// decides where the change lands: spec.enabled on a writable workspace
	// manifest, or a WORKSPACE.md tools policy exclusion for inherited and
	// built-in tools. The PATCH response already reflects the new state, but
	// statuses are agent-classified, so the listing is refetched.
	toggle := queries.UseSetToolEnabled(
		func(target queries.ToolToggle) {
			if target.Enabled {
				setNotice("Enabled " + target.Name + ".")
			} else {
				setNotice("Disabled " + target.Name + ".")
			}
		},
		func(target queries.ToolToggle, err error) {
			if errors.Is(err, queries.ErrToolListingRefresh) {
				setNotice("Updated " + target.Name + ", but " + err.Error())
				return
			}
			setNotice("Failed to update " + target.Name + ": " + err.Error())
		},
	)
	toggleEnabled := func(opt uicomponents.Option) {
		if c == nil || toggle.IsPending {
			return
		}

		for _, tool := range tools {
			if tool.Name == opt.Value {
				toggle.Mutate(queries.ToolToggle{
					Agent:   agent,
					Name:    tool.Name,
					Enabled: !tool.Enabled,
				})

				return
			}
		}
	}

	if toolsQuery.IsLoading {
		return LoadingHint.Props("Loading tools...")
	}

	if route, ok := props.Route.(toolDetailRoute); ok {
		return ToolDetailView.Props(ToolDetailViewProps{Name: route.Name, Tools: tools, OnClose: nav.Pop})
	}

	enabledCount := 0

	for i := range tools {
		if tools[i].Enabled {
			enabledCount++
		}
	}

	message := notice().message("tools", enabledCount)

	if len(tools) == 0 {
		return EmptyToolsView.Props(EmptyToolsViewProps{
			SlotID:   slotID,
			Notice:   message,
			OnReload: doReload,
		})
	}

	title := fmt.Sprintf("Tools (%d available)", enabledCount)
	if enabledCount < len(tools) {
		title = fmt.Sprintf("Tools (%d of %d available)", enabledCount, len(tools))
	}

	if message != "" {
		title = fmt.Sprintf("%s — %s", title, message)
	}

	return ToolsList.Props(ToolsListProps{
		SlotID:   slotID,
		Title:    title,
		Tools:    tools,
		OnToggle: toggleEnabled,
		OnReload: doReload,
	})
})

var ToolsList = kx.FC("ToolsList", func(props ToolsListProps) kx.Node {
	sheet := styles.Use(NewToolsStyles)
	st := controller.Use()
	nav := flight.UseNavigation()
	nameCol, statusCol, scopeCol, annotationCol := toolColumnWidths(props.Tools)

	opts := make([]uicomponents.Option, len(props.Tools))
	for i, tl := range props.Tools {
		statusBadge := toolStatusBadge(tl)
		scopeBadge := fmt.Sprintf("[%s]", ToolScope(tl))
		annotations := toolAnnotationBadges(tl)
		desc := format.CompactSingleLine(tl.Description, 0)

		statusNode := term.Box.Style(sheet.Cell,
			term.Span.Style(sheet.status(tl.Status).Merge(sheet.Badge), kx.Text(statusBadge)),
		)
		descNode := ResourceDescription.Props(desc)

		opts[i] = uicomponents.Option{
			Value:       tl.Name,
			Label:       tl.Name,
			Description: desc,
			Cells:       []string{tl.Name, statusBadge, scopeBadge, annotations, desc},
			CellNodes:   []kx.Node{nil, statusNode, nil, nil, descNode},
		}
	}

	inspect := func(opt uicomponents.Option) {
		nav.Push(toolDetailRoute{Name: opt.Value})
	}

	pickerProps := components.NewPicker(props.Title, opts, inspect)
	pickerProps.Columns = []uicomponents.Column{
		{Width: nameCol, Align: style.TextAlignLeft},
		{Width: statusCol, Align: style.TextAlignLeft},
		{Width: scopeCol, Align: style.TextAlignLeft},
		{Width: annotationCol, Align: style.TextAlignLeft},
		{Width: 0, Align: style.TextAlignLeft},
	}
	pickerProps.Filterable = false
	pickerProps.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "enter", Label: "Inspect tool"},
		{Key: "space", Label: "Enable/disable"},
		{Key: "r", Label: "Reload workspace"},
		{Key: "esc", Label: "Close"},
	}
	pickerProps.Keys = map[string]func(uicomponents.Option){
		"space": props.OnToggle,
		"r": func(_ uicomponents.Option) {
			props.OnReload()
		},
		"i": inspect,
	}
	pickerProps.OnCancel = func() {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID))
		st.AppendCommandOutput("/tools", "Exited /tools command")
	}

	return components.Picker.Props(pickerProps)
})

var EmptyToolsView = kx.FC("EmptyToolsView", func(props EmptyToolsViewProps) kx.Node {
	sheet := styles.Use(NewToolsStyles)
	st := controller.Use()
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"r"}, Label: "Reload workspace", OnPress: props.OnReload},
		{
			Keys:    []string{"esc", "escape"},
			Label:   "Close",
			OnPress: func() { st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID)) },
		},
	}, true)

	return uicomponents.Panel.Props(uicomponents.PanelProps{
		Title: "Tools (0 available)", Notice: props.Notice, Bindings: bindings,
	}, term.Span.Style(sheet.Empty, kx.Text("  No tools available in workspace.")))
})

var ToolDetailView = kx.FC("ToolDetailView", func(props ToolDetailViewProps) kx.Node {
	for _, tool := range props.Tools {
		if tool.Name == props.Name {
			return ToolInspector.Props(ToolInspectorProps{Tool: tool, OnClose: props.OnClose})
		}
	}

	return MissingToolView.Props(props.OnClose)
})

var ToolInspector = kx.FC("ToolInspector", func(props ToolInspectorProps) kx.Node {
	sheet := styles.Use(NewToolsStyles)
	tool := props.Tool
	line := func(face style.Style, text string) kx.Node {
		return term.Box.Style(sheet.Row, term.Span.Style(face, kx.Text(text)))
	}
	label := func(text string) kx.Node {
		return term.Box.Style(sheet.Section, term.Span.Style(sheet.Title, kx.Text(text)))
	}
	schema := func(value map[string]any) kx.Node {
		rendered := toolSchemaJSON(value)
		if rendered == "" {
			return line(sheet.Muted, "— (no schema declared)")
		}

		return uicomponents.CodeBlock.Props(uicomponents.CodeBlockProps{
			Code:       rendered,
			Lang:       "json",
			HideHeader: true,
			Compact:    true,
			Wrap:       true,
			Style:      sheet.Code,
		})
	}

	return uicomponents.ScrollViewer.Props(uicomponents.ScrollViewerProps{
		Header: []kx.Node{
			term.Span.Style(sheet.Title, kx.Textf("Tool: %s  ", tool.Name)),
			term.Span.Style(sheet.Scope, kx.Textf("[%s]  ", ToolScope(tool))),
			term.Span.Style(sheet.status(tool.Status), kx.Textf("%s  ", toolStatusBadge(tool))),
			term.Span.Style(sheet.Secondary, kx.Textf("(est. %s tok)", format.Tokens(tool.Tokens))),
		},
		HeaderMarginBottom: 1,
		Meta: []kx.Node{
			kx.If(tool.DisplayName != "" && tool.DisplayName != tool.Name, func() kx.Node {
				return line(sheet.Secondary, "Display name: "+tool.DisplayName)
			}),
			kx.If(tool.Description != "", func() kx.Node { return line(sheet.Secondary, tool.Description) }),
			label("Command"), line(sheet.Wrapped, toolCommandLine(tool)),
			label("Annotations"), line(sheet.Wrapped, toolInspectorAnnotations(tool)),
		},
		OuterStyle: &sheet.Outer,
		OnClose:    props.OnClose,
		Bindings: []uicomponents.KeyBinding{
			{Key: "↑/↓ or j/k", Label: "Scroll"},
			{Key: "pgup/pgdn", Label: "Page"},
			{Key: "esc", Label: "Return to tools"},
		},
	}, label("inputSchema"), schema(tool.InputSchema), label("outputSchema"), schema(tool.OutputSchema))
})

var MissingToolView = kx.FC("MissingToolView", func(onClose func()) kx.Node {
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"esc", "escape"}, Label: "Return to tools", OnPress: onClose},
	}, true)

	return uicomponents.Panel.Props(uicomponents.PanelProps{Notice: "Tool no longer available.", Bindings: bindings})
})

// ToolScope returns the canonical scope string for a tool:
// [Builtin], [Workspace], [Project], or [User].
func ToolScope(t api.Tool) string {
	if t.Scope != "" {
		return t.Scope
	}

	switch strings.ToLower(strings.TrimSpace(t.Namespace)) {
	case "workspace":
		return "Workspace"
	case "local", "project":
		return "Project"
	case "user":
		return "User"
	case "system", "builtin", "":
		return "Builtin"
	default:
		s := strings.TrimSpace(t.Namespace)
		if len(s) > 0 {
			return strings.ToUpper(s[:1]) + s[1:]
		}

		return "Builtin"
	}
}

// toolStatusBadge returns the availability badge for a tool in the active
// agent's toolset: [Eager] when loaded on the first request, [Deferred] when
// policy-allowed but discoverable only via tool_search, [Denied] when blocked
// by the workspace or agent tool policy ceiling, [Disabled] when the workspace
// switched the tool off (manifest spec.enabled or a WORKSPACE.md exclusion),
// and [Inactive] when the tool is not applicable to the agent at all. An empty
// badge is returned when the listing was not classified for an agent.
func toolStatusBadge(t api.Tool) string {
	switch t.Status {
	case api.ToolStatusEager:
		return "[Eager]"
	case api.ToolStatusDeferred:
		return "[Deferred]"
	case api.ToolStatusDenied:
		return "[Denied]"
	case api.ToolStatusDisabled:
		return "[Disabled]"
	case api.ToolStatusInactive:
		return "[Inactive]"
	default:
		return "[—]"
	}
}

// toolAnnotationBadges renders the safety annotations that shape a tool's
// permission posture as compact badges.
func toolAnnotationBadges(t api.Tool) string {
	var badges []string
	if t.Annotations.IsReadOnly {
		badges = append(badges, "[ReadOnly]")
	}

	if t.Annotations.IsDangerous {
		badges = append(badges, "[Dangerous]")
	}

	if t.Annotations.IsOpenWorld {
		badges = append(badges, "[OpenWorld]")
	}

	return strings.Join(badges, " ")
}

// toolCommandLine renders a tool's declared command line, or an em dash for
// host-native tools that run inside the daemon.
func toolCommandLine(t api.Tool) string {
	if len(t.Command) == 0 {
		return "—"
	}

	return strings.Join(t.Command, " ")
}

// toolSchemaJSON pretty-prints a JSON schema for the inspector, returning an
// empty string when the tool declares no schema for that direction.
func toolSchemaJSON(schema map[string]any) string {
	if len(schema) == 0 {
		return ""
	}

	out, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return ""
	}

	return string(out)
}

// toolColumnWidths sizes the browser's table columns so long tool names, status
// badges, scopes, and annotation sets stay readable. OptionList renders a
// fixed-width column as width minus its two-cell right padding (and the name
// column also carries the two-cell cursor prefix), so each width includes that
// overhead. Status and scope size to the widest badge present but never below
// the common vocabulary, so the columns stay stable for a typical toolset. The
// description column takes whatever width remains.
func toolColumnWidths(tools []api.Tool) (name, status, scope, annotations int) {
	longestName, longestStatus, longestScope, widestAnnotations := len("bash"), 0, 0, 0
	for _, t := range tools {
		if n := len(t.Name); n > longestName {
			longestName = n
		}

		if n := len(toolStatusBadge(t)); n > longestStatus {
			longestStatus = n
		}

		if n := len(ToolScope(t)) + 2; n > longestScope {
			longestScope = n
		}

		if n := len(toolAnnotationBadges(t)); n > widestAnnotations {
			widestAnnotations = n
		}
	}
	const columnPadding = 2
	name = min(max(longestName+2+columnPadding, 16), 30)
	status = max(longestStatus, len("[Deferred]")) + columnPadding + 1
	scope = max(longestScope, len("[Workspace]")) + columnPadding + 1

	annotations = min(max(widestAnnotations+columnPadding+1, 12), 36)

	return name, status, scope, annotations
}

func toolInspectorAnnotations(tool api.Tool) string {
	annotationText := toolAnnotationBadges(tool)
	if tool.Annotations.IsIdempotent {
		if annotationText != "" {
			annotationText += " "
		}
		annotationText += "[Idempotent]"
	}

	if tool.Annotations.UserHint != "" {
		if annotationText != "" {
			annotationText += "  "
		}
		annotationText += "hint: " + tool.Annotations.UserHint
	}

	if annotationText == "" {
		annotationText = "— (no safety annotations declared)"
	}

	return annotationText
}

type toolsListRoute struct{}

type toolDetailRoute struct{ Name string }
