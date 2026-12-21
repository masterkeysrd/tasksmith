package command

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/flight"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/tui/views"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/queries"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// enqueueMCPBrowser opens the server browser with an optional status line.
func enqueueMCPBrowser(st *controller.Controller, notice string) {
	enqueueMCPBrowserWithStore(st, notice, nil)
}

// enqueueMCPBrowserAuth opens the browser directly on the interactive
// authorization screen for one server. Naming a server in the composer is already
// the decision to authenticate it, so nothing is asked on the way in.
func enqueueMCPBrowserAuth(st *controller.Controller, name string) {
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: func(slotID string) kx.Node {
			return MCPBrowser.Props(MCPBrowserProps{
				SlotID:            slotID,
				AuthStore:         newMCPAuthStore(),
				InitialAuthServer: name,
			})
		},
	}))
}

func enqueueMCPBrowserWithStore(st *controller.Controller, notice string, noticeStore *kites.Store[string]) {
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: func(slotID string) kx.Node {
			return MCPBrowser.Props(MCPBrowserProps{
				SlotID:        slotID,
				InitialNotice: notice,
				NoticeStore:   noticeStore,
			})
		},
	}))
}

type MCPViewStyles struct {
	Success, Warning, Failure, Info, Muted, Cell, Clipped, Icon      style.Style
	Viewport, Heading, Title, Secondary, Scope, Disabled             style.Style
	SetupPanel, SetupPanelBusy, SetupSection, SetupRow, SetupDescRow style.Style
	SetupDesc, SetupCursor, SetupSelectedMark, SetupMutedMark        style.Style
	SetupLabel, SetupLabelFocused, SetupDestructive, SetupActionRow  style.Style
	SetupSpinnerRow                                                  style.Style
}

func NewMCPViewStyles(s *theme.Scheme) MCPViewStyles {
	common := styles.NewCommon(s)
	iconStyle := style.S().WhiteSpace(style.WhiteSpacePre)
	fixed := style.S().
		Flex(0, 0).
		WhiteSpace(style.WhiteSpacePre)
	wrappedPrimary := common.Primary.
		WhiteSpace(style.WhiteSpacePreWrap).
		OverflowWrap(style.OverflowWrapAnywhere)
	setupPanel := common.Column.
		Display(style.DisplayFlex).
		Padding(1, 2).
		Width(style.Pct(100))
	setupRow := common.Row.
		Display(style.DisplayFlex).
		Width(style.Pct(100)).
		MinWidth(style.Cells(0))

	return MCPViewStyles{
		Success: common.Success,
		Warning: common.Warning,
		Failure: common.Error,
		Info:    style.S().Foreground(s.Color.Text.Info),
		Muted:   common.Muted,
		Cell: common.Row.
			Width(style.Pct(100)).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden),
		Clipped: iconStyle.
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden),
		Icon: iconStyle,
		Viewport: common.Column.
			Width(style.Pct(100)).
			OverflowY(style.OverflowAuto).
			ScrollbarY(true),
		Heading:   common.Row.MarginBottom(1),
		Title:     common.Title,
		Secondary: common.Secondary,
		Scope: style.S().
			Bold(true).
			Foreground(s.Color.Icon.Primary),
		Disabled:          common.Muted.Bold(true),
		SetupPanel:        setupPanel.Border(style.RoundedBorder().Color(s.Color.Border.Focus)),
		SetupPanelBusy:    setupPanel.Border(style.RoundedBorder().Color(s.Color.Border.Default)),
		SetupSection:      common.Title.MarginTop(1),
		SetupRow:          setupRow,
		SetupDescRow:      style.S().Width(style.Pct(100)).Padding(0, 0, 0, 4),
		SetupDesc:         common.Muted.WhiteSpace(style.WhiteSpacePreWrap).OverflowWrap(style.OverflowWrapAnywhere),
		SetupCursor:       fixed.Bold(true).Foreground(s.Color.Icon.Primary),
		SetupSelectedMark: fixed.Foreground(s.Color.Text.Success),
		SetupMutedMark:    fixed.Foreground(s.Color.Text.Muted),
		SetupLabel:        wrappedPrimary,
		SetupLabelFocused: wrappedPrimary.Bold(true),
		SetupDestructive:  fixed.Foreground(s.Color.Text.Warning),
		SetupActionRow:    setupRow.MarginTop(1),
		SetupSpinnerRow:   style.S().Width(style.Pct(100)).MarginTop(1),
	}
}

func (s MCPViewStyles) iconColor(status api.MCPStatus) style.Style {
	switch status {
	case api.MCPStatusConnected:
		return s.Success
	case api.MCPStatusAuthRequired:
		return s.Warning
	case api.MCPStatusError:
		return s.Failure
	case api.MCPStatusConnecting:
		return s.Info
	default:
		return s.Muted
	}
}

func (s MCPViewStyles) rowColor(status api.MCPStatus) style.Style {
	if status == api.MCPStatusConnected || status == api.MCPStatusDisconnected {
		return s.Muted
	}

	return s.iconColor(status)
}

type MCPPromptStyles struct {
	Row, Header, Warning, Secondary, Muted, Input style.Style
}

func NewMCPPromptStyles(s *theme.Scheme) MCPPromptStyles {
	common := styles.NewCommon(s)

	return MCPPromptStyles{
		Row:       common.Row,
		Header:    common.Row.Margin(0, 0, 1, 0),
		Warning:   common.Warning.Bold(true),
		Secondary: common.Secondary,
		Muted:     common.Muted,
		Input:     style.S().Flex(1),
	}
}

// LivePaneProps is embedded in the props of every browser pane that renders the live
// MCP listing. Kitex memoizes a component whose subtree is large enough once its
// props compare equal, and it compares them by reflection at a bounded depth, which
// can judge two genuinely different servers or tools equal. A pane whose whole job is
// to report what the daemon just discovered would then keep painting the snapshot
// taken when it opened, so these panes decline memoization: re-rendering one small
// view is a far cheaper failure than showing a stale policy verdict.
type LivePaneProps struct{}

// Equal reports live pane props as never equal, which disables automatic memoization.
func (LivePaneProps) Equal(any) bool { return false }

type MCPBrowserProps struct {
	SlotID        string
	InitialNotice string
	NoticeStore   *kites.Store[string]
	// authStore carries an interactive authorization in progress. It is supplied
	// when the browser opens straight onto the authorization screen, so the flow
	// outlives the pane showing it.
	AuthStore *kites.Store[mcpAuthState]
	// initialAuthServer names the server to authorize as soon as the browser opens.
	InitialAuthServer string
}

// MCPBrowser renders the interactive MCP server browser inside <Slot />.
var MCPBrowser = kx.FC("MCPBrowser", func(props MCPBrowserProps) kx.Node {
	common := styles.UseCommon()

	return flight.Stack(flight.StackProps{
		InitialRoute: mcpRoute{},
		RenderRoute: func(r flight.Route) kx.Node {
			return ui.Box.Style(common.Column,
				MCPScreen.Props(MCPScreenProps{props, r.(mcpRoute)}),
			)
		},
	})
})

type MCPScreenProps struct {
	MCPBrowserProps
	Route mcpRoute
}

var MCPScreen = kx.FC("MCPScreen", func(props MCPScreenProps) kx.Node {
	st := controller.Use()
	nav := flight.UseNavigation()
	servers := state.UseWorkspace(state.WorkspaceState.SelectMCPServers)
	read, set := kx.UseState(mcpUIState{notice: props.InitialNotice})
	ui := mcpUI{read: read, change: set.Update}

	activeNoticeStore := props.NoticeStore
	if activeNoticeStore == nil {
		activeNoticeStore = emptyMCPNoticeStore
	}

	sharedNotice := kites.Use(activeNoticeStore, func(s string) string {
		return s
	})

	actions := useMCPActions(st, props.SlotID, servers, ui)
	auth := useMCPBrowserAuth(props, st, nav, servers, ui)
	useMCPListing(st, servers, ui)

	notice := firstNonEmpty(read().notice, sharedNotice)

	return MCPRouteView.Props(MCPRouteViewProps{
		MCPScreenProps: props,
		Servers:        servers,
		Actions:        actions,
		Auth:           auth,
		UI:             ui,
		Notice:         notice,
		ToolNotice:     read().toolNotice,
	})
})

type MCPRouteViewProps struct {
	LivePaneProps
	MCPScreenProps
	Servers    []api.MCPServer
	Actions    mcpActions
	Auth       mcpAuthActions
	UI         mcpUI
	Notice     string
	ToolNotice string
}

