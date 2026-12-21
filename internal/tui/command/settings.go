package command

import (
	"errors"
	"runtime"

	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
	"github.com/masterkeysrd/tasksmith/internal/tui/views"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/queries"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
)

func (r *Registry) registerSettingsCommands() {
	r.Register(Command{
		Name:        "settings",
		Aliases:     []string{"config"},
		Usage:       "/settings",
		Description: "View and edit global and project settings.json preferences",
		Handler:     r.handleSettings,
	})
}

func (r *Registry) handleSettings(args []string) error {
	if len(args) > 0 {
		return errors.New("/settings does not accept arguments")
	}

	c := r.ctrl.Client()
	if c == nil {
		r.ctrl.AppendNotice("Client unavailable.")
		return nil
	}

	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: slotView(SettingsBrowser),
	}))

	return nil
}

// SettingsBrowser renders an interactive settings.json configuration editor inside <Slot />.
var SettingsBrowser = kx.FC("SettingsBrowser", func(props SlotProps) kx.Node {
	slotID := props.SlotID
	st := controller.Use()
	c := st.Client()
	errMsg, setErrMsg := kx.UseState("")
	saving, setSaving := kx.UseState(false)

	settingsQuery := queries.UseSettings()
	updateMutation := queries.UseUpdateSettings(func(resp api.SettingsResponse, err error) {
		setSaving(false)

		if err != nil {
			setErrMsg(err.Error())
			return
		}

		setErrMsg("")
		st.App.Update(kites.Bind((*state.AppState).SetTipsEnabled, resp.Effective.CLI.TipsEnabled()))
		st.App.Update(kites.Bind((*state.AppState).SetCopyOnSelect, resp.Effective.CLI.CopyOnSelectEnabled()))
		st.App.Update(kites.Bind((*state.AppState).SetBellMode, resp.Effective.CLI.BellMode()))
		components.ApplyIconMode(st.App, resp.Effective.CLI.IconsMode())

		shellPref := resp.Defaults.ShellDefault
		if resp.Effective.Shell != nil &&
			resp.Effective.Shell.Program != nil &&
			*resp.Effective.Shell.Program != "" {
			shellPref = *resp.Effective.Shell.Program
		}

		st.Workspace.Update(kites.Bind(
			(*state.WorkspaceState).SetShellFlavor,
			string(shell.InferFlavor(shellPref, runtime.GOOS)),
		))
	})

	kx.UseEffect(func() {
		if c == nil {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendNotice("Client unavailable.")

			return
		}

		if settingsQuery.IsLoading {
			return
		}

		if settingsQuery.IsError {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendError("Error", settingsQuery.Error.Error())

			return
		}

		st.App.Update(kites.Bind((*state.AppState).SetTipsEnabled, settingsQuery.Data.Effective.CLI.TipsEnabled()))
		st.App.Update(kites.Bind(
			(*state.AppState).SetCopyOnSelect,
			settingsQuery.Data.Effective.CLI.CopyOnSelectEnabled(),
		))
		st.App.Update(kites.Bind((*state.AppState).SetBellMode, settingsQuery.Data.Effective.CLI.BellMode()))
		components.ApplyIconMode(st.App, settingsQuery.Data.Effective.CLI.IconsMode())
	},
		st,
		c == nil,
		settingsQuery.IsLoading,
		settingsQuery.IsError,
		settingsQuery.Error,
		settingsQuery.Data.Effective.CLI.TipsEnabled(),
		settingsQuery.Data.Effective.CLI.CopyOnSelectEnabled(),
		settingsQuery.Data.Effective.CLI.BellMode(),
		settingsQuery.Data.Effective.CLI.IconsMode(),
	)

	if c == nil {
		return nil
	}

	if settingsQuery.IsLoading {
		return LoadingHint.Props("Loading settings...")
	}

	if settingsQuery.IsError {
		return nil
	}

	return components.SettingsConfigEditor.Props(components.SettingsConfigEditorProps{
		Response:     settingsQuery.Data,
		Saving:       saving(),
		ErrorMessage: errMsg(),
		OnPatch: func(req api.UpdateSettingsRequest) {
			setSaving(true)
			updateMutation.Mutate(req)
		},
		OnClearError: func() {
			setErrMsg("")
		},
		OnClose: func() {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendCommandOutput("/settings", "Exited /settings command")
		},
	})
})
