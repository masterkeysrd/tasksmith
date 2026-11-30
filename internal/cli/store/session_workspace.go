package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
)

// draftSandboxMode predicts the sandbox backend a draft session will get:
// an explicit local request is always honored, otherwise the workspace's
// host default (native when the kernel backend is available).
func (s *Store) draftSandboxMode() api.SandboxMode {
	s.sessMu.Lock()
	requested := api.SandboxMode(strings.ToLower(strings.TrimSpace(string(s.activeOpts.Sandbox))))
	wsMode := s.workspaceSandboxMode
	s.sessMu.Unlock()

	if requested == api.SandboxLocal {
		return api.SandboxLocal
	}

	if wsMode != "" {
		return wsMode
	}

	return api.SandboxNative
}

// loadSessionUsage fetches the persisted usage of a session so that totals
// are available before the first usage_updated event arrives.
func (s *Store) loadSessionUsage(parent context.Context, c *client.Client, sessionID string) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()

	usage, err := c.SessionUsage(ctx, sessionID)
	if err != nil || parent.Err() != nil {
		return
	}
	s.SetUsage(usage)
}

// refreshQuotaSoon schedules one background quota fetch for a subscription-billed
// model that has no reading yet. The guard lives inside the goroutine so the
// caller never holds a lock, and loadModelQuota re-checks the active model so
// a busy session_updated stream never stacks duplicate requests.
func (s *Store) refreshQuotaSoon(c *client.Client) {
	if c == nil {
		return
	}
	s.sessMu.Lock()
	if s.activeClient != c {
		s.sessMu.Unlock()
		return
	}
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()
	lc.goRun(func(ctx context.Context) {
		s.loadModelQuota(ctx, c)
	})
}

// loadModelQuota fetches the active model's quota once so the status line can
// show a subscription window before the first turn pushes an update. Models
// billed per token are skipped: they have no window to show. When another
// read is already in flight (typically for a model the user just switched
// away from), this waits briefly for it to finish and then fetches for the
// current model, so a fast model switch never leaves the new window blank.
func (s *Store) loadModelQuota(parent context.Context, c *client.Client) {
	claimed := false
	for attempt := 0; attempt < 40 && !claimed; attempt++ {
		if parent.Err() != nil {
			return
		}

		state := s.GetSession()
		if !state.ModelQuotaBilled || state.Quota != nil || state.ActiveModelID() == "" {
			return
		}
		s.quotaPrefetchMu.Lock()
		if !s.quotaPrefetchInFlight {
			s.quotaPrefetchInFlight = true
			claimed = true
		}
		s.quotaPrefetchMu.Unlock()

		if !claimed {
			select {
			case <-parent.Done():
				return
			case <-time.After(125 * time.Millisecond):
			}
		}
	}

	if !claimed {
		return
	}

	defer func() {
		s.quotaPrefetchMu.Lock()
		s.quotaPrefetchInFlight = false
		s.quotaPrefetchMu.Unlock()
	}()

	if parent.Err() != nil {
		return
	}

	state := s.GetSession()
	if !state.ModelQuotaBilled || state.Quota != nil {
		return
	}

	id := state.ActiveModelID()
	if id == "" {
		return
	}

	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()

	quota, err := c.GetModelQuota(ctx, id)
	if err != nil || quota == nil || parent.Err() != nil {
		return
	}
	s.SetQuota(*quota)
}

// SetUsage stores usage as the active session's usage when it belongs to that session.
func (s *Store) SetUsage(usage api.SessionUsage) {
	s.session.Set(func(state SessionState) SessionState {
		if state.Session != nil && state.Session.ID == usage.SessionID {
			state.Usage = usage
		}

		return state
	})
}

// UsageTotals is the comparable subset of session usage shown in the status line.
type UsageTotals struct {
	Calls         int64
	UnpricedCalls int64
	QuotaCalls    int64
	CostNano      int64
	InputTokens   int64
	OutputTokens  int64
}

// UseUsageTotals subscribes a component to the active session's usage totals.
func UseUsageTotals() UsageTotals {
	return UseSession(func(s SessionState) UsageTotals {
		t := s.Usage.Totals

		return UsageTotals{
			Calls:         t.Calls,
			UnpricedCalls: t.UnpricedCalls,
			QuotaCalls:    t.QuotaCalls,
			CostNano:      t.CostNano,
			InputTokens:   t.Tokens.Input,
			OutputTokens:  t.Tokens.Output,
		}
	})
}