var MCPRouteView = kx.FC("MCPRouteView", func(props MCPRouteViewProps) kx.Node {
	st := controller.Use()
	nav := flight.UseNavigation()
	actions := props.Actions
	auth := props.Auth
	servers := props.Servers
	ui := props.UI
	current := props.Route
	catalog := queries.UseBuiltinMCPs()

	if current.pane == mcpPaneEnableBuiltin {
		for _, builtin := range catalog.Data {
			if builtin.Name == current.server {
				return MCPBuiltinSetup.Props(MCPBuiltinSetupProps{Builtin: builtin, SetNotice: ui.setNotice})
			}
		}

		return MCPEmptyNotice.Props(MCPEmptyNoticeProps{
			Title:   current.server,
			Message: "This built-in is no longer available.",
			Action:  nav.Pop,
		})
	}

	// useTarget runs a chosen prompt or resource, collecting arguments first when
	// the prompt declares any. The browser hides the composer while open, so it
	// closes before the turn is submitted.
	useTarget := func(target mcpTarget) {
		if target.kind == mcpTargetPrompt && mcpPromptNeedsArgs(target) {
			nav.Push(mcpRoute{
				pane:   mcpPaneArgs,
				server: target.server.Name,
				item:   target.name,
			})

			return
		}
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID))
		confirmMCPSubmission(st, target, "")
	}

	server, found := findMCPServer(servers, current.server)
	if current.server != "" && !found && (current.pane != mcpPaneAuth || props.InitialAuthServer == "") {
		back := func() { nav.Reset(mcpRoute{}) }
		if current.pane == mcpPaneAuth {
			back = auth.leave
		}

		return MCPEmptyNotice.Props(MCPEmptyNoticeProps{
			Title:   current.server,
			Message: "This server is no longer configured.",
			Action:  back,
		})
	}

	open := func(pane mcpPane) {
		ui.setNotice("")
		nav.Push(mcpRoute{pane: pane, server: current.server})
	}

	switch current.pane {
	case mcpPaneAuth:
		return MCPAuthScreen.Props(MCPAuthScreenProps{
			State:    auth.state,
			OnSubmit: auth.submit,
			OnClose:  auth.leave,
		})
	case mcpPaneArgs:
		target, found := mcpTargetFor(servers, current.server, mcpTargetPrompt, current.item)
		if !found {
			return MCPEmptyNotice.Props(
				MCPEmptyNoticeProps{
					Title:   current.item,
					Message: "This prompt is no longer available.",
					Action:  nav.Pop,
				},
			)
		}

		return MCPArgsPrompt.Props(MCPArgsPromptProps{
			Target: target,
			OnSubmit: func(args map[string]string) {
				submission := target
				submission.args = args
				st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID))
				confirmMCPSubmission(st, submission, "")
			},
			OnCancel: nav.Pop,
		})
	case mcpPanePrompts, mcpPaneResources:
		kind := mcpTargetPrompt
		if current.pane == mcpPaneResources {
			kind = mcpTargetResource
		}

		return MCPItemPicker.Props(MCPItemPickerProps{
			Server: server,
			Kind:   kind,
			OnBack: nav.Pop,
			// Routing through useTarget lets a prompt that declares arguments
			// collect them before it runs.
			OnSelect: useTarget,
		})
	case mcpPaneTools:
		return MCPToolList.Props(MCPToolListProps{
			Server: server,
			OnBack: nav.Pop,
			OnSelect: func(tool api.MCPToolSummary) {
				// A notice left over from another tool must not follow the user in here.
				ui.setToolNotice("")
				nav.Push(mcpRoute{pane: mcpPaneToolDetail, server: current.server, item: tool.Name})
			},
		})
	case mcpPaneToolDetail:
		idx := slices.IndexFunc(server.Tools, func(tool api.MCPToolSummary) bool { return tool.Name == current.item })
		if idx < 0 {
			return MCPEmptyNotice.Props(
				MCPEmptyNoticeProps{Title: current.item, Message: "This tool is no longer available.", Action: nav.Pop},
			)
		}
		tool := server.Tools[idx]
		// A prohibited tool can be permitted only where the manifest can be rewritten,
		// so the shortcut appears exactly when pressing it would do something.
		var onEnable func()
		if !tool.Allowed && mcpEnableManifestReason(server) == "" {
			onEnable = func() { actions.enableTool(server, tool) }
		}

		return MCPToolDetail.Props(MCPToolDetailProps{
			Server:   server,
			Tool:     tool,
			Notice:   props.ToolNotice,
			OnEnable: onEnable,
			OnBack: func() {
				ui.setToolNotice("")
				nav.Pop()
			},
		})
	case mcpPaneInspector:
		return MCPServerInspector.Props(MCPServerInspectorProps{
			Server: server,
			OnBack: func() {
				ui.setNotice("")
				nav.Reset(mcpRoute{})
			},
			OnTools:     func() { open(mcpPaneTools) },
			OnPrompts:   func() { open(mcpPanePrompts) },
			OnResources: func() { open(mcpPaneResources) },
			OnAuth:      func() { auth.open(server.Name) },
			OnRestart:   func() { actions.restart(server.Name) },
			OnToggle:    func() { actions.toggle(server.Name) },
		})
	}

	notice := props.Notice
	if notice == "" && catalog.IsError && !errors.Is(catalog.Error, queries.ErrClientUnavailable) {
		notice = "Failed to load built-ins: " + catalog.Error.Error()
	}

	return MCPServerList.Props(MCPServerListProps{
		SlotID:    props.SlotID,
		Servers:   servers,
		Builtins:  catalog.Data,
		Notice:    notice,
		Actions:   actions,
		OpenAuth:  auth.open,
		SetNotice: ui.setNotice,
	})
})

type MCPServerListProps struct {
	LivePaneProps
	SlotID    string
	Servers   []api.MCPServer
	Builtins  []api.BuiltinMCP
	Notice    string
	Actions   mcpActions
	OpenAuth  func(string)
	SetNotice func(string)
}

var MCPServerList = kx.FC("MCPServerList", func(props MCPServerListProps) kx.Node {
	sheet := styles.Use(NewMCPViewStyles)
	mode := icon.UseMode()
	size := ui.UseViewportSize()
	st := controller.Use()
	nav := flight.UseNavigation()

	var availableBuiltins []api.BuiltinMCP

	for _, builtin := range props.Builtins {
		if _, configured := findMCPServer(props.Servers, builtin.Name); !configured && !builtin.Installed {
			availableBuiltins = append(availableBuiltins, builtin)
		}
	}

	if len(props.Servers) == 0 && len(availableBuiltins) == 0 {
		message := "No MCP servers configured. Add one at .agents/mcps/<name>.mcp.yaml."
		if note := props.Notice; note != "" {
			message = note
		}

		return MCPEmptyNotice.Props(MCPEmptyNoticeProps{
			Title:    "Manage MCP servers (0 configured)",
			Message:  message,
			Action:   func() { st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID)) },
			OnReload: props.Actions.reload,
		})
	}

	listed := mcpGroupServers(props.Servers)
	nameCol, statusCol := mcpListColumns(listed, int(size.Width))

	options, groups := mcpListOptions(sheet, mode, listed, availableBuiltins, statusCol)

	inspect := func(opt uicomponents.Option) {
		pane := mcpPaneInspector
		if groups[opt.Value] == mcpBuiltinGroup {
			pane = mcpPaneEnableBuiltin
		}

		props.SetNotice("")
		nav.Push(mcpRoute{pane: pane, server: opt.Value})
	}
	toggle := func(opt uicomponents.Option) {
		if groups[opt.Value] == mcpBuiltinGroup {
			inspect(opt)
			return
		}

		props.Actions.toggle(opt.Value)
	}
	configuredOnly := func(action func(string)) func(uicomponents.Option) {
		return func(opt uicomponents.Option) {
			if groups[opt.Value] != mcpBuiltinGroup {
				action(opt.Value)
			}
		}
	}

	title := "Manage MCP servers"

	subtitle := mcpServerCountSubtitle(len(listed))
	if disabled := countDisabledMCPServers(listed); disabled > 0 {
		subtitle += fmt.Sprintf(" · %d disabled", disabled)
	}

	if note := strings.TrimSpace(props.Notice); note != "" {
		subtitle = subtitle + " · " + note
	}

	pickerProps := components.NewPicker(title, options, inspect)
	pickerProps.Subtitle = subtitle
	pickerProps.Columns = []uicomponents.Column{
		{Width: nameCol, Align: style.TextAlignLeft},
		{Width: statusCol, Align: style.TextAlignLeft},
	}
	pickerProps.GroupLabel = func(opt uicomponents.Option) string { return groups[opt.Value] }
	// Screen 1 stays unfiltered on purpose: a filter input would swallow the
	// printable keys this screen advertises, and every action is reachable from
	// the server card that Enter opens.
	pickerProps.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "enter", Label: "Open"},
		{Key: "e", Label: "Toggle"},
		{Key: "a", Label: "Auth"},
		{Key: "r", Label: "Restart"},
		{Key: "esc", Label: "Close"},
	}
	if len(listed) == 0 {
		pickerProps.Bindings = []uicomponents.KeyBinding{
			{Key: "↑/↓", Label: "Select"},
			{Key: "enter/space", Label: "Set up"},
			{Key: "esc", Label: "Close"},
		}
	}

	pickerProps.Keys = map[string]func(uicomponents.Option){
		"i":     inspect,
		"space": toggle,
		"e":     toggle,
		"a":     configuredOnly(props.OpenAuth),
		"r":     configuredOnly(props.Actions.restart),
		// Reload keeps R and its chord: the hint row is exactly full at the
		// narrowest supported width, so the toggle takes the advertised slot.
		"R":      func(_ uicomponents.Option) { props.Actions.reload() },
		"ctrl+r": func(_ uicomponents.Option) { props.Actions.reload() },
	}
	pickerProps.OnCancel = func() {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID))
		st.AppendCommandOutput("/mcp", "Exited /mcp command")
	}

	return components.Picker.Props(pickerProps)
})

type MCPBuiltinSetupProps struct {
	Builtin   api.BuiltinMCP
	SetNotice func(string)
}

