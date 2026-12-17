package components

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/cli/state"

	"github.com/masterkeysrd/kite/kites"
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
	StepAttribution  OnboardingStep = "attribution"
	StepReview       OnboardingStep = "review"
	StepDone         OnboardingStep = "done"
)

// OnboardingState encapsulates the mutable draft state of the onboarding wizard.
type OnboardingState struct {
	Active             bool
	IsSetupCmd         bool
	Step               OnboardingStep
	History            []OnboardingStep
	Workspace          string
	Status             api.WorkspaceStatus
	Scope              string // "user", "workspace", "project"
	SelectedProvider   string
	ProviderType       string // explicit driver type for custom providers (e.g. "openai", "anthropic")
	CustomProvider     bool
	APIKey             string
	Endpoint           string
	AuthType           string
	AuthEnv            string
	DefaultMode        api.PermissionMode
	AttributionEnabled bool
	DisabledTools      map[string]bool
	DisabledMCPs       map[string]bool
	Verifying          bool
	VerifyError        string
	OAuthAuthURL       string
	OAuthStatus        string // "idle", "authorizing", "authenticated", "error"
	OAuthAccount       string
	OAuthError         string
	OfferInit          bool
	Completed          bool
}

func newOnboardingStore(req state.OnboardingRequest) *kites.Store[OnboardingState] {
	status := req.Status
	hasGlobal := hasConfiguredGlobalProvider(status)

	scope := "workspace"
	if !hasGlobal {
		scope = "user"
	}

	firstStep := StepProviderPick

	switch {
	case !status.IsTrusted || status.FingerprintChanged:
		firstStep = StepTrust
	case status.IsConfigured && len(status.MissingCredentials) > 0:
		firstStep = StepCredentials
	case hasGlobal:
		firstStep = StepProviderSrc
	}

	attributionEnabled := true
	if status.Attribution != nil {
		attributionEnabled = status.Attribution.IsEnabled()
	}

	return kites.Create(OnboardingState{
		Active:             true,
		IsSetupCmd:         req.IsSetupCmd,
		Step:               firstStep,
		History:            nil,
		Workspace:          req.Workspace,
		Status:             status,
		Scope:              scope,
		DefaultMode:        api.ModeDefault,
		AttributionEnabled: attributionEnabled,
		DisabledTools:      make(map[string]bool),
		DisabledMCPs:       make(map[string]bool),
		SelectedProvider:   defaultProviderFromStatus(status),
	})
}

func hasConfiguredGlobalProvider(status api.WorkspaceStatus) bool {
	for _, p := range status.GlobalProviders {
		if p.HasKey || p.Scope == "user" {
			return true
		}
	}

	return false
}

func defaultProviderFromStatus(status api.WorkspaceStatus) string {
	for _, p := range status.GlobalProviders {
		if p.HasKey || p.Scope == "user" {
			return p.Name
		}
	}

	if len(status.GlobalProviders) > 0 {
		return status.GlobalProviders[0].Name
	}

	return "anthropic"
}

type onboardingActions struct {
	*kites.Store[OnboardingState]
}

// SetOnboardingScope updates the draft provider scope ("user", "workspace", "project").
func (s onboardingActions) SetOnboardingScope(scope string) {
	s.Update(kites.Bind((*OnboardingState).SetOnboardingScope, scope))
}

func (state *OnboardingState) SetOnboardingScope(scope string) {
	state.Scope = scope
}

// SetOnboardingProvider selects a provider for the draft.
func (s onboardingActions) SetOnboardingProvider(provider string) {
	s.Update(kites.Bind((*OnboardingState).SetOnboardingProvider, provider))
}

func (state *OnboardingState) SetOnboardingProvider(provider string) {
	state.VerifyError = ""
	state.Verifying = false
	state.OAuthStatus = "idle"
	state.OAuthAuthURL = ""
	state.OAuthError = ""

	if provider == "custom" {
		state.CustomProvider = true
		state.SelectedProvider = ""
		state.ProviderType = "openai"
		state.AuthType = ""
		state.AuthEnv = ""
		state.Endpoint = ""
		state.APIKey = ""

		return
	}

	changed := state.CustomProvider || state.SelectedProvider != provider
	state.CustomProvider = false
	state.SelectedProvider = provider
	state.ProviderType = ""

	if changed {
		state.APIKey = ""
		state.Endpoint = ""
	}

	if summary := state.ProviderSummary(provider); summary != nil {
		state.AuthType = summary.AuthType
		state.AuthEnv = summary.AuthEnv
	} else {
		state.AuthType = ""
		state.AuthEnv = ""
	}
}

// SetOnboardingCustomProvider stores the custom provider configuration in the draft.
func (s onboardingActions) SetOnboardingCustomProvider(name, providerType, endpoint, authEnv, apiKey string) {
	s.Update(func(state *OnboardingState) {
		state.CustomProvider = true
		state.SelectedProvider = strings.TrimSpace(name)
		state.ProviderType = strings.TrimSpace(providerType)
		state.Endpoint = strings.TrimSpace(endpoint)
		state.AuthEnv = strings.ToUpper(strings.TrimSpace(authEnv))
		state.APIKey = strings.TrimSpace(apiKey)
		state.AuthType = ""
		state.VerifyError = ""
	})
}

