package command

import (
	"errors"
	"fmt"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
)

var tipsArgCandidates = []autocomplete.Candidate{
	{
		Value:       "on",
		Label:       "on",
		Description: "Enable interactive CLI tips",
	},
	{
		Value:       "off",
		Label:       "off",
		Description: "Disable interactive CLI tips",
	},
}

func (r *Registry) registerTipsCommand() {
	r.Register(Command{
		Name:        "tips",
		Usage:       "/tips [on|off]",
		Description: "Show or toggle interactive CLI tips",
		Handler:     r.handleTips,
		Complete:    autocomplete.Static(tipsArgCandidates...),
	})
}

func (r *Registry) handleTips(args []string) error {
	if len(args) == 0 {
		if r.ctrl.App.Get().TipsEnabled {
			r.ctrl.AppendNotice("Tips are enabled. Use /tips off to hide them.")
		} else {
			r.ctrl.AppendNotice("Tips are disabled. Use /tips on to show them.")
		}

		return nil
	}

	if len(args) > 1 {
		return errors.New("usage: /tips [on|off]")
	}

	switch strings.ToLower(strings.TrimSpace(args[0])) {
	case "on":
		if err := state.SaveTipsEnabled(r.ctrl.App, true); err != nil {
			return err
		}

		r.ctrl.AppendNotice("Tips enabled. Saved to settings.json.")

		return nil
	case "off":
		if err := state.SaveTipsEnabled(r.ctrl.App, false); err != nil {
			return err
		}

		r.ctrl.AppendNotice("Tips disabled. Use /tips on to re-enable them.")

		return nil
	default:
		return fmt.Errorf("invalid argument %q: use /tips on or /tips off", args[0])
	}
}