var MCPBuiltinSetup = kx.FC("MCPBuiltinSetup", func(props MCPBuiltinSetupProps) kx.Node {
	sheet := styles.Use(NewMCPViewStyles)
	mode := icon.UseMode()
	nav := flight.UseNavigation()
	enable := queries.UseEnableBuiltinMCP()
	read, set := kx.UseState(mcpSetupState{scope: "workspace"})
	draft := read()
	builtin := props.Builtin
	confirm := 2 + len(builtin.Flags)

	move := func(delta int) func() {
		return func() {
			set.Update(func(s mcpSetupState) mcpSetupState {
				s.cursor = (s.cursor + delta + confirm + 1) % (confirm + 1)

				return s
			})
		}
	}
	submit := func() {
		if read().busy {
			return
		}

		draft.busy = true
		draft.failure = ""
		set(draft)
		enable(draft.request(builtin), func(text string, err error) {
			if err != nil {
				draft.busy = false
				draft.failure = api.CleanMCPError(err.Error())
				set(draft)

				return
			}

			props.SetNotice(text)
			nav.Pop()
		})
	}
	activate := func() {
		if draft.cursor == confirm {
			submit()

			return
		}
		set(draft.toggle(builtin))
	}

	var actions []uicomponents.KeyAction
	actions = append(actions,
		uicomponents.KeyAction{
			Keys:    []string{"up", "k", "ctrl+p"},
			Hint:    "↑/↓",
			Label:   "Navigate",
			OnPress: move(-1),
		},
		uicomponents.KeyAction{
			Keys:    []string{"down", "j", "ctrl+n"},
			OnPress: move(1),
		},
	)

	switch {
	case draft.cursor < 2:
		actions = append(actions, uicomponents.KeyAction{
			Keys:    []string{"space", "enter"},
			Hint:    "space/enter",
			Label:   "Select",
			OnPress: activate,
		})
	case draft.cursor < confirm:
		actions = append(actions, uicomponents.KeyAction{
			Keys:    []string{"space", "enter"},
			Hint:    "space/enter",
			Label:   "Toggle",
			OnPress: activate,
		})
	default:
		actions = append(actions, uicomponents.KeyAction{
			Keys:    []string{"enter"},
			Hint:    "enter",
			Label:   "Enable",
			OnPress: submit,
		})
	}

	actions = append(actions, uicomponents.KeyAction{
		Keys:    []string{"esc", "escape"},
		Label:   "Back",
		OnPress: nav.Pop,
	})

	bindings := uicomponents.UseKeyMap(actions, !draft.busy)

	panelStyle := sheet.SetupPanel
	if draft.busy {
		panelStyle = sheet.SetupPanelBusy
	}

	confirmFocused := !draft.busy && draft.cursor == confirm

	confirmCursor := "  "
	if confirmFocused {
		confirmCursor = "❯ "
	}

	confirmLabelStyle := sheet.SetupLabel
	if confirmFocused {
		confirmLabelStyle = sheet.SetupLabelFocused
	}

	return uicomponents.Panel.Props(uicomponents.PanelProps{
		Title:      "Enable built-in MCP: " + builtin.Name,
		Subtitle:   builtin.Description,
		OuterStyle: &panelStyle,
		Bindings:   bindings,
		Error:      draft.failure,
	},
		ui.Box.Style(sheet.SetupSection, ui.Span.Style(sheet.Title, kx.Text("Scope"))),
		MCPSetupRow.Props(MCPSetupRowProps{
			Label:       "Workspace",
			Description: ".agents/mcps/" + builtin.Name + ".mcp.md · project-scoped, requires /trust",
			Focused:     !draft.busy && draft.cursor == 0,
			Selected:    draft.scope == "workspace",
		}),
		MCPSetupRow.Props(MCPSetupRowProps{
			Label:       "Global",
			Description: "~/.config/tasksmith/agents/mcps/" + builtin.Name + ".mcp.md · connects immediately",
			Focused:     !draft.busy && draft.cursor == 1,
			Selected:    draft.scope == "global",
		}),
		kx.If(len(builtin.Flags) > 0, func() kx.Node {
			return ui.Box.Style(sheet.SetupSection, ui.Span.Style(sheet.Title, kx.Text("Optional flags")))
		}),
		kx.Map(builtin.Flags, func(flag api.BuiltinMCPFlag, i int) kx.Node {
			return MCPSetupRow.Props(MCPSetupRowProps{
				Label:       "--" + flag.Name,
				Description: flag.Description,
				Focused:     !draft.busy && draft.cursor == i+2,
				Selected:    slices.Contains(draft.flags, flag.Name),
				Checkbox:    true,
				Destructive: flag.Destructive,
			})
		}),
		kx.IfElseFn(draft.busy, func() kx.Node {
			return ui.Box.Style(sheet.SetupSpinnerRow, components.Spinner.Props(components.SpinnerProps{
				Text:   "Enabling...",
				Status: api.StatusExecuting,
			}))
		}, func() kx.Node {
			return ui.Box.Style(sheet.SetupActionRow,
				ui.Span.Style(sheet.SetupCursor, kx.Text(confirmCursor)),
				ui.Span.Style(sheet.SetupSelectedMark, kx.Text(icon.CheckGlyph.For(mode)+" ")),
				ui.Span.Style(confirmLabelStyle, kx.Text("Enable "+builtin.Name)),
			)
		}),
	)
})

type MCPSetupRowProps struct {
	Label, Description                       string
	Focused, Selected, Checkbox, Destructive bool
}

var MCPSetupRow = kx.FC("MCPSetupRow", func(props MCPSetupRowProps) kx.Node {
	sheet := styles.Use(NewMCPViewStyles)
	mode := icon.UseMode()
	glyph := icon.CircleOutlineGlyph

	switch {
	case props.Checkbox && props.Selected:
		glyph = icon.TodoDoneGlyph
	case props.Checkbox:
		glyph = icon.TodoPendingGlyph
	case props.Selected:
		glyph = icon.CircleFilledGlyph
	}

	cursor := "  "
	if props.Focused {
		cursor = "❯ "
	}

	markStyle := sheet.SetupMutedMark
	if props.Selected {
		markStyle = sheet.SetupSelectedMark
	}

	labelStyle := sheet.SetupLabel
	if props.Focused {
		labelStyle = sheet.SetupLabelFocused
	}

	return kx.Fragment(
		ui.Box.Style(sheet.SetupRow,
			ui.Span.Style(sheet.SetupCursor, kx.Text(cursor)),
			ui.Span.Style(markStyle, kx.Text(glyph.For(mode)+" ")),
			ui.Span.Style(labelStyle, kx.Text(props.Label)),
			kx.If(props.Destructive, func() kx.Node {
				return ui.Span.Style(sheet.SetupDestructive, kx.Text("  (destructive)"))
			}),
		),
		kx.If(props.Description != "", func() kx.Node {
			return ui.Box.Style(sheet.SetupDescRow, ui.Span.Style(sheet.SetupDesc, kx.Text(props.Description)))
		}),
	)
})

type MCPServerInspectorProps struct {
	LivePaneProps
	Server      api.MCPServer
	OnBack      func()
	OnTools     func()
	OnPrompts   func()
	OnResources func()
	OnAuth      func()
	OnRestart   func()
	OnToggle    func()
}

// MCPServerInspector renders one server's metadata and everything discovered on it.
var MCPServerInspector = kx.FC("MCPServerInspector", func(props MCPServerInspectorProps) kx.Node {
	st := styles.Use(NewMCPViewStyles)
	scroll := uicomponents.UseScroll(uicomponents.ScrollOptions{PageOnly: true})
	winSize := ui.UseViewportSize()

	actions := mcpMenuActions{
		onBack:      props.OnBack,
		onTools:     props.OnTools,
		onPrompts:   props.OnPrompts,
		onResources: props.OnResources,
		onAuth:      props.OnAuth,
		onRestart:   props.OnRestart,
		onToggle:    props.OnToggle,
	}
	items := mcpMenuFor(props.Server)

	menuItems := make([]uicomponents.ActionMenuItem, len(items))
	for i, item := range items {
		menuItems[i] = uicomponents.ActionMenuItem{
			ID:       fmt.Sprintf("%d", i),
			Label:    item.Label,
			Shortcut: item.Key,
		}
	}

	trail.UseInput(func(input string, k event.KeyEvent) {
		if k.MatchString("esc", "escape") {
			actions.run(mcpMenuBack)
			return
		}
		scroll.HandleKey(input, k)
	})

	fullscreen := uicomponents.UseFullscreen()

	return uicomponents.Panel.Props(
		uicomponents.PanelProps{},
		ui.Box(
			ui.BoxProps{
				Ref:   scroll.Ref,
				Style: st.Viewport.MaxHeight(style.Cells(mcpInspectorHeight(int(winSize.Height), fullscreen))),
			},
			MCPOverviewCard.Props(MCPOverviewCardProps{Server: props.Server}),
			MCPBlankRow(),
			uicomponents.ActionMenu.Props(uicomponents.ActionMenuProps{
				Items: menuItems, Numbered: true, Indent: mcpCardIndent, UnselectedStyle: &st.Secondary,
				OnSelect: func(index int, _ uicomponents.ActionMenuItem) {
					if index >= 0 && index < len(items) {
						actions.run(items[index].Action)
					}
				},
			}),
			uicomponents.KeyboardHint.Props(
				uicomponents.KeyboardHintProps{Bindings: mcpInspectorBindings(items, int(winSize.Width))},
			),
		),
	)
})

type MCPOverviewCardProps struct {
	LivePaneProps
	Server api.MCPServer
}

// MCPOverviewCard renders the overview card: the server title, its description when
// it declares one, and the aligned metadata rows.
var MCPOverviewCard = kx.FC("MCPOverviewCard", func(props MCPOverviewCardProps) kx.Node {
	sheet := styles.Use(NewMCPViewStyles)
	_ = icon.UseMode()
	server := props.Server

	return kx.Fragment(
		ui.Box.Style(sheet.Heading,
			ui.Span.Style(sheet.Title, kx.Text(mcpServerName(server)+" MCP Server")),
		),
		kx.If(strings.TrimSpace(server.Description) != "", func() kx.Node {
			return MCPSectionHeading.Props(MCPSectionHeadingProps{
				Style: sheet.Muted,
				Text:  "  " + server.Description,
			})
		}),
		uicomponents.KVList.Props(uicomponents.KVListProps{
			Items:         mcpStyledFields(sheet, server),
			Indent:        mcpCardIndent,
			MinLabelWidth: mcpCardLabelWidth - 2,
		}),
	)
})

