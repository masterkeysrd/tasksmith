package command

import (
	"cmp"
	"context"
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
	"github.com/masterkeysrd/tasksmith/internal/core/tokenizer"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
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
	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: slotView(SkillsBrowser),
	}))

	return nil
}

type ResourceInspectorProps struct {
	Title, Scope, Tokens, Description string
	Instructions, EmptyText           string
	BackLabel, ActionLabel            string
	Metadata                          []uicomponents.KVItem
	OnClose, OnAction                 func()
}

type SkillMarkdownViewerProps struct {
	SlotID  string
	Skill   api.Skill
	OnClose func()
}

type ResourceListProps struct {
	SlotID, Title, InspectLabel string
	Options                     []uicomponents.Option
	Columns                     []uicomponents.Column
	Reload                      resourceReload
	OnReload                    func()
	Detail                      func(string) flight.Route
}

type SkillDetailProps struct{ SlotID, Name string }

// SkillsBrowser renders an interactive skills list and markdown inspector inside <Slot />.
var SkillsBrowser = kx.FC("SkillsBrowser", func(props SlotProps) kx.Node {
	slotID := props.SlotID
	st := controller.Use()
	records := state.UseWorkspace(state.WorkspaceState.SelectSkills)
	reload, onReload := useWorkspaceReload("skills", nil)
	c := st.Client()
	kx.UseAsyncEffect(func(ctx context.Context) {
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
		st.Workspace.Update(kites.Bind((*state.WorkspaceState).SetSkills, items))
	}, st, records == nil, c == nil)

	return flight.Stack(flight.StackProps{
		InitialRoute: skillsListRoute{},
		RenderRoute: func(route flight.Route) kx.Node {
			if detail, ok := route.(skillDetailRoute); ok {
				return SkillDetail.Props(SkillDetailProps{SlotID: slotID, Name: detail.Name})
			}

			return ResourceList.Props(ResourceListProps{
				SlotID:       slotID,
				Title:        "Skills",
				InspectLabel: "Inspect runbook",
				Options:      skillOptions(records),
				Columns: []uicomponents.Column{
					{Width: 30},
					{Width: 10},
					{Width: 8, Align: style.TextAlignRight},
					{},
				},
				Reload:   reload,
				OnReload: onReload,
				Detail:   func(name string) flight.Route { return skillDetailRoute{Name: name} },
			})
		},
	})
})

var ResourceList = kx.FC("ResourceList", func(p ResourceListProps) kx.Node {
	st := controller.Use()
	nav := flight.UseNavigation()
	sheet := styles.UseCommon()
	kind := strings.ToLower(p.Title)
	notice := p.Reload.message(kind, len(p.Options))
	title := fmt.Sprintf("%s (%d available)", p.Title, len(p.Options))
	closeSlot := func() { st.Slot.Update(kites.Bind((*state.SlotState).Remove, p.SlotID)) }

	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"r"}, Label: "Reload workspace", OnPress: p.OnReload},
		{Keys: []string{"esc", "escape"}, Label: "Close", OnPress: closeSlot},
	}, len(p.Options) == 0)
	if len(p.Options) == 0 {
		return uicomponents.Panel.Props(uicomponents.PanelProps{
			Title: title, Notice: notice, Error: p.Reload.failure, Bindings: bindings,
		}, term.Span.Style(sheet.Secondary, kx.Text("  No "+kind+" configured in workspace.")))
	}

	if message := cmp.Or(p.Reload.failure, notice); message != "" {
		title += " — " + message
	}
	inspect := func(opt uicomponents.Option) { nav.Push(p.Detail(opt.Value)) }
	picker := components.NewPicker(title, p.Options, inspect)
	picker.Filterable = false
	picker.Columns = p.Columns
	picker.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "enter/i", Label: p.InspectLabel},
		{Key: "r", Label: "Reload workspace"},
		{Key: "esc", Label: "Close"},
	}
	picker.Keys = map[string]func(uicomponents.Option){
		"r": func(uicomponents.Option) { p.OnReload() },
		"i": inspect,
	}
	picker.OnCancel = func() {
		closeSlot()
		st.AppendCommandOutput("/"+kind, "Exited /"+kind+" command")
	}

	return components.Picker.Props(picker)
})

