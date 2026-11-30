package command

import (
	"fmt"
	"strings"

	"github.com/dustin/go-humanize"
	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
)

func (r *Registry) registerSessionCommands() {
	r.Register(Command{
		Name:        "new",
		Usage:       "/new [model]",
		Description: "Create and switch to a new session",
		Handler: func(args []string) error {
			r.ctrl.NewDraftSession(strings.TrimSpace(strings.Join(args, " ")))
			return nil
		},
	})
	r.Register(Command{
		Name:        "clear",
		Usage:       "/clear",
		Description: "Create and switch to a new session",
		Handler: func(_ []string) error {
			r.ctrl.NewDraftSession("")
			return nil
		},
	})
	r.Register(Command{
		Name:        "fork",
		Usage:       "/fork [title]",
		Description: "Fork the current session into a new branch and switch to it",
		Handler: func(args []string) error {
			r.ctrl.ForkSession("", strings.TrimSpace(strings.Join(args, " ")))
			return nil
		},
	})
	r.Register(Command{
		Name:        "sessions",
		Aliases:     []string{"session", "ls"},
		Usage:       "/sessions [session_id]",
		Description: "Browse, switch, or manage workspace sessions",
		Handler:     r.handleSessions,
	})
}

func (r *Registry) handleSessions(args []string) error {
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		r.ctrl.SwitchSession(strings.TrimSpace(args[0]))
		return nil
	}

	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: SessionBrowser,
	}))

	return nil
}

// SessionBrowser renders an interactive session browser with rename (f2), fork (f3), and delete (f4).
func SessionBrowser(slotID string) kitex.Node {
	return sessionBrowserFC.Props(slotID)
}

var sessionBrowserFC = kitex.FC("SessionBrowser", func(slotID string) kitex.Node {
	st := controller.Use()
	c := st.Client()

	result := queries.UseSessions()
	renameMutation := queries.UseRenameSession()
	deleteMutation := queries.UseDeleteSession()

	kitex.UseEffect(func() {
		if c == nil {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendNotice("Client unavailable.")

			return
		}

		if result.IsLoading {
			return
		}

		if result.IsError {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendError("Error", result.Error.Error())
		} else if len(result.Data) == 0 {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendCommandOutput("/sessions", "No sessions found.")
		}
	}, st, c == nil, result.IsLoading, result.IsError, result.Error, len(result.Data))

	if c == nil {
		return nil
	}

	if result.IsLoading {
		return loadingHint.Props("Loading sessions...")
	}

	if result.IsError || len(result.Data) == 0 {
		return nil
	}

	active := st.Session.Get().Session

	activeID := ""
	if active != nil {
		activeID = active.ID
	}

	opts := make([]uicomponents.Option, len(result.Data))
	for i, s := range result.Data {
		title := strings.TrimSpace(s.Title)
		if title == "" {
			title = "Untitled"
		}

		model := strings.TrimSpace(s.Config.Model)
		if model == "" {
			model = "-"
		}
		relTime := humanize.Time(s.UpdatedAt)
		opts[i] = uicomponents.Option{
			Value:   s.ID,
			Label:   title,
			Cells:   []string{title, model, relTime},
			Current: activeID != "" && s.ID == activeID,
		}
	}

	pickerProps := components.NewPicker("Sessions", opts, func(opt uicomponents.Option) {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
		st.SwitchSession(opt.Value)
	})
	pickerProps.Columns = []uicomponents.Column{
		{Width: 0},
		{Width: 24, Align: style.TextAlignLeft},
		{Width: 26, Align: style.TextAlignRight},
	}
	pickerProps.Filterable = true
	pickerProps.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "enter", Label: "Switch"},
		{Key: "f2", Label: "Rename"},
		{Key: "f3", Label: "Fork"},
		{Key: "f4", Label: "Delete"},
		{Key: "esc", Label: "Cancel"},
	}
	pickerProps.Keys = map[string]func(uicomponents.Option){
		"f3": func(opt uicomponents.Option) {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.ForkSession(opt.Value, "")
		},
	}
	pickerProps.OnCancel = func() {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
		st.AppendCommandOutput("/sessions", "Exited /sessions command")
	}
	pickerProps.InputActions = map[string]components.InputAction{
		"f2": {
			Prompt: "Rename session:",
			InitialValue: func(opt uicomponents.Option) string {
				return opt.Label
			},
			OnSubmit: func(opt uicomponents.Option, val string) {
				renameMutation.Mutate(queries.RenameSession{ID: opt.Value, Title: val})
			},
		},
	}
	pickerProps.ConfirmActions = map[string]components.ConfirmAction{
		"f4": {
			Prompt: func(opt uicomponents.Option) string {
				return fmt.Sprintf("Delete session %q?", opt.Label)
			},
			OnConfirm: func(opt uicomponents.Option) {
				deleteMutation.Mutate(opt.Value)
			},
		},
	}

	return components.Picker(pickerProps)
})