type MCPItemPickerProps struct {
	LivePaneProps
	Server api.MCPServer
	Kind   mcpTargetKind
	OnBack func()
	// onSelect decides what happens to a chosen item. The browser routes it
	// through its own state machine so a prompt that declares arguments collects
	// them before running.
	OnSelect func(target mcpTarget)
}

// MCPItemPicker lists one server's prompts or resources and uses the selected
// one, routing prohibited items through the Option B confirmation. It is
// searchable, which is what makes a server with dozens of items usable.
var MCPItemPicker = kx.FC("MCPItemPicker", func(props MCPItemPickerProps) kx.Node {
	noun := "prompts"
	if props.Kind == mcpTargetResource {
		noun = "resources"
	}

	var items []mcpTarget
	descriptions := make(map[string]string)

	switch props.Kind {
	case mcpTargetPrompt:
		for _, prompt := range props.Server.Prompts {
			items = append(items, mcpTarget{
				server:  props.Server,
				kind:    mcpTargetPrompt,
				name:    prompt.Name,
				allowed: prompt.Allowed,
			})
			descriptions["prompt:"+prompt.Name] = prompt.Description
		}
	case mcpTargetResource:
		for _, resource := range props.Server.Resources {
			items = append(items, mcpTarget{
				server:  props.Server,
				kind:    mcpTargetResource,
				name:    resource.Name,
				uri:     resource.URI,
				allowed: resource.Allowed,
			})

			description := resource.URI
			if resource.Description != "" {
				description = resource.Description + " · " + resource.URI
			}
			descriptions["resource:"+resource.URI] = description
		}
	}

	if len(items) == 0 {
		return MCPEmptyNotice.Props(MCPEmptyNoticeProps{
			Title:   props.Server.Name + " — " + noun,
			Message: "No " + noun + " discovered on this server yet.",
			Action:  props.OnBack,
		})
	}

	options := make([]uicomponents.Option, len(items))
	for i, target := range items {
		key := string(target.kind) + ":"
		if target.kind == mcpTargetResource {
			key += target.uri
		} else {
			key += target.name
		}
		badge := mcpItemBadge(target.allowed)
		options[i] = uicomponents.Option{
			Value:       target.slotValue(),
			Label:       target.label(),
			Description: descriptions[key],
			Cells:       []string{mcpItemCell(target), badge},
			CellNodes: []kx.Node{nil, MCPPolicyBadge.Props(MCPPolicyBadgeProps{
				Label:   badge,
				Allowed: target.allowed,
			})},
		}
	}

	pickerProps := components.NewPicker(
		fmt.Sprintf("%s — %s (%d)", props.Server.Name, noun, len(items)),
		options,
		func(opt uicomponents.Option) {
			serverName, kind, item, ok := parseMCPSlotValue(opt.Value)
			if !ok {
				return
			}

			target, found := mcpTargetFor([]api.MCPServer{props.Server}, serverName, kind, item)
			if !found {
				return
			}

			if props.OnSelect != nil {
				props.OnSelect(target)
			}
		},
	)
	pickerProps.Columns = []uicomponents.Column{
		{Width: 0, Align: style.TextAlignLeft},
		{Width: len("[Prohibited]") + 3, Align: style.TextAlignLeft},
	}
	pickerProps.Filterable = true
	pickerProps.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "type", Label: "Filter"},
		{Key: "enter", Label: "Use item"},
		{Key: "esc", Label: "Back"},
	}
	pickerProps.OnCancel = func() {
		if props.OnBack != nil {
			props.OnBack()
		}
	}

	return components.Picker.Props(pickerProps)
})

type MCPArgsPromptProps struct {
	Target   mcpTarget
	OnSubmit func(args map[string]string)
	OnCancel func()
}

// MCPArgsPrompt collects a prompt's arguments as a JSON object. A
// single-argument prompt accepts a bare value, which is the common case.
var MCPArgsPrompt = kx.FC("MCPArgsPrompt", func(props MCPArgsPromptProps) kx.Node {
	sheet := styles.Use(NewMCPPromptStyles)
	st := controller.Use()
	value, setValue := kx.UseStateFunc(func() string {
		return mcpPromptArgsTemplate(props.Target)
	})
	inputRef := kx.UseRef[dom.Element](nil)
	trail.UseFocus(inputRef, trail.FocusOptions{AutoFocus: true, IsActive: true})

	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"enter"}, Label: "Run prompt", OnPress: func() {
			args, err := parseMCPPromptArgs(props.Target, value())
			if err != nil {
				st.AppendError("MCP", err.Error())
				return
			}

			if props.OnSubmit != nil {
				props.OnSubmit(args)
			}
		}},
		{Keys: []string{"esc", "escape"}, Label: "Cancel", OnPress: props.OnCancel},
	}, true)

	return uicomponents.Panel.Props(
		uicomponents.PanelProps{Title: "Arguments for " + props.Target.ref(), Bindings: bindings},
		ui.Box.Style(sheet.Row,
			ui.Span.Style(sheet.Secondary, kx.Text("> ")),
			ui.Input(ui.InputProps{
				Ref:           inputRef,
				Value:         value(),
				Style:         sheet.Input,
				OnValueChange: setValue,
			}),
		),
		MCPSectionHeading.Props(MCPSectionHeadingProps{
			Style: sheet.Muted,
			Text:  "  " + mcpPromptArgsDescription(props.Target),
		}),
	)
})

type MCPAuthScreenProps struct {
	State    *kites.Store[mcpAuthState]
	OnSubmit func(string)
	OnClose  func()
}

var MCPAuthScreen = kx.FC("MCPAuthScreen", func(props MCPAuthScreenProps) kx.Node {
	state := kites.Use(props.State, func(s mcpAuthState) mcpAuthState { return s })

	return uicomponents.OAuthPrompt.Props(uicomponents.OAuthPromptProps{
		Title:    "Authenticating with " + state.server + "…",
		AuthURL:  state.authURL,
		Status:   state.status,
		OnSubmit: props.OnSubmit,
		OnClose:  props.OnClose,
	})
})

type MCPEmptyNoticeProps struct {
	Title   string
	Message string
	Action  func()
	// onReload optionally offers a workspace reload, which is what a user needs
	// right after adding a manifest that has not been discovered yet.
	OnReload func()
	// onAdd optionally offers the view's own add flow, so an empty listing can
	// bootstrap its first entry instead of dead-ending on esc.
	OnAdd    func()
	AddLabel string
}

// MCPEmptyNotice reports an empty list with a way back.
var MCPEmptyNotice = kx.FC("MCPEmptyNotice", func(props MCPEmptyNoticeProps) kx.Node {
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{
			Keys:     []string{"R", "ctrl+r"},
			Hint:     "R / ctrl+r",
			Label:    "Reload workspace",
			Disabled: props.OnReload == nil,
			OnPress:  props.OnReload,
		},
		{
			Keys:     []string{"a", "n"},
			Label:    cmp.Or(props.AddLabel, "Add"),
			Disabled: props.OnAdd == nil,
			OnPress:  props.OnAdd,
		},
		{Keys: []string{"esc", "escape"}, Label: "Back", OnPress: props.Action},
	}, true)

	return uicomponents.Panel.Props(uicomponents.PanelProps{
		Title:    props.Title,
		Notice:   props.Message,
		Bindings: bindings,
	})
})

type MCPProhibitedHeaderProps struct{ Message string }

var MCPProhibitedHeader = kx.FC("MCPProhibitedHeader", func(props MCPProhibitedHeaderProps) kx.Node {
	sheet := styles.Use(NewMCPPromptStyles)

	return ui.Box.Style(sheet.Header, ui.Span.Style(sheet.Warning, kx.Text(props.Message)))
})

type MCPWrappedLinesProps struct {
	Face  style.Style
	Text  string
	Width int
}

var MCPWrappedLines = kx.FC("MCPWrappedLines", func(props MCPWrappedLinesProps) kx.Node {
	return kx.Map(mcpWrapText(props.Text, props.Width, 0), func(line string, _ int) kx.Node {
		return MCPSectionHeading.Props(MCPSectionHeadingProps{
			Style: props.Face.WhiteSpace(style.WhiteSpacePre),
			Text:  line,
		})
	})
})

type MCPSectionHeadingProps struct {
	Style style.Style
	Text  string
}

var MCPSectionHeading = kx.FC("MCPSectionHeading", func(props MCPSectionHeadingProps) kx.Node {
	return MCPDetailRow(
		ui.Span.Style(props.Style, kx.Text(props.Text)),
	)
})

var MCPBlankRow = kx.FC("MCPBlankRow", func(_ kx.NoProps) kx.Node {
	return MCPDetailRow(
		ui.Span(ui.SpanProps{}, kx.Text("")),
	)
})

// MCPDetailRow renders one logical inspector line. Each line needs its own
// flex-row box because sibling spans inside a column box collapse onto one row.
var MCPDetailRow = kx.FCC("MCPDetailRow", func(_ kx.NoProps, items ...kx.Node) kx.Node {
	common := styles.UseCommon()

	return ui.Box.Style(common.Row, items...)
})

// mcpScope renders a server's scope badge, falling back to the namespace and
// then to Workspace, where an unscoped project manifest lives.
func mcpScope(server api.MCPServer) string {
	if scope := strings.TrimSpace(server.Scope); scope != "" {
		return "[" + scope + "]"
	}

	if ns := strings.TrimSpace(server.Namespace); ns != "" {
		return "[" + ns + "]"
	}

	return "[Workspace]"
}

// mcpScopeOrder lists scope names in the order the browser groups them, weakest
// override first so the servers closest to the repository appear at the top.
var mcpScopeOrder = []string{"Project", "Workspace", "User", "Builtin"}

