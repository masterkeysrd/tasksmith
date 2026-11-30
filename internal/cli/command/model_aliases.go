package command

import (
	"context"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
)

type modelAliasEditorSlotProps struct {
	// ProviderName is the WARP provider name and ModelID the raw manifest
	// model id; the slot resolves the owning manifest itself so /model (which
	// only knows the qualified "provider/model" id) and /providers share it.
	ProviderName string
	ModelID      string
	ModelName    string
	// OnDone reports the save outcome (or a load/save failure via err) so the
	// parent refreshes its listing and surfaces the message.
	onDone   func(message string, err error)
	onCancel func()
}

// modelAliasEditorSlot is the data-fetching wrapper around the shared
// components.ModelAliasEditor card. It resolves the owning provider manifest,
// loads the workspace-wide alias report, and performs the atomic-move save, so
// /model and /providers drive one editor and one daemon endpoint.
var modelAliasEditorSlot = kitex.FC("ModelAliasEditorSlot", func(props modelAliasEditorSlotProps) kitex.Node {
	st := store.Use()
	c := st.Client()
	aliases := queries.UseModelAliases()
	saveMutation := queries.UseAssignModelAliases(func(req api.AssignModelAliasesRequest, err error) {
		if props.onDone == nil {
			return
		}

		if err != nil {
			props.onDone("", err)
			return
		}
		props.onDone(aliasSaveMessage(req), nil)
	})

	errorMessage := ""

	switch {
	case c == nil:
		errorMessage = "Client unavailable."
	case saveMutation.Error != nil:
		errorMessage = saveMutation.Error.Error()
	case aliases.Error != nil:
		errorMessage = aliases.Error.Error()
	}

	provider := providerByName(aliases.Data.Providers, props.ProviderName)

	return components.ModelAliasEditor(components.ModelAliasEditorProps{
		Provider:     props.ProviderName,
		ModelID:      props.ModelID,
		ModelName:    firstNonEmpty(props.ModelName, props.ModelID),
		ManifestPath: provider.Path,
		Scope:        providerScopeName(provider),
		DefaultModel: provider.DefaultModel,
		Assignments:  aliases.Data.Aliases,
		Loading:      c != nil && aliases.IsLoading,
		Saving:       saveMutation.IsPending,
		ErrorMessage: errorMessage,
		OnSave: func(req api.AssignModelAliasesRequest) {
			if c != nil && !saveMutation.IsPending {
				saveMutation.Mutate(req)
			}
		},
		OnCancel: func() {
			if props.onCancel != nil {
				props.onCancel()
			}
		},
	})
})

func aliasSaveMessage(req api.AssignModelAliasesRequest) string {
	var moved []string
	for _, alias := range req.Aliases {
		moved = append(moved, "@"+alias)
	}

	if req.DefaultHere {
		moved = append(moved, "@default")
	}

	message := firstNonEmpty(strings.Join(moved, ", "), "no aliases")

	return "Saved aliases on " + req.Provider + "/" + req.Model + ": " + message
}

// refreshProviderWorkspaceContext re-pulls the workspace warnings and the
// session model preview after a provider or alias mutation, so duplicate-alias
// diagnostics and the model badge reflect the patched manifests. With no
// session yet it refreshes the draft preview instead of skipping it. Callers
// run it off the render thread (inside a background callback).
func refreshProviderWorkspaceContext(st *store.Store, ctx context.Context) {
	c := st.Client()
	if c == nil {
		return
	}

	if ws, err := c.GetWorkspace(ctx); err == nil {
		st.SetWorkspaceWarnings(ws.Warnings, ws.SandboxWarnings...)
	}

	if state := st.GetSession(); state.Session != nil {
		if updated, err := c.GetSession(ctx, state.Session.ID); err == nil && updated != nil {
			st.SetSession(updated)
		}

		return
	}
	st.RefreshDraftModelPreview(ctx)
}
