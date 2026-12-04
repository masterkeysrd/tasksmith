package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/masterkeysrd/kite/extras/flight"
	"github.com/masterkeysrd/kite/extras/kites"
	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/core/tokenizer"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
)

func (r *Registry) registerRuleCommands() {
	r.Register(Command{
		Name:        "rules",
		Usage:       "/rules",
		Description: "List, inspect, and reload workspace rules",
		Handler:     r.handleRules,
	})
}

func (r *Registry) handleRules(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf(
			"/rules does not accept arguments (did you mean to invoke /%s?)",
			strings.TrimPrefix(args[0], "/"),
		)
	}
	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: slotView(RulesBrowser),
	}))

	return nil
}

type RuleMarkdownViewerProps struct {
	SlotID  string
	Rule    api.Rule
	OnClose func()
}

// RulesBrowser renders an interactive rules list and markdown inspector inside <Slot />.
var RulesBrowser = kx.FC("RulesBrowser", func(props SlotProps) kx.Node {
	slotID := props.SlotID
	st := controller.Use()
	cache := queries.UseCache()
	rulesQuery := queries.UseRules()
	transcriptItems := state.UseTranscript(state.TranscriptState.SelectItems)
	streamMessages := state.UseStream(state.StreamState.SelectMessages)
	reload, onReload := useWorkspaceReload("rules", func() {
		if c := st.Client(); c != nil {
			queries.InvalidateRules(cache, c)
		}
	})
	kx.UseEffect(func() {
		if err := rulesQuery.Error; err != nil && !errors.Is(err, queries.ErrClientUnavailable) {
			st.AppendCommandOutput("/rules", "Failed to load workspace rules: "+err.Error())
		}
	}, rulesQuery.Error)

	if rulesQuery.IsLoading {
		return LoadingHint.Props("Loading rules...")
	}

	return flight.Stack(flight.StackProps{
		InitialRoute: rulesListRoute{},
		RenderRoute: func(route flight.Route) kx.Node {
			if detail, ok := route.(ruleDetailRoute); ok {
				for _, rule := range rulesQuery.Data {
					if rule.Name == detail.Name {
						return RuleDetail.Props(RuleMarkdownViewerProps{SlotID: slotID, Rule: rule})
					}
				}

				return MissingResource.Props("Rule")
			}

			loaded := loadedRuleNamesFromSession(transcriptItems, streamMessages)

			return ResourceList.Props(ResourceListProps{
				SlotID:       slotID,
				Title:        "Rules",
				InspectLabel: "Inspect rule",
				Options:      ruleOptions(rulesQuery.Data, loaded),
				Columns: []uicomponents.Column{
					{Width: 30},
					{Width: 12},
					{Width: 10},
					{Width: 8, Align: style.TextAlignRight},
					{},
				},
				Reload:   reload,
				OnReload: onReload,
				Detail:   func(name string) flight.Route { return ruleDetailRoute{Name: name} },
			})
		},
	})
})

var RuleDetail = kx.FC("RuleDetail", func(p RuleMarkdownViewerProps) kx.Node {
	p.OnClose = flight.UseNavigation().Pop
	return RuleMarkdownViewer.Props(p)
})

var RuleMarkdownViewer = kx.FC("RuleMarkdownViewer", func(props RuleMarkdownViewerProps) kx.Node {
	st := controller.Use()
	rule := props.Rule

	priority := ""
	if rule.Priority != 0 {
		priority = strconv.Itoa(rule.Priority)
	}

	return ResourceInspector.Props(ResourceInspectorProps{
		Title:       "Rule: " + rule.Name,
		Scope:       RuleScope(rule),
		Tokens:      resourceTokens(rule.Tokens, rule.Instructions),
		Description: rule.Description,
		Metadata: []uicomponents.KVItem{
			{Label: "Priority", Value: priority, OmitEmpty: true},
			{Label: "Triggers", Value: ruleTriggersSummary(rule)},
			{Label: "When to use", Value: rule.Triggers.UseWhen, OmitEmpty: true},
		},
		Instructions: rule.Instructions,
		EmptyText:    "(no instructions defined for this rule)",
		BackLabel:    "Return to rules",
		ActionLabel:  "Attach rule",
		OnClose:      props.OnClose,
		OnAction: func() {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID))
			st.Send("@rule:" + rule.Name + " ")
		},
	})
})