// mcpScopeName renders a server's bare scope name, using the namespace and then
// Workspace as fallbacks the way mcpScope does.
func mcpScopeName(server api.MCPServer) string {
	scope := strings.Trim(mcpScope(server), "[]")
	for _, known := range mcpScopeOrder {
		if strings.EqualFold(scope, known) {
			return known
		}
	}

	if scope != "" {
		return scope
	}

	return "Workspace"
}

// mcpScopeRank returns the display rank of a scope name. An unrecognised scope
// sorts after the known tiers but before nothing, so it still groups together.
func mcpScopeRank(scope string) int {
	for i, known := range mcpScopeOrder {
		if scope == known {
			return i
		}
	}

	return len(mcpScopeOrder)
}

// mcpGroupServers returns the servers ordered by scope tier and then by name,
// which is the order the browser lists them in.
func mcpGroupServers(servers []api.MCPServer) []api.MCPServer {
	ordered := slices.Clone(servers)
	slices.SortStableFunc(ordered, func(a, b api.MCPServer) int {
		if rank := mcpScopeRank(mcpScopeName(a)) - mcpScopeRank(mcpScopeName(b)); rank != 0 {
			return rank
		}

		return strings.Compare(a.Name, b.Name)
	})

	return ordered
}

// mcpScopeLocation renders the shortened directory a scope's manifests live in,
// taken from a server's own portable manifest path. It returns "" when the path
// is unknown, so a heading never shows empty parentheses.
func mcpScopeLocation(server api.MCPServer) string {
	manifest := strings.TrimSpace(server.Path)
	if manifest == "" {
		return ""
	}

	dir := path.Dir(filepath.ToSlash(manifest))
	if dir == "." || dir == "/" || dir == "" {
		return ""
	}

	return format.ShortenHomePath(filepath.FromSlash(dir))
}

// mcpScopeHeading renders the muted heading above one scope group, naming the
// directory its manifests live in when it is known.
func mcpScopeHeading(server api.MCPServer) string {
	title := mcpScopeName(server) + " MCPs"
	if location := mcpScopeLocation(server); location != "" {
		return title + " (" + location + ")"
	}

	return title
}

// mcpStatusIcon renders the glyph shown in a list row's cursor gutter.
func mcpStatusIcon(status api.MCPStatus) string {
	mode := icon.ResolvedMode()

	switch status {
	case api.MCPStatusConnected:
		return icon.CheckGlyph.For(mode)
	case api.MCPStatusAuthRequired:
		return icon.WarningGlyph.For(mode)
	case api.MCPStatusError:
		return icon.ErrorGlyph.For(mode)
	case api.MCPStatusConnecting:
		return icon.SyncGlyph.For(mode)
	default:
		return icon.CircleOutlineGlyph.For(mode)
	}
}

// mcpStatusIconColor maps a connection state to its icon color: connected is
// green, authorization pending is yellow, a failure is red, an in-flight
// connection is cyan, and everything else is muted.
func mcpStatusIconColor(scheme *theme.Scheme, status api.MCPStatus) style.Style {
	return NewMCPViewStyles(scheme).iconColor(status)
}

// mcpCapabilitySummary renders what a connected server offers, e.g.
// "25 tools · 2 prompts", or "connected" when it discovered nothing. Prohibited
// items are called out only when policy blocks some of them, because listing
// "24/25 tools" everywhere would shout about a policy that rarely exists.
func mcpCapabilitySummary(server api.MCPServer) string {
	var parts []string
	if n := len(server.Tools); n > 0 {
		parts = append(parts, mcpCapabilityCount(server.Tools, countAllowedTools(server.Tools), "tool", "tools"))
	}

	if n := len(server.Prompts); n > 0 {
		parts = append(
			parts,
			mcpCapabilityCount(server.Prompts, countAllowedPrompts(server.Prompts), "prompt", "prompts"),
		)
	}

	if n := len(server.Resources); n > 0 {
		parts = append(
			parts,
			mcpCapabilityCount(server.Resources, countAllowedResources(server.Resources), "resource", "resources"),
		)
	}

	if len(parts) == 0 {
		return "connected"
	}

	return strings.Join(parts, " · ")
}

// mcpCapabilityCount renders one discovered kind's count, appending how many are
// allowed only when the server's policy blocks some of them.
func mcpCapabilityCount[T any](items []T, allowed int, singular, plural string) string {
	noun := plural
	if len(items) == 1 {
		noun = singular
	}

	if allowed < len(items) {
		return fmt.Sprintf("%d %s (%d allowed)", len(items), noun, allowed)
	}

	return fmt.Sprintf("%d %s", len(items), noun)
}

// mcpStatusLabel names a connection state the way the list row does, so notices
// and completions never invent a second vocabulary for the same state.
func mcpStatusLabel(status api.MCPStatus) string {
	switch status {
	case api.MCPStatusConnected:
		return "connected"
	case api.MCPStatusAuthRequired:
		return "needs authentication"
	case api.MCPStatusConnecting:
		return "connecting…"
	case api.MCPStatusError:
		return "failed to connect"
	default:
		return "disconnected"
	}
}

// mcpDisabledReason names why a disabled server is unavailable, phrased for a
// status column or card row.
func mcpDisabledReason(server api.MCPServer) string {
	if server.DisabledBy == api.DisabledByWorkspacePolicy {
		return "disabled (WORKSPACE.md policy)"
	}

	return "disabled (spec.enabled)"
}

// mcpRowStatus renders the right-hand status column of a list row. An unhealthy
// server explains itself there, because a manifest description would otherwise
// hide that it never connected or is waiting for a login. A connected server
// reports what it offers instead, and a failure names its reason.
func mcpRowStatus(server api.MCPServer, maxWidth int) string {
	if !server.Enabled {
		return mcpDisabledReason(server)
	}

	switch server.Status {
	case api.MCPStatusConnected:
		return mcpCapabilitySummary(server)
	case api.MCPStatusError:
		reason := strings.TrimSpace(api.CleanMCPError(server.Error))
		if reason == "" {
			return mcpStatusLabel(server.Status)
		}

		text := "failed to connect (" + reason + ")"
		if maxWidth > 0 {
			// Keep the row scannable: the full reason stays in the inspector.
			return format.CompactSingleLine(text, maxWidth)
		}

		return text
	default:
		return mcpStatusLabel(server.Status)
	}
}

// mcpRowStatusColor styles the status column: everything healthy or neutral is
// muted, while an unhealthy state keeps the color of its icon.
func mcpRowStatusColor(scheme *theme.Scheme, status api.MCPStatus) style.Style {
	return NewMCPViewStyles(scheme).rowColor(status)
}

// mcpTransport renders the transport name, or an em dash when unknown.
func mcpTransport(server api.MCPServer) string {
	if transport := strings.TrimSpace(server.Transport); transport != "" {
		return transport
	}

	return "—"
}

// mcpServerName renders the name shown in listings. The display name is shown
// as a separate inspector field, so the list stays sortable by the name the
// subcommands and references use.
func mcpServerName(server api.MCPServer) string {
	return server.Name
}

// findMCPServer looks one server up by name in a listing so actions always read
// the freshest availability and status rather than the snapshot a pane opened
// with.
func findMCPServer(servers []api.MCPServer, name string) (api.MCPServer, bool) {
	for _, server := range servers {
		if server.Name == name {
			return server, true
		}
	}

	return api.MCPServer{}, false
}

// cleanMCPError reduces a daemon-reported connection failure to its reason, so a
// row or inspector line shows `401 Unauthorized` rather than the whole chain of
// transport wrappers the MCP SDK nests around it.
func cleanMCPError(errText string) string {
	return api.CleanMCPError(errText)
}

// mcpToolBadge renders a discovered tool's policy verdict and safety posture.
func mcpToolBadge(tool api.MCPToolSummary) string {
	badges := []string{mcpItemBadge(tool.Allowed)}
	if tool.Annotations.IsReadOnly {
		badges = append(badges, "[ReadOnly]")
	}

	if tool.Annotations.IsDangerous {
		badges = append(badges, "[Dangerous]")
	}

	if tool.Annotations.IsOpenWorld {
		badges = append(badges, "[OpenWorld]")
	}

	return strings.Join(badges, " ")
}

// mcpItemBadge renders the policy verdict for a tool, prompt, or resource.
// Prohibited items stay visible so the user can see what a policy blocks.
func mcpItemBadge(allowed bool) string {
	if allowed {
		return "[Allowed]"
	}

	return "[Prohibited]"
}

// mcpItemCell labels an item in the prompts/resources picker. A resource shows
// its name and URI together, because the URI is what the user references and a
// friendly name alone would hide it.
func mcpItemCell(target mcpTarget) string {
	if target.kind == mcpTargetResource && target.name != "" && target.name != target.uri {
		return target.name + " (" + target.uri + ")"
	}

	return target.label()
}

const mcpBuiltinGroup = "Built-in (opt-in)"

func mcpListOptions(
	sheet MCPViewStyles,
	mode icon.Mode,
	listed []api.MCPServer,
	available []api.BuiltinMCP,
	statusCol int,
) ([]uicomponents.Option, map[string]string) {
	// Each scope group is named once, from the first server listed in it, because
	// the manifest path that reveals where the group lives is per-server.
	headings := make(map[string]string, len(mcpScopeOrder))

	groups := make(map[string]string, len(listed))
	options := make([]uicomponents.Option, len(listed), len(listed)+len(available))

	for i, server := range listed {
		scope := mcpScopeName(server)
		if _, seen := headings[scope]; !seen {
			headings[scope] = mcpScopeHeading(server)
		}

		groups[server.Name] = headings[scope]
		status := mcpRowStatus(server, statusCol)
		options[i] = uicomponents.Option{
			Value:       server.Name,
			Label:       mcpServerName(server),
			Description: status,
			Cells:       []string{mcpServerName(server), status},
			Icon: ui.Span.Style(sheet.iconColor(server.Status).Merge(sheet.Icon),
				kx.Text(mcpStatusIcon(server.Status)),
			),
			CellNodes: []kx.Node{
				nil,
				ui.Box.Style(sheet.Cell,
					ui.Span.Style(sheet.rowColor(server.Status).Merge(sheet.Clipped), kx.Text(status)),
				),
			},
		}
	}

	for _, builtin := range available {
		groups[builtin.Name] = mcpBuiltinGroup
		status := "not enabled · " + builtin.Description
		options = append(options, uicomponents.Option{
			Value:       builtin.Name,
			Label:       builtin.Name,
			Description: status,
			Cells:       []string{builtin.Name, status},
			Icon:        ui.Span.Style(sheet.Muted.Merge(sheet.Icon), kx.Text(icon.CircleOutlineGlyph.For(mode))),
			CellNodes: []kx.Node{
				nil,
				ui.Box.Style(sheet.Cell, ui.Span.Style(sheet.Muted.Merge(sheet.Clipped), kx.Text(status))),
			},
		})
	}

	return options, groups
}

