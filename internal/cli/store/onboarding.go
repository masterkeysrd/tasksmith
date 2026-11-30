package store

import (
	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
)

type OnboardingRequest struct {
	ID         uint64
	Workspace  string
	Status     api.WorkspaceStatus
	IsSetupCmd bool
}

func (state *AppState) StartOnboarding(req OnboardingRequest) {
	state.OnboardingSeq++
	req.ID = state.OnboardingSeq
	state.Onboarding = &req
}

func (state *AppState) CloseOnboarding() {
	state.Onboarding = nil
}

func (s *Store) StartOnboarding(wsPath string, status api.WorkspaceStatus, isSetupCmd bool) {
	s.DismissWorkspaceTrust()
	s.app.Update(kites.Bind((*AppState).StartOnboarding, OnboardingRequest{
		Workspace:  wsPath,
		Status:     status,
		IsSetupCmd: isSetupCmd,
	}))
}

func (s *Store) CloseOnboarding() {
	s.app.Update((*AppState).CloseOnboarding)
}
