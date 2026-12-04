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

	"github.com/masterkeysrd/kite/dom"
	"github.com/masterkeysrd/kite/event"
	"github.com/masterkeysrd/kite/extras/flight"
	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/style"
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

type mcpAuthScreenProps struct {
	state    *kites.Store[mcpAuthState]
	onSubmit func(string)
	onClose  func()
}

var mcpAuthScreen = kitex.FC("MCPAuthScreen", func(props mcpAuthScreenProps) kitex.Node {
	state := kites.Use(props.state, func(s mcpAuthState) mcpAuthState { return s })

	return uicomponents.OAuthPrompt(uicomponents.OAuthPromptProps{
		Title:    "Authenticating with " + state.server + "…",
		AuthURL:  state.authURL,
		Status:   state.status,
		OnSubmit: props.onSubmit,
		OnClose:  props.onClose,
	})
})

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
		Data: func(slotID string) kitex.Node {
			return mcpBrowser.Props(mcpBrowserProps{
				slotID:            slotID,
				authStore:         newMCPAuthStore(),
				initialAuthServer: name,
			})
		},
	}))
}

func enqueueMCPBrowserWithStore(st *controller.Controller, notice string, noticeStore *kites.Store[string]) {
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: func(slotID string) kitex.Node {
			return mcpBrowser.Props(mcpBrowserProps{
				slotID:        slotID,
				initialNotice: notice,
				noticeStore:   noticeStore,
			})
		},
	}))
}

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

	return components.ShortenHomePath(filepath.FromSlash(dir))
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
	switch status {
	case api.MCPStatusConnected:
		return "✔"
	case api.MCPStatusAuthRequired:
		return "⚠"
	case api.MCPStatusError:
		return "✘"
	case api.MCPStatusConnecting:
		return "⟳"
	default:
		return "○"
	}
}

type mcpViewStyles struct {
	success, warning, failure, info, muted, cell, clipped, icon style.Style
	viewport, heading, title, secondary, scope, disabled        style.Style
}

func newMCPViewStyles(s *theme.Scheme) mcpViewStyles {
	common := styles.NewCommon(s)
	icon := style.S().WhiteSpace(style.WhiteSpacePre)

	return mcpViewStyles{
		success: common.Success,
		warning: common.Warning,
		failure: common.Error,
		info:    style.S().Foreground(s.Color.Text.Info),
		muted:   common.Muted,
		cell: common.Row.
			Width(style.Percent(100)).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden),
		clipped: icon.
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden),
		icon: icon,
		viewport: common.Column.
			Width(style.Percent(100)).
			OverflowY(style.OverflowAuto).
			ScrollbarY(true),
		heading:   common.Row.MarginBottom(1),
		title:     common.Title,
		secondary: common.Secondary,
		scope: style.S().
			Bold(true).
			Foreground(s.Color.Icon.Primary),
		disabled: common.Muted.Bold(true),
	}
}

// mcpStatusIconColor maps a connection state to its icon color: connected is
// green, authorization pending is yellow, a failure is red, an in-flight
// connection is cyan, and everything else is muted.
func mcpStatusIconColor(scheme *theme.Scheme, status api.MCPStatus) style.Style {
	return newMCPViewStyles(scheme).iconColor(status)
}

func (s mcpViewStyles) iconColor(status api.MCPStatus) style.Style {
	switch status {
	case api.MCPStatusConnected:
		return s.success
	case api.MCPStatusAuthRequired:
		return s.warning
	case api.MCPStatusError:
		return s.failure
	case api.MCPStatusConnecting:
		return s.info
	default:
		return s.muted
	}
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
	return newMCPViewStyles(scheme).rowColor(status)
}

