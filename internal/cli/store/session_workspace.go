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
	"sync"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
)

// draftSandboxMode predicts the sandbox backend a draft session will get:
// an explicit local request is always honored, otherwise the workspace's
// host default (native when the kernel backend is available).
func draftSandboxMode() api.SandboxMode {
	sessMu.Lock()
	requested := api.SandboxMode(strings.ToLower(strings.TrimSpace(string(activeOpts.Sandbox))))
	wsMode := workspaceSandboxMode
	sessMu.Unlock()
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
func loadSessionUsage(parent context.Context, c *client.Client, sessionID string) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	usage, err := c.SessionUsage(ctx, sessionID)
	if err != nil || parent.Err() != nil {
		return
	}
	SetUsage(usage)
}

// quotaPrefetchMu guards the in-flight flag so a model switch or a busy
// session_updated stream never stacks duplicate quota requests.
var quotaPrefetchMu sync.Mutex
var quotaPrefetchInFlight bool

// refreshQuotaSoon schedules one background quota fetch for a subscription-billed
// model that has no reading yet. The guard lives inside the goroutine so the
// caller never holds a lock, and loadModelQuota re-checks the active model so
// a busy session_updated stream never stacks duplicate requests.
func refreshQuotaSoon(c *client.Client) {
	if c == nil {
		return
	}
	sessMu.Lock()
	if activeClient != c {
		sessMu.Unlock()
		return
	}
	lc := ensureLifecycleLocked()
	sessMu.Unlock()
	lc.goRun(func(ctx context.Context) {
		loadModelQuota(ctx, c)
	})
}

// loadModelQuota fetches the active model's quota once so the status line can
// show a subscription window before the first turn pushes an update. Models
// billed per token are skipped: they have no window to show. When another
// read is already in flight (typically for a model the user just switched
// away from), this waits briefly for it to finish and then fetches for the
// current model, so a fast model switch never leaves the new window blank.
func loadModelQuota(parent context.Context, c *client.Client) {
	claimed := false
	for attempt := 0; attempt < 40 && !claimed; attempt++ {
		if parent.Err() != nil {
			return
		}
		state := GetSession()
		if !state.ModelQuotaBilled || state.Quota != nil || state.ActiveModelID() == "" {
			return
		}
		quotaPrefetchMu.Lock()
		if !quotaPrefetchInFlight {
			quotaPrefetchInFlight = true
			claimed = true
		}
		quotaPrefetchMu.Unlock()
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
		quotaPrefetchMu.Lock()
		quotaPrefetchInFlight = false
		quotaPrefetchMu.Unlock()
	}()

	if parent.Err() != nil {
		return
	}
	state := GetSession()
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
	SetQuota(*quota)
}

// SetUsage stores usage as the active session's usage when it belongs to that session.
func SetUsage(usage api.SessionUsage) {
	session.Set(func(s SessionState) SessionState {
		if s.Session != nil && s.Session.ID == usage.SessionID {
			s.Usage = usage
		}
		return s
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
		return UsageTotals{Calls: t.Calls, UnpricedCalls: t.UnpricedCalls, QuotaCalls: t.QuotaCalls, CostNano: t.CostNano, InputTokens: t.Tokens.Input, OutputTokens: t.Tokens.Output}
	})
}

