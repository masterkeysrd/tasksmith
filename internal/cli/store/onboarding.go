package store

import (
	"context"
	"slices"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
)

// OnboardingStep identifies the active screen in the onboarding or /setup wizard.
type OnboardingStep string

const (
	StepNone         OnboardingStep = ""
	StepTrust        OnboardingStep = "trust"
	StepProviderSrc  OnboardingStep = "provider_src"
	StepProviderPick OnboardingStep = "provider_pick"
	StepCredentials  OnboardingStep = "credentials"
	StepMode         OnboardingStep = "mode"
	StepTools        OnboardingStep = "tools"
	StepReview       OnboardingStep = "review"
	StepDone         OnboardingStep = "done"
)

// OnboardingState encapsulates the mutable draft state of the onboarding wizard.
type OnboardingState struct {
	Active           bool
	IsSetupCmd       bool
	Step             OnboardingStep
	History          []OnboardingStep
	Workspace        string
	Status           api.WorkspaceStatus
	Scope            string // "user", "workspace", "project"
	SelectedProvider string
	APIKey           string
	Endpoint         string
	AuthType         string
	AuthEnv          string
	DefaultMode      api.PermissionMode
	DisabledTools    map[string]bool
	DisabledMCPs     map[string]bool
	Verifying        bool
	VerifyError      string
	OAuthAuthURL     string
	OAuthStatus      string // "idle", "authorizing", "authenticated", "error"
	OAuthAccount     string
	OAuthError       string
	OfferInit        bool
	Completed        bool
}

// UseOnboarding subscribes a component to a selection from OnboardingState.
func UseOnboarding[U any](selector func(OnboardingState) U) U {
	s := Use()
	return kites.Use(s.onboarding, selector)
}

// GetOnboarding returns a snapshot of the current OnboardingState.
func (s *Store) GetOnboarding() OnboardingState {
	return s.onboarding.Get()
}

// StartOnboarding initializes the wizard with the workspace status.
func (s *Store) StartOnboarding(wsPath string, status api.WorkspaceStatus, isSetupCmd bool) {
	s.DismissWorkspaceTrust()

	scope := "workspace"
	if len(status.GlobalProviders) == 0 {
		scope = "user"
	}

	firstStep := StepProviderPick
	if !status.IsTrusted || status.FingerprintChanged {
		firstStep = StepTrust
	} else if status.IsConfigured && len(status.MissingCredentials) > 0 {
		firstStep = StepCredentials
	} else if len(status.GlobalProviders) > 0 {
		firstStep = StepProviderSrc
	}

	s.onboarding.Set(func(prev OnboardingState) OnboardingState {
		return OnboardingState{
			Active:           true,
			IsSetupCmd:       isSetupCmd,
			Step:             firstStep,
			History:          nil,
			Workspace:        wsPath,
			Status:           status,
			Scope:            scope,
			DefaultMode:      api.ModeDefault,
			DisabledTools:    make(map[string]bool),
			DisabledMCPs:     make(map[string]bool),
			SelectedProvider: defaultProviderFromStatus(status),
		}
	})
}

func defaultProviderFromStatus(status api.WorkspaceStatus) string {
	for _, p := range status.GlobalProviders {
		if p.HasKey || p.Name == "ollama" {
			return p.Name
		}
	}

	if len(status.GlobalProviders) > 0 {
		return status.GlobalProviders[0].Name
	}

	return "anthropic"
}

// SetOnboardingScope updates the draft provider scope ("user", "workspace", "project").
func (s *Store) SetOnboardingScope(scope string) {
	s.onboarding.Update(kites.Bind((*OnboardingState).SetOnboardingScope, scope))
}

func (state *OnboardingState) SetOnboardingScope(scope string) {
	state.Scope = scope
}

// SetOnboardingProvider selects a provider for the draft.
func (s *Store) SetOnboardingProvider(provider string) {
	s.onboarding.Update(kites.Bind((*OnboardingState).SetOnboardingProvider, provider))
}

func (state *OnboardingState) SetOnboardingProvider(provider string) {
	state.SelectedProvider = provider
}

// SetOnboardingCredentials updates the API key / endpoint for the draft.
func (s *Store) SetOnboardingCredentials(apiKey, endpoint, authType, authEnv string) {
	s.onboarding.Update(func(state *OnboardingState) {
		state.APIKey = apiKey
		state.Endpoint = endpoint
		state.AuthType = authType
		state.AuthEnv = authEnv
		state.VerifyError = ""
	})
}

// SetOnboardingOAuth updates interactive OAuth progress in the store.
func (s *Store) SetOnboardingOAuth(status, authURL, account, errMsg string) {
	s.onboarding.Update(func(state *OnboardingState) {
		state.OAuthStatus = status
		state.OAuthAuthURL = authURL
		state.OAuthAccount = account
		state.OAuthError = errMsg
	})
}

