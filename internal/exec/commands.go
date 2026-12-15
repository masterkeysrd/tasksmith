package exec

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
)

// localCommands lists the `/slash` names exec resolves against the daemon API
// without a turn. Anything else beginning with "/" is forwarded so the daemon
// (workspace commands, skills, MCP prompts) stays the single source of truth
// for workflow behavior across clients.
var localCommands = []string{
	"model",
	"models",
	"mode",
	"plan",
	"agent",
	"agents",
	"effort",
	"thinking",
	"budget",
	"usage",
	"compact",
	"fork",
	"login",
	"auth",
	"signin",
	"exit",
	"quit",
	"help",
}

// newMessageID mints the uuid-v7 message id the daemon expects on sends.
func newMessageID() string { return uuid.NewString() }

// reportCommand emits a client-local command outcome through the writer.
func (r *run) reportCommand(command, output string, err error) {
	r.reportCommandData(command, output, nil, err)
}

func (r *run) reportCommandData(command, output string, data any, err error) {
	res := api.ExecCommandResultFrame{Command: command, OK: err == nil, Output: output, Data: data}
	if err != nil {
		res.Error = err.Error()
	}

	if werr := r.w.commandResult(res); werr != nil {
		r.warn(fmt.Sprintf("write command result: %v", werr))
	}
}

// localCommand resolves commands exec owns: session configuration, listings,
// compaction, and exit. It reports whether the text was a local command; a
// non-nil error is a command failure reported by the caller.
func (r *run) localCommand(text string) (bool, error) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return false, nil
	}

	raw, ok := strings.CutPrefix(fields[0], "/")
	if !ok || raw == "" {
		return false, nil
	}
	name := strings.ToLower(raw)
	args := fields[1:]

	switch name {
	case "help":
		r.cmdHelp()

		return true, nil
	case "exit", "quit":
		r.cmdExit()

		return true, nil
	case "model":
		return true, r.cmdModel(args)
	case "models":
		return true, r.cmdModels()
	case "mode":
		return true, r.cmdMode(args)
	case "plan":
		return true, r.cmdPlan(args)
	case "agent":
		return true, r.cmdAgent(args)
	case "agents":
		return true, r.cmdAgents()
	case "effort":
		return true, r.cmdEffort(args)
	case "thinking":
		return true, r.cmdThinking(args)
	case "budget":
		return true, r.cmdBudget(args)
	case "usage":
		return true, r.cmdUsage(args)
	case "compact":
		return true, r.cmdCompact(args)
	case "fork":
		return true, r.cmdFork(args)
	case "login", "auth", "signin":
		return true, r.cmdLogin(args)
	default:
		return false, nil
	}
}

func (r *run) cmdHelp() {
	out := "exec local commands: " + strings.Join(localCommands, ", ") +
		"\nanything else (/name, !cmd, /mcp:<server>:<prompt>) runs on the daemon."
	r.reportCommand("/help", out, nil)
}

// cmdExit ends the run: in a bidirectional session pending work drains first;
// in one-shot mode the loop settles with the current status.
func (r *run) cmdExit() {
	select {
	case r.quit <- struct{}{}:
	default:
	}
}

// cmdModel shows or sets the session model, delegating ID and @alias resolution
// to the daemon so every client accepts the exact same model references.
func (r *run) cmdModel(args []string) error {
	var force bool
	var id string

	for _, a := range args {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}

		if a == "--force" || a == "-f" {
			force = true
			continue
		}

		if id == "" {
			id = a
		}
	}

	if id == "" {
		if force {
			return fmt.Errorf("usage: /model [--force] <model_id>")
		}

		label := "(daemon default)"
		if r.sess.Model != nil {
			label = modelLabel(r.sess.Model)
		}
		r.reportCommandData("/model", "model: "+label, r.sess.Model, nil)

		return nil
	}

	sess, err := r.c.UpdateSession(r.ctx, r.sess.ID, api.UpdateSessionRequest{
		Config: api.SessionConfig{Model: id},
		Force:  force,
	})
	if err != nil {
		if apiErr, ok := client.IsCapabilityMismatch(err); ok {
			model, _, _ := apiErr.CapabilityMismatch()

			return fmt.Errorf(
				"%s; pass /model --force %s to omit unsupported attachments on future turns",
				apiErr.Message,
				cmp.Or(model, id),
			)
		}

		return err
	}

	if sess != nil {
		r.sess = sess
	}

	label := id
	if r.sess.Model != nil {
		label = modelLabel(r.sess.Model)
	}
	r.reportCommandData("/model "+id, "model set to "+label, r.sess.Model, nil)

	return nil
}