// SetQuota records a quota reading for the active session's model. A reading
// for a different model is ignored, since showing another model's window would
// be a false fact.
func (s *Store) SetQuota(quota api.ModelQuota) {
	s.session.Set(func(state SessionState) SessionState {
		if id := state.ActiveModelID(); id != "" && quota.Model != "" && id != quota.Model {
			return state
		}
		reading := quota
		state.Quota = &reading

		return state
	})
}

// QuotaState is the comparable snapshot of the active model's bottleneck
// quota bucket shown in the status line.
type QuotaState struct {
	Known    bool
	BucketID string
	// RemainingPct is whole percent of the window still available (0-100).
	RemainingPct int
	Unlimited    bool
	// ResetAt is when the window refills; zero when the provider did not say.
	ResetAt time.Time
	// Account is the authenticated identity behind the window, when known.
	Account string
}

// UseQuota subscribes a component to the active model's bottleneck quota reading.
func UseQuota() QuotaState {
	return UseSession(func(s SessionState) QuotaState {
		if !s.ModelQuotaBilled || s.Quota == nil {
			return QuotaState{}
		}

		bucket, ok := s.Quota.Bottleneck()
		if !ok {
			return QuotaState{}
		}

		pct := quotaPercent(bucket.RemainingFraction)
		if bucket.Unlimited {
			pct = 100
		}

		var resetAt time.Time
		if bucket.ResetAt != nil {
			resetAt = *bucket.ResetAt
		}

		return QuotaState{
			Known:        true,
			BucketID:     bucket.ID,
			RemainingPct: pct,
			Unlimited:    bucket.Unlimited,
			ResetAt:      resetAt,
			Account:      s.Quota.Account,
		}
	})
}

// GetQuota returns the active model's latest quota reading, or nil.
func (s *Store) GetQuota() *api.ModelQuota {
	return s.GetSession().Quota
}

// quotaPercent clamps a remaining fraction to a whole percentage.
func quotaPercent(fraction float64) int {
	pct := int(fraction * 100)
	return min(max(pct, 0), 100)
}

// GetUsage returns the active session's usage snapshot.
func (s *Store) GetUsage() api.SessionUsage {
	return s.GetSession().Usage
}

// NextPermissionMode returns the next permission mode in the cycle sequence:
// default -> accept_edits -> plan -> ask -> auto -> default.
func NextPermissionMode(current api.PermissionMode) api.PermissionMode {
	switch current {
	case "", api.ModeDefault:
		return api.ModeAcceptEdits
	case api.ModeAcceptEdits:
		return api.ModePlan
	case api.ModePlan:
		return api.ModeAsk
	case api.ModeAsk:
		return api.ModeAuto
	default:
		return api.ModeDefault
	}
}

// CycleMode atomically advances to the next permission mode in sequence and returns the new mode.
func (s *Store) CycleMode() api.PermissionMode {
	next := NextPermissionMode(s.GetSession().Config.Mode)
	s.SetMode(next)

	return next
}

// SetSessionMode updates the permission mode in SessionState without syncing to the daemon.
func (s *Store) SetSessionMode(mode api.PermissionMode) {
	if mode == "" {
		mode = api.ModeDefault
	}
	s.session.Set(func(state SessionState) SessionState {
		state.Config.Mode = mode
		if state.Session != nil {
			state.Session.Config.Mode = mode
		}

		return state
	})
}

