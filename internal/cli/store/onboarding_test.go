package store

import (
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
)

func TestStartOnboardingSteps(t *testing.T) {
	st := testStore(t)

	// 1. Untrusted workspace starts at StepTrust
	untrustedStatus := api.WorkspaceStatus{
		Path:      "/workspace/test",
		IsTrusted: false,
	}
	st.StartOnboarding("/workspace/test", untrustedStatus, false)

	s := st.GetOnboarding()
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
	st.StartOnboarding("/workspace/test", missingCredsStatus, false)

	s = st.GetOnboarding()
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
	st.StartOnboarding("/workspace/test", globalProvStatus, false)

	s = st.GetOnboarding()
	if s.Step != StepProviderSrc {
		t.Fatalf("expected StepProviderSrc, got %+v", s)
	}

	// 4. Trusted unconfigured without global providers starts at StepProviderPick
	emptyStatus := api.WorkspaceStatus{
		Path:         "/workspace/test",
		IsTrusted:    true,
		IsConfigured: false,
	}
	st.StartOnboarding("/workspace/test", emptyStatus, false)

	s = st.GetOnboarding()
	if s.Step != StepProviderPick || s.Scope != "user" {
		t.Fatalf("expected StepProviderPick with Scope=user, got %+v", s)
	}
}

func TestOnboardingNavigationAndToggles(t *testing.T) {
	st := testStore(t)

	status := api.WorkspaceStatus{
		Path:            "/workspace/test",
		IsTrusted:       true,
		GlobalProviders: []api.ProviderSummary{{Name: "anthropic", HasKey: true}},
	}
	st.StartOnboarding("/workspace/test", status, false)

	if s := st.GetOnboarding(); s.Scope != "workspace" {
		t.Fatalf("expected Scope=workspace with global providers, got %+v", s)
	}

	// Step navigation
	st.GoToStep(StepMode)

	s := st.GetOnboarding()
	if s.Step != StepMode || len(s.History) != 1 {
		t.Fatalf("expected StepMode with 1 history entry, got %+v", s)
	}

	st.GoToStep(StepTools)

	s = st.GetOnboarding()
	if s.Step != StepTools || len(s.History) != 2 {
		t.Fatalf("expected StepTools with 2 history entries, got %+v", s)
	}

	// Back
	if !st.GoBack() {
		t.Fatal("expected GoBack to succeed")
	}

	s = st.GetOnboarding()
	if s.Step != StepMode {
		t.Fatalf("expected to return to StepMode, got %v", s.Step)
	}

	// Toggles
	st.ToggleOnboardingTool("bash")

	if !st.GetOnboarding().DisabledTools["bash"] {
		t.Fatal("expected bash to be disabled")
	}
	st.ToggleOnboardingTool("bash")

	if st.GetOnboarding().DisabledTools["bash"] {
		t.Fatal("expected bash to be enabled after second toggle")
	}

	st.ToggleOnboardingMCP("github")

	if !st.GetOnboarding().DisabledMCPs["github"] {
		t.Fatal("expected github MCP to be disabled")
	}
}

// TestOnboardingUserScopeSkipsToolsStep pins the deterministic-availability
// behavior: the user scope has no repository to write WORKSPACE.md policies
// into, so the tool-selection step is skipped entirely.
func TestOnboardingUserScopeSkipsToolsStep(t *testing.T) {
	st := testStore(t)

	st.StartOnboarding("/workspace/test", api.WorkspaceStatus{Path: "/workspace/test", IsTrusted: true}, false)

	if s := st.GetOnboarding(); s.Scope != "user" {
		t.Fatalf("expected Scope=user with no global providers, got %+v", s)
	}

	st.GoToStep(StepMode)
	st.GoToStep(StepTools)

	s := st.GetOnboarding()
	if s.Step != StepReview {
		t.Fatalf("expected user scope to skip StepTools and land on review, got %v", s.Step)
	}
}

func TestSetOnboardingOAuth(t *testing.T) {
	st := testStore(t)

	status := api.WorkspaceStatus{
		Path:      "/workspace/test",
		IsTrusted: true,
	}
	st.StartOnboarding("/workspace/test", status, false)

	st.SetOnboardingOAuth("authorizing", "https://accounts.google.com/o/oauth2/v2/auth?client_id=xyz", "", "")

	s := st.GetOnboarding()
	if s.OAuthStatus != "authorizing" || s.OAuthAuthURL == "" {
		t.Fatalf("expected authorizing status, got %+v", s)
	}

	st.SetOnboardingOAuth("authenticated", "", "developer@example.com", "")

	s = st.GetOnboarding()
	if s.OAuthStatus != "authenticated" || s.OAuthAccount != "developer@example.com" {
		t.Fatalf("expected authenticated with account, got %+v", s)
	}

	st.SetOnboardingOAuth("error", "", "", "auth failed")

	s = st.GetOnboarding()
	if s.OAuthStatus != "error" || s.OAuthError != "auth failed" {
		t.Fatalf("expected error status, got %+v", s)
	}
}