// SetQuota records a quota reading for the active session's model. A reading
// for a different model is ignored, since showing another model's window would
// be a false fact.
func SetQuota(quota api.ModelQuota) {
	session.Set(func(s SessionState) SessionState {
		if id := s.ActiveModelID(); id != "" && quota.Model != "" && id != quota.Model {
			return s
		}
		reading := quota
		s.Quota = &reading
		return s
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
func GetQuota() *api.ModelQuota {
	return GetSession().Quota
}

// quotaPercent clamps a remaining fraction to a whole percentage.
func quotaPercent(fraction float64) int {
	pct := int(fraction * 100)
	return min(max(pct, 0), 100)
}

// GetUsage returns the active session's usage snapshot.
func GetUsage() api.SessionUsage {
	return GetSession().Usage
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
func CycleMode() api.PermissionMode {
	next := NextPermissionMode(GetSession().Config.Mode)
	SetMode(next)
	return next
}

// SetSessionMode updates the permission mode in SessionState without syncing to the daemon.
func SetSessionMode(mode api.PermissionMode) {
	if mode == "" {
		mode = api.ModeDefault
	}
	session.Set(func(s SessionState) SessionState {
		s.Config.Mode = mode
		if s.Session != nil {
			s.Session.Config.Mode = mode
		}
		return s
	})
}

// SetMode updates the active permission mode immediately and debounces syncing to the daemon.
func SetMode(mode api.PermissionMode) {
	if mode == "" {
		mode = api.ModeDefault
	}
	var sessID string
	session.Set(func(s SessionState) SessionState {
		s.Config.Mode = mode
		if s.Session != nil {
			sessID = s.Session.ID
		}
		return s
	})
	if sessID != "" {
		sessMu.Lock()
		defer sessMu.Unlock()
		cancelModeDebounceLocked()
		c := activeClient
		if c == nil {
			return
		}
		lc := ensureLifecycleLocked()
		targetSessID := sessID
		modeDebounceTimer = time.AfterFunc(modeDebounceDelay, func() {
			lc.goRun(func(ctx context.Context) {
				sessMu.Lock()
				cl := activeClient
				sameLifecycle := activeLifecycle == lc
				sessMu.Unlock()
				if cl == nil || !sameLifecycle {
					return
				}
				current := GetSession()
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
					session.Set(func(s SessionState) SessionState {
						if s.Session != nil && s.Session.ID == targetSessID {
							s.Session.Config.Mode = currentMode
						}
						return s
					})
				}
			})
		})
	}
}

// SetModelInfo sets the display model label and reasoning effort.
func SetModelInfo(label, thinking string) {
	session.Set(func(s SessionState) SessionState {
		s.ModelLabel = label
		s.Thinking = thinking
		s.Ready = true
		return s
	})
}

// SetSessionModelInfo records a resolved model: its identifier, display label,
// and reasoning effort. The identifier is what lets `/model` highlight the
// active row even when no model was selected explicitly.
func SetSessionModelInfo(model *api.Model, setting *api.ThinkingSetting) {
	label, thinking := modelDisplay(model, setting)
	session.Set(func(s SessionState) SessionState {
		quotaBilled := model != nil && model.QuotaBilled
		if quotaBilled != s.ModelQuotaBilled || quotaBilled && modelIdentifier(model) != s.ModelID {
			s.Quota = nil
		}
		s.ModelQuotaBilled = quotaBilled
		s.Model = model
		s.ModelID = modelIdentifier(model)
		s.ModelLabel = label
		s.Thinking = thinking
		s.Ready = true
		return s
	})
	if state := GetSession(); state.ModelQuotaBilled && state.Quota == nil {
		sessMu.Lock()
		c := activeClient
		sessMu.Unlock()
		refreshQuotaSoon(c)
	}
}

// SetActiveModelID records the identifier of the model the current label refers
// to, for updates that carry an identifier but no model description.
func SetActiveModelID(id string) {
	session.Set(func(s SessionState) SessionState {
		s.ModelID = strings.TrimSpace(id)
		if modelIdentifier(s.Model) != s.ModelID {
			s.Model = nil
		}
		return s
	})
}

func modelIdentifier(model *api.Model) string {
	if model == nil {
		return ""
	}
	return strings.TrimSpace(model.ID)
}

// SetSessionAgent updates the active agent name in SessionState.
func SetSessionAgent(agent string) {
	session.Set(func(s SessionState) SessionState {
		s.Config.Agent = agent
		if s.Session != nil {
			s.Session.Config.Agent = agent
		}
		return s
	})
}

// effectiveToolAgent returns the agent whose tool statuses should be cached:
// the active session's agent, falling back to the draft config agent and then
// the workspace default agent.
func effectiveToolAgent() string {
	st := GetSession()
	if agent := strings.TrimSpace(st.Config.Agent); agent != "" {
		return agent
	}
	return strings.TrimSpace(GetApp().DefaultAgent)
}

// RefreshWorkspaceTools fetches the workspace tools classified for agent using
// the active client and caches them in AppState. It returns the number of
// cached tools, and is a no-op when the cache already holds tools for that
// agent.
func RefreshWorkspaceTools(ctx context.Context, agent string) (int, error) {
	return refreshWorkspaceToolsForce(ctx, Client(), agent, false)
}

// ForceRefreshWorkspaceTools refetches tools for the effective agent and
// replaces the AppState cache even when it already looks fresh. Use it after a
// daemon-side mutation (such as enabling or disabling a tool) whose response is
// not agent-classified.
func ForceRefreshWorkspaceTools(ctx context.Context) (int, error) {
	return refreshWorkspaceToolsForce(ctx, Client(), effectiveToolAgent(), true)
}

// refreshWorkspaceTools fetches the workspace tools classified for agent and
// caches them in AppState. The fetch is skipped when the cache already holds
// tools for the same agent, unless force is true.
func refreshWorkspaceTools(ctx context.Context, c *client.Client, agent string) {
	_, _ = refreshWorkspaceToolsForce(ctx, c, agent, false)
}

func refreshWorkspaceToolsForce(ctx context.Context, c *client.Client, agent string, force bool) (int, error) {
	if c == nil {
		return 0, errors.New("no daemon connection")
	}
	// The recorded agent plus the fetched flag form the freshness key: an empty
	// toolset is a valid cached result and must not trigger a re-fetch.
	if appState := GetApp(); !force && appState.ToolsFetched && appState.ToolsAgent == agent {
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
	SetWorkspaceTools(tools, agent)
	return len(tools), nil
}

// DefaultAgent returns the default agent configured at startup.
func DefaultAgent() string {
	sessMu.Lock()
	defer sessMu.Unlock()
	return activeOpts.Agent
}

// DefaultModel returns the default model configured at startup.
func DefaultModel() string {
	sessMu.Lock()
	defer sessMu.Unlock()
	return activeOpts.Model
}

// ActiveModelSupports reports whether the active (or draft) session model
// supports the requested input modality ("image", "pdf", "audio"), returning the
// model ID for notices when explicitly unsupported. Models with unknown
// modalities (nil InputModalities) report supported=true.
func ActiveModelSupports(mod string) (modelID string, supported bool) {
	st := GetSession()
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
func SetModel(modelID string) {
	setModel(modelID, false)
}

// ForceSetModel updates the model for the session, omitting any unsupported
// historical media descriptors on future turns when switching drops modalities.
func ForceSetModel(modelID string) {
	setModel(modelID, true)
}

func setModel(modelID string, force bool) {
	st := GetSession()
	sessMu.Lock()
	c := activeClient
	ctx := activeCtx
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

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
					EnqueueSlot(SlotItem{
						Kind: SlotKindModelSwitch,
						Data: ModelSwitchRequest{
							Model:             cmp.Or(model, modelID),
							MissingModalities: slices.Clone(missing),
						},
					})
					return
				}
				AppendError("Error", err.Error())
				return
			}
			if ctx.Err() != nil || !isActiveLifecycle(lc) {
				return
			}
			SetSession(updated)
			showSessionDiagnostics(updated, false)
		})
		return
	}

	if st.Config.Model != modelID && st.Config.Thinking != nil {
		AppendNotice("Thinking override cleared after changing the model.")
	}
	session.Set(func(s SessionState) SessionState {
		if s.Config.Model != modelID && s.Config.Thinking != nil {
			s.Config.Thinking = nil
		}
		s.Config.Model = modelID
		return s
	})
	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	cfg := GetSession().Config
	updateDraftModel(ctx, c, cfg)
	AppendCommandOutput("/model "+modelID, "Model set to "+modelID)
}

