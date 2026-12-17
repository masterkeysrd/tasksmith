package components

import (
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/cli/state"

	"github.com/masterkeysrd/tasksmith/api"
)

func TestStartOnboardingSteps(t *testing.T) {
	// 1. Untrusted workspace starts at StepTrust
	untrustedStatus := api.WorkspaceStatus{
		Path:      "/workspace/test",
		IsTrusted: false,
	}
	st := onboardingActions{
		newOnboardingStore(state.OnboardingRequest{Workspace: "/workspace/test", Status: untrustedStatus}),
	}

	s := st.Get()
	if !s.Active || s.Step != StepTrust {
		t.Fatalf("expected StepTrust, got %+v", s)
	}

	// 2. Trusted but missing credentials starts at StepCredentials
	missingCredsStatus := api.WorkspaceStatus{
		Path:               "/workspace/test",
		IsTrusted:          true,
		IsConfigured:       true,
		MissingCredentials: []string{"ANTHROPIC_API_KEY"},
	}
	st = onboardingActions{
		newOnboardingStore(state.OnboardingRequest{Workspace: "/workspace/test", Status: missingCredsStatus}),
	}

	s = st.Get()
	if s.Step != StepCredentials {
		t.Fatalf("expected StepCredentials, got %+v", s)
	}

	// 3. Trusted unconfigured with global providers starts at StepProviderSrc
	globalProvStatus := api.WorkspaceStatus{
		Path:         "/workspace/test",
		IsTrusted:    true,
		IsConfigured: false,
		GlobalProviders: []api.ProviderSummary{
			{Name: "anthropic", HasKey: true},
		},
	}
	st = onboardingActions{
		newOnboardingStore(state.OnboardingRequest{Workspace: "/workspace/test", Status: globalProvStatus}),
	}

	s = st.Get()
	if s.Step != StepProviderSrc {
		t.Fatalf("expected StepProviderSrc, got %+v", s)
	}

	// 4. Trusted unconfigured with only unconfigured system presets starts at StepProviderPick
	unconfiguredPresetsStatus := api.WorkspaceStatus{
		Path:         "/workspace/test",
		IsTrusted:    true,
		IsConfigured: false,
		GlobalProviders: []api.ProviderSummary{
			{Name: "anthropic", HasKey: false, Scope: "system"},
			{Name: "ollama", HasKey: false, Scope: "system"},
		},
	}
	st = onboardingActions{
		newOnboardingStore(state.OnboardingRequest{
			Workspace: "/workspace/test",
			Status:    unconfiguredPresetsStatus,
		}),
	}

	s = st.Get()
	if s.Step != StepProviderPick || s.Scope != "user" {
		t.Fatalf("expected StepProviderPick with Scope=user when no presets are configured, got %+v", s)
	}

	// 5. Trusted unconfigured without global providers starts at StepProviderPick
	emptyStatus := api.WorkspaceStatus{
		Path:         "/workspace/test",
		IsTrusted:    true,
		IsConfigured: false,
	}
	st = onboardingActions{
		newOnboardingStore(state.OnboardingRequest{Workspace: "/workspace/test", Status: emptyStatus}),
	}

	s = st.Get()
	if s.Step != StepProviderPick || s.Scope != "user" {
		t.Fatalf("expected StepProviderPick with Scope=user, got %+v", s)
	}
}

func TestOnboardingCustomProviderDraftState(t *testing.T) {
	st := onboardingActions{
		newOnboardingStore(state.OnboardingRequest{
			Workspace: "/workspace/test",
			Status:    api.WorkspaceStatus{Path: "/workspace/test", IsTrusted: true},
		}),
	}

	st.SetOnboardingProvider("custom")

	s := st.Get()
	if !s.CustomProvider || s.SelectedProvider != "" || s.ProviderType != "openai" {
		t.Fatalf("unexpected custom provider initial state: %+v", s)
	}

	st.SetOnboardingCustomProvider(
		"openrouter",
		"openai",
		"https://openrouter.ai/api/v1",
		"openrouter_api_key",
		"sk-or-123",
	)

	s = st.Get()
	if !s.CustomProvider ||
		s.SelectedProvider != "openrouter" ||
		s.ProviderType != "openai" ||
		s.Endpoint != "https://openrouter.ai/api/v1" ||
		s.AuthEnv != "OPENROUTER_API_KEY" ||
		s.APIKey != "sk-or-123" {
		t.Fatalf("unexpected custom provider saved state: %+v", s)
	}
}

