package command

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/flight"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/trail"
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

func (r *Registry) registerTaskCommands() {
	r.Register(Command{
		Name:        "tasks",
		Usage:       "/tasks",
		Description: "List and manage background tasks",
		Handler:     r.handleTasks,
	})
}

func (r *Registry) handleTasks(_ []string) error {
	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: slotView(TasksBrowser),
	}))

	return nil
}

type TaskOutputViewerStyles struct {
	Command style.Style
	Output  style.Style
}

func NewTaskOutputViewerStyles(s *theme.Scheme) TaskOutputViewerStyles {
	command := styles.NewCommon(s).Secondary.MarginBottom(1)
	return TaskOutputViewerStyles{Command: command, Output: command.WhiteSpace(style.WhiteSpacePre)}
}

type TaskOutputViewerProps struct {
	Task    api.Task
	OnClose func()
}

type TasksListProps struct {
	SlotID  string
	ShowAll bool
	Toggle  func()
}

// TasksBrowser renders an interactive tasks list and inline output viewer inside <Slot />.
var TasksBrowser = kx.FC("TasksBrowser", func(props SlotProps) kx.Node {
	slotID := props.SlotID
	showAll, setShowAll := kx.UseState(false)

	return flight.Stack(flight.StackProps{
		InitialRoute: tasksListRoute{},
		RenderRoute: func(route flight.Route) kx.Node {
			if output, ok := route.(taskOutputRoute); ok {
				return TaskDetail.Props(output.ID)
			}

			return TasksList.Props(TasksListProps{
				SlotID: slotID, ShowAll: showAll(), Toggle: func() { setShowAll(!showAll()) },
			})
		},
	})
})

var TasksList = kx.FC("TasksList", func(props TasksListProps) kx.Node {
	st := controller.Use()
	nav := flight.UseNavigation()
	tasks := state.UseTasks()

	title, toggleLabel := "Background Tasks", "Show all"
	if props.ShowAll {
		title, toggleLabel = "Background Tasks (all)", "Hide completed"
	}
	var opts []uicomponents.Option
	statuses := make(map[string]api.TaskStatus, len(tasks))
	hasKillable := false

	for _, task := range tasks {
		active := taskCanKill(task.Status)
		if props.ShowAll || active {
			opts = append(opts, taskOption(task))
			statuses[task.ID] = task.Status
			hasKillable = hasKillable || active
		}
	}
	closeList := func() { st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID)) }

	emptyBindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"a"}, Label: toggleLabel, Disabled: len(tasks) == 0 && !props.ShowAll, OnPress: props.Toggle},
		{Keys: []string{"esc", "escape"}, Label: "Close", OnPress: closeList},
	}, len(opts) == 0)
	if len(opts) == 0 {
		msg := "  No background tasks."
		if len(tasks) > 0 {
			msg = "  No running background tasks."
		}

		return uicomponents.Panel.Props(uicomponents.PanelProps{Title: title, Notice: msg, Bindings: emptyBindings})
	}

	picker := components.NewPicker(title, opts, func(opt uicomponents.Option) {
		nav.Push(taskOutputRoute{ID: opt.Value})
	})
	picker.Filterable = false
	picker.Columns = []uicomponents.Column{{}, {Width: 14}, {Width: 14, Align: style.TextAlignRight}}

	picker.Bindings = []uicomponents.KeyBinding{{Key: "↑/↓", Label: "Select"}, {Key: "enter", Label: "View output"}}
	if hasKillable {
		picker.Bindings = append(picker.Bindings, uicomponents.KeyBinding{Key: "x", Label: "Kill"})
	}
	picker.Bindings = append(picker.Bindings,
		uicomponents.KeyBinding{Key: "a", Label: toggleLabel}, uicomponents.KeyBinding{Key: "esc", Label: "Close"},
	)
	picker.Keys = map[string]func(uicomponents.Option){"a": func(uicomponents.Option) { props.Toggle() }}
	picker.OnCancel = func() {
		closeList()
		st.AppendCommandOutput("/tasks", "Exited /tasks command")
	}
	picker.ConfirmActions = map[string]components.ConfirmAction{
		"x": {
			DisabledReason: func(opt uicomponents.Option) string {
				if status := statuses[opt.Value]; !taskCanKill(status) {
					return fmt.Sprintf("Task is already %s.", status)
				}

				return ""
			},
			Prompt: func(opt uicomponents.Option) string { return "Kill background task " + opt.Label + "?" },
			OnConfirm: func(opt uicomponents.Option) {
				if taskCanKill(statuses[opt.Value]) {
					_ = st.KillTask(opt.Value)
				}
			},
		},
	}

	return components.Picker.Props(picker)
})

