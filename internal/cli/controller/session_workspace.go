package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

// draftSandboxMode predicts the sandbox backend a draft session will get:
// an explicit local request is always honored, otherwise the workspace's
// host default (native when the kernel backend is available).
func (s *Controller) draftSandboxMode() api.SandboxMode {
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
func (s *Controller) loadSessionUsage(parent context.Context, c *client.Client, sessionID string) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()

	usage, err := c.SessionUsage(ctx, sessionID)
	if err != nil || parent.Err() != nil {
		return
	}
	s.Session.Update(kites.Bind((*uistate.SessionState).SetUsage, usage))
}

// refreshQuotaSoon schedules one background quota fetch for a subscription-billed
// model that has no reading yet. The guard lives inside the goroutine so the
// caller never holds a lock, and loadModelQuota re-checks the active model so
// a busy session_updated stream never stacks duplicate requests.
func (s *Controller) refreshQuotaSoon(c *client.Client) {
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
func (s *Controller) loadModelQuota(parent context.Context, c *client.Client) {
	claimed := false
	for attempt := 0; attempt < 40 && !claimed; attempt++ {
		if parent.Err() != nil {
			return
		}

		state := s.Session.Get()
		if !state.ModelQuotaBilled || state.Quota != nil || state.QuotaError != nil || state.ActiveModelID() == "" {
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

	state := s.Session.Get()
	if !state.ModelQuotaBilled || state.Quota != nil || state.QuotaError != nil {
		return
	}

	id := state.ActiveModelID()
	if id == "" {
		return
	}

	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()

	quota, err := c.GetModelQuota(ctx, id)

	if parent.Err() != nil {
		return
	}

	if err != nil {
		qe := api.QuotaErrorFromError(err)
		s.Session.Update(func(snapshot *uistate.SessionState) {
			snapshot.SetQuotaError(id, qe)
		})

		return
	}

	if quota == nil {
		return
	}
	s.Session.Update(kites.Bind((*uistate.SessionState).SetQuota, *quota))
}

// RefreshActiveModelQuota clears any cached quota fetch error for the active
// subscription-billed model and schedules a fresh quota lookup.
func (s *Controller) RefreshActiveModelQuota() {
	s.Session.Set(func(snapshot uistate.SessionState) uistate.SessionState {
		snapshot.QuotaError = nil
		return snapshot
	})

	if state := s.Session.Get(); state.ModelQuotaBilled && state.Quota == nil {
		s.sessMu.Lock()
		c := s.activeClient
		s.sessMu.Unlock()
		s.refreshQuotaSoon(c)
	}
}

// CycleMode atomically advances to the next permission mode in sequence and returns the new mode.
func (s *Controller) CycleMode() api.PermissionMode {
	next := uistate.NextPermissionMode(s.Session.Get().Config.Mode)
	s.SetMode(next)

	return next
}

// SetMode updates the active permission mode immediately and debounces syncing to the daemon.
func (s *Controller) SetMode(mode api.PermissionMode) {
	if mode == "" {
		mode = api.ModeDefault
	}
	var sessID string
	s.Session.Set(func(state uistate.SessionState) uistate.SessionState {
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

				current := s.Session.Get()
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
					s.Session.Set(func(state uistate.SessionState) uistate.SessionState {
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

// SetSessionModelInfo records a resolved model: its identifier, display label,
// and reasoning effort. The identifier is what lets `/model` highlight the
// active row even when no model was selected explicitly.
func (s *Controller) SetSessionModelInfo(model *api.Model, setting *api.ThinkingSetting) {
	label, thinking := uistate.ModelDisplay(model, setting)
	s.Session.Set(func(snapshot uistate.SessionState) uistate.SessionState {
		quotaBilled := model != nil && model.QuotaBilled
		if quotaBilled != snapshot.ModelQuotaBilled ||
			quotaBilled && uistate.ModelIdentifier(model) != snapshot.ModelID {
			snapshot.Quota = nil
			snapshot.QuotaError = nil
		}
		snapshot.ModelQuotaBilled = quotaBilled
		snapshot.Model = model
		snapshot.ModelID = uistate.ModelIdentifier(model)
		snapshot.ModelLabel = label
		snapshot.Thinking = thinking
		snapshot.Ready = true

		return snapshot
	})

	if state := s.Session.Get(); state.ModelQuotaBilled && state.Quota == nil && state.QuotaError == nil {
		s.sessMu.Lock()
		c := s.activeClient
		s.sessMu.Unlock()
		s.refreshQuotaSoon(c)
	}
}

// DefaultAgent returns the default agent configured at startup.
func (s *Controller) DefaultAgent() string {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()

	return s.activeOpts.Agent
}

// DefaultModel returns the default model configured at startup.
func (s *Controller) DefaultModel() string {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()

	return s.activeOpts.Model
}

// SetModel updates the model for the session, either via daemon API or in draft config.
func (s *Controller) SetModel(modelID string) {
	s.setModel(modelID, false)
}

// ForceSetModel updates the model for the session, omitting any unsupported
// historical media descriptors on future turns when switching drops modalities.
func (s *Controller) ForceSetModel(modelID string) {
	s.setModel(modelID, true)
}

func (s *Controller) setModel(modelID string, force bool) {
	st := s.Session.Get()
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
					s.Slot.Update(kites.Bind((*uistate.SlotState).Enqueue, uistate.SlotItem{
						Kind: uistate.SlotKindModelSwitch,
						Data: uistate.ModelSwitchRequest{
							Model:             cmp.Or(model, modelID),
							MissingModalities: slices.Clone(missing),
						},
					}))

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
	s.Session.Set(func(state uistate.SessionState) uistate.SessionState {
		if state.Config.Model != modelID && state.Config.Thinking != nil {
			state.Config.Thinking = nil
		}
		state.Config.Model = modelID

		return state
	})

	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	cfg := s.Session.Get().Config
	s.updateDraftModel(ctx, c, cfg)
	s.AppendCommandOutput("/model "+modelID, "Model set to "+modelID)
}

// SetAgent updates the agent for the session, either via daemon API or in draft config.
func (s *Controller) SetAgent(agentName string) {
	st := s.Session.Get()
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

	s.Session.Set(func(state uistate.SessionState) uistate.SessionState {
		state.Config.Agent = agentName
		return state
	})

	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	cfg := s.Session.Get().Config
	s.updateDraftModel(ctx, c, cfg)
	s.AppendCommandOutput("/agent "+agentName, "Agent set to "+agentName)
}

// RefreshDraftModelPreview re-resolves the draft session's model preview
// against the daemon. Callers use it after workspace mutations (providers,
// aliases) so the composer badge tracks the patched manifests before the
// first turn creates a real session.
func (s *Controller) RefreshDraftModelPreview(ctx context.Context) {
	state := s.Session.Get()
	if state.Session != nil {
		return
	}
	s.updateDraftModel(ctx, s.Client(), state.Config)
}

func (s *Controller) updateDraftModel(ctx context.Context, c *client.Client, cfg api.SessionConfig) {
	var model *api.Model

	if c != nil {
		if preview, _ := c.PreviewSession(ctx, api.PreviewSessionRequest{Config: cfg}); preview != nil {
			model = preview.Model
		}
	}
	label, thinking := uistate.ModelDisplay(model, cfg.Thinking)
	quotaBilled := model != nil && model.QuotaBilled
	s.Session.Set(func(snapshot uistate.SessionState) uistate.SessionState {
		if snapshot.Session == nil && snapshot.Config.Agent == cfg.Agent && snapshot.Config.Model == cfg.Model &&
			reflect.DeepEqual(snapshot.Config.Thinking, cfg.Thinking) {
			if quotaBilled != snapshot.ModelQuotaBilled ||
				(quotaBilled && uistate.ModelIdentifier(model) != snapshot.ModelID) {
				snapshot.Quota = nil
				snapshot.QuotaError = nil
			}
			snapshot.ModelQuotaBilled = quotaBilled
			snapshot.Model = model
			snapshot.ModelID = uistate.ModelIdentifier(model)
			snapshot.ModelLabel, snapshot.Thinking = label, thinking
			snapshot.Context = api.ContextState{}
		}

		return snapshot
	})

	if state := s.Session.Get(); state.ModelQuotaBilled && state.Quota == nil && state.QuotaError == nil {
		s.refreshQuotaSoon(c)
	}
}

const workspaceTrustSlot = uistate.WorkspaceTrustSlot

func (s *Controller) updateRestriction(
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
		s.Slot.Update(kites.Bind((*uistate.SlotState).Remove, workspaceTrustSlot))
	}

	var changed bool
	s.Workspace.Update(func(w *uistate.WorkspaceState) { changed = w.SetRestricted(restricted) })

	if !changed || !restricted || !prompt ||
		s.App.Get().Onboarding != nil {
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

	if ctx.Err() == nil && s.isActiveLifecycle(lc) && s.Workspace.Get().IsRestricted &&
		s.App.Get().Onboarding == nil {
		s.Slot.Update(
			kites.Bind(
				(*uistate.SlotState).Enqueue,
				uistate.SlotItem{ID: workspaceTrustSlot, Kind: uistate.SlotKindTrust, Data: *status},
			),
		)
	}
}

func (s *Controller) TrustWorkspace(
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

	if s.Workspace.Get().IsRestricted {
		return errors.New(
			"workspace is still restricted; review the folder's executable configuration before trusting this folder",
		)
	}

	return nil
}

func (s *Controller) RevokeTrust(ctx context.Context) error {
	c := s.Client()
	if err := c.RevokeTrust(ctx); err != nil {
		return err
	}

	return s.refreshWorkspace(ctx, c)
}

// ReloadWorkspace instructs the daemon to reload workspace resources from disk
// and refreshes AppState with updated skills and commands.
func (s *Controller) ReloadWorkspace(ctx context.Context) error {
	c := s.Client()
	if err := c.ReloadWorkspace(ctx); err != nil {
		return err
	}

	return s.refreshWorkspace(ctx, c)
}

func (s *Controller) refreshWorkspace(ctx context.Context, c *client.Client) error {
	s.sessMu.Lock()
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	if sks, err := c.ListSkills(ctx); err == nil {
		s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetSkills, sks))
	}

	if ags, err := c.ListAgents(ctx); err == nil {
		s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetAgents, ags))
	}

	if cmds, err := c.ListCommands(ctx); err == nil {
		s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetCommands, cmds))
	}

	ws, err := c.GetWorkspace(ctx)
	if err != nil {
		return fmt.Errorf("refresh workspace: %w", err)
	}
	s.updateRestriction(ctx, c, lc, ws.IsRestricted, true, nil)
	s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetWarnings, uistate.WorkspaceWarnings{
		Warnings: ws.Warnings,
		Sandbox:  ws.SandboxWarnings,
	}))
	s.sessMu.Lock()
	s.workspaceSandboxMode = api.SandboxMode(strings.ToLower(strings.TrimSpace(string(ws.SandboxMode))))
	s.sessMu.Unlock()
	s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetDefaultAgent, strings.TrimSpace(ws.DefaultAgent)))
	s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetShellFlavor, ws.ShellFlavor))
	// A reload re-syncs MCP connections, so health captured before it is stale.
	if servers, err := c.ListMCPs(ctx); err == nil {
		s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetMCPServers, servers))
		s.watchMCPSettlement(ctx, c, servers, lc)
	}

	state := s.Session.Get()
	if state.Session == nil {
		s.updateDraftModel(ctx, c, state.Config)
	} else if updated, err := c.GetSession(ctx, state.Session.ID); err == nil && updated != nil {
		s.SetSession(updated)
	}

	return nil
}

// RefreshWorkspaceWarnings fetches the latest workspace warnings from the
// daemon on a background goroutine so runtime auth-health diagnostics appear
// in the statusline immediately.
func (s *Controller) RefreshWorkspaceWarnings() {
	s.sessMu.Lock()

	c := s.activeClient
	if c == nil {
		s.sessMu.Unlock()
		return
	}
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()
	lc.goRun(func(parent context.Context) {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()

		ws, err := c.GetWorkspace(ctx)
		if err != nil || ws == nil || parent.Err() != nil || !s.isActiveLifecycle(lc) {
			return
		}
		s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetWarnings, uistate.WorkspaceWarnings{
			Warnings: ws.Warnings,
			Sandbox:  ws.SandboxWarnings,
		}))
	})
}
