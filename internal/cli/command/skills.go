package command

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/extras/flight"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/core/tokenizer"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func (r *Registry) registerSkillCommands() {
	r.Register(Command{
		Name:        "skills",
		Usage:       "/skills",
		Description: "List, inspect, and reload workspace skills",
		Handler:     r.handleSkills,
	})
}

func (r *Registry) handleSkills(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf(
			"/skills does not accept arguments (did you mean to invoke /%s?)",
			strings.TrimPrefix(args[0], "/"),
		)
	}
	r.store.EnqueueSlot(store.SlotItem{
		Kind: store.SlotKindPicker,
		Data: SkillsBrowser,
	})

	return nil
}

// SkillScope returns the canonical scope string for a skill:
// [Workspace], [Project], [User], or [Builtin] (System and Builtin are treated as Builtin).
func SkillScope(sk api.Skill) string {
	return resourceScope(sk.Scope, sk.Namespace)
}

func resourceScope(scope, namespace string) string {
	if scope != "" {
		return scope
	}

	namespace = strings.TrimSpace(namespace)
	switch strings.ToLower(namespace) {
	case "workspace":
		return "Workspace"
	case "local", "project":
		return "Project"
	case "user":
		return "User"
	case "system", "builtin", "":
		return "Builtin"
	default:
		return strings.ToUpper(namespace[:1]) + namespace[1:]
	}
}

// EstimateSkillTokens calculates approximate tokens for skill instructions using
// the code-calibrated tokenizer density (⌈bytes / 3⌉).
func EstimateSkillTokens(instructions string) int {
	return tokenizer.Estimate(strings.TrimSpace(instructions))
}

func resourceTokens(tokens int, instructions string) string {
	if tokens == 0 {
		tokens = tokenizer.Estimate(strings.TrimSpace(instructions))
	}

	return format.Tokens(tokens)
}

type resourceInspectorProps struct {
	title, scope, tokens, description string
	instructions, emptyText           string
	backLabel, actionLabel            string
	metadata                          []uicomponents.KVItem
	onClose, onAction                 func()
}

var resourceInspector = kitex.FC("ResourceInspector", func(p resourceInspectorProps) kitex.Node {
	st := styles.UseCommon()

	return uicomponents.ScrollViewer(uicomponents.ScrollViewerProps{
		OuterStyle: &st.Panel,
		Header: []kitex.Node{
			kitex.Span.Style(st.Title, kitex.Text(p.title+"  ")),
			uicomponents.Badge(uicomponents.BadgeProps{Label: "[" + p.scope + "]", Tone: uicomponents.ToneAccent}),
			kitex.Span.Style(st.Secondary, kitex.Text("  (est. "+p.tokens+" tok)")),
		},
		HeaderMarginBottom: 1,
		Meta: []kitex.Node{
			kitex.If(p.description != "", func() kitex.Node {
				return kitex.Span.Style(st.Secondary, kitex.Text(p.description))
			}),
			uicomponents.KVList(uicomponents.KVListProps{Items: p.metadata}),
		},
		Markdown:  p.instructions,
		EmptyText: p.emptyText,
		OnClose:   p.onClose,
		Actions:   []uicomponents.ScrollViewerAction{{Keys: []string{"enter"}, Handler: p.onAction}},
		Bindings: []uicomponents.KeyBinding{
			{Key: "↑/↓ or j/k", Label: "Scroll"},
			{Key: "pgup/pgdn", Label: "Page"},
			{Key: "esc", Label: p.backLabel},
			{Key: "enter", Label: p.actionLabel},
		},
	})
})

type skillMarkdownProps struct {
	slotID  string
	skill   api.Skill
	onClose func()
}

