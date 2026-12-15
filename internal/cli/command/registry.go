package command

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/cli/controller"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
)

// Handler executes a slash command with supplied arguments.
type Handler func(args []string) error

// ErrUnknownCommand reports a slash command no local handler owns. Callers
// forward such a line to the daemon, which resolves workspace commands, skills,
// and MCP prompts, so the TUI, exec, and ACP share one workflow surface.
var ErrUnknownCommand = errors.New("unknown command")

// Command defines a REPL slash command and its metadata.
type Command struct {
	Name        string
	Aliases     []string
	Usage       string
	Description string
	Handler     Handler
	Complete    autocomplete.Completer
	// CompletePriority wins over other sources matching the same input.
	CompletePriority int
	// CompleteGreedy lets the argument query span whitespace.
	CompleteGreedy bool
	// CompleteMatch selects how Complete's candidates are filtered.
	CompleteMatch autocomplete.MatchMode
	skill         bool
}

// Registry maintains the collection of REPL slash commands.
type Registry struct {
	ctrl     *controller.Controller
	commands []Command
	byName   map[string]int
}

// NewRegistry constructs a Registry pre-populated with all built-in REPL commands.
func NewRegistry(ctrl *controller.Controller) *Registry {
	if ctrl == nil {
		panic("command.NewRegistry requires a non-nil *controller.Controller")
	}

	r := &Registry{
		ctrl:   ctrl,
		byName: make(map[string]int),
	}
	r.registerBuiltins()

	return r
}

// Register adds or replaces a Command in the registry and indexes its name and aliases.
func (r *Registry) Register(cmd Command) {
	cmd.Name = normalizeCommandKey(cmd.Name)
	if cmd.Name == "" {
		return
	}

	if cmd.Usage == "" {
		cmd.Usage = "/" + cmd.Name
	}

	idx, exists := r.byName[cmd.Name]
	if !exists {
		idx = len(r.commands)
		r.commands = append(r.commands, cmd)
	} else {
		r.commands[idx] = cmd
	}

	r.byName[cmd.Name] = idx
	for _, alias := range cmd.Aliases {
		key := normalizeCommandKey(alias)
		if key != "" {
			r.byName[key] = idx
		}
	}
}

// RegisterWorkspace registers workspace commands and skills as interactive slash commands.
func (r *Registry) RegisterWorkspace(commands []api.Command, skills []api.Skill) {
	for _, cmd := range commands {
		r.RegisterCommandResource(cmd)
	}

	for _, sk := range skills {
		r.RegisterSkillResource(sk)
	}
}

// RegisterCommandResource registers a workspace Command manifest as a REPL slash command.
func (r *Registry) RegisterCommandResource(cmd api.Command) {
	usage := "/" + cmd.Name
	if cmd.ArgumentHint != "" {
		hint := strings.TrimSpace(cmd.ArgumentHint)
		if strings.HasPrefix(hint, "/") {
			usage = hint
		} else {
			usage = "/" + cmd.Name + " " + hint
		}
	} else if len(cmd.Arguments) > 0 {
		usage = formatUsageFromArguments("/"+cmd.Name, cmd.Arguments)
	}

	if _, exists := r.Lookup(cmd.Name); exists {
		return
	}
	r.Register(Command{
		Name:        cmd.Name,
		Usage:       usage,
		Description: cmd.Description,
		Complete:    argumentCompleter(cmd.Arguments),
	})
}

// RegisterSkillResource registers a workspace Skill manifest as a REPL slash command.
func (r *Registry) RegisterSkillResource(sk api.Skill) {
	if _, exists := r.Lookup(sk.Name); exists {
		return
	}

	usage := "/" + sk.Name
	if sk.ArgumentHint != "" {
		hint := strings.TrimSpace(sk.ArgumentHint)
		if strings.HasPrefix(hint, "/") {
			usage = hint
		} else {
			usage = "/" + sk.Name + " " + hint
		}
	} else if len(sk.Arguments) > 0 {
		usage = formatUsageFromArguments("/"+sk.Name, sk.Arguments)
	}

	r.Register(Command{
		Name:        sk.Name,
		Usage:       usage,
		Description: sk.Description,
		skill:       true,
		Complete:    argumentCompleter(sk.Arguments),
	})
}

func formatUsageFromArguments(prefix string, args []api.Argument) string {
	parts := []string{prefix}

	for _, a := range args {
		switch {
		case a.Required && a.Default == "":
			parts = append(parts, "<"+a.Name+">")
		case a.Default != "":
			parts = append(parts, "["+a.Name+"="+a.Default+"]")
		default:
			parts = append(parts, "["+a.Name+"]")
		}
	}

	return strings.Join(parts, " ")
}

func argumentCompleter(argDefs []api.Argument) autocomplete.Completer {
	if len(argDefs) == 0 {
		return nil
	}

	return func(ctx context.Context, req autocomplete.Request) ([]autocomplete.Candidate, error) {
		candidates := make([]autocomplete.Candidate, 0, len(argDefs))
		for _, a := range argDefs {
			label := a.Name
			if a.Required {
				label += " (required)"
			} else if a.Default != "" {
				label += " (default: " + a.Default + ")"
			}
			desc := a.Description
			candidates = append(candidates, autocomplete.Candidate{
				Value:       a.Name,
				Label:       label,
				Description: desc,
			})
		}

		return candidates, nil
	}
}

// Lookup resolves a command by its primary name or alias, ignoring any leading "/".
func (r *Registry) Lookup(name string) (Command, bool) {
	key := normalizeCommandKey(name)
	if key == "" {
		return Command{}, false
	}

	idx, ok := r.byName[key]
	if !ok || idx < 0 || idx >= len(r.commands) {
		return Command{}, false
	}

	return r.commands[idx], true
}

// List returns all registered commands in registration order.
func (r *Registry) List() []Command {
	out := make([]Command, len(r.commands))
	copy(out, r.commands)

	return out
}

// Execute parses a raw slash command line and invokes the matching Handler.
func (r *Registry) Execute(line string) error {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return nil
	}

	fields := strings.Fields(trimmed)

	cmd, ok := r.Lookup(fields[0])
	if !ok || cmd.Handler == nil {
		return fmt.Errorf("%w: %s", ErrUnknownCommand, trimmed)
	}

	return cmd.Handler(fields[1:])
}

func normalizeCommandKey(raw string) string {
	return strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "/")))
}

func (r *Registry) registerBuiltins() {
	r.registerSystemCommands()
	r.registerSessionCommands()
	r.registerChangesCommands()
	r.registerPermissionCommands()
	r.registerSandboxCommands()
	r.registerSettingsCommands()
	r.registerTaskCommands()
	r.registerSubagentCommands()
	r.registerDaemonCommands()
	r.registerCompactCommand()
	r.registerContextCommand()
	r.registerUsageCommand()
	r.registerStatsCommand()
	r.registerSkillCommands()
	r.registerRuleCommands()
	r.registerToolCommands()
	r.registerMCPCommands()
	r.registerProviderCommands()
	r.registerAuthCommands()
	r.registerWorkspaceCommands()
	r.registerSetupCommands()
	r.registerStatusLineCommands()
	r.registerTipsCommand()
	r.registerWarningsCommand()
}