// SetMode updates the active permission mode immediately and debounces syncing to the daemon.
func (s *Store) SetMode(mode api.PermissionMode) {
	if mode == "" {
		mode = api.ModeDefault
	}
	var sessID string
	s.session.Set(func(state SessionState) SessionState {
		state.Config.Mode = mode
		if state.Session != nil {
			sessID = state.Session.ID
		}

		return state
	})

	if sessID != "" {
		s.sessMu.Lock()
		defer s.sessMu.Unlock()
		s.cancelModeDebounceLocked()

		c := s.activeClient
		if c == nil {
			return
		}
		lc := s.ensureLifecycleLocked()
		targetSessID := sessID
		s.modeDebounceTimer = time.AfterFunc(s.modeDebounceDelay, func() {
			lc.goRun(func(ctx context.Context) {
				s.sessMu.Lock()
				cl := s.activeClient
				sameLifecycle := s.activeLifecycle == lc
				s.sessMu.Unlock()

				if cl == nil || !sameLifecycle {
					return
				}

				current := s.GetSession()
				if current.Session == nil || current.Session.ID != targetSessID {
					return
				}
				currentMode := cmp.Or(current.Config.Mode, api.ModeDefault)

				persistedMode := cmp.Or(current.Session.Config.Mode, api.ModeDefault)
				if currentMode == persistedMode {
					return
				}

				updated, err := cl.UpdateSession(ctx, targetSessID, api.UpdateSessionRequest{
					Config: api.SessionConfig{Mode: currentMode},
				})
				if err == nil && updated != nil && ctx.Err() == nil {
					s.session.Set(func(state SessionState) SessionState {
						if state.Session != nil && state.Session.ID == targetSessID {
							state.Session.Config.Mode = currentMode
						}

						return state
					})
				}
			})
		})
	}
}

// SetModelInfo sets the display model label and reasoning effort.
func (s *Store) SetModelInfo(label, thinking string) {
	s.session.Set(func(state SessionState) SessionState {
		state.ModelLabel = label
		state.Thinking = thinking
		state.Ready = true

		return state
	})
}

// SetSessionModelInfo records a resolved model: its identifier, display label,
// and reasoning effort. The identifier is what lets `/model` highlight the
// active row even when no model was selected explicitly.
func (s *Store) SetSessionModelInfo(model *api.Model, setting *api.ThinkingSetting) {
	label, thinking := modelDisplay(model, setting)
	s.session.Set(func(snapshot SessionState) SessionState {
		quotaBilled := model != nil && model.QuotaBilled
		if quotaBilled != snapshot.ModelQuotaBilled || quotaBilled && modelIdentifier(model) != snapshot.ModelID {
			snapshot.Quota = nil
		}
		snapshot.ModelQuotaBilled = quotaBilled
		snapshot.Model = model
		snapshot.ModelID = modelIdentifier(model)
		snapshot.ModelLabel = label
		snapshot.Thinking = thinking
		snapshot.Ready = true

		return snapshot
	})

	if state := s.GetSession(); state.ModelQuotaBilled && state.Quota == nil {
		s.sessMu.Lock()
		c := s.activeClient
		s.sessMu.Unlock()
		s.refreshQuotaSoon(c)
	}
}

// SetActiveModelID records the identifier of the model the current label refers
// to, for updates that carry an identifier but no model description.
func (s *Store) SetActiveModelID(id string) {
	s.session.Set(func(state SessionState) SessionState {
		state.ModelID = strings.TrimSpace(id)
		if modelIdentifier(state.Model) != state.ModelID {
			state.Model = nil
		}

		return state
	})
}

func modelIdentifier(model *api.Model) string {
	if model == nil {
		return ""
	}

	return strings.TrimSpace(model.ID)
}

// SetSessionAgent updates the active agent name in SessionState.
func (s *Store) SetSessionAgent(agent string) {
	s.session.Set(func(state SessionState) SessionState {
		state.Config.Agent = agent
		if state.Session != nil {
			state.Session.Config.Agent = agent
		}

		return state
	})
}

// effectiveToolAgent returns the agent whose tool statuses should be cached:
// the active session's agent, falling back to the draft config agent and then
// the workspace default agent.
func (s *Store) effectiveToolAgent() string {
	st := s.GetSession()
	if agent := strings.TrimSpace(st.Config.Agent); agent != "" {
		return agent
	}

	return strings.TrimSpace(s.GetApp().DefaultAgent)
}

// RefreshWorkspaceTools fetches the workspace tools classified for agent using
// the active client and caches them in AppState. It returns the number of
// cached tools, and is a no-op when the cache already holds tools for that
// agent.
func (s *Store) RefreshWorkspaceTools(ctx context.Context, agent string) (int, error) {
	return s.refreshWorkspaceToolsForce(ctx, s.Client(), agent, false)
}

