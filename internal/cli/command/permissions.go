package command

import (
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
)

func (r *Registry) registerPermissionCommands() {
	r.Register(Command{
		Name:        "permissions",
		Aliases:     []string{"perm", "perms"},
		Usage:       "/permissions",
		Description: "View and edit project and global permission rules",
		Handler:     r.handlePermissions,
	})
}

func (r *Registry) handlePermissions(_ []string) error {
	c := r.store.Client()
	if c == nil {
		r.store.AppendNotice("Client unavailable.")
		return nil
	}

	r.store.EnqueueSlot(state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: PermissionBrowser,
	})

	return nil
}

// PermissionBrowser renders an interactive permission configuration editor inside <Slot />.
func PermissionBrowser(slotID string) kitex.Node {
	return permissionBrowserFC.Props(slotID)
}

var permissionBrowserFC = kitex.FC("PermissionBrowser", func(slotID string) kitex.Node {
	st := store.Use()
	c := st.Client()
	errMsg, setErrMsg := kitex.UseState("")

	permsQuery := queries.UsePermissions()
	done := func(err error) {
		if err != nil {
			setErrMsg(err.Error())
			return
		}
		setErrMsg("")
	}
	addMutation := queries.UseAddPermissionRule(done)
	removeMutation := queries.UseRemovePermissionRule(done)
	editMutation := queries.UseEditPermissionRule(done)

	kitex.UseEffect(func() {
		if c == nil {
			st.RemoveSlot(slotID)
			st.AppendNotice("Client unavailable.")

			return
		}

		if permsQuery.IsLoading {
			return
		}

		if permsQuery.IsError {
			st.RemoveSlot(slotID)
			st.AppendError("Error", permsQuery.Error.Error())
		}
	}, st, c == nil, permsQuery.IsLoading, permsQuery.IsError, permsQuery.Error)

	if c == nil {
		return nil
	}

	if permsQuery.IsLoading {
		return loadingHint.Props("Loading permissions...")
	}

	if permsQuery.IsError {
		return nil
	}

	return components.PermissionConfigEditor(components.PermissionConfigEditorProps{
		Permissions:  permsQuery.Data,
		ErrorMessage: errMsg(),
		OnAddRule: func(scope api.PermissionScope, effect api.PermissionEffect, rule string) {
			addMutation.Mutate(api.PermissionRuleRequest{
				Scope:  scope,
				Effect: effect,
				Rule:   rule,
			})
		},
		OnEditRule: func(scope api.PermissionScope, effect api.PermissionEffect, oldRule, newRule string) {
			editMutation.Mutate(queries.EditPermissionRule{
				Scope:   scope,
				Effect:  effect,
				OldRule: oldRule,
				NewRule: newRule,
			})
		},
		OnRemoveRule: func(scope api.PermissionScope, effect api.PermissionEffect, rule string) {
			removeMutation.Mutate(api.PermissionRuleRequest{
				Scope:  scope,
				Effect: effect,
				Rule:   rule,
			})
		},
		OnClearError: func() {
			setErrMsg("")
		},
		OnClose: func() {
			st.RemoveSlot(slotID)
			st.AppendCommandOutput("/permissions", "Exited /permissions command")
		},
	})
})