func TestOnboardingNavigationAndToggles(t *testing.T) {
	status := api.WorkspaceStatus{
		Path:            "/workspace/test",
		IsTrusted:       true,
		GlobalProviders: []api.ProviderSummary{{Name: "anthropic", HasKey: true}},
	}
	st := onboardingActions{newOnboardingStore(state.OnboardingRequest{Workspace: "/workspace/test", Status: status})}

	if s := st.Get(); s.Scope != "workspace" {
		t.Fatalf("expected Scope=workspace with global providers, got %+v", s)
	}

	// Step navigation
	st.GoToStep(StepMode)

	s := st.Get()
	if s.Step != StepMode || len(s.History) != 1 {
		t.Fatalf("expected StepMode with 1 history entry, got %+v", s)
	}

	st.GoToStep(StepTools)

	s = st.Get()
	if s.Step != StepTools || len(s.History) != 2 {
		t.Fatalf("expected StepTools with 2 history entries, got %+v", s)
	}

	// Back
	if !st.GoBack() {
		t.Fatal("expected GoBack to succeed")
	}

	s = st.Get()
	if s.Step != StepMode {
		t.Fatalf("expected to return to StepMode, got %v", s.Step)
	}

	// Toggles
	st.ToggleOnboardingTool("bash")

	if !st.Get().DisabledTools["bash"] {
		t.Fatal("expected bash to be disabled")
	}
	st.ToggleOnboardingTool("bash")

	if st.Get().DisabledTools["bash"] {
		t.Fatal("expected bash to be enabled after second toggle")
	}

	st.ToggleOnboardingMCP("github")

	if !st.Get().DisabledMCPs["github"] {
		t.Fatal("expected github MCP to be disabled")
	}
}

func TestOnboardingHistoryImmutability(t *testing.T) {
	s := OnboardingState{
		Step:    StepProviderSrc,
		Scope:   "workspace",
		History: make([]OnboardingStep, 0, 4),
	}

	s.GoToStep(StepMode)
	firstHist := s.History

	s.GoToStep(StepTools)
	secondHist := s.History

	// Going back and branching to a different step must not overwrite earlier snapshots.
	if !s.GoBack() {
		t.Fatal("expected GoBack to succeed")
	}

	if s.Step != StepMode {
		t.Fatalf("expected StepMode after GoBack, got %v", s.Step)
	}

	s.GoToStep(StepAttribution)

	if len(firstHist) != 1 || firstHist[0] != StepProviderSrc {
		t.Fatalf("first history snapshot mutated: %+v", firstHist)
	}

	if len(secondHist) != 2 || secondHist[0] != StepProviderSrc || secondHist[1] != StepMode {
		t.Fatalf("second history snapshot mutated: %+v", secondHist)
	}

	if !s.GoBack() || s.Step != StepMode {
		t.Fatalf("expected StepMode after GoBack, got %v", s.Step)
	}

	if !s.GoBack() || s.Step != StepProviderSrc || len(s.History) != 0 {
		t.Fatalf("expected StepProviderSrc with empty history, got step=%v hist=%+v", s.Step, s.History)
	}

	if s.GoBack() {
		t.Fatal("expected GoBack to return false when history is empty")
	}
}

// TestOnboardingUserScopeSkipsToolsStep pins the deterministic-availability
// behavior: the user scope has no repository to write WORKSPACE.md policies
// into, so the tool-selection step is skipped entirely.
func TestOnboardingUserScopeSkipsToolsStep(t *testing.T) {
	st := onboardingActions{
		newOnboardingStore(
			state.OnboardingRequest{
				Workspace: "/workspace/test",
				Status:    api.WorkspaceStatus{Path: "/workspace/test", IsTrusted: true},
			},
		),
	}

	if s := st.Get(); s.Scope != "user" {
		t.Fatalf("expected Scope=user with no global providers, got %+v", s)
	}

	st.GoToStep(StepMode)
	st.GoToStep(StepTools)

	s := st.Get()
	if s.Step != StepAttribution {
		t.Fatalf("expected user scope to skip StepTools and land on attribution, got %v", s.Step)
	}

	st.GoToStep(StepReview)

	if s := st.Get(); s.Step != StepReview {
		t.Fatalf("expected StepReview after StepAttribution, got %v", s.Step)
	}
}

