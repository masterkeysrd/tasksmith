package command

import (
	"context"
	"strings"

	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
)

type ModelAliasEditorSlotProps struct {
	// ProviderName is the WARP provider name and ModelID the raw manifest
	// model id; the slot resolves the owning manifest itself so /model (which
	// only knows the qualified "provider/model" id) and /providers share it.
	ProviderName string
	ModelID      string
	ModelName    string
	// OnDone reports the save outcome (or a load/save failure via err) so the
	// parent refreshes its listing and surfaces the message.
	OnDone   func(message string, err error)
	OnCancel func()
}

// ModelAliasEditorSlot is the data-fetching wrapper around the shared
// components.ModelAliasEditor card. It resolves the owning provider manifest,
// loads the workspace-wide alias report, and performs the atomic-move save, so
// /model and /providers drive one editor and one daemon endpoint.
var ModelAliasEditorSlot = kx.FC("ModelAliasEditorSlot", func(props ModelAliasEditorSlotProps) kx.Node {
	st := controller.Use()
	c := st.Client()
	aliases := queries.UseModelAliases()
	saveMutation := queries.UseAssignModelAliases(func(req api.AssignModelAliasesRequest, err error) {
		if props.OnDone == nil {
			return
		}

		if err != nil {
			props.OnDone("", err)
			return
		}
		props.OnDone(aliasSaveMessage(req), nil)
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

	return components.ModelAliasEditor.Props(components.ModelAliasEditorProps{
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
			if props.OnCancel != nil {
				props.OnCancel()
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
func refreshProviderWorkspaceContext(st *controller.Controller, ctx context.Context) {
	queries.RefreshProviderWorkspaceContext(st, ctx)
}
