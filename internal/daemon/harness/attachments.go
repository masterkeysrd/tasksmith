package harness

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/hash"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/media"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

type AttachmentMedia interface {
	Put(context.Context, []byte) (string, int64, error)
	Exists(string) bool
}

// AttachmentResolverConfig configures a unified [AttachmentResolver] for user messages.
type AttachmentResolverConfig struct {
	AgentName        string
	Workspace        workspace.View
	Tools            tools.Container
	Rules            *RuleMatcher
	Std              *std.Std
	Sandbox          sandbox.Sandbox
	Permissions      permissions.SessionManager
	WorkDir          string
	MCPCaller        func() tools.MCPCaller
	MediaStore       AttachmentMedia
	SupportsModality func(media.Modality) (modelID string, supported bool)
	RenderGlobals    map[string]any
	Logger           log.Interface
}

// Validate ensures all required dependencies are present.
func (c AttachmentResolverConfig) Validate() error {
	if c.Workspace == nil {
		return fmt.Errorf("%w: workspace is required", ErrInvalidConfig)
	}

	if c.Std == nil {
		return fmt.Errorf("%w: std is required", ErrInvalidConfig)
	}

	if c.Sandbox == nil {
		return fmt.Errorf("%w: sandbox is required", ErrInvalidConfig)
	}

	if c.Permissions == nil {
		return fmt.Errorf("%w: permissions manager is required", ErrInvalidConfig)
	}

	return nil
}

// AttachmentResolver validates and resolves all structured user-message attachments
// (files, directories, rules, skills, MCP resources) alongside conditional rule
// suggestions into a single <system_reminders> block.
type AttachmentResolver struct {
	agentName        string
	workspace        workspace.View
	tools            tools.Container
	rules            *RuleMatcher
	std              *std.Std
	sandbox          sandbox.Sandbox
	perms            permissions.SessionManager
	workDir          string
	mcpCaller        func() tools.MCPCaller
	mediaStore       AttachmentMedia
	supportsModality func(media.Modality) (string, bool)
	renderGlobals    map[string]any
	logger           log.Interface
}

// NewAttachmentResolver validates cfg and constructs a unified [AttachmentResolver].
func NewAttachmentResolver(cfg AttachmentResolverConfig) (*AttachmentResolver, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return &AttachmentResolver{
		agentName:        cfg.AgentName,
		workspace:        cfg.Workspace,
		tools:            cfg.Tools,
		rules:            cfg.Rules,
		std:              cfg.Std,
		sandbox:          cfg.Sandbox,
		perms:            cfg.Permissions,
		workDir:          cmp.Or(strings.TrimSpace(cfg.WorkDir), cfg.Workspace.RootDir()),
		mcpCaller:        cfg.MCPCaller,
		mediaStore:       cfg.MediaStore,
		supportsModality: cfg.SupportsModality,
		renderGlobals:    maps.Clone(cfg.RenderGlobals),
		logger:           cmp.Or(cfg.Logger, log.Default()),
	}, nil
}

func normalizeLineRange(start, end int) (int, int) {
	if start > 0 && end > 0 && end < start {
		return end, start
	}

	return start, end
}

func parseMCPTarget(target string) (serverName, uri string, ok bool) {
	serverName, uri, found := strings.Cut(strings.TrimSpace(target), ":")
	serverName = strings.TrimSpace(serverName)

	uri = strings.TrimSpace(uri)
	if !found || serverName == "" || uri == "" {
		return "", "", false
	}

	return serverName, uri, true
}

