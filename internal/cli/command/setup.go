package command

import (
	"context"
	"time"
)

func (r *Registry) registerSetupCommands() {
	r.Register(Command{
		Name:        "setup",
		Usage:       "/setup",
		Description: "Configure workspace trust, providers, permissions, tools, and attribution",
		Handler:     r.handleSetup,
	})
}

func (r *Registry) handleSetup(args []string) error {
	c := r.ctrl.Client()
	if c == nil {
		r.ctrl.AppendError("Error", "Client unavailable.")
		return nil
	}

	wsDir := r.ctrl.App.Get().Workspace
	if wsDir == "" {
		wsDir = c.CWD()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	status, err := c.GetWorkspaceStatus(ctx)
	if err != nil {
		r.ctrl.AppendError("Error", "Failed to retrieve workspace status: "+err.Error())
		return nil
	}

	r.ctrl.StartOnboarding(wsDir, *status, true)

	return nil
}
