package command

import (
	"strings"
)

func (r *Registry) registerCompactCommand() {
	r.Register(Command{
		Name:        "compact",
		Usage:       "/compact [focus]",
		Description: "Compact conversation history to free context",
		Handler:     r.handleCompact,
	})
}

func (r *Registry) handleCompact(args []string) error {
	focus := strings.TrimSpace(strings.Join(args, " "))
	r.store.SendCompact(focus)

	return nil
}
