package controller

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func (acc *conversationAccumulator) applyEvent(event api.Event) {
	acc.mu.Lock()
	defer acc.mu.Unlock()

	if event.Type != api.EventChunk {
		acc.flushFrameLocked()
		acc.lastChunk = time.Time{}
	}

	switch event.Type {
	case api.EventConnected:
		return

	case api.EventCompactionStarted:
		p, ok := event.Payload.(api.CompactionStartedEvent)
		if ok && acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}
		acc.status = uistate.StreamRunning
		acc.sessionStatus = api.StatusCompacting
		acc.publishLocked()

	case api.EventUsageUpdated:
		p, ok := event.Payload.(api.UsageUpdatedEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}

		if acc.hooks.onUsage != nil {
			acc.hooks.onUsage(p.Usage)
		}
		// A finished LLM call is now part of the session totals; drop its running count.
		if p.Usage.Totals.Calls > acc.baseCalls {
			acc.baseCalls = p.Usage.Totals.Calls
			acc.callInput, acc.callOutput = 0, 0
			acc.publishLocked()
		}

	case api.EventQuotaUpdated:
		p, ok := event.Payload.(api.QuotaUpdatedEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}

		if acc.hooks.onQuota != nil {
			acc.hooks.onQuota(p)
		}

	case api.EventContextUpdated:
		p, ok := event.Payload.(api.ContextUpdatedEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}

		if acc.hooks.onContext != nil {
			acc.hooks.onContext(p.Context)
		}

	case api.EventSessionUpdated:
		p, ok := event.Payload.(api.SessionUpdatedEvent)
		if !ok {
			return
		}

		if acc.hooks.onSessionUpdated != nil {
			acc.hooks.onSessionUpdated(p.Session)
		}

	case api.EventStatusChanged:
		p, ok := event.Payload.(api.StatusChangedEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}

		acc.sessionStatus = p.Status
		switch p.Status {
		case api.StatusWaitingPermission:
			acc.status = uistate.StreamWaitingPermission
		case api.StatusWaitingQuestion:
			acc.status = uistate.StreamWaitingQuestion
		case api.StatusWaitingPlanReview:
			acc.status = uistate.StreamWaitingPlanReview
		case api.StatusIdle:
			acc.status = uistate.StreamIdle
		default:
			acc.status = uistate.StreamRunning
			acc.markParentTurnLocked()
		}
		acc.publishLocked()

	case api.EventEntryAdded:
		p, ok := event.Payload.(api.EntryAddedEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}

		if p.Entry.Kind != api.TimelineKindMessage {
			if p.Entry.Kind == api.TimelineKindCommand {
				acc.pendingCommand = ""
				acc.pendingCommandID = ""
				acc.queue = slices.DeleteFunc(acc.queue, func(item api.QueueItem) bool {
					return item.ID == p.Entry.ID
				})
				acc.publishLocked()
				acc.appendTimeline(p.Entry)

				return
			}

			if p.Entry.Kind == api.TimelineKindInterrupted {
				acc.status = uistate.StreamIdle
				acc.sessionStatus = api.StatusIdle
				acc.err = nil
				acc.pendingUser = nil
				acc.pendingCommand = ""
				acc.pendingCommandID = ""
				acc.clearPermissionsLocked()
				acc.clearQuestionsLocked()
				acc.clearPlanReviewsLocked()
				acc.discardDraftLocked()
				acc.publishLocked()
				acc.appendTimeline(p.Entry)

				return
			}

			if p.Entry.Kind == api.TimelineKindQuestion && p.Entry.Question != nil {
				acc.recordQuestionLocked(*p.Entry.Question)
				acc.removeQuestionLocked(p.Entry.Question.Request.ID)
				acc.publishLocked()

				return
			}

			if p.Entry.Kind == api.TimelineKindPlanReview && p.Entry.PlanReview != nil {
				acc.removePlanReviewLocked(p.Entry.PlanReview.Request.ID)
				acc.publishLocked()

				return
			}

			if p.Entry.Kind == api.TimelineKindPermission {
				if p.Entry.Permission != nil {
					if p.Entry.Permission.Review != nil && p.Entry.Permission.Request.ToolCallID != "" {
						if acc.permissionReviews == nil {
							acc.permissionReviews = make(map[string]api.PermissionReview)
						}
						acc.permissionReviews[p.Entry.Permission.Request.ToolCallID] = *p.Entry.Permission.Review
					}
					reqID := p.Entry.Permission.Request.ID
					acc.permissions = slices.DeleteFunc(acc.permissions, func(r api.PermissionRequest) bool {
						return r.ID == reqID
					})
					acc.removeSlot(permSlotID(reqID))

					if len(acc.permissions) == 0 && acc.status == uistate.StreamWaitingPermission {
						switch {
						case len(acc.questions) > 0:
							acc.status, acc.sessionStatus = uistate.StreamWaitingQuestion, api.StatusWaitingQuestion
						case len(acc.planReviews) > 0:
							acc.status, acc.sessionStatus = uistate.StreamWaitingPlanReview, api.StatusWaitingPlanReview
						default:
							acc.status = uistate.StreamRunning
						}
					}
					acc.publishLocked()

					if p.Entry.Permission.Request.ToolName == "net" && p.Entry.Permission.Review != nil {
						acc.appendTimeline(p.Entry)
					}
				}

				return
			}

			// Non-message timeline entry: flush to Transcript
			acc.appendTimeline(p.Entry)
			acc.applyTimelineMetadata(p.Entry)

			return
		}

		if p.Entry.Message == nil {
			return
		}

		msg := *p.Entry.Message
		// Check if this confirms our pending user message
		if acc.pendingUser != nil && acc.pendingUser.ID == msg.ID {
			acc.pendingUser = nil
		} else if msg.Role != api.RoleUser {
			acc.promotePendingUserLocked()
		}
		acc.queue = slices.DeleteFunc(acc.queue, func(item api.QueueItem) bool {
			return item.ID == msg.ID
		})

		_ = acc.addMessageLocked(msg)
		switch msg.Role {
		case api.RoleUser:
			// A delegated command echoes its invocation after the turn that carried
			// it may already have ended, so a late confirmation must not restart the
			// spinner or discard the turn's outcome.
			if acc.status != uistate.StreamCompleted && acc.status != uistate.StreamFailed {
				acc.status, acc.err = uistate.StreamRunning, nil
				acc.sessionStatus = api.StatusThinking
			}
		case api.RoleAssistant:
			acc.markParentTurnLocked()
			hasToolCall := false

			for _, b := range msg.Content {
				if b.Type == api.BlockToolCall {
					hasToolCall = true
					break
				}
			}

			if hasToolCall {
				acc.sessionStatus = api.StatusExecuting
			}
		case api.RoleTool:
			acc.markParentTurnLocked()

			acc.sessionStatus = api.StatusThinking
			if acc.status == uistate.StreamWaitingPermission && len(acc.permissions) == 0 {
				acc.status = uistate.StreamRunning
			}
		}
		acc.publishLocked()

	case api.EventChunk:
		p, ok := event.Payload.(api.ChunkEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}

		if _, persisted := acc.identities[p.Chunk.ID]; persisted {
			return
		}
		acc.markParentTurnLocked()
		acc.promotePendingUserLocked()

		_ = acc.addChunkLocked(p.Chunk)
		if p.Chunk.Usage != nil {
			// Each chunk carries the call's cumulative usage, so it replaces the last value.
			acc.callInput, acc.callOutput = int64(p.Chunk.Usage.Input), int64(p.Chunk.Usage.Output)
		}
		acc.status, acc.err = uistate.StreamRunning, nil
		hasGenerating := false
		hasThinking := false

		for _, b := range p.Chunk.Content {
			switch b.Type {
			case api.BlockText, api.BlockToolCall:
				hasGenerating = true
			case api.BlockReasoning:
				hasThinking = true
			}
		}

		previousStatus := acc.sessionStatus
		switch {
		case hasGenerating:
			acc.sessionStatus = api.StatusGenerating
		case hasThinking:
			acc.sessionStatus = api.StatusThinking
		case acc.sessionStatus == "" || acc.sessionStatus == api.StatusIdle:
			acc.sessionStatus = api.StatusGenerating
		}

		if previousStatus != acc.sessionStatus || p.Chunk.Done {
			acc.lastChunk = time.Time{}
		}
		acc.publishChunkLocked()

	case api.EventPermissionRequested:
		p, ok := event.Payload.(api.PermissionRequestedEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}

		acc.addPermissionsLocked(p.Permissions)

		if len(acc.permissions) > 0 {
			acc.status, acc.err = uistate.StreamWaitingPermission, nil
			acc.sessionStatus = api.StatusWaitingPermission
		}
		acc.publishLocked()

	case api.EventQuestionRequested:
		p, ok := event.Payload.(api.QuestionRequestedEvent)
		if !ok || (acc.sessionID != "" && p.SessionID != acc.sessionID) {
			return
		}
		acc.addQuestionsLocked(p.Questions)

		if len(acc.questions) > 0 && len(acc.permissions) == 0 {
			acc.status, acc.err = uistate.StreamWaitingQuestion, nil
			acc.sessionStatus = api.StatusWaitingQuestion
		}
		acc.publishLocked()

	case api.EventPlanReviewRequested:
		p, ok := event.Payload.(api.PlanReviewRequestedEvent)
		if !ok || (acc.sessionID != "" && p.SessionID != acc.sessionID) {
			return
		}
		acc.addPlanReviewsLocked(p.PlanReviews)

		if len(acc.planReviews) > 0 && len(acc.permissions) == 0 && len(acc.questions) == 0 {
			acc.status, acc.err = uistate.StreamWaitingPlanReview, nil
			acc.sessionStatus = api.StatusWaitingPlanReview
		}
		acc.publishLocked()

	case api.EventTaskUpdated:
		p, ok := event.Payload.(api.TaskUpdatedEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}

		if acc.hooks.onTaskUpdated != nil {
			acc.hooks.onTaskUpdated(p.Task)
		}

	case api.EventTodosUpdated:
		p, ok := event.Payload.(api.TodosUpdatedEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}
		acc.todos = slices.Clone(p.Todos)
		acc.publishLocked()

	case api.EventCommandStarted:
		p, ok := event.Payload.(api.CommandStartedEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}
		acc.queue = slices.DeleteFunc(acc.queue, func(item api.QueueItem) bool {
			return item.ID == p.ID
		})
		acc.markParentTurnLocked()
		acc.status = uistate.StreamRunning
		acc.sessionStatus = api.StatusExecuting
		acc.pendingCommandID = p.ID
		acc.pendingCommand = p.Command
		acc.publishLocked()

	case api.EventQueueUpdated:
		p, ok := event.Payload.(api.QueueUpdatedEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}
		acc.queue = acc.filterActiveQueueLocked(p.Queue)
		acc.publishLocked()

	case api.EventCompleted:
		p, ok := event.Payload.(api.CompletedEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}
		acc.pendingCommand = ""
		acc.pendingCommandID = ""
		acc.status, acc.err = uistate.StreamCompleted, nil
		acc.sessionStatus = api.StatusIdle
		acc.resolvePendingUserLocked()
		acc.discardDraftLocked()
		acc.clearPermissionsLocked()
		acc.clearQuestionsLocked()
		acc.clearPlanReviewsLocked()
		acc.publishLocked()

	case api.EventError:
		p, ok := event.Payload.(api.ErrorEvent)
		if !ok {
			return
		}

		if acc.sessionID != "" && p.SessionID != acc.sessionID {
			return
		}
		acc.pendingCommand = ""
		acc.pendingCommandID = ""
		acc.status = uistate.StreamFailed
		acc.sessionStatus = api.StatusIdle
		acc.resolvePendingUserLocked()

		if p.Error == "" {
			acc.err = errors.New("server reported a failure without details")
		} else {
			acc.err = fmt.Errorf("%s", p.Error)
		}
		acc.discardDraftLocked()
		acc.clearPermissionsLocked()
		acc.clearQuestionsLocked()
		acc.clearPlanReviewsLocked()
		acc.publishLocked()

		if acc.hooks.onError != nil {
			acc.hooks.onError("Error", p.Error)
		}

		if p.Code == api.ErrCodeProviderAuthExpired || p.Code == api.ErrCodeProviderAuthInvalid {
			if acc.hooks.onRefreshWarnings != nil {
				acc.hooks.onRefreshWarnings()
			}
		}

		if p.Code == api.ErrCodeProviderAuthExpired {
			if prov := strings.TrimSpace(p.Provider); prov != "" {
				acc.enqueueSlot(uistate.SlotItem{
					ID:   "reauth-" + prov,
					Kind: uistate.SlotKindProviderReauth,
					Data: uistate.ProviderReauthRequest{
						Provider: prov,
						Message:  p.Error,
					},
				})
			}
		}
	}
}