func (s mcpViewStyles) rowColor(status api.MCPStatus) style.Style {
	if status == api.MCPStatusConnected || status == api.MCPStatusDisconnected {
		return s.muted
	}

	return s.iconColor(status)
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

func mcpWrappedLines(face style.Style, text string, width int) kitex.Node {
	return kitex.Map(mcpWrapText(text, width, 0), func(line string, _ int) kitex.Node {
		return sectionHeading(face.WhiteSpace(style.WhiteSpacePre), line)
	})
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

// mcpDetailLine renders one logical inspector line. Each line needs its own
// flex-row box because sibling spans inside a column box collapse onto one row.
var mcpDetailLine = kitex.FCC("MCPDetailRow", func(_ kitex.NoProps, items ...kitex.Node) kitex.Node {
	common := styles.UseCommon()

	return kitex.Box.Style(common.Row, items...)
})

// blankRow renders the empty line that separates two blocks of a card.
func blankRow() kitex.Node {
	return mcpDetailLine(kitex.Span(kitex.SpanProps{}, kitex.Text("")))
}

// sectionHeading renders the title of a card section, such as `Parameters:`.
func sectionHeading(sty style.Style, text string) kitex.Node {
	return mcpDetailLine(kitex.Span.Style(sty, kitex.Text(text)))
}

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
		ValueNode: kitex.Span.Style(face.WhiteSpace(style.WhiteSpacePreWrap), kitex.Text(text)),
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
	return mcpStyledFields(newMCPViewStyles(scheme), server)
}

func mcpStyledFields(sheet mcpViewStyles, server api.MCPServer) []uicomponents.KVItem {
	metaStyle := sheet.secondary

	status := mcpStatusIcon(server.Status) + " " + mcpStatusLabel(server.Status)
	fields := []uicomponents.KVItem{mcpCardTextField("Status", status, sheet.iconColor(server.Status))}

	if !server.Enabled {
		fields = append(fields, mcpCardTextField("Availability", "[Disabled] "+mcpDisabledReason(server),
			sheet.disabled))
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
		location := components.ShortenHomePath(filepath.FromSlash(filepath.ToSlash(config)))
		fields = append(
			fields,
			uicomponents.KVItem{
				Label: "Config location",
				Value: location + " " + mcpScope(server),
				ValueNode: mcpDetailLine(
					kitex.Span.Style(metaStyle.WhiteSpace(style.WhiteSpacePreWrap),
						kitex.Text(location),
					),
					kitex.Span.Style(sheet.scope, kitex.Text(" "+mcpScope(server))),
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
func mcpOverviewAuthField(sheet mcpViewStyles, server api.MCPServer, authType string) uicomponents.KVItem {
	switch server.Status {
	case api.MCPStatusAuthRequired:
		text := "not authenticated"
		if authType != "" {
			text += " (" + authType + ")"
		}

		return mcpCardTextField("Auth", "✘ "+text, sheet.warning)
	case api.MCPStatusConnected:
		return mcpCardTextField(
			"Auth",
			"✔ authenticated ("+authType+")",
			sheet.success,
		)
	default:
		return mcpCardTextField("Auth", authType, sheet.secondary)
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

// mcpCardRows renders the overview card: the server title, its description when
// it declares one, and the aligned metadata rows.
func mcpCardRows(scheme *theme.Scheme, server api.MCPServer) []kitex.Node {
	return mcpStyledCardRows(newMCPViewStyles(scheme), server)
}

func mcpStyledCardRows(sheet mcpViewStyles, server api.MCPServer) []kitex.Node {
	return []kitex.Node{
		kitex.Box.Style(sheet.heading,
			kitex.Span.Style(sheet.title, kitex.Text(mcpServerName(server)+" MCP Server")),
		),
		kitex.If(strings.TrimSpace(server.Description) != "", func() kitex.Node {
			return sectionHeading(sheet.muted, "  "+server.Description)
		}),
		uicomponents.KVList(uicomponents.KVListProps{
			Items:         mcpStyledFields(sheet, server),
			Indent:        mcpCardIndent,
			MinLabelWidth: mcpCardLabelWidth - 2,
		}),
	}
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

// livePaneProps is embedded in the props of every browser pane that renders the live
// MCP listing. Kitex memoizes a component whose subtree is large enough once its
// props compare equal, and it compares them by reflection at a bounded depth, which
// can judge two genuinely different servers or tools equal. A pane whose whole job is
// to report what the daemon just discovered would then keep painting the snapshot
// taken when it opened, so these panes decline memoization: re-rendering one small
// view is a far cheaper failure than showing a stale policy verdict.
type livePaneProps struct{}

// Equal reports live pane props as never equal, which disables automatic memoization.
func (livePaneProps) Equal(any) bool { return false }

type mcpInspectorProps struct {
	livePaneProps
	server      api.MCPServer
	onBack      func()
	onTools     func()
	onPrompts   func()
	onResources func()
	onAuth      func()
	onRestart   func()
	onToggle    func()
}

// mcpInspector renders one server's metadata and everything discovered on it.
var mcpInspector = kitex.FC("MCPServerInspector", func(props mcpInspectorProps) kitex.Node {
	st := styles.Use(newMCPViewStyles)
	scroll := uicomponents.UseScroll(uicomponents.ScrollOptions{PageOnly: true})
	winSize := kitex.UseViewportSize()

	actions := mcpMenuActions{
		onBack:      props.onBack,
		onTools:     props.onTools,
		onPrompts:   props.onPrompts,
		onResources: props.onResources,
		onAuth:      props.onAuth,
		onRestart:   props.onRestart,
		onToggle:    props.onToggle,
	}
	items := mcpMenuFor(props.server)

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

	return uicomponents.Panel(
		uicomponents.PanelProps{},
		kitex.Box(
			kitex.BoxProps{
				Ref:   scroll.Ref,
				Style: st.viewport.MaxHeight(style.Cells(mcpInspectorHeight(winSize.Height))),
			},
			kitex.Fragment(mcpStyledCardRows(st, props.server)...),
			blankRow(),
			uicomponents.ActionMenu(uicomponents.ActionMenuProps{
				Items: menuItems, Numbered: true, Indent: mcpCardIndent, UnselectedStyle: &st.secondary,
				OnSelect: func(index int, _ uicomponents.ActionMenuItem) {
					if index >= 0 && index < len(items) {
						actions.run(items[index].Action)
					}
				},
			}),
			uicomponents.KeyboardHint(
				uicomponents.KeyboardHintProps{Bindings: mcpInspectorBindings(items, winSize.Width)},
			),
		),
	)
})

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

// mcpInspectorHeight sizes the overview's scroll region from the terminal so a
// long failure reason stays readable instead of pushing the menu off screen. An
// unknown terminal height falls back to the roomy default.
func mcpInspectorHeight(termHeight int) int {
	const fallback, minRows, maxRows = 22, 8, 28
	if termHeight <= 0 {
		return fallback
	}

	rows := termHeight - 10
	if rows < minRows {
		return minRows
	}

	if rows > maxRows {
		return maxRows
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

	props.Header = mcpProhibitedHeader.Props(message)

	return props
}

type mcpPromptStyles struct {
	row, header, warning, secondary, muted, input style.Style
}

func newMCPPromptStyles(s *theme.Scheme) mcpPromptStyles {
	common := styles.NewCommon(s)

	return mcpPromptStyles{
		row:       common.Row,
		header:    common.Row.Margin(0, 0, 1, 0),
		warning:   common.Warning.Bold(true),
		secondary: common.Secondary,
		muted:     common.Muted,
		input:     style.S().Flex(1),
	}
}

var mcpProhibitedHeader = kitex.FC("MCPProhibitedHeader", func(message string) kitex.Node {
	sheet := styles.Use(newMCPPromptStyles)

	return kitex.Box.Style(sheet.header, kitex.Span.Style(sheet.warning, kitex.Text(message)))
})

type mcpArgsPromptProps struct {
	target   mcpTarget
	onSubmit func(args map[string]string)
	onCancel func()
}

// mcpArgsPrompt collects a prompt's arguments as a JSON object. A
// single-argument prompt accepts a bare value, which is the common case.
var mcpArgsPrompt = kitex.FC("mcpArgsPrompt", func(props mcpArgsPromptProps) kitex.Node {
	sheet := styles.Use(newMCPPromptStyles)
	st := controller.Use()
	value, setValue := kitex.UseStateFunc(func() string {
		return mcpPromptArgsTemplate(props.target)
	})
	inputRef := kitex.UseRef[dom.Element](nil)
	trail.UseFocus(inputRef, trail.FocusOptions{AutoFocus: true, IsActive: true})

	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"enter"}, Label: "Run prompt", OnPress: func() {
			args, err := parseMCPPromptArgs(props.target, value())
			if err != nil {
				st.AppendError("MCP", err.Error())
				return
			}

			if props.onSubmit != nil {
				props.onSubmit(args)
			}
		}},
		{Keys: []string{"esc", "escape"}, Label: "Cancel", OnPress: props.onCancel},
	}, true)

	return uicomponents.Panel(
		uicomponents.PanelProps{Title: "Arguments for " + props.target.ref(), Bindings: bindings},
		kitex.Box.Style(sheet.row,
			kitex.Span.Style(sheet.secondary, kitex.Text("> ")),
			kitex.Input(kitex.InputProps{
				Ref:           inputRef,
				Value:         value(),
				Style:         sheet.input,
				OnValueChange: setValue,
			}),
		),
		sectionHeading(sheet.muted, "  "+mcpPromptArgsDescription(props.target)),
	)
})

type mcpItemPickerProps struct {
	livePaneProps
	server api.MCPServer
	kind   mcpTargetKind
	onBack func()
	// onSelect decides what happens to a chosen item. The browser routes it
	// through its own state machine so a prompt that declares arguments collects
	// them before running.
	onSelect func(target mcpTarget)
}

// mcpItemPicker lists one server's prompts or resources and uses the selected
// one, routing prohibited items through the Option B confirmation. It is
// searchable, which is what makes a server with dozens of items usable.
var mcpItemPicker = kitex.FC("mcpItemPicker", func(props mcpItemPickerProps) kitex.Node {
	noun := "prompts"
	if props.kind == mcpTargetResource {
		noun = "resources"
	}

	var items []mcpTarget
	descriptions := make(map[string]string)

	switch props.kind {
	case mcpTargetPrompt:
		for _, prompt := range props.server.Prompts {
			items = append(items, mcpTarget{
				server:  props.server,
				kind:    mcpTargetPrompt,
				name:    prompt.Name,
				allowed: prompt.Allowed,
			})
			descriptions["prompt:"+prompt.Name] = prompt.Description
		}
	case mcpTargetResource:
		for _, resource := range props.server.Resources {
			items = append(items, mcpTarget{
				server:  props.server,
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
		return mcpEmptyNotice.Props(mcpEmptyNoticeProps{
			title:   props.server.Name + " — " + noun,
			message: "No " + noun + " discovered on this server yet.",
			action:  props.onBack,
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
			CellNodes:   []kitex.Node{nil, mcpPolicyBadge(badge, target.allowed)},
		}
	}

	pickerProps := components.NewPicker(
		fmt.Sprintf("%s — %s (%d)", props.server.Name, noun, len(items)),
		options,
		func(opt uicomponents.Option) {
			serverName, kind, item, ok := parseMCPSlotValue(opt.Value)
			if !ok {
				return
			}

			target, found := mcpTargetFor([]api.MCPServer{props.server}, serverName, kind, item)
			if !found {
				return
			}

			if props.onSelect != nil {
				props.onSelect(target)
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
		if props.onBack != nil {
			props.onBack()
		}
	}

	return components.Picker(pickerProps)
})

type mcpEmptyNoticeProps struct {
	title   string
	message string
	action  func()
	// onReload optionally offers a workspace reload, which is what a user needs
	// right after adding a manifest that has not been discovered yet.
	onReload func()
	// onAdd optionally offers the view's own add flow, so an empty listing can
	// bootstrap its first entry instead of dead-ending on esc.
	onAdd    func()
	addLabel string
}

// mcpEmptyNotice reports an empty list with a way back.
var mcpEmptyNotice = kitex.FC("mcpEmptyNotice", func(props mcpEmptyNoticeProps) kitex.Node {
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{
			Keys:     []string{"R", "ctrl+r"},
			Hint:     "R / ctrl+r",
			Label:    "Reload workspace",
			Disabled: props.onReload == nil,
			OnPress:  props.onReload,
		},
		{
			Keys:     []string{"a", "n"},
			Label:    cmp.Or(props.addLabel, "Add"),
			Disabled: props.onAdd == nil,
			OnPress:  props.onAdd,
		},
		{Keys: []string{"esc", "escape"}, Label: "Back", OnPress: props.action},
	}, true)

	return uicomponents.Panel(uicomponents.PanelProps{Title: props.title, Notice: props.message, Bindings: bindings})
})

type mcpBrowserProps struct {
	slotID        string
	initialNotice string
	noticeStore   *kites.Store[string]
	// authStore carries an interactive authorization in progress. It is supplied
	// when the browser opens straight onto the authorization screen, so the flow
	// outlives the pane showing it.
	authStore *kites.Store[mcpAuthState]
	// initialAuthServer names the server to authorize as soon as the browser opens.
	initialAuthServer string
}

// mcpPane selects which view the browser shows.
type mcpPane int

const (
	mcpPaneServers mcpPane = iota
	mcpPaneInspector
	mcpPaneTools
	mcpPaneToolDetail
	mcpPanePrompts
	mcpPaneResources
	mcpPaneArgs
	mcpPaneAuth
)

type mcpRoute struct {
	pane   mcpPane
	server string
	item   string
}

type mcpScreenProps struct {
	mcpBrowserProps
	route mcpRoute
}

var emptyMCPNoticeStore = kites.Create("")

// mcpBrowser renders the interactive MCP server browser inside <Slot />.
var mcpBrowser = kitex.FC("MCPBrowser", func(props mcpBrowserProps) kitex.Node {
	common := styles.UseCommon()

	return flight.Stack(flight.StackProps{
		InitialRoute: mcpRoute{},
		RenderRoute: func(r flight.Route) kitex.Node {
			return kitex.Box.Style(common.Column, mcpScreen.Props(mcpScreenProps{props, r.(mcpRoute)}))
		},
	})
})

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
	kitex.UseAsyncEffect(func(ctx context.Context) {
		if _, err := queries.RefreshMCPServers(st, ctx); err != nil && ctx.Err() == nil {
			ui.setNotice("Failed to load MCP servers: " + err.Error())
		}
	}, st, clientReady)
	kitex.UseAsyncEffect(func(ctx context.Context) {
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

var mcpScreen = kitex.FC("MCPScreen", func(props mcpScreenProps) kitex.Node {
	sheet := styles.Use(newMCPViewStyles)
	st := controller.Use()
	nav := flight.UseNavigation()
	winSize := kitex.UseViewportSize()
	servers := state.UseWorkspace(state.WorkspaceState.SelectMCPServers)
	read, set := kitex.UseState(mcpUIState{notice: props.initialNotice})
	ui := mcpUI{read: read, change: set.Update}

	activeNoticeStore := props.noticeStore
	if activeNoticeStore == nil {
		activeNoticeStore = emptyMCPNoticeStore
	}
	sharedNotice := kites.Use(activeNoticeStore, func(s string) string { return s })

	actions := useMCPActions(st, props.slotID, servers, ui)
	auth := useMCPBrowserAuth(props, st, nav, servers, ui)
	useMCPListing(st, servers, ui)

	return renderMCPRoute(
		props,
		st,
		nav,
		sheet,
		winSize.Width,
		servers,
		ui,
		firstNonEmpty(read().notice, sharedNotice),
		actions,
		auth,
	)
})

type mcpAuthActions struct {
	state        *kites.Store[mcpAuthState]
	open, submit func(string)
	leave        func()
}

func useMCPBrowserAuth(
	props mcpScreenProps,
	st *controller.Controller,
	nav flight.Navigator,
	servers []api.MCPServer,
	ui mcpUI,
) mcpAuthActions {
	// One authorization flow per browser instance, surviving the pane that shows it
	// so leaving and re-entering the screen does not restart the browser flow.
	authStoreRef := kitex.UseRef[*kites.Store[mcpAuthState]](nil)
	if props.authStore != nil {
		authStoreRef.Current = props.authStore
	} else if authStoreRef.Current == nil {
		authStoreRef.Current = newMCPAuthStore()
	}
	authStore := authStoreRef.Current
	flowRef := kitex.UseRef[*mcpAuthFlow](nil)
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
		if props.initialAuthServer != "" {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.slotID))
			return
		}
		nav.Reset(mcpRoute{})
	}

	// An authorization that finishes while the browser is open reports itself once in
	// the timeline and closes the browser slot so the outcome is immediately visible.
	// authReported guards the write so a re-render cannot record the same outcome twice.
	kitex.UseEffect(func() {
		if !authState.settled || ui.read().authReported {
			return
		}
		ui.change(func(s mcpUIState) mcpUIState { s.authReported = true; return s })
		mcpAuthTimelineReport(st, authState)
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.slotID))
	}, st, authState.settled, authState.outcome)

	// /mcp auth <name> names the server to authorize, so the browser opens on that
	// flow rather than on a list the user has already decided they did not want.
	kitex.UseEffect(func() {
		if props.initialAuthServer == "" {
			return
		}
		doAuth(props.initialAuthServer)
	}, st, props.initialAuthServer)

	return mcpAuthActions{state: authStore, open: doAuth, leave: leaveAuth, submit: func(url string) {
		if flowRef.Current != nil {
			flowRef.Current.submit(context.Background(), url)
		}
	}}
}

func renderMCPRoute(
	props mcpScreenProps,
	st *controller.Controller,
	nav flight.Navigator,
	sheet mcpViewStyles,
	width int,
	servers []api.MCPServer,
	ui mcpUI,
	notice string,
	actions mcpActions,
	auth mcpAuthActions,
) kitex.Node {
	current := props.route
	// useTarget runs a chosen prompt or resource, collecting arguments first when
	// the prompt declares any. The browser hides the composer while open, so it
	// closes before the turn is submitted.
	useTarget := func(target mcpTarget) {
		if target.kind == mcpTargetPrompt && mcpPromptNeedsArgs(target) {
			nav.Push(mcpRoute{pane: mcpPaneArgs, server: target.server.Name, item: target.name})
			return
		}
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.slotID))
		confirmMCPSubmission(st, target, "")
	}

	server, found := findMCPServer(servers, current.server)
	if current.server != "" && !found && (current.pane != mcpPaneAuth || props.initialAuthServer == "") {
		back := func() { nav.Reset(mcpRoute{}) }
		if current.pane == mcpPaneAuth {
			back = auth.leave
		}

		return mcpEmptyNotice.Props(mcpEmptyNoticeProps{
			title:   current.server,
			message: "This server is no longer configured.",
			action:  back,
		})
	}

	open := func(pane mcpPane) {
		ui.setNotice("")
		nav.Push(mcpRoute{pane: pane, server: current.server})
	}
	switch current.pane {
	case mcpPaneAuth:
		return mcpAuthScreen.Props(mcpAuthScreenProps{
			state:    auth.state,
			onSubmit: auth.submit,
			onClose:  auth.leave,
		})
	case mcpPaneArgs:
		target, found := mcpTargetFor(servers, current.server, mcpTargetPrompt, current.item)
		if !found {
			return mcpEmptyNotice.Props(
				mcpEmptyNoticeProps{
					title:   current.item,
					message: "This prompt is no longer available.",
					action:  nav.Pop,
				},
			)
		}

		return mcpArgsPrompt.Props(mcpArgsPromptProps{
			target: target,
			onSubmit: func(args map[string]string) {
				submission := target
				submission.args = args
				st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.slotID))
				confirmMCPSubmission(st, submission, "")
			},
			onCancel: nav.Pop,
		})
	case mcpPanePrompts, mcpPaneResources:
		kind := mcpTargetPrompt
		if current.pane == mcpPaneResources {
			kind = mcpTargetResource
		}

		return mcpItemPicker.Props(mcpItemPickerProps{
			server: server,
			kind:   kind,
			onBack: nav.Pop,
			// Routing through useTarget lets a prompt that declares arguments
			// collect them before it runs.
			onSelect: useTarget,
		})
	case mcpPaneTools:
		return mcpToolList.Props(mcpToolListProps{
			server: server,
			onBack: nav.Pop,
			onSelect: func(tool api.MCPToolSummary) {
				// A notice left over from another tool must not follow the user in here.
				ui.setToolNotice("")
				nav.Push(mcpRoute{pane: mcpPaneToolDetail, server: current.server, item: tool.Name})
			},
		})
	case mcpPaneToolDetail:
		idx := slices.IndexFunc(server.Tools, func(tool api.MCPToolSummary) bool { return tool.Name == current.item })
		if idx < 0 {
			return mcpEmptyNotice.Props(
				mcpEmptyNoticeProps{title: current.item, message: "This tool is no longer available.", action: nav.Pop},
			)
		}
		tool := server.Tools[idx]
		// A prohibited tool can be permitted only where the manifest can be rewritten,
		// so the shortcut appears exactly when pressing it would do something.
		var onEnable func()
		if !tool.Allowed && mcpEnableManifestReason(server) == "" {
			onEnable = func() { actions.enableTool(server, tool) }
		}

		return mcpToolDetailView.Props(mcpToolDetailProps{
			server:   server,
			tool:     tool,
			notice:   ui.read().toolNotice,
			onEnable: onEnable,
			onBack: func() {
				ui.setToolNotice("")
				nav.Pop()
			},
		})
	case mcpPaneInspector:
		return mcpInspector.Props(mcpInspectorProps{
			server: server,
			onBack: func() {
				ui.setNotice("")
				nav.Reset(mcpRoute{})
			},
			onTools:     func() { open(mcpPaneTools) },
			onPrompts:   func() { open(mcpPanePrompts) },
			onResources: func() { open(mcpPaneResources) },
			onAuth:      func() { auth.open(server.Name) },
			onRestart:   func() { actions.restart(server.Name) },
			onToggle:    func() { actions.toggle(server.Name) },
		})
	}

	if len(servers) == 0 {
		message := "No MCP servers configured. Add one at .agents/mcps/<name>.mcp.yaml."
		if note := notice; note != "" {
			message = note
		}

		return mcpEmptyNotice.Props(mcpEmptyNoticeProps{
			title:    "Manage MCP servers (0 configured)",
			message:  message,
			action:   func() { st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.slotID)) },
			onReload: actions.reload,
		})
	}

	listed := mcpGroupServers(servers)
	nameCol, statusCol := mcpListColumns(listed, width)

	// Each scope group is named once, from the first server listed in it, because
	// the manifest path that reveals where the group lives is per-server.
	headings := make(map[string]string, len(mcpScopeOrder))

	options := make([]uicomponents.Option, len(listed))
	for i, server := range listed {
		scope := mcpScopeName(server)
		if _, seen := headings[scope]; !seen {
			headings[scope] = mcpScopeHeading(server)
		}
		status := mcpRowStatus(server, statusCol)
		options[i] = uicomponents.Option{
			Value:       server.Name,
			Label:       mcpServerName(server),
			Description: status,
			Cells:       []string{mcpServerName(server), status},
			Icon: kitex.Span.Style(sheet.iconColor(server.Status).Merge(sheet.icon),
				kitex.Text(mcpStatusIcon(server.Status)),
			),
			CellNodes: []kitex.Node{
				nil,
				kitex.Box.Style(sheet.cell,
					kitex.Span.Style(sheet.rowColor(server.Status).Merge(sheet.clipped), kitex.Text(status)),
				),
			},
		}
	}

	inspect := func(opt uicomponents.Option) {
		ui.setNotice("")
		nav.Push(mcpRoute{pane: mcpPaneInspector, server: opt.Value})
	}

	title := "Manage MCP servers"

	subtitle := mcpServerCountSubtitle(len(listed))
	if disabled := countDisabledMCPServers(listed); disabled > 0 {
		subtitle += fmt.Sprintf(" · %d disabled", disabled)
	}

	if note := strings.TrimSpace(notice); note != "" {
		subtitle = subtitle + " · " + note
	}

	pickerProps := components.NewPicker(title, options, inspect)
	pickerProps.Subtitle = subtitle
	pickerProps.Columns = []uicomponents.Column{
		{Width: nameCol, Align: style.TextAlignLeft},
		{Width: statusCol, Align: style.TextAlignLeft},
	}
	pickerProps.GroupLabel = func(opt uicomponents.Option) string {
		for _, server := range listed {
			if server.Name == opt.Value {
				return headings[mcpScopeName(server)]
			}
		}

		return ""
	}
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
	pickerProps.Keys = map[string]func(uicomponents.Option){
		"i":     inspect,
		"space": func(opt uicomponents.Option) { actions.toggle(opt.Value) },
		"e":     func(opt uicomponents.Option) { actions.toggle(opt.Value) },
		"a":     func(opt uicomponents.Option) { auth.open(opt.Value) },
		"r":     func(opt uicomponents.Option) { actions.restart(opt.Value) },
		// Reload keeps R and its chord: the hint row is exactly full at the
		// narrowest supported width, so the toggle takes the advertised slot.
		"R":      func(_ uicomponents.Option) { actions.reload() },
		"ctrl+r": func(_ uicomponents.Option) { actions.reload() },
	}
	pickerProps.OnCancel = func() {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.slotID))
		st.AppendCommandOutput("/mcp", "Exited /mcp command")
	}

	return components.Picker(pickerProps)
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