// Validate normalizes incoming request attachments and enforces sandbox file
// policies and MCP resource policies upfront at turn submission time.
func (r *AttachmentResolver) Validate(ctx context.Context, atts []api.Attachment) ([]api.Attachment, error) {
	if len(atts) == 0 {
		return nil, nil
	}
	cat := r.workspace.Catalog()

	out := make([]api.Attachment, len(atts))
	for i, att := range atts {
		target := strings.TrimSpace(att.Target)
		if target == "" {
			return nil, fmt.Errorf("%w: invalid attachment %d: target cannot be empty", ErrInvalidConfig, i)
		}

		norm := api.Attachment{
			Kind:   att.Kind,
			Ref:    att.Ref,
			Target: target,
		}

		switch att.Kind {
		case api.AttachmentFile:
			norm.StartLine, norm.EndLine = normalizeLineRange(att.StartLine, att.EndLine)

			m, _ := fileMentionFromAttachment(norm)
			if err := r.CheckFileAccess(ctx, m); err != nil {
				return nil, errs.E(errs.Permission, api.ErrCodeForbidden, err)
			}

		case api.AttachmentMCP:
			serverName, uri, ok := parseMCPTarget(target)
			if !ok {
				return nil, fmt.Errorf("%w: invalid mcp attachment %d: expected <server>:<uri>", ErrInvalidConfig, i)
			}
			norm.Target = serverName + ":" + uri
			norm.AllowProhibited = att.AllowProhibited

			def, found := cat.GetMCP(serverName)
			if !found {
				return nil, errs.E(
					errs.NotFound, api.ErrCodeNotFound,
					fmt.Sprintf("MCP server %q is not configured in this workspace", serverName),
				)
			}

			if !norm.AllowProhibited && !def.AllowsResource(uri) {
				return nil, errs.E(
					errs.Permission, api.ErrCodeMCPPolicyProhibited,
					fmt.Sprintf("MCP resource %q is prohibited by spec.policies.resources", uri),
				)
			}

		case api.AttachmentSymbol:
			norm.StartLine, norm.EndLine = normalizeLineRange(att.StartLine, att.EndLine)

		case api.AttachmentRule, api.AttachmentSkill:

		case api.AttachmentMedia:
			if att.Media == nil {
				return nil, fmt.Errorf(
					"%w: invalid media attachment %d: media descriptor is required",
					ErrInvalidConfig,
					i,
				)
			}

			sha := strings.TrimSpace(att.Media.SHA256)
			if !hash.IsValidSHA256(sha) {
				return nil, fmt.Errorf(
					"%w: invalid media attachment %d: invalid sha256 %q",
					ErrInvalidConfig,
					i,
					att.Media.SHA256,
				)
			}
			mime := media.CanonicalMIME(att.Media.MIMEType)

			mod, ok := media.ModalityForMIME(mime)
			if !ok {
				return nil, fmt.Errorf(
					"%w: invalid media attachment %d: unsupported mime type %q",
					ErrInvalidConfig,
					i,
					att.Media.MIMEType,
				)
			}

			if err := media.CheckSize(mod, att.Media.ByteSize); err != nil {
				return nil, fmt.Errorf("%w: invalid media attachment %d: %v", ErrInvalidConfig, i, err)
			}

			if r.mediaStore != nil && !r.mediaStore.Exists(sha) {
				return nil, fmt.Errorf(
					"%w: invalid media attachment %d: media blob %s not found in session store",
					ErrInvalidConfig,
					i,
					sha,
				)
			}
			norm.Target = sha
			norm.Media = &api.Media{
				SHA256:      sha,
				MIMEType:    mime,
				ByteSize:    att.Media.ByteSize,
				DisplayName: strings.TrimSpace(att.Media.DisplayName),
				Pages:       strings.TrimSpace(att.Media.Pages),
			}

		default:
			return nil, fmt.Errorf("%w: invalid attachment %d: unknown kind %q", ErrInvalidConfig, i, att.Kind)
		}

		out[i] = norm
	}

	return out, nil
}