// ForceRefreshWorkspaceTools refetches tools for the effective agent and
// replaces the AppState cache even when it already looks fresh. Use it after a
// daemon-side mutation (such as enabling or disabling a tool) whose response is
// not agent-classified.
func (s *Store) ForceRefreshWorkspaceTools(ctx context.Context) (int, error) {
	return s.refreshWorkspaceToolsForce(ctx, s.Client(), s.effectiveToolAgent(), true)
}

// refreshWorkspaceTools fetches the workspace tools classified for agent and
// caches them in AppState. The fetch is skipped when the cache already holds
// tools for the same agent, unless force is true.
func (s *Store) refreshWorkspaceTools(ctx context.Context, c *client.Client, agent string) {
	_, _ = s.refreshWorkspaceToolsForce(ctx, c, agent, false)
}

func (s *Store) refreshWorkspaceToolsForce(
	ctx context.Context,
	c *client.Client,
	agent string,
	force bool,
) (int, error) {
	if c == nil {
		return 0, errors.New("no daemon connection")
	}
	// The recorded agent plus the fetched flag form the freshness key: an empty
	// toolset is a valid cached result and must not trigger a re-fetch.
	if appState := s.GetApp(); !force && appState.ToolsFetched && appState.ToolsAgent == agent {
		return 0, nil
	}

	tools, err := c.ListTools(ctx, agent)
	if err != nil {
		if agent == "" {
			return 0, err
		}
		// An agent the daemon no longer resolves would otherwise leave the tool
		// browser empty, so fall back to the unclassified workspace listing while
		// still marking the cache as belonging to the requested agent.
		unscoped, fallbackErr := c.ListTools(ctx, "")
		if fallbackErr != nil {
			return 0, err
		}
		tools = unscoped
	}
	s.SetWorkspaceTools(tools, agent)

	return len(tools), nil
}

// DefaultAgent returns the default agent configured at startup.
func (s *Store) DefaultAgent() string {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()

	return s.activeOpts.Agent
}

// DefaultModel returns the default model configured at startup.
func (s *Store) DefaultModel() string {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()

	return s.activeOpts.Model
}

// ActiveModelSupports reports whether the active (or draft) session model
// supports the requested input modality ("image", "pdf", "audio"), returning the
// model ID for notices when explicitly unsupported. Models with unknown
// modalities (nil InputModalities) report supported=true.
func (s *Store) ActiveModelSupports(mod string) (modelID string, supported bool) {
	st := s.GetSession()

	m := st.Model
	if st.Session != nil && st.Session.Model != nil {
		m = st.Session.Model
	}

	if m == nil {
		return st.ActiveModelID(), true
	}

	if m.Capabilities.InputModalities != nil && !slices.Contains(m.Capabilities.InputModalities, mod) {
		return m.ID, false
	}

	return m.ID, true
}

// SetModel updates the model for the session, either via daemon API or in draft config.
func (s *Store) SetModel(modelID string) {
	s.setModel(modelID, false)
}

// ForceSetModel updates the model for the session, omitting any unsupported
// historical media descriptors on future turns when switching drops modalities.
func (s *Store) ForceSetModel(modelID string) {
	s.setModel(modelID, true)
}

func (s *Store) setModel(modelID string, force bool) {
	st := s.GetSession()
	s.sessMu.Lock()
	c := s.activeClient
	ctx := s.activeCtx
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	if st.Session != nil && st.Session.ID != "" {
		if c == nil {
			return
		}
		lc.goRun(func(ctx context.Context) {
			updated, err := c.UpdateSession(ctx, st.Session.ID, api.UpdateSessionRequest{
				Config: api.SessionConfig{Model: modelID},
				Force:  force,
			})
			if err != nil {
				if ctx.Err() != nil {
					return
				}

				if apiErr, ok := client.IsCapabilityMismatch(err); ok {
					model, missing, _ := apiErr.CapabilityMismatch()
					s.EnqueueSlot(SlotItem{
						Kind: SlotKindModelSwitch,
						Data: ModelSwitchRequest{
							Model:             cmp.Or(model, modelID),
							MissingModalities: slices.Clone(missing),
						},
					})

					return
				}
				s.AppendError("Error", err.Error())

				return
			}

			if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
				return
			}
			s.SetSession(updated)
			s.showSessionDiagnostics(updated, false)
		})

		return
	}

	if st.Config.Model != modelID && st.Config.Thinking != nil {
		s.AppendNotice("Thinking override cleared after changing the model.")
	}
	s.session.Set(func(state SessionState) SessionState {
		if state.Config.Model != modelID && state.Config.Thinking != nil {
			state.Config.Thinking = nil
		}
		state.Config.Model = modelID

		return state
	})

	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	cfg := s.GetSession().Config
	s.updateDraftModel(ctx, c, cfg)
	s.AppendCommandOutput("/model "+modelID, "Model set to "+modelID)
}

