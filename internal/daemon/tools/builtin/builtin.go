package builtin

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"maps"
	"strings"

	"github.com/masterkeysrd/loom/tool"
	"github.com/masterkeysrd/tasksmith/internal/core/shellguard"
	"github.com/masterkeysrd/tasksmith/internal/daemon/media"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandboxcfg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tasks"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

//go:generate go run github.com/masterkeysrd/tasksmith/tools/toolgen -dir . -pkg builtin -out generated.go -types-pkg api -types-out ../../../../api/tools.go

//go:embed *.tool.md
var builtinFS embed.FS

// FS returns a read-only filesystem containing the embedded default *.tool.md
// manifests for all built-in tools.
func FS() fs.FS {
	return builtinFS
}

// ErrInvalidConfig is returned when [New] receives an invalid [Config].
var ErrInvalidConfig = tools.ErrInvalidConfig

type MediaWriter interface {
	Put(context.Context, []byte) (string, int64, error)
}

// Config holds the required dependencies for constructing the built-in system tools.
type Config struct {
	Std          *std.Std
	Sandbox      sandbox.Sandbox
	Guard        *shellguard.Guard
	Tasks        tasks.Store
	Workspace    workspace.View
	AllowedTools []string
	Skills       []warp.Skill
	Rules        []warp.Rule
	Subagents    []*warp.Agent
	Agents       AgentManager
	// SandboxSettings is the workspace's live sandbox.json manager. The bash
	// tool consults it for excludedCommands matching and the allowUnsandboxed
	// lock; when nil, bypass_sandbox is rejected and exclusion is disabled.
	SandboxSettings sandboxcfg.Manager
	// AgentName is the active agent's name, used to resolve a loaded skill's
	// declared tools against the agent's policy ceiling. When empty, the
	// workspace default agent is used.
	AgentName string
	// Agent is the active agent definition, injected into skill render options
	// so skill templates can reference {{.Agent.*}} fields.
	Agent *warp.Agent
	// DeferredTools is the set of tool names withheld from the initial model
	// context (DeferLoading: true). Skill tools in this set are activated into
	// context via tool references when the skill is loaded.
	DeferredTools []string
	// MCPCaller is the MCP runtime backing the resource-reading built-in tool. When
	// nil, that tool is not constructed: with no runtime attached there is nothing
	// for it to read, and offering it would only invite failed calls.
	MCPCaller tools.MCPCaller
	// MediaStore snapshots viewed media files into <session-dir>/media/<sha256>
	// so historical tool turns stay immutable and lightweight.
	MediaStore MediaWriter
	// SupportsModality reports whether the active session model supports mod,
	// returning its model ID for diagnostic messages when unsupported.
	SupportsModality func(mod media.Modality) (modelID string, supported bool)
	// Plans coordinates enter_plan_mode and exit_plan_mode on top-level
	// sessions. When nil (e.g., delegated subagents), plan-mode tools are omitted.
	Plans PlanController
	// RenderGlobals supplies extra WARP template globals (such as Env and Limits)
	// for built-in tool instructions, load_skill, and load_rule. When nil, defaults
	// are derived from Workspace and default tool limits.
	RenderGlobals map[string]any
}

// Validate ensures that all required dependencies are non-nil. Zero silent
// fallbacks are permitted.
func (c Config) Validate() error {
	if c.Std == nil {
		return fmt.Errorf("%w: std is required", ErrInvalidConfig)
	}

	if c.Sandbox == nil {
		return fmt.Errorf("%w: sandbox is required", ErrInvalidConfig)
	}

	if c.Guard == nil {
		return fmt.Errorf("%w: guard is required", ErrInvalidConfig)
	}

	return nil
}