func (acc *conversationAccumulator) addChunkLocked(chunk api.Chunk) error {
	for _, block := range chunk.Content {
		if err := validateConversationBlock(block, true); err != nil {
			return err
		}
	}

	if acc.draft < 0 {
		acc.draft = len(acc.messages)
		acc.messages = append(acc.messages, conversationMessage{
			id:      acc.messageID("", ""),
			message: api.Message{Role: api.RoleAssistant}, draft: true,
		})
	}

	record := &acc.messages[acc.draft]
	for _, block := range chunk.Content {
		record.message.Content = acc.appendConversationBlock(record.message.Content, block)
	}
	record.done = chunk.Done

	return nil
}

func (acc *conversationAccumulator) stopFrameLocked() {
	if acc.timer != nil {
		acc.timer.Stop()
		acc.timer = nil
	}
	acc.lastChunk = time.Time{}
}

func (acc *conversationAccumulator) flushFrameLocked() {
	if acc.timer != nil {
		acc.publishLocked()
	}
}

func (acc *conversationAccumulator) publishChunkLocked() {
	delay := acc.frame - time.Since(acc.lastChunk)
	if delay <= 0 {
		acc.publishLocked()
		acc.lastChunk = time.Now()

		return
	}

	if acc.timer != nil {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		acc.mu.Lock()
		defer acc.mu.Unlock()

		if acc.timer == timer {
			acc.publishLocked()
			acc.lastChunk = time.Now()
		}
	})
	acc.timer = timer
}
