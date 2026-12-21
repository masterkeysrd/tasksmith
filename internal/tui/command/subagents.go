package command

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/flight"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/tui/views"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/queries"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func (r *Registry) registerSubagentCommands() {
	r.ctrl.SetSubagentOpener(func(subagentID string) {
		r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
			ID:   "subagent-viewer-" + subagentID,
			Kind: state.SlotKindPicker,
			Data: func(slotID string) kx.Node {
				return SubagentViewer.Props(SubagentViewerProps{
					SubagentID: subagentID,
					OnClose: func() {
						r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
					},
				})
			},
		}))
	})
	r.Register(Command{
		Name:        "subagents",
		Aliases:     []string{"subagent"},
		Usage:       "/subagents",
		Description: "List and inspect subagents",
		Handler:     r.handleSubagents,
	})
}

func (r *Registry) handleSubagents(_ []string) error {
	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: slotView(SubagentsBrowser),
	}))

	return nil
}

type SubagentViewerStyles struct {
	styles.Common
	Header style.Style
	Chat   style.Style
}

func NewSubagentViewerStyles(s *theme.Scheme) SubagentViewerStyles {
	common := styles.NewCommon(s)

	return SubagentViewerStyles{
		Common: common,
		Header: common.Row.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			MarginBottom(1),
		Chat: common.Column.
			MaxHeight(style.Cells(18)).
			OverflowY(style.OverflowAuto).
			ScrollbarY(true).
			Width(style.Pct(100)).
			MarginBottom(1),
	}
}

// SubagentViewerProps defines the properties for the live SubagentViewer component.
type SubagentViewerProps struct {
	SubagentID string
	OnClose    func()
}

type EmptySubagentsViewProps struct {
	SlotID          string
	Title           string
	EmptyMsg        string
	ToggleLabel     string
	HasAllSubagents bool
	OnToggle        func()
}

type SubagentsListProps struct {
	SlotID   string
	ShowAll  bool
	OnToggle func()
}

// SubagentsBrowser renders an interactive subagents list and inline live viewer inside <Slot />.
var SubagentsBrowser = kx.FC("SubagentsBrowser", func(props SlotProps) kx.Node {
	slotID := props.SlotID
	showAll, setShowAll := kx.UseState(false)

	return flight.Stack(flight.StackProps{
		InitialRoute: subagentsListRoute{},
		RenderRoute: func(route flight.Route) kx.Node {
			if detail, ok := route.(subagentDetailRoute); ok {
				return SubagentDetailView.Props(detail.ID)
			}

			return SubagentsList.Props(SubagentsListProps{
				SlotID: slotID, ShowAll: showAll(), OnToggle: func() { setShowAll(!showAll()) },
			})
		},
	})
})