var skillMarkdownViewer = kitex.FC("SkillMarkdownViewer", func(props skillMarkdownProps) kitex.Node {
	st := store.Use()
	sk := props.skill

	return resourceInspector.Props(resourceInspectorProps{
		title:       "Skill: " + sk.Name,
		scope:       SkillScope(sk),
		tokens:      resourceTokens(sk.Tokens, sk.Instructions),
		description: sk.Description,
		metadata: []uicomponents.KVItem{
			{Label: "When to use", Value: sk.UseWhen, OmitEmpty: true},
			{Label: "Usage", Value: sk.ArgumentHint, OmitEmpty: true},
		},
		instructions: sk.Instructions,
		emptyText:    "(no markdown runbook or instructions defined for this skill)",
		backLabel:    "Return to skills",
		actionLabel:  "Invoke skill",
		onClose:      props.onClose,
		onAction: func() {
			st.RemoveSlot(props.slotID)
			st.Send("/" + sk.Name)
		},
	})
})

type resourceReload struct {
	notice, failure string
	reloaded        bool
}

func (r resourceReload) message(kind string, count int) string {
	if r.reloaded {
		return fmt.Sprintf("Workspace reloaded via registry.Reload (%d %s available).", count, kind)
	}

	return r.notice
}

func useWorkspaceReload(kind string, refetch func()) (resourceReload, func()) {
	status, setStatus := kitex.UseState(resourceReload{})
	mutation := queries.UseReloadWorkspace(func() {
		if refetch != nil {
			refetch()
		}
		setStatus(resourceReload{reloaded: true})
	}, func(err error) {
		setStatus(resourceReload{failure: "Failed to reload workspace: " + err.Error()})
	})

	if mutation.IsPending {
		return resourceReload{notice: "Reloading workspace " + kind + " via registry.Reload..."}, func() {}
	}

	return status(), func() { mutation.Mutate(struct{}{}) }
}

type resourceListProps struct {
	slotID, title, inspectLabel string
	options                     []uicomponents.Option
	columns                     []uicomponents.Column
	reload                      resourceReload
	onReload                    func()
	detail                      func(string) flight.Route
}

var resourceList = kitex.FC("ResourceList", func(p resourceListProps) kitex.Node {
	st := store.Use()
	nav := flight.UseNavigation()
	sheet := styles.UseCommon()
	kind := strings.ToLower(p.title)
	notice := p.reload.message(kind, len(p.options))
	title := fmt.Sprintf("%s (%d available)", p.title, len(p.options))
	closeSlot := func() { st.RemoveSlot(p.slotID) }

	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"r"}, Label: "Reload workspace", OnPress: p.onReload},
		{Keys: []string{"esc", "escape"}, Label: "Close", OnPress: closeSlot},
	}, len(p.options) == 0)
	if len(p.options) == 0 {
		return uicomponents.Panel(uicomponents.PanelProps{
			Title: title, Notice: notice, Error: p.reload.failure, Bindings: bindings,
		}, kitex.Span.Style(sheet.Secondary, kitex.Text("  No "+kind+" configured in workspace.")))
	}

	if message := cmp.Or(p.reload.failure, notice); message != "" {
		title += " — " + message
	}
	inspect := func(opt uicomponents.Option) { nav.Push(p.detail(opt.Value)) }
	picker := components.NewPicker(title, p.options, inspect)
	picker.Filterable = false
	picker.Columns = p.columns
	picker.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "enter/i", Label: p.inspectLabel},
		{Key: "r", Label: "Reload workspace"},
		{Key: "esc", Label: "Close"},
	}
	picker.Keys = map[string]func(uicomponents.Option){
		"r": func(uicomponents.Option) { p.onReload() },
		"i": inspect,
	}
	picker.OnCancel = func() {
		closeSlot()
		st.AppendCommandOutput("/"+kind, "Exited /"+kind+" command")
	}

	return components.Picker(picker)
})

type resourceDescriptionStyles struct{ row, text style.Style }

func newResourceDescriptionStyles(s *theme.Scheme) resourceDescriptionStyles {
	common := styles.NewCommon(s)

	return resourceDescriptionStyles{
		row: common.Row.
			Width(style.Percent(100)).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden),
		text: common.Muted.
			Flex(0, 1).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden).
			WhiteSpace(style.WhiteSpacePre),
	}
}