// cmdModels lists workspace models with the active one marked.
func (r *run) cmdModels() error {
	models, err := r.c.ListModels(r.ctx)
	if err != nil {
		return err
	}

	var activeID string
	if r.sess.Model != nil {
		activeID = r.sess.Model.ID
	}

	lines := make([]string, 0, len(models))
	for i, m := range models {
		marker := "  "
		if m.ID == activeID {
			marker = "* "
		}
		lines = append(lines, marker+modelLabel(&models[i]))
	}
	r.reportCommandData("/models", strings.Join(lines, "\n"), models, nil)

	return nil
}

// cmdMode shows or sets the permission mode.
func (r *run) cmdMode(args []string) error {
	if len(args) == 0 {
		mode := r.sess.Config.Mode
		if mode == "" {
			mode = api.ModeDefault
		}
		r.reportCommandData("/mode", "mode: "+string(mode), mode, nil)

		return nil
	}

	mode := api.PermissionMode(strings.ToLower(args[0]))
	if !mode.IsValid() {
		return fmt.Errorf("unknown mode %q (want default, accept_edits, plan, ask, or auto)", args[0])
	}

	sess, err := r.c.UpdateSession(r.ctx, r.sess.ID, api.UpdateSessionRequest{
		Config: api.SessionConfig{Mode: mode},
	})
	if err != nil {
		return err
	}

	if sess != nil {
		r.sess = sess
	}
	r.reportCommandData("/mode "+string(mode), "mode set to "+string(mode), mode, nil)

	return nil
}

// cmdPlan switches to plan mode and optionally submits a planning prompt.
func (r *run) cmdPlan(args []string) error {
	prompt := strings.TrimSpace(strings.Join(args, " "))
	if prompt == "" {
		return r.cmdMode([]string{string(api.ModePlan)})
	}

	if r.sess.Config.Mode != api.ModePlan {
		sess, err := r.c.UpdateSession(r.ctx, r.sess.ID, api.UpdateSessionRequest{
			Config: api.SessionConfig{Mode: api.ModePlan},
		})
		if err != nil {
			return err
		}

		if sess != nil {
			r.sess = sess
		}
	}

	return r.sendPrompt(prompt, prompt)
}

// cmdAgent shows or sets the session agent, delegating validation to the daemon.
func (r *run) cmdAgent(args []string) error {
	if len(args) == 0 {
		agent := r.sess.Config.Agent
		if agent == "" {
			agent = "(workspace default)"
		}
		r.reportCommandData("/agent", "agent: "+agent, r.sess.Config.Agent, nil)

		return nil
	}
	name := args[0]

	sess, err := r.c.UpdateSession(r.ctx, r.sess.ID, api.UpdateSessionRequest{
		Config: api.SessionConfig{Agent: name},
	})
	if err != nil {
		return err
	}

	if sess != nil {
		r.sess = sess
	}
	r.reportCommandData("/agent "+name, "agent set to "+name, r.sess.Config.Agent, nil)

	return nil
}

// cmdAgents lists workspace agents.
func (r *run) cmdAgents() error {
	agents, err := r.c.ListAgents(r.ctx)
	if err != nil {
		return err
	}

	lines := make([]string, 0, len(agents))
	for _, a := range agents {
		desc := a.Description
		if desc != "" {
			desc = " - " + format.CompactSingleLine(desc, 80)
		}
		lines = append(lines, a.Name+desc)
	}
	r.reportCommandData("/agents", strings.Join(lines, "\n"), agents, nil)

	return nil
}

