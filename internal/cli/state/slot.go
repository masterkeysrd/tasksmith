package state

import (
	"slices"
	"strconv"
	"strings"

	"github.com/masterkeysrd/kite/extras/kites"
)

var SlotCtx = kites.NewContext(SlotState{})

func NewSlot() *kites.Store[SlotState] {
	return kites.Create(SlotCtx.Default().Initial())
}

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

func (s *SlotState) setQueue(items []SlotItem) {
	if len(items) == 0 {
		s.Active = nil
		s.Queue = nil

		return
	}
	s.Queue = items
	s.Active = &items[0]
}

// UseSlot subscribes a component to a selection from SlotState.
func UseSlot[U any](selector func(SlotState) U) U {
	return kites.UseContext(SlotCtx, selector)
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

func (s *SlotState) Enqueue(item SlotItem) {
	if strings.TrimSpace(item.ID) == "" {
		s.NextSlotID++
		item.ID = "slot-" + strconv.FormatUint(s.NextSlotID, 10)
	}

	for i, existing := range s.Queue {
		if existing.ID == item.ID {
			s.Queue[i] = item
			s.setQueue(s.Queue)

			return
		}
	}
	s.setQueue(append(s.Queue, item))
}

func (s *SlotState) Remove(id string) {
	for i, item := range s.Queue {
		if item.ID == id {
			s.setQueue(slices.Delete(s.Queue, i, i+1))
			return
		}
	}
}

func (s *SlotState) Dequeue() {
	if len(s.Queue) == 0 {
		return
	}

	s.setQueue(s.Queue[1:])
}

func (s SlotState) ActiveItem() *SlotItem { return s.Active }

func (s SlotState) HidesComposer() bool { return s.Active != nil && s.Active.Kind.HidesComposer() }

func (s SlotState) HasActive() bool { return s.Active != nil }

const WorkspaceTrustSlot = "workspace-trust"

func (s *SlotState) DismissWorkspaceTrust() { s.Remove(WorkspaceTrustSlot) }