func TestOnboardingAttributionStateAndResolution(t *testing.T) {
	// 1. First-run setup (nil Attribution) defaults to enabled in the wizard.
	firstRun := onboardingActions{
		newOnboardingStore(state.OnboardingRequest{
			Workspace: "/workspace/test",
			Status:    api.WorkspaceStatus{Path: "/workspace/test", IsTrusted: true},
		}),
	}

	if !firstRun.Get().AttributionEnabled {
		t.Fatal("expected first-run onboarding to default AttributionEnabled=true")
	}

	got := resolvedOnboardingAttribution(firstRun.Get())
	if got == nil || !got.IsEnabled() ||
		got.Commit == nil || *got.Commit != api.DefaultCommitAttribution ||
		got.PR == nil || *got.PR != api.DefaultPRAttribution {
		t.Fatalf("resolvedOnboardingAttribution (first-run default) = %+v", got)
	}

	firstRun.SetOnboardingAttribution(false)

	disabled := resolvedOnboardingAttribution(firstRun.Get())
	if disabled == nil || disabled.IsEnabled() ||
		disabled.Commit == nil || *disabled.Commit != "" ||
		disabled.PR == nil || *disabled.PR != "" {
		t.Fatalf("resolvedOnboardingAttribution (disabled) = %+v", disabled)
	}

	// 2. Re-running /setup preserves custom enabled attribution when kept enabled.
	customCommit := "Assisted-by: Custom"
	customPR := "Custom PR footer"
	reRunEnabled := onboardingActions{
		newOnboardingStore(state.OnboardingRequest{
			Workspace: "/workspace/test",
			Status: api.WorkspaceStatus{
				Path:      "/workspace/test",
				IsTrusted: true,
				Attribution: &api.AttributionSettings{
					Commit: &customCommit,
					PR:     &customPR,
				},
			},
		}),
	}

	if !reRunEnabled.Get().AttributionEnabled {
		t.Fatal("expected re-run with enabled attribution to start enabled")
	}

	preserved := resolvedOnboardingAttribution(reRunEnabled.Get())
	if preserved.Commit == nil || *preserved.Commit != customCommit ||
		preserved.PR == nil || *preserved.PR != customPR {
		t.Fatalf("expected custom attribution to be preserved, got %+v", preserved)
	}

	// 3. Re-running /setup after disabling starts disabled and restores defaults if re-enabled.
	reRunDisabled := onboardingActions{
		newOnboardingStore(state.OnboardingRequest{
			Workspace: "/workspace/test",
			Status: api.WorkspaceStatus{
				Path:        "/workspace/test",
				IsTrusted:   true,
				Attribution: api.DisabledAttributionSettings(),
			},
		}),
	}

	if reRunDisabled.Get().AttributionEnabled {
		t.Fatal("expected re-run with disabled attribution to start disabled")
	}

	reRunDisabled.SetOnboardingAttribution(true)

	restored := resolvedOnboardingAttribution(reRunDisabled.Get())
	if restored.Commit == nil || *restored.Commit != api.DefaultCommitAttribution ||
		restored.PR == nil || *restored.PR != api.DefaultPRAttribution {
		t.Fatalf("expected default attribution when re-enabling, got %+v", restored)
	}
}

func TestSetOnboardingOAuth(t *testing.T) {
	status := api.WorkspaceStatus{
		Path:      "/workspace/test",
		IsTrusted: true,
	}
	st := onboardingActions{newOnboardingStore(state.OnboardingRequest{Workspace: "/workspace/test", Status: status})}

	st.SetOnboardingOAuth("authorizing", "https://accounts.google.com/o/oauth2/v2/auth?client_id=xyz", "", "")

	s := st.Get()
	if s.OAuthStatus != "authorizing" || s.OAuthAuthURL == "" {
		t.Fatalf("expected authorizing status, got %+v", s)
	}

	st.SetOnboardingOAuth("authenticated", "", "developer@example.com", "")

	s = st.Get()
	if s.OAuthStatus != "authenticated" || s.OAuthAccount != "developer@example.com" {
		t.Fatalf("expected authenticated with account, got %+v", s)
	}

	st.SetOnboardingOAuth("error", "", "", "auth failed")

	s = st.Get()
	if s.OAuthStatus != "error" || s.OAuthError != "auth failed" {
		t.Fatalf("expected error status, got %+v", s)
	}
}
