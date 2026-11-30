package store

import uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"

// SetProviderAuthLauncher registers the callback invoked when the inline
// re-authentication prompt starts a provider sign-in flow.
func (s *Store) SetProviderAuthLauncher(fn func(provider string)) {
	s.providerAuthLauncherMu.Lock()
	s.providerAuthLauncher = fn
	s.providerAuthLauncherMu.Unlock()
}

// LaunchProviderAuth triggers the registered provider sign-in screen, if any.
func (s *Store) LaunchProviderAuth(provider string) {
	s.providerAuthLauncherMu.RLock()
	fn := s.providerAuthLauncher
	s.providerAuthLauncherMu.RUnlock()

	if fn != nil {
		fn(provider)
	}
}

func (s *Store) GetSlot() uistate.SlotState {
	return s.Stores.GetSlot()
}

func (s *Store) EnqueueSlot(item uistate.SlotItem) {
	s.Stores.EnqueueSlot(item)
}

func (s *Store) RemoveSlot(id string) {
	s.Stores.RemoveSlot(id)
}

func (s *Store) DequeueSlot() {
	s.Stores.DequeueSlot()
}

func (s *Store) ClearSlot() {
	s.Stores.ClearSlot()
}