// New validates cfg and constructs the built-in system tools backed by
// [std.Std], [shellguard.Guard], and [tasks.Store]. [Config.AllowedTools] is
// an explicit allowlist: only tools whose name appears in it are constructed.
// A nil or empty allowlist constructs zero tools.
func New(cfg Config) ([]tools.Tool, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	tasksMgr := cfg.Tasks
	if tasksMgr == nil {
		tasksMgr = tasks.New(tasks.Config{})
	}

	renderGlobals := maps.Clone(cfg.RenderGlobals)
	if renderGlobals == nil {
		var env workspace.RuntimeEnv
		var attr workspace.Attribution

		if cfg.Workspace != nil && cfg.Workspace.Catalog() != nil {
			cat := cfg.Workspace.Catalog()
			env = cat.RuntimeEnv()
			attr = cat.Attribution()
		}

		renderGlobals = workspace.RenderGlobals(
			env,
			tools.DefaultRuntimeLimits(nil),
			workspace.AttributionGlobals(attr),
		)
	}

	isAllowed := func(name string) bool {
		for _, a := range cfg.AllowedTools {
			if strings.EqualFold(a, name) {
				return true
			}
		}

		return false
	}

	toolEntries := []struct {
		name    string
		factory func(meta tools.Metadata) tools.Tool
	}{
		{ToolView, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(ToolView, m, &viewTool{
				std:              cfg.Std,
				sandbox:          cfg.Sandbox,
				guard:            cfg.Guard,
				mediaStore:       cfg.MediaStore,
				supportsModality: cfg.SupportsModality,
			})
		}},
		{ToolLS, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(ToolLS, m, &lsTool{std: cfg.Std, sandbox: cfg.Sandbox, guard: cfg.Guard})
		}},
		{ToolGlob, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(ToolGlob, m, &globTool{std: cfg.Std, sandbox: cfg.Sandbox, guard: cfg.Guard})
		}},
		{ToolGrep, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(ToolGrep, m, &grepTool{std: cfg.Std, sandbox: cfg.Sandbox, guard: cfg.Guard})
		}},
		{ToolWrite, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(ToolWrite, m, &writeTool{std: cfg.Std, guard: cfg.Guard})
		}},
		{ToolEdit, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(ToolEdit, m, &editTool{std: cfg.Std, guard: cfg.Guard})
		}},
		{ToolRemove, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(ToolRemove, m, &removeTool{std: cfg.Std, guard: cfg.Guard})
		}},
		{ToolBash, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(
				ToolBash,
				m,
				&bashTool{
					std:        cfg.Std,
					sandbox:    cfg.Sandbox,
					guard:      cfg.Guard,
					tasks:      tasksMgr,
					sandboxCfg: cfg.SandboxSettings,
				},
			)
		}},
		{ToolWebFetch, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(ToolWebFetch, m, &webFetchTool{std: cfg.Std})
		}},
		{ToolWebSearch, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(ToolWebSearch, m, &webSearchTool{std: cfg.Std})
		}},
		{ToolDownload, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(ToolDownload, m, &downloadTool{std: cfg.Std, guard: cfg.Guard})
		}},
		{
			ToolTasks,
			func(m tools.Metadata) tools.Tool { return tools.NewHandler(ToolTasks, m, &tasksTool{tasks: tasksMgr}) },
		},
		{ToolTodos, func(m tools.Metadata) tools.Tool { return tools.NewHandler(ToolTodos, m, &todosTool{}) }},
		{
			ToolAskQuestion,
			func(m tools.Metadata) tools.Tool { return tools.NewHandler(ToolAskQuestion, m, &askQuestionTool{}) },
		},
		{ToolLoadSkill, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(
				ToolLoadSkill,
				m,
				newLoadSkillTool(
					cfg.Skills,
					cfg.Workspace,
					cfg.AgentName,
					cfg.Agent,
					cfg.DeferredTools,
					renderGlobals,
				),
			)
		}},
		{ToolLoadRule, func(m tools.Metadata) tools.Tool {
			return tools.NewHandler(
				ToolLoadRule,
				m,
				newLoadRuleTool(cfg.Rules, cfg.Workspace, cfg.Agent, renderGlobals),
			)
		}},
	}

	// read_mcp_resource needs a live MCP runtime to read from, so it is offered only
	// when one is attached. The catalog independently keeps it out of every agent's
	// tool list until a server actually exposes a permitted resource.
	if cfg.MCPCaller != nil {
		toolEntries = append(toolEntries, struct {
			name    string
			factory func(meta tools.Metadata) tools.Tool
		}{
			ToolReadMCPResource, func(m tools.Metadata) tools.Tool {
				return tools.NewHandler(
					ToolReadMCPResource,
					m,
					newReadMCPResourceTool(cfg.Workspace, cfg.MCPCaller, m.Annotation),
				)
			},
		})
	}

	if cfg.Plans != nil {
		toolEntries = append(toolEntries,
			struct {
				name    string
				factory func(meta tools.Metadata) tools.Tool
			}{
				ToolEnterPlanMode, func(m tools.Metadata) tools.Tool {
					return tools.NewHandler(ToolEnterPlanMode, m, &enterPlanModeTool{plans: cfg.Plans})
				},
			},
			struct {
				name    string
				factory func(meta tools.Metadata) tools.Tool
			}{
				ToolExitPlanMode, func(m tools.Metadata) tools.Tool {
					return tools.NewHandler(ToolExitPlanMode, m, &exitPlanModeTool{
						sandbox: cfg.Sandbox,
						guard:   cfg.Guard,
						plans:   cfg.Plans,
					})
				},
			},
		)
	}

	if cfg.Agents != nil && len(cfg.Subagents) > 0 {
		toolEntries = append(toolEntries,
			struct {
				name    string
				factory func(meta tools.Metadata) tools.Tool
			}{
				ToolInvokeAgent, func(m tools.Metadata) tools.Tool {
					return tools.NewHandler(ToolInvokeAgent, m, newInvokeAgentTool(cfg.Agents, cfg.Subagents))
				},
			},
			struct {
				name    string
				factory func(meta tools.Metadata) tools.Tool
			}{
				ToolManageAgents, func(m tools.Metadata) tools.Tool {
					return tools.NewHandler(ToolManageAgents, m, newManageAgentsTool(cfg.Agents, cfg.Subagents))
				},
			},
		)
	}

	var out []tools.Tool

	for _, entry := range toolEntries {
		if isAllowed(entry.name) {
			var meta tools.Metadata

			if cfg.Workspace != nil && cfg.Workspace.Catalog() != nil {
				wsTool, ok := cfg.Workspace.Catalog().GetTool(entry.name)
				if !ok {
					return nil, fmt.Errorf("%w: tool %q not found in workspace", tools.ErrToolNotFound, entry.name)
				}

				if wsTool.Metadata.DisplayName != "" {
					meta.Title = wsTool.Metadata.DisplayName
				} else {
					meta.Title = wsTool.Metadata.Name
				}

				if wsTool.Spec.Instructions != "" {
					meta.Description = renderBuiltinToolInstructions(wsTool, cfg.Workspace, cfg.Agent, renderGlobals)
				} else {
					meta.Description = wsTool.Metadata.Description
				}

				meta.InputSchema = wsTool.Spec.InputSchema
				if wsTool.Spec.Annotations != nil {
					meta.Annotation = tool.Annotation{
						IsOpenWorld:  wsTool.Spec.Annotations.IsOpenWorld,
						IsDangerous:  wsTool.Spec.Annotations.IsDangerous,
						IsReadOnly:   wsTool.Spec.Annotations.IsReadOnly,
						IsIdempotent: wsTool.Spec.Annotations.IsIdempotent,
						UserHint:     wsTool.Spec.Annotations.UserHint,
					}
				}
			}
			out = append(out, entry.factory(meta))
		}
	}

	return out, nil
}

func renderBuiltinToolInstructions(
	wsTool *warp.Tool,
	ws workspace.View,
	agent *warp.Agent,
	globals map[string]any,
) string {
	raw := wsTool.Spec.Instructions
	if !strings.Contains(raw, "{{") {
		return raw
	}

	opts := &warp.ToolRenderOptions{
		Agent:   agent,
		Globals: maps.Clone(globals),
	}
	if ws != nil && ws.Catalog() != nil {
		opts.Workspace = ws.Catalog().WorkspaceSpec()
		opts.Project = ws.Catalog().Project()
	}

	rendered, err := wsTool.Render(opts)
	if err != nil || strings.Contains(rendered, "<no value>") {
		return raw
	}

	return strings.TrimSpace(rendered)
}