// cmdEffort shows or sets reasoning effort on the active session.
func (r *run) cmdEffort(args []string) error {
	if len(args) == 0 {
		r.reportCommandData("/effort", "thinking: "+thinkingLabel(r.sess), r.sess.Config.Thinking, nil)
		return nil
	}

	if len(args) > 1 {
		return fmt.Errorf("usage: /effort [level|default]")
	}
	val := strings.ToLower(strings.TrimSpace(args[0]))
	setting := api.ThinkingSetting{Type: "effort", Effort: val}

	msg := "thinking effort set to " + val
	if val == "default" {
		setting = api.ThinkingSetting{Type: "default"}
		msg = "thinking reset to default"
	}

	return r.applyThinking("/effort "+val, setting, msg)
}

// cmdThinking shows or sets thinking strategy (on, off, adaptive, default).
func (r *run) cmdThinking(args []string) error {
	if len(args) == 0 {
		r.reportCommandData("/thinking", "thinking: "+thinkingLabel(r.sess), r.sess.Config.Thinking, nil)
		return nil
	}

	if len(args) > 1 {
		return fmt.Errorf("usage: /thinking [on|off|adaptive|default]")
	}
	val := strings.ToLower(strings.TrimSpace(args[0]))
	var setting api.ThinkingSetting
	var msg string

	switch val {
	case "on":
		setting = api.ThinkingSetting{Type: "toggle", Enabled: true}
		msg = "thinking enabled"
	case "off":
		setting = api.ThinkingSetting{Type: "toggle", Enabled: false}
		msg = "thinking disabled"
	case "adaptive":
		setting = api.ThinkingSetting{Type: "adaptive"}
		msg = "thinking set to adaptive"
	case "default":
		setting = api.ThinkingSetting{Type: "default"}
		msg = "thinking reset to default"
	default:
		return fmt.Errorf("unknown thinking mode %q (want on, off, adaptive, or default)", args[0])
	}

	return r.applyThinking("/thinking "+val, setting, msg)
}

// cmdBudget shows or sets the thinking token budget.
func (r *run) cmdBudget(args []string) error {
	if len(args) == 0 {
		r.reportCommandData("/budget", "thinking: "+thinkingLabel(r.sess), r.sess.Config.Thinking, nil)
		return nil
	}

	if len(args) > 1 {
		return fmt.Errorf("usage: /budget [tokens|default]")
	}

	val := strings.ToLower(strings.TrimSpace(args[0]))
	if val == "default" {
		return r.applyThinking("/budget default", api.ThinkingSetting{Type: "default"}, "thinking reset to default")
	}

	tokens, err := strconv.Atoi(val)
	if err != nil || tokens <= 0 {
		return fmt.Errorf("invalid token budget %q (want positive integer or default)", args[0])
	}

	return r.applyThinking(
		"/budget "+val,
		api.ThinkingSetting{Type: "budget", Budget: tokens},
		fmt.Sprintf("thinking budget set to %d", tokens),
	)
}

func (r *run) applyThinking(cmd string, setting api.ThinkingSetting, summary string) error {
	sess, err := r.c.UpdateSession(r.ctx, r.sess.ID, api.UpdateSessionRequest{
		Config: api.SessionConfig{Thinking: &setting},
	})
	if err != nil {
		return err
	}

	if sess != nil {
		r.sess = sess
	}
	r.reportCommandData(cmd, summary, r.sess.Config.Thinking, nil)

	return nil
}

func thinkingLabel(sess *api.Session) string {
	t := sess.Config.Thinking
	defaulted := false

	if t == nil && sess.Model != nil {
		t = sess.Model.ThinkingDefault
		defaulted = true
	}

	if t == nil {
		return "provider default"
	}
	var desc string

	switch t.Type {
	case "effort":
		desc = t.Effort
	case "budget", "budget_tokens":
		desc = fmt.Sprintf("%d tokens", t.Budget)
	case "toggle":
		if t.Enabled {
			desc = "on"
		} else {
			desc = "off"
		}
	case "adaptive":
		desc = "adaptive"
	default:
		desc = t.Type
	}

	if defaulted {
		return "default (" + desc + ")"
	}

	return desc
}