// SetAgent updates the agent for the session, either via daemon API or in draft config.
func (s *Store) SetAgent(agentName string) {
	st := s.GetSession()
	s.sessMu.Lock()
	c := s.activeClient
	ctx := s.activeCtx
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	if st.Session != nil && st.Session.ID != "" {
		if c == nil {
			return
		}
		lc.goRun(func(ctx context.Context) {
			updated, err := c.UpdateSession(ctx, st.Session.ID, api.UpdateSessionRequest{
				Config: api.SessionConfig{Agent: agentName},
			})
			if err != nil {
				if ctx.Err() == nil {
					s.AppendError("Error", err.Error())
				}

				return
			}

			if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
				return
			}
			s.SetSession(updated)
			s.showSessionDiagnostics(updated, false)
		})

		return
	}

	s.session.Set(func(state SessionState) SessionState {
		state.Config.Agent = agentName
		return state
	})

	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	cfg := s.GetSession().Config
	s.updateDraftModel(ctx, c, cfg)
	s.AppendCommandOutput("/agent "+agentName, "Agent set to "+agentName)
}

func modelDisplay(model *api.Model, setting *api.ThinkingSetting) (string, string) {
	label, thinking := "default", ThinkingProviderDefault
	if model != nil {
		label = cmp.Or(
			strings.TrimSpace(model.Label),
			strings.TrimSpace(model.Name),
			strings.TrimSpace(model.ID),
			label,
		)
		if resolved := ModelThinkingDefault(model); resolved != nil {
			thinking = thinkingDisplay(resolved)
		}
	}

	if setting != nil {
		thinking = thinkingDisplay(setting)
	}

	return label, thinking
}

// ModelThinkingDefault reports the thinking a model applies without any session
// or agent override. The daemon resolves this into ThinkingDefault; the scan of
// declared capabilities keeps the status line correct when it does not.
func ModelThinkingDefault(model *api.Model) *api.ThinkingSetting {
	if model.ThinkingDefault != nil {
		return model.ThinkingDefault
	}

	for _, option := range model.Thinking {
		if option.IsDefault {
			return thinkingCapabilityDefault(option)
		}
	}

	for _, option := range model.Thinking {
		if option.Type == "effort" && option.Default != "" {
			return &api.ThinkingSetting{Type: "effort", Effort: option.Default}
		}
	}

	return nil
}

func thinkingCapabilityDefault(option api.ThinkingCapability) *api.ThinkingSetting {
	switch option.Type {
	case "effort":
		if option.Default == "" {
			return nil
		}

		return &api.ThinkingSetting{Type: "effort", Effort: option.Default}
	case "budget", "budget_tokens":
		budget, err := strconv.Atoi(option.Default)
		if err != nil || budget <= 0 {
			budget = option.Min
		}

		if budget <= 0 {
			return nil
		}

		return &api.ThinkingSetting{Type: "budget", Budget: budget}
	case "toggle":
		if option.Default == "false" {
			return nil
		}

		return &api.ThinkingSetting{Type: "toggle", Enabled: true}
	case "adaptive":
		return &api.ThinkingSetting{Type: "adaptive"}
	}

	return nil
}

// RefreshDraftModelPreview re-resolves the draft session's model preview
// against the daemon. Callers use it after workspace mutations (providers,
// aliases) so the composer badge tracks the patched manifests before the
// first turn creates a real session.
func (s *Store) RefreshDraftModelPreview(ctx context.Context) {
	state := s.GetSession()
	if state.Session != nil {
		return
	}
	s.updateDraftModel(ctx, s.Client(), state.Config)
}

