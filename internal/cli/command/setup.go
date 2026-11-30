package command

import (
	"context"
	"time"
)

func (r *Registry) registerSetupCommands() {
	r.Register(Command{
		Name:        "setup",
		Usage:       "/setup",
		Description: "Configure workspace trust, providers, permissions, and tools",
		Handler:     r.handleSetup,
	})
}

func (r *Registry) handleSetup(args []string) error {
	c := r.store.Client()
	if c == nil {
		r.store.AppendError("Error", "Client unavailable.")
		return nil
	}

	wsDir := r.store.GetApp().Workspace
	if wsDir == "" {
		wsDir = c.CWD()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	status, err := c.GetWorkspaceStatus(ctx)
	if err != nil {
		r.store.AppendError("Error", "Failed to retrieve workspace status: "+err.Error())
		return nil
	}

	r.store.StartOnboarding(wsDir, *status, true)

	return nil
}