// SetOnboardingMode updates the default permission mode.
func (s *Store) SetOnboardingMode(mode api.PermissionMode) {
	s.onboarding.Update(kites.Bind((*OnboardingState).SetOnboardingMode, mode))
}

func (state *OnboardingState) SetOnboardingMode(mode api.PermissionMode) {
	state.DefaultMode = mode
}

// ToggleOnboardingTool toggles a tool between enabled and disabled.
func (s *Store) ToggleOnboardingTool(tool string) {
	s.onboarding.Update(kites.Bind((*OnboardingState).ToggleOnboardingTool, tool))
}

func (state *OnboardingState) ToggleOnboardingTool(tool string) {
	if state.DisabledTools == nil {
		state.DisabledTools = make(map[string]bool)
	}

	if state.DisabledTools[tool] {
		delete(state.DisabledTools, tool)
	} else {
		state.DisabledTools[tool] = true
	}
}

// ToggleOnboardingMCP toggles a global MCP server between enabled and disabled.
func (s *Store) ToggleOnboardingMCP(mcp string) {
	s.onboarding.Update(kites.Bind((*OnboardingState).ToggleOnboardingMCP, mcp))
}

func (state *OnboardingState) ToggleOnboardingMCP(mcp string) {
	if state.DisabledMCPs == nil {
		state.DisabledMCPs = make(map[string]bool)
	}

	if state.DisabledMCPs[mcp] {
		delete(state.DisabledMCPs, mcp)
	} else {
		state.DisabledMCPs[mcp] = true
	}
}

// GoToStep transitions directly to targetStep while recording current step in
// history. The user scope has no repository, so nothing a tool-selection step
// chooses could be written deterministically; it is skipped there.
func (s *Store) GoToStep(targetStep OnboardingStep) {
	s.onboarding.Update(kites.Bind((*OnboardingState).GoToStep, targetStep))
}

func (state *OnboardingState) GoToStep(targetStep OnboardingStep) {
	if targetStep == StepTools && state.Scope == "user" {
		targetStep = StepReview
	}

	if state.Step != targetStep {
		state.History = append(state.History, state.Step)
		state.Step = targetStep
	}
}

// GoBack pops the previous step from History, or cancels if history is empty.
func (s *Store) GoBack() bool {
	state := s.onboarding.Get()
	if len(state.History) == 0 {
		return false
	}
	prev := state.History[len(state.History)-1]
	s.onboarding.Update(func(snapshot *OnboardingState) {
		snapshot.History = snapshot.History[:len(snapshot.History)-1]
		snapshot.Step = prev
	})

	return true
}

// FinishOnboarding calls client.InitWorkspace with the draft configuration and marks completed.
func (s *Store) FinishOnboarding(ctx context.Context, c *client.Client) error {
	state := s.onboarding.Get()

	var disabledTools []string

	for t, disabled := range state.DisabledTools {
		if disabled {
			disabledTools = append(disabledTools, t)
		}
	}
	slices.Sort(disabledTools)

	var disabledMcps []string

	for m, disabled := range state.DisabledMCPs {
		if disabled {
			disabledMcps = append(disabledMcps, m)
		}
	}
	slices.Sort(disabledMcps)

	req := api.InitWorkspaceRequest{
		CWD:           state.Workspace,
		Scope:         state.Scope,
		Provider:      state.SelectedProvider,
		APIKey:        state.APIKey,
		Endpoint:      state.Endpoint,
		AuthType:      state.AuthType,
		AuthEnv:       state.AuthEnv,
		DefaultMode:   state.DefaultMode,
		DisabledTools: disabledTools,
		DisabledMCPs:  disabledMcps,
	}

	result, err := c.InitWorkspaceWithResult(ctx, req)
	if err != nil {
		return err
	}
	s.AppendSkippedPresetAliasNotices(result.SkippedPresetAliases)

	s.onboarding.Update(func(snapshot *OnboardingState) {
		snapshot.Step = StepDone
		snapshot.Active = false
		snapshot.Completed = true
		snapshot.OfferInit = !snapshot.Status.HasAgentsMD
	})

	return nil
}

// CloseOnboarding closes the wizard without writing.
func (s *Store) CloseOnboarding() {
	s.onboarding.Update((*OnboardingState).CloseOnboarding)
}

func (state *OnboardingState) CloseOnboarding() {
	state.Active = false
	state.Step = StepNone
}

// IsProviderConfigured reports whether p has a detected key or is local ollama.
func (s OnboardingState) IsProviderConfigured(providerName string) bool {
	for _, p := range s.Status.GlobalProviders {
		if p.Name == providerName {
			return p.HasKey || p.Name == "ollama"
		}
	}

	return false
}

// ProviderSummary returns the summary for a provider, if known.
func (s OnboardingState) ProviderSummary(providerName string) *api.ProviderSummary {
	for _, p := range s.Status.GlobalProviders {
		if p.Name == providerName {
			return &p
		}
	}

	return nil
}