func (s *Store) updateDraftModel(ctx context.Context, c *client.Client, cfg api.SessionConfig) {
	var model *api.Model

	if c != nil {
		if preview, _ := c.PreviewSession(ctx, api.PreviewSessionRequest{Config: cfg}); preview != nil {
			model = preview.Model
		}
	}
	label, thinking := modelDisplay(model, cfg.Thinking)
	quotaBilled := model != nil && model.QuotaBilled
	s.session.Set(func(snapshot SessionState) SessionState {
		if snapshot.Session == nil && snapshot.Config.Agent == cfg.Agent && snapshot.Config.Model == cfg.Model &&
			reflect.DeepEqual(snapshot.Config.Thinking, cfg.Thinking) {
			if quotaBilled != snapshot.ModelQuotaBilled || (quotaBilled && modelIdentifier(model) != snapshot.ModelID) {
				snapshot.Quota = nil
			}
			snapshot.ModelQuotaBilled = quotaBilled
			snapshot.Model = model
			snapshot.ModelID = modelIdentifier(model)
			snapshot.ModelLabel, snapshot.Thinking = label, thinking
			snapshot.Context = api.ContextState{}
		}

		return snapshot
	})

	if state := s.GetSession(); state.ModelQuotaBilled && state.Quota == nil {
		s.refreshQuotaSoon(c)
	}
}

const workspaceTrustSlot = "workspace-trust"

func (s *Store) updateRestriction(
	ctx context.Context,
	c *client.Client,
	lc *sessionLifecycle,
	restricted, prompt bool,
	status *api.WorkspaceStatus,
) {
	if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
		return
	}

	if !restricted {
		s.RemoveSlot(workspaceTrustSlot)
	}

	if !s.SetWorkspaceRestricted(restricted) || !restricted || !prompt || s.GetOnboarding().Active {
		return
	}

	if status == nil {
		var err error

		status, err = c.GetWorkspaceStatus(ctx)
		if err != nil {
			s.AppendWarning("Could not load workspace trust details: " + err.Error())
			return
		}
	}

	if ctx.Err() == nil && s.isActiveLifecycle(lc) && s.GetApp().IsRestricted && !s.GetOnboarding().Active {
		s.EnqueueSlot(SlotItem{ID: workspaceTrustSlot, Kind: SlotKindTrust, Data: *status})
	}
}

func (s *Store) DismissWorkspaceTrust() {
	s.RemoveSlot(workspaceTrustSlot)
}

func (s *Store) TrustWorkspace(
	ctx context.Context,
	c *client.Client,
	scope api.TrustScope,
	reviewed api.WorkspaceStatus,
) error {
	target := c

	if scope == api.TrustScopeParent {
		base := strings.TrimSpace(reviewed.Path)
		if base == "" {
			base = filepath.Clean(c.CWD())
		}
		target = c.WithCWD(filepath.Dir(base))
	}

	if err := target.TrustWorkspace(ctx, scope); err != nil {
		return err
	}

	if scope == api.TrustScopeParent && reviewed.FingerprintChanged {
		current, err := c.GetWorkspaceStatus(ctx)
		if err != nil {
			return err
		}

		if current.IsTrusted && current.FingerprintChanged && current.Path == reviewed.Path &&
			reflect.DeepEqual(current.Executables, reviewed.Executables) {
			if err := c.TrustWorkspace(ctx, api.TrustScopeFolder); err != nil {
				return fmt.Errorf("parent trusted, but could not renew the reviewed folder grant: %w", err)
			}
		}
	}

	if err := s.refreshWorkspace(ctx, c); err != nil {
		return err
	}

	if s.GetApp().IsRestricted {
		return errors.New(
			"workspace is still restricted; review the folder's executable configuration before trusting this folder",
		)
	}

	return nil
}

func (s *Store) RevokeTrust(ctx context.Context) error {
	c := s.Client()
	if err := c.RevokeTrust(ctx); err != nil {
		return err
	}

	return s.refreshWorkspace(ctx, c)
}

// ReloadWorkspace instructs the daemon to reload workspace resources from disk
// and refreshes AppState with updated skills and commands.
func (s *Store) ReloadWorkspace(ctx context.Context) error {
	c := s.Client()
	if err := c.ReloadWorkspace(ctx); err != nil {
		return err
	}

	return s.refreshWorkspace(ctx, c)
}