var resourceDescription = kitex.FC("ResourceDescription", func(text string) kitex.Node {
	st := styles.Use(newResourceDescriptionStyles)
	return kitex.Box.Style(st.row, kitex.Span.Style(st.text, kitex.Text(text)))
})

func resourceDescriptionWidth(width, reserved int) int {
	if width == 0 {
		return 0
	}

	return max(20, width-reserved)
}

var missingResource = kitex.FC("MissingResource", func(kind string) kitex.Node {
	nav := flight.UseNavigation()
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"esc", "escape"}, Label: "Return to " + strings.ToLower(kind) + "s", OnPress: nav.Pop},
	}, true)

	return uicomponents.Panel(uicomponents.PanelProps{Notice: kind + " no longer available.", Bindings: bindings})
})

type skillsListRoute struct{}

type skillDetailRoute struct{ Name string }

type resourceDetailProps struct{ slotID, name string }

var skillDetail = kitex.FC("SkillDetail", func(p resourceDetailProps) kitex.Node {
	nav := flight.UseNavigation()

	if records := store.UseApp(selectSkills); records != nil {
		for _, sk := range *records {
			if sk.Name == p.name {
				return skillMarkdownViewer.Props(skillMarkdownProps{slotID: p.slotID, skill: sk, onClose: nav.Pop})
			}
		}
	}

	return missingResource.Props("Skill")
})

func selectSkills(s store.AppState) *[]api.Skill { return s.Skills }

func skillOptions(records *[]api.Skill, width int) []uicomponents.Option {
	if records == nil {
		return nil
	}

	options := make([]uicomponents.Option, 0, len(*records))
	for _, sk := range *records {
		desc := format.CompactSingleLine(sk.Description, width)
		options = append(options, uicomponents.Option{
			Value: sk.Name, Label: sk.Name, Description: desc,
			Cells:     []string{sk.Name, "[" + SkillScope(sk) + "]", resourceTokens(sk.Tokens, sk.Instructions), desc},
			CellNodes: []kitex.Node{nil, nil, nil, resourceDescription.Props(desc)},
		})
	}

	return options
}

// SkillsBrowser renders an interactive skills list and markdown inspector inside <Slot />.
func SkillsBrowser(slotID string) kitex.Node {
	return skillsBrowserFC.Props(slotID)
}

var skillsBrowserFC = kitex.FC("SkillsBrowser", func(slotID string) kitex.Node {
	st := store.Use()
	records := store.UseApp(selectSkills)
	reload, onReload := useWorkspaceReload("skills", nil)
	width := resourceDescriptionWidth(kitex.UseViewportSize().Width, 30+10+8+4)
	c := st.Client()
	kitex.UseAsyncEffect(func(ctx context.Context) {
		if records != nil || c == nil {
			return
		}

		items, err := c.ListSkills(ctx)
		if ctx.Err() != nil {
			return
		}

		if err != nil {
			st.AppendCommandOutput("/skills", "Failed to load workspace skills: "+err.Error())
			return
		}
		st.SetWorkspaceSkills(items)
	}, st, records == nil, c == nil)

	return flight.Stack(flight.StackProps{
		InitialRoute: skillsListRoute{},
		RenderRoute: func(route flight.Route) kitex.Node {
			if detail, ok := route.(skillDetailRoute); ok {
				return skillDetail.Props(resourceDetailProps{slotID: slotID, name: detail.Name})
			}

			return resourceList.Props(resourceListProps{
				slotID:       slotID,
				title:        "Skills",
				inspectLabel: "Inspect runbook",
				options:      skillOptions(records, width),
				columns: []uicomponents.Column{
					{Width: 30},
					{Width: 10},
					{Width: 8, Align: style.TextAlignRight},
					{},
				},
				reload:   reload,
				onReload: onReload,
				detail:   func(name string) flight.Route { return skillDetailRoute{Name: name} },
			})
		},
	})
})