// mcpListColumns sizes the browser's two list columns from the servers actually
// listed. OptionList renders a fixed-width column as width minus its two-cell
// right padding, and the name column also carries the two-cell cursor gutter plus
// a one-cell status glyph and space, so those widths include that overhead. A
// zero or narrow terminal leaves the status column unmeasured (0), which lets the
// status text render unsqueezed.
func mcpListColumns(servers []api.MCPServer, termWidth int) (name, status int) {
	longestName := len("notes")
	for _, server := range servers {
		if n := len(mcpServerName(server)); n > longestName {
			longestName = n
		}
	}
	const (
		cursorGutter = 2
		iconCells    = 2 // status glyph plus the space before the name
		cellPadding  = 2
		minName      = 16
		maxName      = 28
	)

	name = min(max(longestName+cursorGutter+iconCells+cellPadding, minName), maxName)
	if termWidth > name+cellPadding+minStatusColumn {
		status = termWidth - name - cellPadding
	}

	return name, status
}

// minStatusColumn keeps the status column wide enough to say something useful
// before the browser starts squeezing the reason into an ellipsis.
const minStatusColumn = 18

// The overview card lays its values out as an aligned table: a fixed indent,
// then a label column wide enough for the longest label.
const (
	mcpCardIndent     = 2
	mcpCardLabelWidth = 18
)

func mcpCardTextField(label, text string, face style.Style) uicomponents.KVItem {
	return uicomponents.KVItem{
		Label:     label,
		Value:     text,
		ValueNode: ui.Span.Style(face.WhiteSpace(style.WhiteSpacePreWrap), kx.Text(text)),
	}
}

// mcpWrapText breaks text at width on spaces. A word that cannot fit a line on
// its own is cut mid-word so a long URL or failure reason still reaches the
// terminal instead of being clipped. Continuation lines are indented to line up
// under the value they belong to, and that indent is itself capped so narrow
// terminals still leave room for at least a few characters per line.
func mcpWrapText(text string, width, indent int) []string {
	const minWidth = 12
	if width < minWidth {
		width = minWidth
	}

	if len([]rune(text)) <= width {
		return []string{text}
	}

	pad := []rune(strings.Repeat(" ", min(indent, width/2)))
	var lines []string
	var current []rune
	// empty tracks whether the line being built holds any content yet, since a
	// line that only holds its indent must not be given a word separator.
	empty := true

	flush := func() {
		if len(current) > 0 {
			lines = append(lines, string(current))
		}
		current = nil
		empty = true
	}

	for word := range strings.FieldsSeq(text) {
		runes := []rune(word)
		for len(runes) > 0 {
			room := width - len(current)
			// Start a new line when the current one has no room left for a separator,
			// or when the word would fit on a line of its own and so should move down
			// whole instead of being split across two lines.
			moveWholeWord := room <= len(runes) && len(runes) <= width-len(pad)
			if !empty && (room < 2 || moveWholeWord) {
				flush()
			}

			if len(current) == 0 && len(lines) > 0 {
				current = append(current, pad...)
			}

			if !empty {
				current = append(current, ' ')
			}
			empty = false

			room = width - len(current)
			if len(runes) > room {
				current = append(current, runes[:room]...)
				runes = runes[room:]
				flush()

				continue
			}
			current = append(current, runes...)
			runes = nil
		}
	}
	flush()

	return lines
}

// mcpOverviewFields returns the card's rows in display order. A field is
// omitted rather than shown as an em dash when it says nothing: a stdio server
// has no URL, a server with no authentication has no auth row, and a server that
// connected cleanly has no error row.
func mcpOverviewFields(scheme *theme.Scheme, server api.MCPServer) []uicomponents.KVItem {
	return mcpStyledFields(NewMCPViewStyles(scheme), server)
}

func mcpStyledFields(sheet MCPViewStyles, server api.MCPServer) []uicomponents.KVItem {
	metaStyle := sheet.Secondary

	status := mcpStatusIcon(server.Status) + " " + mcpStatusLabel(server.Status)
	fields := []uicomponents.KVItem{mcpCardTextField("Status", status, sheet.iconColor(server.Status))}

	if !server.Enabled {
		fields = append(fields, mcpCardTextField("Availability", "[Disabled] "+mcpDisabledReason(server),
			sheet.Disabled))
	}

	if authType := strings.TrimSpace(server.AuthType); authType != "" || server.Status == api.MCPStatusAuthRequired {
		fields = append(fields, mcpOverviewAuthField(sheet, server, authType))
	}

	if len(server.Command) > 0 {
		fields = append(fields, mcpCardTextField("Command", strings.Join(server.Command, " "), metaStyle))
	}

	if endpoint := strings.TrimSpace(server.Endpoint); endpoint != "" {
		fields = append(fields, mcpCardTextField("URL", endpoint, metaStyle))
	}

	fields = append(fields, mcpCardTextField("Transport", mcpTransport(server), metaStyle))

	if config := strings.TrimSpace(server.Path); config != "" {
		location := format.ShortenHomePath(filepath.FromSlash(filepath.ToSlash(config)))
		fields = append(
			fields,
			uicomponents.KVItem{
				Label: "Config location",
				Value: location + " " + mcpScope(server),
				ValueNode: MCPDetailRow(
					ui.Span.Style(metaStyle.WhiteSpace(style.WhiteSpacePreWrap),
						kx.Text(location),
					),
					ui.Span.Style(sheet.Scope, kx.Text(" "+mcpScope(server))),
				),
			},
		)
	}

	fields = append(fields, mcpCardTextField("Capabilities", mcpCapabilityKinds(server), metaStyle))
	if n := len(server.Tools); n > 0 {
		fields = append(
			fields,
			mcpCardTextField("Tools", mcpCountSummary(n, countAllowedTools(server.Tools), "tool", "tools"), metaStyle),
		)
	}

	if n := len(server.Prompts); n > 0 {
		fields = append(
			fields,
			mcpCardTextField(
				"Prompts",
				mcpCountSummary(n, countAllowedPrompts(server.Prompts), "prompt", "prompts"),
				metaStyle,
			),
		)
	}

	if n := len(server.Resources); n > 0 {
		fields = append(
			fields,
			mcpCardTextField(
				"Resources",
				mcpCountSummary(n, countAllowedResources(server.Resources), "resource", "resources"),
				metaStyle,
			),
		)
	}

	if server.AuthURL != "" {
		fields = append(fields, mcpCardTextField("Authorize at", server.AuthURL, metaStyle))
	}

	if reason := strings.TrimSpace(cleanMCPError(server.Error)); reason != "" {
		fields = append(fields, mcpCardTextField("Error", reason, sheet.iconColor(server.Status)))
	}

	return fields
}

// mcpOverviewAuthField renders the auth row: an outstanding authorization is
// called out with a warning glyph, a satisfied one with a check, and a static
// scheme just names itself. The caller only asks for this row when there is an
// auth scheme to report or an authorization still outstanding.
func mcpOverviewAuthField(sheet MCPViewStyles, server api.MCPServer, authType string) uicomponents.KVItem {
	mode := icon.ResolvedMode()

	switch server.Status {
	case api.MCPStatusAuthRequired:
		text := "not authenticated"
		if authType != "" {
			text += " (" + authType + ")"
		}

		return mcpCardTextField("Auth", icon.ErrorGlyph.For(mode)+" "+text, sheet.Warning)
	case api.MCPStatusConnected:
		return mcpCardTextField(
			"Auth",
			icon.CheckGlyph.For(mode)+" authenticated ("+authType+")",
			sheet.Success,
		)
	default:
		return mcpCardTextField("Auth", authType, sheet.Secondary)
	}
}

// mcpCapabilityKinds lists the capability kinds a server actually discovered, so
// a tool-only server does not advertise prompts it has none of.
func mcpCapabilityKinds(server api.MCPServer) string {
	var kinds []string
	if len(server.Tools) > 0 {
		kinds = append(kinds, "tools")
	}

	if len(server.Prompts) > 0 {
		kinds = append(kinds, "prompts")
	}

	if len(server.Resources) > 0 {
		kinds = append(kinds, "resources")
	}

	if len(kinds) == 0 {
		return "none"
	}

	return strings.Join(kinds, " · ")
}

// mcpCountSummary renders one discovered kind's total, calling out how many are
// allowed and how many a policy blocks only when a policy blocks some of them.
func mcpCountSummary(total, allowed int, singular, plural string) string {
	noun := plural
	if total == 1 {
		noun = singular
	}

	if allowed == total {
		return fmt.Sprintf("%d %s", total, noun)
	}

	return fmt.Sprintf("%d %s (%d allowed, %d prohibited)", total, noun, allowed, total-allowed)
}

// mcpMenuAction is what selecting a menu entry does.
type mcpMenuAction int

