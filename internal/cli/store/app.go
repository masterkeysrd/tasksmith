package store

import (
	"time"

	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func (s *Store) GetApp() uistate.AppState {
	return s.Stores.GetApp()
}

func (s *Store) SetHeaderMeta(version, workspace string) {
	s.Stores.SetHeaderMeta(version, workspace)
}

func (s *Store) SetCtrlCPending(pending bool) {
	s.Stores.SetCtrlCPending(pending)
}

func (s *Store) RequestExit() {
	s.Stores.RequestExit()
}

func (s *Store) SetHint(hint string) {
	s.Stores.SetHint(hint)
}

func (s *Store) SetDaemonStatus(status uistate.DaemonStatus) {
	s.Stores.SetDaemonStatus(status)
}

func (s *Store) SetDaemonReconnectState(status uistate.DaemonStatus, detail string, attempt int, nextRetry time.Time) {
	s.Stores.SetDaemonReconnectState(status, detail, attempt, nextRetry)
}

func (s *Store) ResetApp() {
	s.Stores.ResetApp()
}
