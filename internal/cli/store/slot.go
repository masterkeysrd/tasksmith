package store

import (
	"slices"
	"strconv"
	"strings"

	"github.com/masterkeysrd/kite/extras/kites"
)

// SlotKind identifies the kind of UI component rendered in the Slot.
type SlotKind string

const (
	SlotKindTrust          SlotKind = "workspace_trust"
	SlotKindPermission     SlotKind = "permission"
	SlotKindQuestion       SlotKind = "question"
	SlotKindPlanReview     SlotKind = "plan_review"
	SlotKindPicker         SlotKind = "picker"
	SlotKindAutocomplete   SlotKind = "autocomplete"
	SlotKindModelSwitch    SlotKind = "model_switch"
	SlotKindProviderReauth SlotKind = "provider_reauth"
)

// ModelSwitchRequest describes a pending confirmation prompt when switching
// models would drop active-session modalities.
type ModelSwitchRequest struct {
	Model             string
	MissingModalities []string
}

// ProviderReauthRequest describes a pending inline re-authentication prompt
// shown when a turn fails because an OAuth provider session expired.
type ProviderReauthRequest struct {
	Provider string
	Message  string
}

// HidesComposer reports whether this slot kind should hide the Composer while active.
func (k SlotKind) HidesComposer() bool {
	switch k {
	case SlotKindTrust,
		SlotKindPermission,
		SlotKindQuestion,
		SlotKindPlanReview,
		SlotKindPicker,
		SlotKindModelSwitch,
		SlotKindProviderReauth:
		return true
	default:
		return false
	}
}

// SlotItem is a pure data descriptor enqueued into the Slot.
type SlotItem struct {
	ID   string
	Kind SlotKind
	Data any
}

// SlotState holds the FIFO queue of SlotItems and the currently active front item.
type SlotState struct {
	Active *SlotItem
	Queue  []SlotItem
}

func (state *SlotState) setQueue(items []SlotItem) {
	if len(items) == 0 {
		*state = SlotState{}
		return
	}
	state.Queue = items
	state.Active = &items[0]
}

// UseSlot subscribes a component to a selection from SlotState.
func UseSlot[U any](selector func(SlotState) U) U {
	s := Use()
	return kites.Use(s.slot, selector)
}

// GetSlot returns the current SlotState snapshot.
func (s *Store) GetSlot() SlotState {
	return s.slot.Get()
}

// UseActiveSlot returns the currently active SlotItem, or nil if none.
func UseActiveSlot() *SlotItem {
	return UseSlot(func(s SlotState) *SlotItem {
		return s.Active
	})
}

// UseHideComposer reports whether the currently active slot component hides the composer.
func UseHideComposer() bool {
	return UseSlot(func(s SlotState) bool {
		return s.Active != nil && s.Active.Kind.HidesComposer()
	})
}

// UseHasActiveSlot reports whether there is currently an active slot.
func UseHasActiveSlot() bool {
	return UseSlot(func(s SlotState) bool {
		return s.Active != nil
	})
}

// EnqueueSlot enqueues an item into the slot queue. If item.ID is empty, a unique
// non-empty ID is automatically assigned. If an item with the same ID already exists,
// it is updated in place to prevent duplicates.
func (s *Store) EnqueueSlot(item SlotItem) {
	if strings.TrimSpace(item.ID) == "" {
		item.ID = "slot-" + strconv.FormatUint(s.nextSlotID.Add(1), 10)
	}
	s.slot.Update(kites.Bind((*SlotState).EnqueueSlot, item))
}

func (state *SlotState) EnqueueSlot(item SlotItem) {
	for i, existing := range state.Queue {
		if existing.ID == item.ID {
			state.Queue[i] = item
			state.setQueue(state.Queue)

			return
		}
	}
	state.setQueue(append(state.Queue, item))
}

// RemoveSlot removes the item with matching ID from the slot queue.
func (s *Store) RemoveSlot(id string) {
	if id == "" {
		return
	}
	s.slot.Update(kites.Bind((*SlotState).RemoveSlot, id))
}

func (state *SlotState) RemoveSlot(id string) {
	for i, item := range state.Queue {
		if item.ID == id {
			state.setQueue(slices.Delete(state.Queue, i, i+1))
			return
		}
	}
}

// DequeueSlot removes the front item from the slot queue if non-empty.
func (s *Store) DequeueSlot() {
	s.slot.Update((*SlotState).DequeueSlot)
}

func (state *SlotState) DequeueSlot() {
	if len(state.Queue) == 0 {
		return
	}

	state.setQueue(state.Queue[1:])
}

// ClearSlot resets SlotState to empty.
func (s *Store) ClearSlot() {
	s.slot.Reset()
}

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