// SetOnboardingCredentials updates the API key / endpoint for the draft.
func (s onboardingActions) SetOnboardingCredentials(apiKey, endpoint, authType, authEnv string) {
	s.Update(func(state *OnboardingState) {
		state.APIKey = apiKey
		state.Endpoint = endpoint
		state.AuthType = authType
		state.AuthEnv = authEnv
		state.VerifyError = ""
	})
}

// SetOnboardingOAuth updates interactive OAuth progress in the store.
func (s onboardingActions) SetOnboardingOAuth(status, authURL, account, errMsg string) {
	s.Update(func(state *OnboardingState) {
		state.OAuthStatus = status
		state.OAuthAuthURL = authURL
		state.OAuthAccount = account
		state.OAuthError = errMsg
	})
}

// SetOnboardingMode updates the default permission mode.
func (s onboardingActions) SetOnboardingMode(mode api.PermissionMode) {
	s.Update(kites.Bind((*OnboardingState).SetOnboardingMode, mode))
}

func (state *OnboardingState) SetOnboardingMode(mode api.PermissionMode) {
	state.DefaultMode = mode
}

// SetOnboardingAttribution updates whether git commit and PR attribution is enabled.
func (s onboardingActions) SetOnboardingAttribution(enabled bool) {
	s.Update(kites.Bind((*OnboardingState).SetOnboardingAttribution, enabled))
}

func (state *OnboardingState) SetOnboardingAttribution(enabled bool) {
	state.AttributionEnabled = enabled
}

// ToggleOnboardingTool toggles a tool between enabled and disabled.
func (s onboardingActions) ToggleOnboardingTool(tool string) {
	s.Update(kites.Bind((*OnboardingState).ToggleOnboardingTool, tool))
}

func (state *OnboardingState) ToggleOnboardingTool(tool string) {
	state.DisabledTools = maps.Clone(state.DisabledTools)

	if state.DisabledTools[tool] {
		delete(state.DisabledTools, tool)
	} else {
		state.DisabledTools[tool] = true
	}
}

// ToggleOnboardingMCP toggles a global MCP server between enabled and disabled.
func (s onboardingActions) ToggleOnboardingMCP(mcp string) {
	s.Update(kites.Bind((*OnboardingState).ToggleOnboardingMCP, mcp))
}

func (state *OnboardingState) ToggleOnboardingMCP(mcp string) {
	state.DisabledMCPs = maps.Clone(state.DisabledMCPs)

	if state.DisabledMCPs[mcp] {
		delete(state.DisabledMCPs, mcp)
	} else {
		state.DisabledMCPs[mcp] = true
	}
}

// GoToStep transitions directly to targetStep while recording current step in
// history. The user scope has no repository, so nothing a tool-selection step
// chooses could be written deterministically; it is skipped there.
func (s onboardingActions) GoToStep(targetStep OnboardingStep) {
	s.Update(kites.Bind((*OnboardingState).GoToStep, targetStep))
}

func (state *OnboardingState) GoToStep(targetStep OnboardingStep) {
	if targetStep == StepTools && state.Scope == "user" {
		targetStep = StepAttribution
	}

	if state.Step != targetStep {
		state.History = append(slices.Clone(state.History), state.Step)
		state.Step = targetStep
	}
}

// GoBack pops the previous step from History, or returns false if history is empty.
func (s onboardingActions) GoBack() bool {
	if len(s.Get().History) == 0 {
		return false
	}

	var moved bool
	s.Update(func(snapshot *OnboardingState) {
		moved = snapshot.GoBack()
	})

	return moved
}

// GoBack pops the previous step from History immutably, returning false when at the first step.
func (state *OnboardingState) GoBack() bool {
	if len(state.History) == 0 {
		return false
	}

	last := len(state.History) - 1
	state.Step = state.History[last]

	if last == 0 {
		state.History = nil
	} else {
		state.History = slices.Clone(state.History[:last])
	}

	return true
}

// CompleteOnboarding calls client.InitWorkspace with the draft configuration and marks completed.
func CompleteOnboarding(
	ctx context.Context,
	c *client.Client,
	st *kites.Store[OnboardingState],
) ([]api.SkippedPresetAlias, error) {
	state := st.Get()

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
		ProviderType:  state.ProviderType,
		APIKey:        state.APIKey,
		Endpoint:      state.Endpoint,
		AuthType:      state.AuthType,
		AuthEnv:       state.AuthEnv,
		DefaultMode:   state.DefaultMode,
		Attribution:   resolvedOnboardingAttribution(state),
		DisabledTools: disabledTools,
		DisabledMCPs:  disabledMcps,
	}

	result, err := c.InitWorkspaceWithResult(ctx, req)
	if err != nil {
		return nil, err
	}

	st.Update(func(snapshot *OnboardingState) {
		snapshot.Step = StepDone
		snapshot.Active = false
		snapshot.Completed = true
		snapshot.OfferInit = !snapshot.Status.HasAgentsMD
	})

	return result.SkippedPresetAliases, nil
}

// IsProviderConfigured reports whether p has detected credentials.
func (s OnboardingState) IsProviderConfigured(providerName string) bool {
	for _, p := range s.Status.GlobalProviders {
		if p.Name == providerName {
			return p.HasKey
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

func resolvedOnboardingAttribution(state OnboardingState) *api.AttributionSettings {
	if !state.AttributionEnabled {
		return api.DisabledAttributionSettings()
	}

	if state.Status.Attribution != nil && state.Status.Attribution.IsEnabled() {
		return state.Status.Attribution.Clone()
	}

	return api.DefaultAttributionSettings()
}