// cmdLogin answers the REPL's /login (and its /auth, /signin aliases) in
// headless runs. Provider sign-in is interactive — it waits on a browser or a
// pasted redirect URL — which a script driving exec cannot supply, so the
// command never starts a flow and instead names the CLI subcommand built for
// exactly that job.
func (r *run) cmdLogin(args []string) error {
	provider := strings.TrimSpace(strings.Join(args, " "))
	if provider == "" {
		return fmt.Errorf(
			"provider sign-in is interactive; run `tasksmith auth login [--paste]` " +
				"(add a provider name when several OAuth providers exist)",
		)
	}

	return fmt.Errorf("provider sign-in is interactive; run `tasksmith auth login %s [--paste]`", provider)
}

// cmdUsage prints the session usage totals, or workspace quota snapshots when
// invoked as `/usage quotas`.
func (r *run) cmdUsage(args []string) error {
	if len(args) > 1 {
		return fmt.Errorf("usage: /usage [session|quotas]")
	}

	if len(args) == 1 {
		switch strings.ToLower(strings.TrimSpace(args[0])) {
		case "session":
		case "quota", "quotas":
			return r.cmdUsageQuotas()
		default:
			return fmt.Errorf("usage: /usage [session|quotas]")
		}
	}

	usage, err := r.c.SessionUsage(r.ctx, r.sess.ID)
	if err != nil {
		return err
	}
	t := usage.Totals
	var out strings.Builder
	fmt.Fprintf(&out, "calls: %d | tokens in/out: %s / %s | cache read/write: %s / %s | cost: %s",
		t.Calls,
		format.Tokens(int(t.Tokens.Input)), format.Tokens(int(t.Tokens.Output)),
		format.Tokens(int(t.Tokens.CacheRead)), format.Tokens(int(t.Tokens.CacheWrite)),
		format.FormatCostNano(t.CostNano, t.UnpricedCalls > 0))

	if t.QuotaCalls > 0 {
		fmt.Fprintf(&out, " | quota-billed calls: %d", t.QuotaCalls)
	}

	if r.sess.Model != nil && r.sess.Model.QuotaBilled {
		quota, qerr := r.c.GetModelQuota(r.ctx, r.sess.Model.ID)
		switch {
		case qerr != nil:
			qe := api.QuotaErrorFromError(qerr)
			fmt.Fprintf(&out, " | quota unavailable (%s)", formatQuotaErrorText(qe, r.sess.Model.Provider))
		case quota != nil:
			if b, ok := quota.Bottleneck(); ok {
				if b.Unlimited {
					out.WriteString(" | quota: unlimited")
				} else {
					pct := min(max(int(b.RemainingFraction*100), 0), 100)
					fmt.Fprintf(&out, " | quota: %d%% (%s)", pct, b.ID)
				}
			}
		}
	}

	if usage.Review != nil && usage.Review.Reviews > 0 {
		rev := usage.Review
		fmt.Fprintf(
			&out,
			" | permission reviews: %d (%d approved, %d deferred)",
			rev.Reviews,
			rev.Approved,
			rev.Deferred,
		)

		for _, p := range usage.Purposes {
			if p.Key == "permission_review" && p.Calls > 0 {
				fmt.Fprintf(
					&out,
					" | review inference: %d calls, %s tokens, %s",
					p.Calls,
					format.Tokens(int(p.Tokens.Total())),
					format.FormatCostNano(p.CostNano, p.UnpricedCalls > 0),
				)

				break
			}
		}
	}
	r.reportCommandData("/usage", out.String(), usage, nil)

	return nil
}

func (r *run) cmdUsageQuotas() error {
	snap, err := r.c.GetQuotaSnapshots(r.ctx)
	if err != nil {
		return err
	}

	text := formatQuotaSnapshotsText(snap)
	r.reportCommandData("/usage quotas", text, snap, nil)

	return nil
}