const (
	mcpMenuBack mcpMenuAction = iota
	mcpMenuTools
	mcpMenuPrompts
	mcpMenuResources
	mcpMenuAuth
	mcpMenuReconnect
	mcpMenuToggle
)

// mcpMenuItem is one numbered entry of the overview's action menu.
type mcpMenuItem struct {
	Label  string
	Action mcpMenuAction
	// Key is the single-letter shortcut that runs the same action from the
	// overview, empty when the entry has none.
	Key string
}

// mcpMenuActions carries the callbacks a menu entry can invoke.
type mcpMenuActions struct {
	onBack      func()
	onTools     func()
	onPrompts   func()
	onResources func()
	onAuth      func()
	onRestart   func()
	onToggle    func()
}

// mcpMenuFor builds the action menu for a server. A server that cannot be used
// yet leads with the thing that would fix it, so the first entry is the answer to
// "why can't I use this server?". A disabled server offers only re-enabling:
// there is nothing connected to inspect, restart, or authorize.
func mcpMenuFor(server api.MCPServer) []mcpMenuItem {
	items := []mcpMenuItem{}

	if !server.Enabled {
		if server.DisabledBy == api.DisabledByWorkspacePolicy {
			items = append(
				items,
				mcpMenuItem{Label: "Enable (remove WORKSPACE.md exclusion)", Action: mcpMenuToggle, Key: "e"},
			)
		} else {
			items = append(items, mcpMenuItem{Label: "Enable (patch spec.enabled)", Action: mcpMenuToggle, Key: "e"})
		}
		items = append(items, mcpMenuItem{Label: "Back to servers", Action: mcpMenuBack})

		return items
	}

	if server.Status == api.MCPStatusAuthRequired {
		items = append(items, mcpMenuItem{Label: "Authenticate", Action: mcpMenuAuth, Key: "a"})
		items = append(items, mcpMenuItem{Label: "Reconnect", Action: mcpMenuReconnect, Key: "r"})
		items = append(items, mcpMenuItem{Label: "Disable server", Action: mcpMenuToggle, Key: "e"})
		items = append(items, mcpMenuItem{Label: "Back to servers", Action: mcpMenuBack})

		return items
	}

	if len(server.Tools) > 0 {
		items = append(items, mcpMenuItem{
			Label:  fmt.Sprintf("View tools (%d)", len(server.Tools)),
			Action: mcpMenuTools,
		})
	}

	if len(server.Prompts) > 0 {
		items = append(items, mcpMenuItem{
			Label:  fmt.Sprintf("Run prompt (%d)", len(server.Prompts)),
			Action: mcpMenuPrompts,
			Key:    "p",
		})
	}

	if len(server.Resources) > 0 {
		items = append(items, mcpMenuItem{
			Label:  fmt.Sprintf("Attach resource (%d)", len(server.Resources)),
			Action: mcpMenuResources,
			Key:    "u",
		})
	}

	if api.MCPSchemeUsesOAuth(server.AuthType) && server.Status != api.MCPStatusAuthRequired {
		items = append(items, mcpMenuItem{Label: "Authenticate", Action: mcpMenuAuth, Key: "a"})
	}
	items = append(items, mcpMenuItem{Label: "Reconnect", Action: mcpMenuReconnect, Key: "r"})
	items = append(items, mcpMenuItem{Label: "Disable server", Action: mcpMenuToggle, Key: "e"})

	return items
}

// run dispatches a menu entry to its callback. A missing callback is a no-op
// rather than a crash, because a pane can legitimately omit one.
func (a mcpMenuActions) run(action mcpMenuAction) {
	switch action {
	case mcpMenuBack:
		if a.onBack != nil {
			a.onBack()
		}
	case mcpMenuTools:
		if a.onTools != nil {
			a.onTools()
		}
	case mcpMenuPrompts:
		if a.onPrompts != nil {
			a.onPrompts()
		}
	case mcpMenuResources:
		if a.onResources != nil {
			a.onResources()
		}
	case mcpMenuAuth:
		if a.onAuth != nil {
			a.onAuth()
		}
	case mcpMenuReconnect:
		if a.onRestart != nil {
			a.onRestart()
		}
	case mcpMenuToggle:
		if a.onToggle != nil {
			a.onToggle()
		}
	}
}

// mcpMenuHint names a menu action for the shortcut hint row, where the full menu
// label ("Attach resource (3)") would be too wide to sit beside the other keys.
func mcpMenuHint(action mcpMenuAction) string {
	switch action {
	case mcpMenuTools:
		return "Tools"
	case mcpMenuPrompts:
		return "Prompts"
	case mcpMenuResources:
		return "Resources"
	case mcpMenuAuth:
		return "Auth"
	case mcpMenuReconnect:
		return "Reconnect"
	case mcpMenuToggle:
		return "Enable/Disable"
	default:
		return ""
	}
}

// mcpHintRank orders the letter shortcuts by how essential they are to advertise,
// lowest first: the two actions a user reaches for most stay on a narrow terminal
// while the drill-down shortcuts, which the numbered menu lists anyway, go first.
func mcpHintRank(action mcpMenuAction) int {
	switch action {
	case mcpMenuReconnect:
		return 0
	case mcpMenuAuth:
		return 1
	case mcpMenuToggle:
		return 2
	case mcpMenuPrompts:
		return 3
	case mcpMenuResources:
		return 4
	default:
		return 4
	}
}

// mcpInspectorBindings lists only the shortcuts that exist for the current
// server, so the hint row never advertises a key that does nothing. Letter
// shortcuts are dropped when the terminal is too narrow for the whole row; they
// keep working either way, and the numbered menu spells them out.
func mcpInspectorBindings(items []mcpMenuItem, termWidth int) []uicomponents.KeyBinding {
	bindings := []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "enter", Label: "Run"},
		{Key: "1-9", Label: "Jump"},
	}
	// Letters are collected in menu order so the hint row reads left to right in
	// the same sequence as the menu below it.
	letters := make([]mcpMenuItem, 0, len(items))
	for _, item := range items {
		if item.Key != "" {
			letters = append(letters, item)
		}
	}

	esc := uicomponents.KeyBinding{Key: "esc", Label: "Back"}
	// Esc is the way out of the screen, so it counts against the width before any
	// letter shortcut is dropped.
	row := func(items []mcpMenuItem) []uicomponents.KeyBinding {
		row := slices.Clone(bindings)
		for _, item := range items {
			row = append(row, uicomponents.KeyBinding{Key: item.Key, Label: mcpMenuHint(item.Action)})
		}

		return append(row, esc)
	}
	drop := slices.Clone(letters)
	slices.SortStableFunc(drop, func(a, b mcpMenuItem) int {
		return mcpHintRank(b.Action) - mcpHintRank(a.Action)
	})

	for _, item := range drop {
		if mcpHintWidth(row(letters)) <= termWidth {
			break
		}
		letters = slices.DeleteFunc(letters, func(candidate mcpMenuItem) bool {
			return candidate.Action == item.Action
		})
	}

	return row(letters)
}

// mcpHintWidth measures the row KeyboardHint renders for these bindings: a
// "Keyboard: " prefix, then "key label" pairs separated by two spaces.
func mcpHintWidth(bindings []uicomponents.KeyBinding) int {
	const prefix = len("Keyboard: ")
	width := prefix

	for i, binding := range bindings {
		if i > 0 {
			width += 2
		}

		width += len([]rune(binding.Key))
		if binding.Label != "" {
			width += 1 + len([]rune(binding.Label))
		}
	}

	return width
}

// mcpInspectorHeight sizes scrollable MCP inspector panes so long failure
// reasons stay readable without pushing navigation chrome off screen.
func mcpInspectorHeight(termHeight int, fullscreen bool) int {
	const fallback, minRows, inlineMax = 22, 8, 28
	if termHeight <= 0 {
		return fallback
	}

	if fullscreen {
		return max(minRows, uicomponents.InspectorMaxHeight(termHeight, true, fallback, inlineMax))
	}

	rows := termHeight - 10
	if rows < minRows {
		return minRows
	}

	if rows > inlineMax {
		return inlineMax
	}

	return rows
}

// mcpOptionBPrompt renders the three-choice confirmation for a prohibited item.
// The default choice is Cancel, so an accidental Enter changes nothing.
func mcpOptionBPrompt(st *controller.Controller, target mcpTarget, suffix string) components.PickerProps {
	message := mcpProhibitedMessage(target)
	reason := mcpEnableManifestReason(target.server)

	options := []uicomponents.Option{
		{Value: "cancel", Label: "Cancel", Description: "Abort and do nothing (default)", Current: true},
		{Value: "once", Label: "Use once", Description: "Run this single request without editing the manifest"},
	}
	if reason == "" {
		options = append(options, uicomponents.Option{
			Value: "manifest",
			Label: "Enable in manifest",
			Description: fmt.Sprintf(
				"Permit %s in %s, refresh the server, then run it",
				target.label(),
				target.server.Path,
			),
		})
	}

	release := st.RetainClipboardMedia(target.attachments)
	props := components.NewPicker("Prohibited MCP item", options, func(opt uicomponents.Option) {
		defer release()

		switch opt.Value {
		case "once":
			runMCPTarget(st, target, suffix)
		case "manifest":
			enableMCPPolicyAndRun(st, target, suffix)
		default:
			st.AppendCommandOutput("/mcp", "Cancelled "+target.ref()+".")
		}
	})
	props.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "enter", Label: "Apply"},
		{Key: "esc", Label: "Cancel"},
	}
	props.OnCancel = func() {
		release()
		st.AppendCommandOutput("/mcp", "Cancelled "+target.ref()+".")
	}

	props.Header = MCPProhibitedHeader.Props(MCPProhibitedHeaderProps{Message: message})

	return props
}

// mcpPane selects which view the browser shows.
type mcpPane int