// ResolveUserMessage resolves all structured attachments and rule triggers on a
// genuine user message into a single <system_reminders> message, returning the
// updated state, the synthesized reminder (or nil when nothing matched), and any
// newly loaded rules.
func (r *AttachmentResolver) ResolveUserMessage(
	ctx context.Context,
	msg message.Message,
	state State,
) (State, *message.User, []RuleLoaded) {
	user, ok := msg.(*message.User)
	if !ok || user == nil || SystemKindOf(user) != "" {
		return state, nil, nil
	}

	if invokedSkill, _ := user.GetMetadata()["skill"].(string); strings.TrimSpace(invokedSkill) != "" {
		state = state.RecordLoadedSkills(strings.TrimSpace(invokedSkill))
	}

	atts := AttachmentsOf(user)

	var items []ReminderItem
	var ruleNames []string

	ruleItems, loaded := r.resolveRuleBlocks(atts, state)
	if len(loaded) > 0 {
		state = state.RecordLoadedRules(ruleLoadedNames(loaded)...)
		ruleNames = append(ruleNames, ruleLoadedNames(loaded)...)
		items = append(items, ruleItems...)
	}

	suggestion, suggested := r.rules.SuggestUserRules(user, state)
	if len(suggested) > 0 {
		state = state.RecordSuggestedRules(suggested...)
		ruleNames = append(ruleNames, suggested...)
	}

	if len(suggestion.Rules) > 0 {
		items = append(items, suggestion)
	}

	skillItems, loadedSkills, skillToolBlocks := r.resolveSkillBlocks(atts, state)
	if len(loadedSkills) > 0 {
		state = state.RecordLoadedSkills(loadedSkills...)
		items = append(items, skillItems...)
	}

	if len(atts) > 0 {
		fileItems, fileMediaBlocks := r.resolveFileAndMediaBlocks(ctx, atts)

		items = append(items, fileItems...)
		if len(fileMediaBlocks) > 0 {
			user.Content = append(user.Content, fileMediaBlocks...)
		}
		items = append(items, r.resolveMCPBlocks(ctx, atts)...)
	}

	if mediaNotes := r.filterUserMediaBlocks(user); len(mediaNotes) > 0 {
		items = append(items, mediaNotes...)
	}

	reminder := (SystemReminder{
		Items:       items,
		RuleNames:   ruleNames,
		ExtraBlocks: skillToolBlocks,
	}).Message()
	if reminder == nil {
		return state, nil, loaded
	}

	if len(skillToolBlocks) > 0 {
		var reminderMsg message.Message = reminder
		var newTools []string
		reminderMsg, newTools = state.DeduplicateToolBlocks(reminderMsg)
		state = state.RecordLoadedTools(newTools...)
		reminder, _ = reminderMsg.(*message.User)
	}

	return state, reminder, loaded
}

func (r *AttachmentResolver) renderContext() (*warp.Workspace, *warp.Project, *warp.Agent, map[string]any) {
	cat := r.workspace.Catalog()

	var activeAgent *warp.Agent
	var agentGlobals map[string]any

	if resolved, err := cat.ResolveAgent(r.agentName); err == nil {
		activeAgent = resolved.Agent
		agentGlobals = cat.AgentRenderGlobals(resolved)
	}

	globals := workspace.MergeGlobals(agentGlobals, r.renderGlobals)
	if len(globals) == 0 {
		globals = nil
	}

	return cat.WorkspaceSpec(), cat.Project(), activeAgent, globals
}

func (r *AttachmentResolver) lookupRule(name string) (*warp.Rule, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return nil, false
	}

	cat := r.workspace.Catalog()
	if snap, ok := cat.GetRule(strings.TrimSpace(name)); ok {
		return snap.Def, true
	}

	for _, snap := range cat.Rules() {
		if matchWarpResourceKey(snap.Def, snap.Namespace, key) {
			return snap.Def, true
		}
	}

	return nil, false
}

func (r *AttachmentResolver) lookupSkill(name string) (*warp.Skill, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return nil, false
	}

	cat := r.workspace.Catalog()
	if snap, ok := cat.GetSkill(strings.TrimSpace(name)); ok {
		return snap.Def, true
	}

	for _, snap := range cat.Skills() {
		if matchWarpResourceKey(snap.Def, snap.Namespace, key) {
			return snap.Def, true
		}
	}

	return nil, false
}

func (r *AttachmentResolver) portablePath(raw string) string {
	raw = strings.TrimSpace(raw)
	return cmp.Or(r.workspace.PortablePath(raw), raw)
}