func formatQuotaSnapshotsText(snap *api.QuotaSnapshotResponse) string {
	if snap == nil || len(snap.Providers) == 0 {
		return "no quota-billed models in this workspace"
	}

	lines := make([]string, 0, len(snap.Providers))
	for _, p := range snap.Providers {
		head := p.Provider
		if p.Account != "" {
			head += " (" + p.Account + ")"
		}

		if p.Error != nil {
			lines = append(
				lines,
				fmt.Sprintf("%s: quota unavailable (%s)", head, formatQuotaErrorText(*p.Error, p.Provider)),
			)

			continue
		}

		if len(p.Buckets) == 0 {
			continue
		}

		bucketIDs := make([]string, 0, len(p.Buckets))
		for id := range p.Buckets {
			bucketIDs = append(bucketIDs, id)
		}
		slices.Sort(bucketIDs)

		parts := make([]string, 0, len(bucketIDs))
		for _, id := range bucketIDs {
			b := p.Buckets[id]
			if b.Unlimited {
				parts = append(parts, id+" unlimited")
				continue
			}

			pct := min(max(int(b.RemainingFraction*100), 0), 100)
			parts = append(parts, fmt.Sprintf("%s %d%%", id, pct))
		}
		lines = append(lines, fmt.Sprintf("%s: %s", head, strings.Join(parts, ", ")))
	}

	if len(lines) == 0 {
		return "no quota-billed models in this workspace"
	}

	return strings.Join(lines, "\n")
}

func formatExecQuotaHint(qe api.QuotaError, provider string) string {
	prov := strings.TrimSpace(provider)

	switch qe.Action {
	case api.QuotaActionSignIn:
		if prov != "" {
			return fmt.Sprintf("Run `tasksmith auth login %s`.", prov)
		}

		return "Run `tasksmith auth login`."
	case api.QuotaActionConfigure:
		return "Check provider configuration and credentials."
	case api.QuotaActionRetry:
		if qe.Kind == api.QuotaErrorNetwork {
			return "Check your network connection and retry."
		}

		return "Retry shortly."
	default:
		return ""
	}
}

func formatQuotaErrorText(e api.QuotaError, provider string) string {
	msg := strings.TrimRight(strings.TrimSpace(e.Message), ".")
	if msg == "" {
		msg = "quota error"
	}

	if hint := strings.TrimRight(strings.TrimSpace(formatExecQuotaHint(e, provider)), "."); hint != "" {
		return msg + " — " + hint
	}

	return msg
}

// cmdCompact triggers daemon-side context compaction as a turn.
func (r *run) cmdCompact(args []string) error {
	req := api.SendRequest{Compact: &api.CompactRequest{}}
	if len(args) > 0 {
		req.Compact.Focus = strings.Join(args, " ")
	}

	r.pendingSends++
	if err := r.c.Send(r.ctx, r.sess.ID, req); err != nil {
		r.pendingSends--
		return err
	}

	return nil
}

// cmdFork branches the active session into a new top-level session and
// rebinds the run to the fork: subsequent turns (jsonl mode) and the terminal
// result belong to the branch, while the source keeps its own history
// untouched. The daemon rejects forking a session with a turn in flight, and
// that conflict surfaces as a command error.
func (r *run) cmdFork(args []string) error {
	title := strings.TrimSpace(strings.Join(args, " "))

	forked, err := r.c.ForkSession(r.ctx, r.sess.ID, api.ForkSessionRequest{Title: title})
	if err != nil {
		return err
	}
	r.sess = forked
	r.started = time.Now()

	r.startCursor = client.NewCursor()
	if r.watchCancel != nil {
		r.rebindMainWatch()
	}
	r.reportCommandData("/fork", fmt.Sprintf("forked session %s as %q.", forked.ID, forked.Title), forked, nil)

	return nil
}

// modelLabel renders a model's display label.
func modelLabel(m *api.Model) string {
	if m == nil {
		return ""
	}

	if m.Label != "" {
		return m.Label
	}

	if m.Name != "" {
		return m.Name
	}

	return m.ID
}