const (
	mcpPaneServers mcpPane = iota
	mcpPaneEnableBuiltin
	mcpPaneInspector
	mcpPaneTools
	mcpPaneToolDetail
	mcpPanePrompts
	mcpPaneResources
	mcpPaneArgs
	mcpPaneAuth
)

type mcpSetupState struct {
	cursor  int
	scope   string
	flags   []string
	busy    bool
	failure string
}

func (s mcpSetupState) toggle(builtin api.BuiltinMCP) mcpSetupState {
	switch s.cursor {
	case 0:
		s.scope = "workspace"
	case 1:
		s.scope = "global"
	default:
		name := builtin.Flags[s.cursor-2].Name
		s.flags = slices.Clone(s.flags)

		if i := slices.Index(s.flags, name); i >= 0 {
			s.flags = slices.Delete(s.flags, i, i+1)
		} else {
			s.flags = append(s.flags, name)
		}
	}

	return s
}

func (s mcpSetupState) request(builtin api.BuiltinMCP) api.EnableBuiltinMCPRequest {
	req := api.EnableBuiltinMCPRequest{Name: builtin.Name, Scope: s.scope}

	for _, flag := range builtin.Flags {
		if slices.Contains(s.flags, flag.Name) {
			req.Flags = append(req.Flags, flag.Name)
		}
	}

	return req
}

type mcpRoute struct {
	pane   mcpPane
	server string
	item   string
}

var emptyMCPNoticeStore = kites.Create("")

type mcpUIState struct {
	notice, toolNotice string
	busy, authReported bool
}

type mcpUI struct {
	read   func() mcpUIState
	change func(func(mcpUIState) mcpUIState)
}

func (ui mcpUI) setNotice(text string) {
	ui.change(func(s mcpUIState) mcpUIState { s.notice = text; return s })
}

func (ui mcpUI) setToolNotice(text string) {
	ui.change(func(s mcpUIState) mcpUIState { s.toolNotice = text; return s })
}

func (ui mcpUI) begin(progress string) bool {
	if ui.read().busy {
		return false
	}
	ui.change(func(s mcpUIState) mcpUIState {
		s.busy = true
		if progress != "" {
			s.notice = progress
		}

		return s
	})

	return true
}

func (ui mcpUI) finish(text string, tool bool) {
	ui.change(func(s mcpUIState) mcpUIState {
		s.busy = false
		if tool {
			s.toolNotice = text
		} else {
			s.notice = text
		}

		return s
	})
}

type mcpActions struct {
	reload          func()
	restart, toggle func(string)
	enableTool      func(api.MCPServer, api.MCPToolSummary)
}

func useMCPActions(st *controller.Controller, slotID string, servers []api.MCPServer, ui mcpUI) mcpActions {
	reload := queries.UseReloadMCPWorkspace()
	restart := queries.UseRestartMCPServer(func(name string, server api.MCPServer, err error) {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))

		if err != nil {
			message := "Failed to restart " + name + ": " + api.CleanMCPError(err.Error())
			if errors.Is(err, queries.ErrClientUnavailable) {
				message = "No daemon connection; cannot restart " + name
			}
			st.AppendError("MCP", message)

			return
		}
		st.AppendCommandOutput("/mcp", fmt.Sprintf("Restarted %s — %s.", name, mcpStatusLabel(server.Status)))
	})
	toggle := queries.UseSetMCPEnabled()
	allow := queries.UseAllowMCPTool()

	return mcpActions{
		reload: func() {
			if ui.begin("Reloading workspace…") {
				reload(struct{}{}, func(n int, err error) {
					text := fmt.Sprintf("Workspace reloaded (%d MCP servers).", n)
					if errors.Is(err, queries.ErrMCPListingRefresh) {
						text = "Workspace reloaded, but the " + err.Error()
					} else if err != nil {
						text = "Failed to reload workspace: " + err.Error()
					}
					ui.finish(text, false)
				})
			}
		},
		restart: func(name string) {
			if server, ok := findMCPServer(servers, name); ok && !server.Enabled {
				ui.setNotice(name + " is disabled — enable it first (space or the e key in its card).")
				return
			}

			if !ui.begin("Restarting " + name + "…") {
				return
			}
			restart(name)
		},
		toggle: func(name string) {
			server, ok := findMCPServer(servers, name)
			if ok && ui.begin("") {
				toggle(queries.MCPToggle{Name: name, Enabled: !server.Enabled}, func(text string, err error) {
					if errors.Is(err, queries.ErrClientUnavailable) {
						text = "No daemon connection; cannot update " + name
					} else if err != nil {
						text = "Failed to update " + name + ": " + err.Error()
					}
					ui.finish(text, false)
				})
			}
		},
		enableTool: func(server api.MCPServer, tool api.MCPToolSummary) {
			if ui.begin("") {
				name := mcpToolName(tool)
				p := queries.MCPTool{
					Server: server.Name,
					Path:   server.Path,
					Name:   name,
				}
				allow(p, func(text string, err error) {
					if errors.Is(err, queries.ErrClientUnavailable) {
						text = "No daemon connection; cannot update " + server.Path
					} else if err != nil {
						text = "Failed to enable " + name + " in " + server.Path + ": " + err.Error()
					}
					ui.finish(text, true)
				})
			}
		},
	}
}

func useMCPListing(st *controller.Controller, servers []api.MCPServer, ui mcpUI) {
	clientReady := st.Client() != nil
	connecting := slices.ContainsFunc(
		servers,
		func(s api.MCPServer) bool { return s.Status == api.MCPStatusConnecting },
	)
	kx.UseAsyncEffect(func(ctx context.Context) {
		if _, err := queries.RefreshMCPServers(st, ctx); err != nil && ctx.Err() == nil {
			ui.setNotice("Failed to load MCP servers: " + err.Error())
		}
	}, st, clientReady)
	kx.UseAsyncEffect(func(ctx context.Context) {
		if !clientReady || !connecting {
			return
		}

		timer := time.NewTicker(2 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				_, _ = queries.RefreshMCPServers(st, ctx)
			}
		}
	}, st, clientReady, connecting)
}

type mcpAuthActions struct {
	state        *kites.Store[mcpAuthState]
	open, submit func(string)
	leave        func()
}

func useMCPBrowserAuth(
	props MCPScreenProps,
	st *controller.Controller,
	nav flight.Navigator,
	servers []api.MCPServer,
	ui mcpUI,
) mcpAuthActions {
	// One authorization flow per browser instance, surviving the pane that shows it
	// so leaving and re-entering the screen does not restart the browser flow.
	authStoreRef := kx.UseRef[*kites.Store[mcpAuthState]](nil)
	if props.AuthStore != nil {
		authStoreRef.Current = props.AuthStore
	} else if authStoreRef.Current == nil {
		authStoreRef.Current = newMCPAuthStore()
	}
	authStore := authStoreRef.Current
	flowRef := kx.UseRef[*mcpAuthFlow](nil)
	authState := kites.Use(authStore, func(s mcpAuthState) mcpAuthState { return s })

	// doAuth opens the authorization screen and starts the browser flow behind it.
	// Unlike a restart, authorization is interactive and can take minutes, so it runs
	// on its own tracked goroutine instead of occupying the browser's single busy
	// slot, which would freeze every other action while the user is at the login page.
	doAuth := func(name string) {
		if server, ok := findMCPServer(servers, name); ok && !server.Enabled {
			ui.setNotice(name + " is disabled — enable it first (space or the e key in its card).")
			return
		}
		ui.change(func(s mcpUIState) mcpUIState { s.notice = ""; s.authReported = false; return s })
		nav.Push(mcpRoute{pane: mcpPaneAuth, server: name})

		if flowRef.Current != nil {
			flowRef.Current.cancel()
		}
		flowRef.Current = startMCPAuth(st, name, authStore)
	}

	// leaveAuth stops this client's reporting and returns to wherever the user came
	// from. The daemon keeps holding the callback open, so finishing the login in the
	// browser afterwards still connects the server.
	leaveAuth := func() {
		if flowRef.Current != nil {
			flowRef.Current.cancel()
			flowRef.Current = nil
		}
		// /mcp auth <name> opened this screen directly, so going back means leaving
		// the browser too; there is nothing behind it to return to.
		if props.InitialAuthServer != "" {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID))
			return
		}
		nav.Reset(mcpRoute{})
	}

	// An authorization that finishes while the browser is open reports itself once in
	// the timeline and closes the browser slot so the outcome is immediately visible.
	// authReported guards the write so a re-render cannot record the same outcome twice.
	kx.UseEffect(func() {
		if !authState.settled || ui.read().authReported {
			return
		}
		ui.change(func(s mcpUIState) mcpUIState { s.authReported = true; return s })
		mcpAuthTimelineReport(st, authState)
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID))
	}, st, authState.settled, authState.outcome)

	// /mcp auth <name> names the server to authorize, so the browser opens on that
	// flow rather than on a list the user has already decided they did not want.
	kx.UseEffect(func() {
		if props.InitialAuthServer == "" {
			return
		}
		doAuth(props.InitialAuthServer)
	}, st, props.InitialAuthServer)

	return mcpAuthActions{state: authStore, open: doAuth, leave: leaveAuth, submit: func(url string) {
		if flowRef.Current != nil {
			flowRef.Current.submit(context.Background(), url)
		}
	}}
}

// mcpServerCountSubtitle renders the line under the browser title, singular for
// one server so the count reads as English rather than a debug counter.
func mcpServerCountSubtitle(count int) string {
	if count == 1 {
		return "1 server"
	}

	return fmt.Sprintf("%d servers", count)
}

// countDisabledMCPServers reports how many listed servers the workspace switched
// off, so the browser subtitle shows availability at a glance.
func countDisabledMCPServers(servers []api.MCPServer) int {
	n := 0

	for _, server := range servers {
		if !server.Enabled {
			n++
		}
	}

	return n
}