var TaskDetail = kx.FC("TaskDetail", func(id string) kx.Node {
	nav := flight.UseNavigation()

	tasks := state.UseTasks()
	for _, task := range tasks {
		if task.ID == id {
			return TaskOutputViewer.Props(TaskOutputViewerProps{Task: task, OnClose: nav.Pop})
		}
	}

	return MissingTask.Props(nav.Pop)
})

var TaskOutputViewer = kx.FC("TaskOutputViewer", func(props TaskOutputViewerProps) kx.Node {
	st := controller.Use()
	t := props.Task
	sheet := styles.Use(NewTaskOutputViewerStyles)
	notice, setNotice := kx.UseState("")
	stream := queries.UseTaskOutput(t.ID)

	killLabel := "Kill task"
	if !taskCanKill(t.Status) {
		killLabel = ""
	}
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"esc", "escape"}, Label: "Return to tasks", OnPress: props.OnClose},
		{Keys: []string{"x"}, Label: killLabel, OnPress: func() {
			if taskCanKill(t.Status) {
				setNotice("")
				_ = st.KillTask(t.ID)
			} else {
				setNotice(fmt.Sprintf("Task is already %s.", t.Status))
			}
		}},
	}, true)
	trail.UseInput(func(_ string, k event.KeyEvent) {
		if !k.MatchString("x") {
			setNotice("")
		}
	}, trail.InputOptions{IsActive: notice() != ""})

	text := stream.Data
	if text == "" {
		text = "(no output)"
		if stream.IsLoading || stream.IsFetching {
			text = "Waiting for output..."
		}
	}
	title := cmp.Or(taskLine(t.Title), "Task "+t.ID)
	cmd := taskLine(t.Command)

	return uicomponents.Panel.Props(uicomponents.PanelProps{
		Title: fmt.Sprintf("%s (%s):", title, t.Status), Notice: notice(), Bindings: bindings,
	},
		kx.If(cmd != "", func() kx.Node {
			return term.Span.Style(sheet.Command, kx.Text("$ "+cmd))
		}),
		term.Span.Style(sheet.Output, kx.Text(text)),
	)
})

var MissingTask = kx.FC("MissingTask", func(back func()) kx.Node {
	kx.UseEffect(back)
	return term.Box(term.BoxProps{})
})

type tasksListRoute struct{}

type taskOutputRoute struct{ ID string }

func taskLine(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
}

func taskCanKill(status api.TaskStatus) bool {
	return status == api.TaskStatusRunning || status == api.TaskStatusPending
}

func taskOption(t api.Task) uicomponents.Option {
	started := "--:--:--"
	if !t.StartedAt.IsZero() {
		started = t.StartedAt.Local().Format("15:04:05")
	}
	title, cmd := taskLine(t.Title), taskLine(t.Command)

	label := fmt.Sprintf("[%s] %s", started, cmp.Or(title, cmd, t.ID))
	if title != "" && cmd != "" && title != cmd {
		label += " (" + cmd + ")"
	}
	tone := uicomponents.ToneMuted

	switch t.Status {
	case api.TaskStatusCompleted:
		tone = uicomponents.ToneSuccess
	case api.TaskStatusFailed:
		tone = uicomponents.ToneError
	case api.TaskStatusPending:
		tone = uicomponents.ToneWarning
	case api.TaskStatusRunning:
		tone = uicomponents.ToneAccent
	}

	return uicomponents.Option{
		Value: t.ID,
		Label: label,
		Cells: []string{label, string(t.Status), format.DurationMilis(t.DurationMs)},
		CellNodes: []kx.Node{
			nil,
			uicomponents.Badge.Props(uicomponents.BadgeProps{
				Label: string(t.Status),
				Tone:  tone,
			}),
		},
	}
}