// SetAgent updates the agent for the session, either via daemon API or in draft config.
func SetAgent(agentName string) {
	st := GetSession()
	sessMu.Lock()
	c := activeClient
	ctx := activeCtx
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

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
					AppendError("Error", err.Error())
				}
				return
			}
			if ctx.Err() != nil || !isActiveLifecycle(lc) {
				return
			}
			SetSession(updated)
			showSessionDiagnostics(updated, false)
		})
		return
	}

	session.Set(func(s SessionState) SessionState {
		s.Config.Agent = agentName
		return s
	})
	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	cfg := GetSession().Config
	updateDraftModel(ctx, c, cfg)
	AppendCommandOutput("/agent "+agentName, "Agent set to "+agentName)
}

func modelDisplay(model *api.Model, setting *api.ThinkingSetting) (string, string) {
	label, thinking := "default", ThinkingProviderDefault
	if model != nil {
		label = cmp.Or(strings.TrimSpace(model.Label), strings.TrimSpace(model.Name), strings.TrimSpace(model.ID), label)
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
func RefreshDraftModelPreview(ctx context.Context) {
	state := GetSession()
	if state.Session != nil {
		return
	}
	updateDraftModel(ctx, Client(), state.Config)
}

func updateDraftModel(ctx context.Context, c *client.Client, cfg api.SessionConfig) {
	var model *api.Model
	if c != nil {
		if preview, _ := c.PreviewSession(ctx, api.PreviewSessionRequest{Config: cfg}); preview != nil {
			model = preview.Model
		}
	}
	label, thinking := modelDisplay(model, cfg.Thinking)
	quotaBilled := model != nil && model.QuotaBilled
	session.Set(func(s SessionState) SessionState {
		if s.Session == nil && s.Config.Agent == cfg.Agent && s.Config.Model == cfg.Model && reflect.DeepEqual(s.Config.Thinking, cfg.Thinking) {
			if quotaBilled != s.ModelQuotaBilled || (quotaBilled && modelIdentifier(model) != s.ModelID) {
				s.Quota = nil
			}
			s.ModelQuotaBilled = quotaBilled
			s.Model = model
			s.ModelID = modelIdentifier(model)
			s.ModelLabel, s.Thinking = label, thinking
			s.Context = api.ContextState{}
		}
		return s
	})
	if state := GetSession(); state.ModelQuotaBilled && state.Quota == nil {
		refreshQuotaSoon(c)
	}
}

const workspaceTrustSlot = "workspace-trust"

func updateRestriction(ctx context.Context, c *client.Client, lc *sessionLifecycle, restricted, prompt bool, status *api.WorkspaceStatus) {
	if ctx.Err() != nil || !isActiveLifecycle(lc) {
		return
	}
	if !restricted {
		RemoveSlot(workspaceTrustSlot)
	}
	if !SetWorkspaceRestricted(restricted) || !restricted || !prompt || GetOnboarding().Active {
		return
	}
	if status == nil {
		var err error
		status, err = c.GetWorkspaceStatus(ctx)
		if err != nil {
			AppendWarning("Could not load workspace trust details: " + err.Error())
			return
		}
	}
	if ctx.Err() == nil && isActiveLifecycle(lc) && GetApp().IsRestricted && !GetOnboarding().Active {
		EnqueueSlot(SlotItem{ID: workspaceTrustSlot, Kind: SlotKindTrust, Data: *status})
	}
}

func DismissWorkspaceTrust() {
	RemoveSlot(workspaceTrustSlot)
}

func TrustWorkspace(ctx context.Context, c *client.Client, scope api.TrustScope, reviewed api.WorkspaceStatus) error {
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
	if err := refreshWorkspace(ctx, c); err != nil {
		return err
	}
	if GetApp().IsRestricted {
		return errors.New("workspace is still restricted; review the folder's executable configuration before trusting this folder")
	}
	return nil
}

func RevokeTrust(ctx context.Context) error {
	c := Client()
	if err := c.RevokeTrust(ctx); err != nil {
		return err
	}
	return refreshWorkspace(ctx, c)
}

// ReloadWorkspace instructs the daemon to reload workspace resources from disk
// and refreshes AppState with updated skills and commands.
func ReloadWorkspace(ctx context.Context) error {
	c := Client()
	if err := c.ReloadWorkspace(ctx); err != nil {
		return err
	}
	return refreshWorkspace(ctx, c)
}

func refreshWorkspace(ctx context.Context, c *client.Client) error {
	sessMu.Lock()
	lc := ensureLifecycleLocked()
	sessMu.Unlock()
	if sks, err := c.ListSkills(ctx); err == nil {
		SetWorkspaceSkills(sks)
	}
	if rules, err := c.ListRules(ctx); err == nil {
		SetWorkspaceRules(rules)
	}
	if ags, err := c.ListAgents(ctx); err == nil {
		SetWorkspaceAgents(ags)
	}
	if cmds, err := c.ListCommands(ctx); err == nil {
		SetWorkspaceCommands(cmds)
	}
	ws, err := c.GetWorkspace(ctx)
	if err != nil {
		return fmt.Errorf("refresh workspace: %w", err)
	}
	updateRestriction(ctx, c, lc, ws.IsRestricted, true, nil)
	SetWorkspaceWarnings(ws.Warnings, ws.SandboxWarnings...)
	sessMu.Lock()
	workspaceSandboxMode = api.SandboxMode(strings.ToLower(strings.TrimSpace(string(ws.SandboxMode))))
	sessMu.Unlock()
	SetDefaultAgent(strings.TrimSpace(ws.DefaultAgent))
	// A reload re-syncs MCP connections, so health captured before it is stale.
	if servers, err := c.ListMCPs(ctx); err == nil {
		SetWorkspaceMCPServers(servers)
		watchMCPSettlement(ctx, c, servers, lc)
	}
	state := GetSession()
	if state.Session == nil {
		updateDraftModel(ctx, c, state.Config)
	} else if updated, err := c.GetSession(ctx, state.Session.ID); err == nil && updated != nil {
		SetSession(updated)
	}
	_, _ = refreshWorkspaceToolsForce(ctx, c, effectiveToolAgent(), true)
	return nil
}
