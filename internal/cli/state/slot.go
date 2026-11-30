package state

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
	NextSlotID uint64
	Active     *SlotItem
	Queue      []SlotItem
}

func (state *SlotState) setQueue(items []SlotItem) {
	if len(items) == 0 {
		state.Active = nil
		state.Queue = nil

		return
	}
	state.Queue = items
	state.Active = &items[0]
}

// UseSlot subscribes a component to a selection from SlotState.
func UseSlot[U any](selector func(SlotState) U) U {
	return kites.UseContext(SlotCtx, selector)
}

// GetSlot returns the current SlotState snapshot.
func (s *Stores) GetSlot() SlotState {
	return s.Slot.Get()
}

// UseActiveSlot returns the currently active SlotItem, or nil if none.
func UseActiveSlot() *SlotItem {
	return UseSlot(SlotState.ActiveItem)
}

// UseHideComposer reports whether the currently active slot component hides the composer.
func UseHideComposer() bool {
	return UseSlot(SlotState.HidesComposer)
}

// UseHasActiveSlot reports whether there is currently an active slot.
func UseHasActiveSlot() bool {
	return UseSlot(SlotState.HasActive)
}

// EnqueueSlot enqueues an item into the slot queue. If item.ID is empty, a unique
// non-empty ID is automatically assigned. If an item with the same ID already exists,
// it is updated in place to prevent duplicates.
func (s *Stores) EnqueueSlot(item SlotItem) {
	s.Slot.Update(kites.Bind((*SlotState).Enqueue, item))
}

func (state *SlotState) Enqueue(item SlotItem) {
	if strings.TrimSpace(item.ID) == "" {
		state.NextSlotID++
		item.ID = "slot-" + strconv.FormatUint(state.NextSlotID, 10)
	}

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
func (s *Stores) RemoveSlot(id string) {
	if id == "" {
		return
	}
	s.Slot.Update(kites.Bind((*SlotState).Remove, id))
}

func (state *SlotState) Remove(id string) {
	for i, item := range state.Queue {
		if item.ID == id {
			state.setQueue(slices.Delete(state.Queue, i, i+1))
			return
		}
	}
}

// DequeueSlot removes the front item from the slot queue if non-empty.
func (s *Stores) DequeueSlot() {
	s.Slot.Update((*SlotState).Dequeue)
}

func (state *SlotState) Dequeue() {
	if len(state.Queue) == 0 {
		return
	}

	state.setQueue(state.Queue[1:])
}

// ClearSlot resets SlotState to empty.
func (s *Stores) ClearSlot() {
	s.Slot.Update(func(state *SlotState) { state.setQueue(nil) })
}

func (s SlotState) ActiveItem() *SlotItem { return s.Active }

func (s SlotState) HidesComposer() bool { return s.Active != nil && s.Active.Kind.HidesComposer() }

func (s SlotState) HasActive() bool { return s.Active != nil }

const WorkspaceTrustSlot = "workspace-trust"

func (s *SlotState) DismissWorkspaceTrust() { s.Remove(WorkspaceTrustSlot) }