var SkillDetail = kx.FC("SkillDetail", func(p SkillDetailProps) kx.Node {
	nav := flight.UseNavigation()

	for _, sk := range state.UseWorkspace(state.WorkspaceState.SelectSkills) {
		if sk.Name == p.Name {
			return SkillMarkdownViewer.Props(SkillMarkdownViewerProps{SlotID: p.SlotID, Skill: sk, OnClose: nav.Pop})
		}
	}

	return MissingResource.Props("Skill")
})

var SkillMarkdownViewer = kx.FC("SkillMarkdownViewer", func(props SkillMarkdownViewerProps) kx.Node {
	st := controller.Use()
	sk := props.Skill

	return ResourceInspector.Props(ResourceInspectorProps{
		Title:       "Skill: " + sk.Name,
		Scope:       SkillScope(sk),
		Tokens:      resourceTokens(sk.Tokens, sk.Instructions),
		Description: sk.Description,
		Metadata: []uicomponents.KVItem{
			{Label: "When to use", Value: sk.UseWhen, OmitEmpty: true},
			{Label: "Usage", Value: sk.ArgumentHint, OmitEmpty: true},
		},
		Instructions: sk.Instructions,
		EmptyText:    "(no markdown runbook or instructions defined for this skill)",
		BackLabel:    "Return to skills",
		ActionLabel:  "Invoke skill",
		OnClose:      props.OnClose,
		OnAction: func() {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID))
			st.Send("/" + sk.Name)
		},
	})
})

var ResourceInspector = kx.FC("ResourceInspector", func(p ResourceInspectorProps) kx.Node {
	st := styles.UseCommon()

	return uicomponents.ScrollViewer.Props(uicomponents.ScrollViewerProps{
		OuterStyle: &st.Panel,
		Header: []kx.Node{
			term.Span.Style(st.Title, kx.Text(p.Title+"  ")),
			uicomponents.Badge.Props(uicomponents.BadgeProps{
				Label: "[" + p.Scope + "]",
				Tone:  uicomponents.ToneAccent,
			}),
			term.Span.Style(st.Secondary, kx.Text("  (est. "+p.Tokens+" tok)")),
		},
		HeaderMarginBottom: 1,
		Meta: []kx.Node{
			kx.If(p.Description != "", func() kx.Node {
				return term.Span.Style(st.Secondary, kx.Text(p.Description))
			}),
			uicomponents.KVList.Props(uicomponents.KVListProps{Items: p.Metadata}),
		},
		Markdown:  p.Instructions,
		EmptyText: p.EmptyText,
		OnClose:   p.OnClose,
		Actions:   []uicomponents.ScrollViewerAction{{Keys: []string{"enter"}, Handler: p.OnAction}},
		Bindings: []uicomponents.KeyBinding{
			{Key: "↑/↓ or j/k", Label: "Scroll"},
			{Key: "pgup/pgdn", Label: "Page"},
			{Key: "esc", Label: p.BackLabel},
			{Key: "enter", Label: p.ActionLabel},
		},
	})
})

var ResourceDescription = kx.FC("ResourceDescription", func(text string) kx.Node {
	common := styles.UseCommon()
	return term.Span.Style(common.Muted, kx.Text(text))
})

var MissingResource = kx.FC("MissingResource", func(kind string) kx.Node {
	nav := flight.UseNavigation()
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"esc", "escape"}, Label: "Return to " + strings.ToLower(kind) + "s", OnPress: nav.Pop},
	}, true)

	return uicomponents.Panel.Props(uicomponents.PanelProps{Notice: kind + " no longer available.", Bindings: bindings})
})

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
	status, setStatus := kx.UseState(resourceReload{})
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

type skillsListRoute struct{}

type skillDetailRoute struct{ Name string }

func skillOptions(records []api.Skill) []uicomponents.Option {
	if records == nil {
		return nil
	}

	options := make([]uicomponents.Option, 0, len(records))
	for _, sk := range records {
		desc := format.CompactSingleLine(sk.Description, 0)
		options = append(options, uicomponents.Option{
			Value: sk.Name, Label: sk.Name, Description: desc,
			Cells:     []string{sk.Name, "[" + SkillScope(sk) + "]", resourceTokens(sk.Tokens, sk.Instructions), desc},
			CellNodes: []kx.Node{nil, nil, nil, ResourceDescription.Props(desc)},
		})
	}

	return options
}