var SubagentsList = kx.FC("SubagentsList", func(props SubagentsListProps) kx.Node {
	st := controller.Use()
	nav := flight.UseNavigation()
	allSubs := state.UseSubagents()

	var visibleSubs []api.Session
	if props.ShowAll {
		visibleSubs = allSubs
	} else {
		for _, s := range allSubs {
			if s.Status != "" && s.Status != api.StatusIdle {
				visibleSubs = append(visibleSubs, s)
			}
		}
	}

	toggleLabel := "Show all"
	if props.ShowAll {
		toggleLabel = "Hide idle"
	}

	title := "Subagents"
	if props.ShowAll {
		title = "Subagents (all)"
	}

	if len(visibleSubs) == 0 {
		emptyMsg := "  No subagents."
		if !props.ShowAll && len(allSubs) > 0 {
			emptyMsg = "  No running subagents."
		}

		return EmptySubagentsView.Props(EmptySubagentsViewProps{
			SlotID:          props.SlotID,
			Title:           title,
			EmptyMsg:        emptyMsg,
			ToggleLabel:     toggleLabel,
			HasAllSubagents: len(allSubs) > 0 || props.ShowAll,
			OnToggle:        props.OnToggle,
		})
	}

	mainSess := st.Session.Get().Session

	opts := make([]uicomponents.Option, len(visibleSubs))
	for i, s := range visibleSubs {
		timeStr := "--:--:--"
		if !s.CreatedAt.IsZero() {
			timeStr = s.CreatedAt.Local().Format("15:04:05")
		}

		agentName := cmp.Or(s.Config.Agent, "subagent")

		taskTitle := strings.TrimSpace(strings.ReplaceAll(s.Title, "\n", " "))
		if taskTitle == "" {
			taskTitle = s.ID
		}

		label := fmt.Sprintf("[%s] @%s · %s", timeStr, agentName, taskTitle)
		if s.WorkDir != "" && mainSess != nil && mainSess.WorkDir != "" && s.WorkDir != mainSess.WorkDir {
			label += " (worktree)"
		}

		var durStr string
		if s.CreatedAt.IsZero() {
			durStr = "-"
		} else if s.Status != api.StatusIdle {
			durStr = format.Duration(time.Since(s.CreatedAt))
		} else if !s.UpdatedAt.IsZero() {
			durStr = format.Duration(s.UpdatedAt.Sub(s.CreatedAt))
		} else {
			durStr = "-"
		}

		opts[i] = uicomponents.Option{
			Value: s.ID,
			Label: label,
			Cells: []string{label, formatSubagentStatus(s.Status), durStr},
			Icon:  components.SubagentModelBadge.Props(components.SubagentModelBadgeProps{Session: s}),
		}
	}

	var hasKillable bool

	for _, s := range visibleSubs {
		if s.Status != api.StatusIdle {
			hasKillable = true
			break
		}
	}

	bindings := []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "enter", Label: "Inspect"},
	}
	if hasKillable {
		bindings = append(bindings, uicomponents.KeyBinding{Key: "x", Label: "Kill"})
	}
	bindings = append(bindings,
		uicomponents.KeyBinding{Key: "a", Label: toggleLabel},
		uicomponents.KeyBinding{Key: "esc", Label: "Close"},
	)

	pickerProps := components.NewPicker(title, opts, func(opt uicomponents.Option) {
		nav.Push(subagentDetailRoute{ID: opt.Value})
	})
	pickerProps.Columns = []uicomponents.Column{
		{Width: 0},
		{Width: 20, Align: style.TextAlignLeft},
		{Width: 14, Align: style.TextAlignRight},
	}
	pickerProps.Filterable = false
	pickerProps.Bindings = bindings
	pickerProps.Keys = map[string]func(uicomponents.Option){
		"a": func(_ uicomponents.Option) {
			props.OnToggle()
		},
	}
	pickerProps.OnCancel = func() {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID))
		st.AppendCommandOutput("/subagents", "Exited /subagents command")
	}
	pickerProps.ConfirmActions = map[string]components.ConfirmAction{
		"x": {
			DisabledReason: func(opt uicomponents.Option) string {
				for _, s := range visibleSubs {
					if s.ID == opt.Value {
						if s.Status == api.StatusIdle {
							return "Subagent is already idle."
						}

						return ""
					}
				}

				return ""
			},
			Prompt: func(opt uicomponents.Option) string {
				for _, s := range visibleSubs {
					if s.ID == opt.Value {
						if s.Status == api.StatusIdle {
							return ""
						}

						return fmt.Sprintf("Kill subagent %s?", opt.Label)
					}
				}

				return ""
			},
			OnConfirm: func(opt uicomponents.Option) {
				_ = st.KillSubagent(opt.Value)
			},
		},
	}

	return components.Picker.Props(pickerProps)
})

var EmptySubagentsView = kx.FC("EmptySubagentsView", func(props EmptySubagentsViewProps) kx.Node {
	st := controller.Use()
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"a"}, Label: props.ToggleLabel, Disabled: !props.HasAllSubagents, OnPress: props.OnToggle},
		{
			Keys:    []string{"esc", "escape"},
			Label:   "Close",
			OnPress: func() { st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID)) },
		},
	}, true)

	return uicomponents.Panel.Props(uicomponents.PanelProps{
		Title:    props.Title,
		Notice:   props.EmptyMsg,
		Bindings: bindings,
	})
})

var SubagentDetailView = kx.FC("SubagentDetailView", func(id string) kx.Node {
	nav := flight.UseNavigation()
	return SubagentViewer.Props(SubagentViewerProps{SubagentID: id, OnClose: nav.Pop})
})

