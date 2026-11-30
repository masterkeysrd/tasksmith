package command

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func (r *Registry) registerContextCommand() {
	r.Register(Command{
		Name:        "context",
		Usage:       "/context",
		Description: "Show context window token usage by category",
		Handler:     r.handleContext,
	})
}

func (r *Registry) handleContext(_ []string) error {
	ctx := r.ctrl.Session.Get().Context
	sess := r.ctrl.Session.Get()

	modelName := sess.ModelLabel
	if modelName == "" {
		modelName = "default"
	}

	if sess.Thinking != "" {
		modelName = fmt.Sprintf("%s (%s)", modelName, sess.Thinking)
	}

	cfgModel := strings.TrimSpace(sess.Config.Model)
	if cfgModel != "" && cfgModel != sess.ModelLabel {
		modelName = fmt.Sprintf("%s · %s", modelName, cfgModel)
	}

	r.ctrl.AppendContextUsage(state.ContextUsageData{
		ModelName: modelName,
		Context:   ctx,
	})

	return nil
}
