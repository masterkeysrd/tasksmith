package store

import (
	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func (s *Store) StartOnboarding(wsPath string, status api.WorkspaceStatus, isSetupCmd bool) {
	s.DismissWorkspaceTrust()
	s.Stores.App.Update(kites.Bind((*uistate.AppState).StartOnboarding, uistate.OnboardingRequest{
		Workspace:  wsPath,
		Status:     status,
		IsSetupCmd: isSetupCmd,
	}))
}

func (s *Store) CloseOnboarding() {
	s.Stores.App.Update((*uistate.AppState).CloseOnboarding)
}