// SubagentViewer renders a live, non-static, navigable chat view of a subagent session.
var SubagentViewer = kx.FC("SubagentViewer", func(props SubagentViewerProps) kx.Node {
	st := controller.Use()
	sheet := styles.Use(NewSubagentViewerStyles)
	scheme := theme.UseTheme()
	fullscreen := uicomponents.UseFullscreen()
	winSize := ui.UseViewportSize()
	liveSub := state.UseSession(kites.Select(state.SessionState.SubagentByID, props.SubagentID))

	c := st.Client()

	query := queries.UseSubagentDetail(props.SubagentID)

	var sub *api.Session
	if liveSub.ID != "" {
		sub = &liveSub
	} else {
		sub = query.Data.Session
	}

	conv := kx.UseMemo(func() *controller.SubagentConversation {
		return st.NewSubagentConversation(props.SubagentID)
	}, st, props.SubagentID)

	rev, setRev := kx.UseState(0)
	bumpRev := func() {
		setRev.Update(func(n int) int { return n + 1 })
	}
	scroll := uicomponents.UseScroll(uicomponents.ScrollOptions{
		FollowTail: true,
		ExtraDeps:  []any{rev()},
	})

	ready := c != nil && !query.IsLoading && !query.IsFetching
	kx.UseAsyncEffect(func(ctx context.Context) {
		if !ready {
			return
		}

		snapshot := query.Data
		if loaded := snapshot.Session; loaded != nil {
			if snapshot.HasTimeline {
				conv.LoadTimelineSnapshot(loaded, snapshot.Entries, loaded.PendingQuestions)
			}

			if len(loaded.PendingPermissions) > 0 {
				conv.SeedPermissions(loaded.PendingPermissions)
			}
			conv.ReconcileStreamStatus(loaded)
			bumpRev()
		}

		for ev, err := range c.Watch(ctx, "", api.SessionStreamTopic(props.SubagentID)) {
			if err != nil || ctx.Err() != nil {
				break
			}
			conv.ApplyEvent(ev)
			bumpRev()
		}
	}, c, props.SubagentID, ready, query.Data)

	var perms []api.PermissionRequest
	var questions []api.QuestionRequest

	if sub != nil {
		perms = sub.PendingPermissions
		questions = sub.PendingQuestions
	}

	if len(perms) == 0 {
		perms = conv.PendingPermissions()
	}

	if len(questions) == 0 {
		questions = conv.PendingQuestions()
	}

	reviews := conv.PendingPlanReviews()
	if sub != nil && len(sub.PendingPlanReviews) > 0 {
		reviews = sub.PendingPlanReviews
	}
	planReviewActive := len(reviews) > 0 && len(perms) == 0 && len(questions) == 0
	hasPrompt := len(perms) > 0 || len(questions) > 0 || len(reviews) > 0

	pageLabel := "Page"
	if hasPrompt {
		pageLabel = "Scroll chat"
	}
	pageKeys := []string{"pgup", "ctrl+u", "b", "ctrl+b", "pgdown", "ctrl+d", "f", "ctrl+f"}
	trail.UseInput(func(input string, k event.KeyEvent) {
		if !hasPrompt || k.MatchString(pageKeys...) {
			scroll.HandleKey(input, k)
		}
	}, trail.InputOptions{IsActive: !planReviewActive})

	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Hint: "↑/↓ or j/k", Label: "Scroll", Disabled: hasPrompt},
		{Keys: pageKeys, Hint: "pgup/pgdn", Label: pageLabel},
		{Hint: "g/G", Label: "Top/Bottom", Disabled: hasPrompt},
		{
			Keys: []string{"x"}, Label: "Kill subagent",
			Disabled: hasPrompt || sub == nil || sub.Status == api.StatusIdle,
			OnPress:  func() { _ = st.KillSubagent(props.SubagentID) },
		},
		{Keys: []string{"esc", "escape"}, Label: "Return", OnPress: props.OnClose},
	}, !planReviewActive)

	agentName := "subagent"
	title := props.SubagentID
	status := api.StatusExecuting
	isWorktree := false

	if sub != nil {
		if sub.Config.Agent != "" {
			agentName = sub.Config.Agent
		}

		if strings.TrimSpace(sub.Title) != "" {
			title = strings.TrimSpace(strings.ReplaceAll(sub.Title, "\n", " "))
		}

		if sub.Status != "" {
			status = sub.Status
		}

		if sub.WorkDir != "" {
			mainSess := st.Session.Get().Session
			if mainSess != nil && mainSess.WorkDir != "" && sub.WorkDir != mainSess.WorkDir {
				isWorktree = true
			}
		}
	}
	agentColor := components.SubagentColor(scheme, agentName)

	headerChildren := []kx.Node{
		ui.Span.Style(sheet.Title.Foreground(agentColor), kx.Text("@"+agentName)),
	}

	if sub != nil {
		badge := components.SubagentModelBadge.Props(components.SubagentModelBadgeProps{Session: *sub})
		headerChildren = append(headerChildren, badge)
	}

	headerChildren = append(
		headerChildren,
		ui.Span.Style(sheet.Title, kx.Text(" · "+title+" ("+formatSubagentStatus(status)+")")),
	)
	if isWorktree {
		headerChildren = append(headerChildren, ui.Span.Style(sheet.Secondary, kx.Text(" · worktree")))
	}

	if !scroll.AutoScroll && scroll.Pos > 0 {
		headerChildren = append(headerChildren, ui.Span.Style(sheet.Secondary, kx.Text(" [scrolled up]")))
	}

	headerNode := ui.Box.Style(sheet.Header, headerChildren...)

	chatChildren := make([]kx.Node, 0)
	for _, msg := range conv.Messages() {
		chatChildren = append(chatChildren, components.Message.Props(components.MessageProps{Message: msg}))
	}

	if conv.IsStreaming() && status != api.StatusIdle && status != api.StatusWaitingPermission &&
		status != api.StatusWaitingQuestion &&
		status != api.StatusWaitingPlanReview {
		startedAt, input, output := conv.TurnStats()
		todos := conv.Todos()
		activeText := ""

		for _, it := range todos {
			if it.Status == "in_progress" {
				activeText = it.Content
				break
			}
		}
		spinnerProps := components.SpinnerProps{
			Status:     conv.SessionStatus(),
			ActiveText: activeText,
			StartedAt:  startedAt,
			Input:      input,
			Output:     output,
		}
		chatChildren = append(chatChildren, components.Spinner.Props(spinnerProps))
	}

	chatMaxHeight := uicomponents.InspectorMaxHeight(int(winSize.Height), fullscreen, 18, 18)
	chatBox := ui.Box(ui.BoxProps{
		Ref:   scroll.Ref,
		Style: sheet.Chat.MaxHeight(style.Cells(chatMaxHeight)),
	}, chatChildren...)

	var promptNode kx.Node
	if len(perms) > 0 {
		promptNode = components.PermissionPrompt.Props(components.PermissionPromptProps{
			Request: perms[0],
			OnDecision: func(req api.PermissionRequest, dec api.PermissionDecision) {
				conv.RemovePermission(req.ID)
				st.DecideSubagentPermission(props.SubagentID, req, dec)
			},
		})
	} else if len(questions) > 0 {
		promptNode = components.QuestionPrompt.Props(components.QuestionPromptProps{
			Request: questions[0],
			OnSubmit: func(req api.QuestionRequest, resp api.QuestionResponse, done func(error)) {
				conv.RemoveQuestion(req.ID)
				st.SubmitSubagentQuestion(props.SubagentID, req, resp, done)
			},
		})
	} else if len(reviews) > 0 {
		promptNode = components.PlanReviewPrompt.Props(components.PlanReviewPromptProps{
			Request: reviews[0],
			OnSubmit: func(req api.PlanReviewRequest, dec api.PlanReviewDecision, done func(error)) {
				st.SubmitSubagentPlanReview(props.SubagentID, req, dec, func(err error) {
					if err == nil {
						conv.RemovePlanReview(req.ID)

						if c != nil {
							query.Refetch()
						}
						bumpRev()
					}
					done(err)
				})
			},
		})
	}

	return uicomponents.Panel.Props(uicomponents.PanelProps{
		Header: headerNode, Bindings: bindings,
	}, chatBox, promptNode)
})

func formatSubagentStatus(s api.SessionStatus) string {
	switch s {
	case api.StatusWaitingPermission:
		return "Waiting Permission"
	case api.StatusWaitingQuestion:
		return "Waiting Answer"
	case api.StatusWaitingPlanReview:
		return "Waiting Plan Review"
	default:
		return strings.ReplaceAll(string(s), "_", " ")
	}
}

type subagentsListRoute struct{}

type subagentDetailRoute struct{ ID string }
