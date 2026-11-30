package store

import (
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
	Queue  *[]SlotItem
}

func normalizeSlotState(items []SlotItem) SlotState {
	if len(items) == 0 {
		return SlotState{
			Active: nil,
			Queue:  nil,
		}
	}
	q := make([]SlotItem, len(items))
	copy(q, items)

	return SlotState{
		Active: &q[0],
		Queue:  &q,
	}
}

// UseSlot subscribes a component to a comparable slice of SlotState.
func UseSlot[U comparable](selector func(SlotState) U) U {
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
	s.slot.Set(func(state SlotState) SlotState {
		var current []SlotItem
		if state.Queue != nil {
			current = append(current, *state.Queue...)
		}

		for i, existing := range current {
			if existing.ID == item.ID {
				current[i] = item
				return normalizeSlotState(current)
			}
		}
		current = append(current, item)

		return normalizeSlotState(current)
	})
}

// RemoveSlot removes the item with matching ID from the slot queue.
func (s *Store) RemoveSlot(id string) {
	if id == "" {
		return
	}
	s.slot.Set(func(state SlotState) SlotState {
		if state.Queue == nil || len(*state.Queue) == 0 {
			return state
		}
		var current []SlotItem

		found := false
		for _, item := range *state.Queue {
			if !found && item.ID == id {
				found = true
				continue
			}
			current = append(current, item)
		}

		if !found {
			return state
		}

		return normalizeSlotState(current)
	})
}

// DequeueSlot removes the front item from the slot queue if non-empty.
func (s *Store) DequeueSlot() {
	s.slot.Set(func(state SlotState) SlotState {
		if state.Queue == nil || len(*state.Queue) == 0 {
			return state
		}

		return normalizeSlotState((*state.Queue)[1:])
	})
}

// ClearSlot resets SlotState to empty.
func (s *Store) ClearSlot() {
	s.slot.Set(func(SlotState) SlotState {
		return SlotState{}
	})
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

func GetSlot() SlotState { return defaultStore.GetSlot() }

func EnqueueSlot(item SlotItem) { defaultStore.EnqueueSlot(item) }

func RemoveSlot(id string) { defaultStore.RemoveSlot(id) }

func DequeueSlot() { defaultStore.DequeueSlot() }

func ClearSlot() { defaultStore.ClearSlot() }

func SetProviderAuthLauncher(fn func(provider string)) { defaultStore.SetProviderAuthLauncher(fn) }

func LaunchProviderAuth(provider string) { defaultStore.LaunchProviderAuth(provider) }
