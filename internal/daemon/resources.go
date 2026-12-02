package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func (d *Daemon) ListAgents(ctx context.Context, rawWS string) ([]api.Agent, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	cat := rt.Workspace().Catalog()
	agents := cat.Agents()

	out := make([]api.Agent, len(agents))
	for i, ag := range agents {
		out[i] = ag.Agent
	}

	return out, nil
}

func (d *Daemon) GetAgent(ctx context.Context, rawWS, name string) (*api.Agent, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	name = strings.TrimSpace(name)
	cat := rt.Workspace().Catalog()

	ag, ok := cat.GetAgent(name)
	if !ok {
		return nil, errs.E(errs.NotFound, api.ErrCodeNotFound, fmt.Sprintf("agent %q not found", name))
	}

	res := ag.Agent

	return &res, nil
}

func (d *Daemon) ListCommands(ctx context.Context, rawWS string) ([]api.Command, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	commands := rt.Workspace().Catalog().Commands()

	out := make([]api.Command, len(commands))
	for i, cmd := range commands {
		out[i] = cmd.Command
	}

	return out, nil
}

func (d *Daemon) GetCommand(ctx context.Context, rawWS, name string) (*api.Command, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	name = strings.TrimSpace(name)

	cmd, ok := rt.Workspace().Catalog().GetCommand(name)
	if !ok {
		return nil, errs.E(errs.NotFound, api.ErrCodeNotFound, fmt.Sprintf("command %q not found", name))
	}

	res := cmd.Command

	return &res, nil
}

func (d *Daemon) ListSkills(ctx context.Context, rawWS string) ([]api.Skill, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	cat := rt.Workspace().Catalog()
	skills := cat.Skills()

	out := make([]api.Skill, len(skills))
	for i, sk := range skills {
		out[i] = sk.Skill
	}

	return out, nil
}

func (d *Daemon) GetSkill(ctx context.Context, rawWS, name string) (*api.Skill, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	name = strings.TrimSpace(name)
	cat := rt.Workspace().Catalog()

	sk, ok := cat.GetSkill(name)
	if !ok {
		return nil, errs.E(errs.NotFound, api.ErrCodeNotFound, fmt.Sprintf("skill %q not found", name))
	}

	res := sk.Skill

	return &res, nil
}

func (d *Daemon) ListRules(ctx context.Context, rawWS string) ([]api.Rule, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	ws := rt.Workspace()
	rules := ws.Catalog().Rules()

	out := make([]api.Rule, len(rules))
	for i, rl := range rules {
		r := rl.Rule
		r.Path = ws.PortablePath(rl.Path)
		out[i] = r
	}

	return out, nil
}

// ListTools returns every effective tool in the workspace. When agent is not
// empty, each tool is also classified with its availability for that agent
// (eager, deferred, denied, or inactive).
func (d *Daemon) ListTools(ctx context.Context, rawWS, agent string) ([]api.Tool, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	cat := rt.Workspace().Catalog()
	snapshots := cat.ToolSnapshots()
	// Tools discovered on an MCP server but prohibited by its policy are never
	// registered as callable, so they are listed separately with a denied status.
	denied := cat.DeniedMCPToolSnapshots()

	out := make([]api.Tool, 0, len(snapshots)+len(denied))
	for _, snap := range snapshots {
		out = append(out, snap.Tool)
	}

	for _, snap := range denied {
		out = append(out, snap.Tool)
	}
	slices.SortFunc(out, func(a, b api.Tool) int { return strings.Compare(a.Name, b.Name) })

	agent = strings.TrimSpace(agent)
	if agent == "" {
		return out, nil
	}

	resolved, err := cat.ResolveAgent(agent)
	if err != nil {
		return nil, errs.E(errs.NotFound, api.ErrCodeNotFound, fmt.Sprintf("agent %q not found", agent))
	}

	statuses := cat.ToolStatuses(resolved)
	for i := range out {
		if status, ok := statuses[out[i].Name]; ok {
			out[i].Status = status
		}
	}

	return out, nil
}

// resourceAPIError maps the workspace tool/MCP patch layer's sentinel errors
// onto HTTP semantics so clients can distinguish "no such resource" from
// "read-only manifest" or "an exclusion pattern still matches" without parsing
// message text.
func resourceAPIError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, workspace.ErrToolNotFound), errors.Is(err, workspace.ErrMCPNotFound):
		return errs.E(errs.NotFound, api.ErrCodeNotFound, err)
	case errors.Is(err, workspace.ErrManifestReadOnly):
		return errs.E(errs.Conflict, api.ErrCodeManifestReadOnly, err)
	case errors.Is(err, workspace.ErrNoSafePolicyEdit):
		return errs.E(errs.Conflict, api.ErrCodePolicyPatternConflict, err)
	default:
		return err
	}
}

// SetToolEnabled patches availability for the named tool — spec.enabled on its
// own manifest when writable, otherwise a WORKSPACE.md tools policy exclusion —
// and hot-reloads the workspace so sessions, listings, and the deferred tool
// catalog agree immediately.
func (d *Daemon) SetToolEnabled(ctx context.Context, rawWS, name string, enabled bool) ([]api.Tool, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(name) == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "tool name is required")
	}
	var result []api.Tool
	err = rt.ApplyReload(ctx, func(reload func() error) error {
		if err := resourceAPIError(rt.Workspace().SetToolEnabled(name, enabled)); err != nil {
			return err
		}

		if err := reload(); err != nil {
			return fmt.Errorf("daemon: reload workspace after tool update: %w", err)
		}
		result, err = d.ListTools(ctx, rawWS, "")

		return err
	})

	return result, err
}

func (d *Daemon) ListModels(ctx context.Context, rawWS string) ([]api.Model, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	listed := rt.Catalog().List()

	out := make([]api.Model, 0, len(listed))
	for _, m := range listed {
		out = append(out, m.ToAPI())
	}

	return out, nil
}

func (d *Daemon) GetModel(ctx context.Context, rawWS, id string) (*api.Model, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "model ID must not be empty")
	}

	var model models.Model

	var ok bool
	if models.ID(id).Valid() {
		model, ok = rt.Catalog().GetContext(ctx, models.ID(id))
	} else {
		model, ok = rt.Catalog().ResolveContext(ctx, models.RoleCompletion, id)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if !ok {
		return &api.Model{ID: id, Name: id, Label: id}, nil
	}
	m := model.ToAPI()

	return &m, nil
}

// GetModelQuota reports the remaining quota of a quota-billed model. It
// returns a nil payload (HTTP 204 semantics handled by the router) when the
// model is unknown, has no provider gateway, or its provider does not report
// quotas.
func (d *Daemon) GetModelQuota(ctx context.Context, rawWS, id string) (*api.ModelQuota, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "model ID must not be empty")
	}

	var model models.Model

	var ok bool
	if models.ID(id).Valid() {
		model, ok = rt.Catalog().GetContext(ctx, models.ID(id))
	} else {
		model, ok = rt.Catalog().ResolveContext(ctx, models.RoleCompletion, id)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if !ok {
		return nil, nil
	}

	gw := rt.Gateway()
	if gw == nil {
		return nil, nil
	}

	return gw.Quota(ctx, model)
}

// GetQuotaSnapshots returns the live multi-bucket quota snapshots across all
// quota-capable providers in the workspace.
func (d *Daemon) GetQuotaSnapshots(ctx context.Context, rawWS string) (*api.QuotaSnapshotResponse, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	gw := rt.Gateway()
	if gw == nil {
		return &api.QuotaSnapshotResponse{}, nil
	}

	return gw.QuotaSnapshots(ctx)
}
