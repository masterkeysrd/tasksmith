package store

import uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"

func (s *Store) LoadStatusLine() {
	s.Stores.LoadStatusLine()
}

func (s *Store) ApplyStatusLine(cfg uistate.StatusLineConfig) ([]string, error) {
	return s.Stores.ApplyStatusLine(cfg)
}

func (s *Store) SaveStatusLine(cfg uistate.StatusLineConfig) ([]string, error) {
	return s.Stores.SaveStatusLine(cfg)
}

func (s *Store) GetStatusLine() uistate.StatusLineConfig {
	return s.Stores.GetStatusLine()
}

func (s *Store) GetStatusLineDropped() []string {
	return s.Stores.GetStatusLineDropped()
}