func (r *AttachmentResolver) resolveRuleBlocks(atts []api.Attachment, state State) ([]ReminderItem, []RuleLoaded) {
	if len(atts) == 0 {
		return nil, nil
	}
	var items []ReminderItem
	var loaded []RuleLoaded
	seen := make(map[string]struct{})
	wsSpec, proj, activeAgent, globals := r.renderContext()

	for _, att := range atts {
		if att.Kind != api.AttachmentRule {
			continue
		}

		rl, ok := r.lookupRule(att.Target)
		if !ok || state.HasLoadedRule(rl.Metadata.Name) {
			continue
		}

		key := strings.ToLower(rl.Metadata.Name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}

		path := r.portablePath(rl.GetPath())
		rendered := renderWarpRule(rl, wsSpec, proj, activeAgent, globals)
		items = append(items, RuleReminder{
			Name:    rl.Metadata.Name,
			Path:    path,
			Content: rendered,
		})
		loaded = append(loaded, RuleLoaded{
			ID:      uuid.NewString(),
			Rule:    rl.Metadata.Name,
			Trigger: "manual",
			Matched: cmp.Or(att.Ref, "@rule:"+rl.Metadata.Name),
			Path:    path,
		})
	}

	return items, loaded
}

func (r *AttachmentResolver) resolveSkillBlocks(
	atts []api.Attachment,
	state State,
) ([]ReminderItem, []string, []message.Block) {
	if len(atts) == 0 {
		return nil, nil, nil
	}
	var items []ReminderItem
	var loaded []string
	var toolBlocks []message.Block
	seen := make(map[string]struct{})
	seenTools := make(map[string]struct{})
	wsSpec, proj, activeAgent, globals := r.renderContext()

	for _, att := range atts {
		if att.Kind != api.AttachmentSkill {
			continue
		}

		sk, ok := r.lookupSkill(att.Target)
		if !ok || state.HasLoadedSkill(sk.Metadata.Name) {
			continue
		}

		key := strings.ToLower(sk.Metadata.Name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}

		rendered, err := sk.Render(&warp.SkillRenderOptions{
			Workspace: wsSpec,
			Project:   proj,
			Agent:     activeAgent,
			Globals:   globals,
		})
		if err != nil {
			rendered = sk.Spec.Instructions
		}

		path := r.portablePath(sk.Directory)
		body, _ := tools.TruncateSkillInstructions(strings.TrimSpace(rendered), path)
		items = append(items, SkillReminder{
			Name:    sk.Metadata.Name,
			Path:    path,
			Content: body,
		})
		loaded = append(loaded, sk.Metadata.Name)

		for _, blk := range r.skillToolBlocks(sk) {
			if tName := strings.ToLower(toolBlockName(blk)); tName != "" {
				if _, dup := seenTools[tName]; dup {
					continue
				}
				seenTools[tName] = struct{}{}
			}
			toolBlocks = append(toolBlocks, blk)
		}
	}

	return items, loaded, toolBlocks
}

func (r *AttachmentResolver) skillToolBlocks(sk *warp.Skill) []message.Block {
	cat := r.workspace.Catalog()

	skillTools, err := cat.ToolsForSkill(r.agentName, cmp.Or(sk.QualifiedName(), sk.Metadata.Name))
	if err != nil {
		return nil
	}

	return tools.ActivationBlocks(r.tools, cat, skillTools)
}

func (r *AttachmentResolver) resolveMCPBlocks(ctx context.Context, atts []api.Attachment) []ReminderItem {
	var caller tools.MCPCaller
	if r.mcpCaller != nil {
		caller = r.mcpCaller()
	}

	var items []ReminderItem
	seen := make(map[string]struct{})

	for _, att := range atts {
		if att.Kind != api.AttachmentMCP {
			continue
		}

		serverName, uri, ok := parseMCPTarget(att.Target)
		if !ok {
			continue
		}

		dedupKey := strings.ToLower(serverName) + ":" + uri
		if _, exists := seen[dedupKey]; exists {
			continue
		}
		seen[dedupKey] = struct{}{}

		resp, err := tools.ReadMCPResource(ctx, r.workspace, caller, serverName, uri, att.AllowProhibited)
		if err != nil {
			if _, prohibited := errors.AsType[*tools.MCPProhibitedError](err); !prohibited {
				r.logger.Warn(
					"mcp resource attachment failed",
					log.String("server", serverName),
					log.String("uri", uri),
					log.Any("err", err),
				)
			}

			continue
		}

		items = append(items, MCPResourceReminder{
			Attachment: att,
			Server:     serverName,
			URI:        uri,
			MIMEType:   resp.MIMEType,
			Content:    resp.Text,
		})
	}

	return items
}