func (s *Store) refreshWorkspace(ctx context.Context, c *client.Client) error {
	s.sessMu.Lock()
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	if sks, err := c.ListSkills(ctx); err == nil {
		s.SetWorkspaceSkills(sks)
	}

	if rules, err := c.ListRules(ctx); err == nil {
		s.SetWorkspaceRules(rules)
	}

	if ags, err := c.ListAgents(ctx); err == nil {
		s.SetWorkspaceAgents(ags)
	}

	if cmds, err := c.ListCommands(ctx); err == nil {
		s.SetWorkspaceCommands(cmds)
	}

	ws, err := c.GetWorkspace(ctx)
	if err != nil {
		return fmt.Errorf("refresh workspace: %w", err)
	}
	s.updateRestriction(ctx, c, lc, ws.IsRestricted, true, nil)
	s.SetWorkspaceWarnings(ws.Warnings, ws.SandboxWarnings...)
	s.sessMu.Lock()
	s.workspaceSandboxMode = api.SandboxMode(strings.ToLower(strings.TrimSpace(string(ws.SandboxMode))))
	s.sessMu.Unlock()
	s.SetDefaultAgent(strings.TrimSpace(ws.DefaultAgent))
	// A reload re-syncs MCP connections, so health captured before it is stale.
	if servers, err := c.ListMCPs(ctx); err == nil {
		s.SetWorkspaceMCPServers(servers)
		s.watchMCPSettlement(ctx, c, servers, lc)
	}

	state := s.GetSession()
	if state.Session == nil {
		s.updateDraftModel(ctx, c, state.Config)
	} else if updated, err := c.GetSession(ctx, state.Session.ID); err == nil && updated != nil {
		s.SetSession(updated)
	}
	_, _ = s.refreshWorkspaceToolsForce(ctx, c, s.effectiveToolAgent(), true)

	return nil
}

func SetUsage(usage api.SessionUsage) { defaultStore.SetUsage(usage) }

func SetQuota(quota api.ModelQuota) { defaultStore.SetQuota(quota) }

func GetQuota() *api.ModelQuota { return defaultStore.GetQuota() }

func GetUsage() api.SessionUsage { return defaultStore.GetUsage() }

func CycleMode() api.PermissionMode { return defaultStore.CycleMode() }

func SetSessionMode(mode api.PermissionMode) { defaultStore.SetSessionMode(mode) }

func SetMode(mode api.PermissionMode) { defaultStore.SetMode(mode) }

func SetModelInfo(label, thinking string) { defaultStore.SetModelInfo(label, thinking) }

func SetSessionModelInfo(model *api.Model, setting *api.ThinkingSetting) {
	defaultStore.SetSessionModelInfo(model, setting)
}

func SetActiveModelID(id string) { defaultStore.SetActiveModelID(id) }

func SetSessionAgent(agent string) { defaultStore.SetSessionAgent(agent) }

func RefreshWorkspaceTools(ctx context.Context, agent string) (int, error) {
	return defaultStore.RefreshWorkspaceTools(ctx, agent)
}

func ForceRefreshWorkspaceTools(ctx context.Context) (int, error) {
	return defaultStore.ForceRefreshWorkspaceTools(ctx)
}

func DefaultAgent() string { return defaultStore.DefaultAgent() }

func DefaultModel() string { return defaultStore.DefaultModel() }

func ActiveModelSupports(mod string) (modelID string, supported bool) {
	return defaultStore.ActiveModelSupports(mod)
}

func SetModel(modelID string) { defaultStore.SetModel(modelID) }

func ForceSetModel(modelID string) { defaultStore.ForceSetModel(modelID) }

func SetAgent(agentName string) { defaultStore.SetAgent(agentName) }

func RefreshDraftModelPreview(ctx context.Context) { defaultStore.RefreshDraftModelPreview(ctx) }

func DismissWorkspaceTrust() { defaultStore.DismissWorkspaceTrust() }

func TrustWorkspace(ctx context.Context, c *client.Client, scope api.TrustScope, reviewed api.WorkspaceStatus) error {
	return defaultStore.TrustWorkspace(ctx, c, scope, reviewed)
}

func RevokeTrust(ctx context.Context) error { return defaultStore.RevokeTrust(ctx) }

func ReloadWorkspace(ctx context.Context) error { return defaultStore.ReloadWorkspace(ctx) }