// RuleScope returns the canonical scope string for a rule:
// [Workspace], [Project], [User], or [Builtin] (System and Builtin are treated as Builtin).
func RuleScope(r api.Rule) string {
	return resourceScope(r.Scope, r.Namespace)
}

// EstimateRuleTokens calculates approximate tokens for rule instructions using
// the code-calibrated tokenizer density (⌈bytes / 3⌉).
func EstimateRuleTokens(instructions string) int {
	return tokenizer.Estimate(strings.TrimSpace(instructions))
}

// ruleStatusBadge returns the status badge for a rule: [Always] for always-active
// rules, [Loaded] when the rule is active in the session, otherwise [Standby].
func ruleStatusBadge(rule api.Rule, loaded map[string]bool) string {
	if rule.Triggers.Always {
		return "[Always]"
	}

	if loaded[strings.ToLower(rule.Name)] {
		return "[Loaded]"
	}

	return "[Standby]"
}

// ruleTriggersSummary renders a compact summary of a rule's trigger conditions.
func ruleTriggersSummary(rule api.Rule) string {
	var parts []string
	if rule.Triggers.Always {
		parts = append(parts, "always")
	}

	if len(rule.Triggers.Globs) > 0 {
		parts = append(parts, "globs")
	}

	if len(rule.Triggers.Tools) > 0 {
		parts = append(parts, "tools")
	}

	if len(rule.Triggers.Keywords) > 0 {
		parts = append(parts, "keywords")
	}

	if len(parts) == 0 {
		return "—"
	}

	return strings.Join(parts, ", ")
}

// loadedRuleNamesFromSession collects the rules active in the current session:
// rules surfaced by TimelineKindRule transcript entries and rules loaded on
// demand via successful load_rule tool calls. Keys are lower-cased rule names.
func loadedRuleNamesFromSession(items []state.TranscriptItem, messages []state.Message) map[string]bool {
	loaded := make(map[string]bool)

	for _, item := range items {
		switch data := item.Data.(type) {
		case api.TimelineEntry:
			if data.Kind == api.TimelineKindRule && data.Rule != nil {
				loaded[strings.ToLower(data.Rule.Rule)] = true
			}
		case state.Message:
			addLoadRuleParts(loaded, data.Parts)
		}
	}

	for _, msg := range messages {
		addLoadRuleParts(loaded, msg.Parts)
	}

	return loaded
}

// addLoadRuleParts records rules loaded via successful load_rule tool calls.
func addLoadRuleParts(loaded map[string]bool, parts []state.MessagePart) {
	for _, part := range parts {
		if part.Type != state.PartTool || part.Tool == nil {
			continue
		}

		tool := *part.Tool
		if tool.Call == nil || tool.Call.Name != "load_rule" {
			continue
		}

		if tool.Response != nil && !tool.Response.IsError && len(tool.Response.StructuredContent) > 0 {
			var out api.LoadRuleOutput
			if err := json.Unmarshal(
				tool.Response.StructuredContent,
				&out,
			); err == nil &&
				strings.TrimSpace(out.Rule) != "" {
				loaded[strings.ToLower(strings.TrimSpace(out.Rule))] = true
				continue
			}
		}

		if tool.Status == state.ToolSucceeded && tool.Call.Args != nil {
			if rule, ok := tool.Call.Args["rule"].(string); ok && strings.TrimSpace(rule) != "" {
				loaded[strings.ToLower(strings.TrimSpace(rule))] = true
			}
		}
	}
}

type rulesListRoute struct{}

type ruleDetailRoute struct{ Name string }

func ruleOptions(records []api.Rule, loaded map[string]bool) []uicomponents.Option {
	options := make([]uicomponents.Option, 0, len(records))
	for _, rule := range records {
		desc := format.CompactSingleLine(rule.Description, 0)
		tokens := resourceTokens(rule.Tokens, rule.Instructions)
		status := ruleStatusBadge(rule, loaded)

		tone := uicomponents.ToneSuccess
		if status == "[Standby]" {
			tone = uicomponents.ToneMuted
		}
		badge := uicomponents.Badge.Props(uicomponents.BadgeProps{Label: status, Tone: tone})
		options = append(options, uicomponents.Option{
			Value: rule.Name, Label: rule.Name, Description: desc,
			Cells:     []string{rule.Name, status, "[" + RuleScope(rule) + "]", tokens, desc},
			CellNodes: []kx.Node{nil, badge, nil, nil, ResourceDescription.Props(desc)},
		})
	}

	return options
}
