package controller

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	uistate "github.com/masterkeysrd/tasksmith/internal/ui/state"
)

func (acc *conversationAccumulator) addMessageLocked(message api.Message) error {
	if message.ID == "" || message.Role == "" {
		return errors.New("conversation: persisted messages require an ID and role")
	}

	if _, exists := acc.identities[message.ID]; exists {
		return nil
	}

	for _, block := range message.Content {
		if err := validateConversationBlock(block, false); err != nil {
			return err
		}
	}

	if message.Role == api.RoleAssistant && acc.draft >= 0 {
		record := acc.messages[acc.draft]
		record.id = acc.messageID(message.ID, record.id)
		record.message, record.draft, record.done = cloneConversationMessage(message), false, true
		acc.discardDraftLocked()
		acc.messages = append(acc.messages, record)
	} else {
		acc.messages = append(acc.messages, conversationMessage{
			id: acc.messageID(message.ID, ""), message: cloneConversationMessage(message), done: true,
		})
	}

	if message.Role == api.RoleTool {
		acc.resolvedTools[message.ToolCallID] = true
		if message.Name == "todos" && len(message.StructuredContent) > 0 {
			var out api.TodosOutput
			if err := json.Unmarshal(message.StructuredContent, &out); err == nil && out.Todos != nil {
				acc.todos = slices.Clone(out.Todos)
			}
		}

		for _, req := range slices.Clone(acc.questions) {
			if req.ToolCallID == message.ToolCallID {
				acc.removeQuestionLocked(req.ID)
			}
		}

		for _, req := range acc.permissions {
			if req.ToolCallID == message.ToolCallID {
				acc.removeSlot(permSlotID(req.ID))
			}
		}
		acc.permissions = slices.DeleteFunc(acc.permissions, func(request api.PermissionRequest) bool {
			return request.ToolCallID == message.ToolCallID
		})
	}

	return nil
}

func (acc *conversationAccumulator) discardDraftLocked() {
	if acc.draft >= 0 && acc.draft < len(acc.messages) {
		acc.messages = slices.Delete(acc.messages, acc.draft, acc.draft+1)
		acc.draft = -1
		acc.textBuilder.Reset()
		acc.signatureBuilder.Reset()
	}
}

func (acc *conversationAccumulator) markFlushedLocked(msg uistate.Message) {
	acc.flushedIDs[msg.ID] = true

	for _, part := range msg.Parts {
		if tool := part.Tool; tool != nil {
			if tool.ID != "" {
				acc.flushedToolCalls[tool.ID] = true
			}

			if tool.Response != nil {
				delete(acc.questionRecords, tool.ID)
				delete(acc.permissionReviews, tool.ID)
				acc.flushedIDs[acc.identities[tool.Response.ID]] = true
			}
		}
	}
}

func (acc *conversationAccumulator) publishLocked() {
	acc.stopFrameLocked()
	history, streamMsgs := acc.projectLocked()

	// Flush newly confirmed history messages to Transcript
	for _, h := range history {
		if !acc.flushedIDs[h.ID] {
			acc.markFlushedLocked(h)
			acc.appendMessage(h)
		}
	}

	if acc.hooks.onTranscript != nil && (len(history) > 0 || len(acc.flushedToolCalls) > 0) {
		acc.messages = slices.DeleteFunc(acc.messages, func(record conversationMessage) bool {
			return acc.flushedIDs[record.id] ||
				(record.message.Role == api.RoleTool && acc.flushedToolCalls[record.message.ToolCallID])
		})
		if acc.draft >= 0 {
			acc.draft = slices.IndexFunc(acc.messages, func(record conversationMessage) bool { return record.draft })
		}
	}

	isStreaming := acc.status == uistate.StreamRunning || acc.status == uistate.StreamWaitingPermission ||
		acc.status == uistate.StreamWaitingQuestion ||
		acc.status == uistate.StreamWaitingPlanReview ||
		acc.pendingUser != nil ||
		acc.pendingCommand != "" ||
		(len(streamMsgs) > 0 &&
			acc.status != uistate.StreamIdle &&
			acc.status != uistate.StreamCompleted &&
			acc.status != uistate.StreamFailed)
	isWaiting := acc.status == uistate.StreamWaitingPermission || len(acc.permissions) > 0
	isWaitingQuestion := acc.status == uistate.StreamWaitingQuestion || len(acc.questions) > 0
	isWaitingPlanReview := acc.status == uistate.StreamWaitingPlanReview || len(acc.planReviews) > 0

	sessionStatus := acc.sessionStatus
	if sessionStatus == "" {
		switch {
		case isWaiting:
			sessionStatus = api.StatusWaitingPermission
		case isWaitingQuestion:
			sessionStatus = api.StatusWaitingQuestion
		case isWaitingPlanReview:
			sessionStatus = api.StatusWaitingPlanReview
		case isStreaming:
			sessionStatus = api.StatusThinking
		default:
			sessionStatus = api.StatusIdle
		}
	} else if !isStreaming && !isWaiting && !isWaitingQuestion && !isWaitingPlanReview {
		sessionStatus = api.StatusIdle
	}

	settled := false

	if isStreaming && !acc.wasStreaming {
		totals := acc.store.Session.Get().Usage.Totals
		if acc.turnStart.IsZero() {
			acc.turnStart = time.Now()
		}
		acc.baseInput, acc.baseOutput, acc.baseCalls = totals.Tokens.Input, totals.Tokens.Output, totals.Calls
		acc.callInput, acc.callOutput = 0, 0
	} else if !isStreaming && acc.wasStreaming {
		acc.endTurnLocked()
		settled = true
	}
	acc.wasStreaming = isStreaming

	if settled && acc.hooks.onTurnSettled != nil {
		acc.hooks.onTurnSettled(time.Now())
	}

	// A session with running delegated-command children but no turn of its own is
	// waiting on them, which is a different thing to tell the user than "I am
	// thinking". Autonomous invoke_agent workers run independently in TasksBar.
	running := len(acc.store.Session.Get().RunningDelegatedSubagents())
	acc.runningSubagents = running
	delegated := isStreaming && !acc.parentTurnActive && running > 0

	turnStart, baseIn, baseOut, callIn, callOut := acc.turnStart,
		acc.baseInput, acc.baseOutput, acc.callInput, acc.callOutput
	acc.publishStream(uistate.StreamState{
		TurnStartedAt:     turnStart,
		BaseInput:         baseIn,
		BaseOutput:        baseOut,
		CallInput:         callIn,
		CallOutput:        callOut,
		Messages:          streamMsgs,
		Streaming:         isStreaming,
		WaitingPermission: isWaiting,
		WaitingQuestion:   isWaitingQuestion,
		WaitingPlanReview: isWaitingPlanReview,
		Status:            sessionStatus,
		PendingCommand:    acc.pendingCommand,
		Queue:             append([]api.QueueItem(nil), acc.queue...),
		Todos:             append([]api.TodoItem(nil), acc.todos...),
		Delegated:         delegated,
		TurnFailed:        acc.status == uistate.StreamFailed && acc.err != nil,
	})
}

func (acc *conversationAccumulator) projectLocked() (history []uistate.Message, streamMsgs []uistate.Message) {
	messages := make([]uistate.Message, len(acc.messages))
	tools := make(map[string]*uistate.ToolPart)

	for i, record := range acc.messages {
		message := uistate.Message{
			ID: record.id, SourceID: record.message.ID, Role: record.message.Role,
			CreatedAt:   record.message.CreatedAt,
			Streaming:   record.draft && acc.status == uistate.StreamRunning && !record.done,
			Attachments: slices.Clone(record.message.Attachments),
		}
		if message.Role != api.RoleTool {
			for _, block := range record.message.Content {
				part := uistate.MessagePart{ID: record.id + ":" + strconv.Itoa(len(message.Parts))}

				switch block.Type {
				case api.BlockText:
					part.Type, part.Text = uistate.PartText, &uistate.TextPart{
						Text:        block.Text,
						Annotations: api.CloneAnnotations(block.Annotations),
					}
				case api.BlockReasoning:
					part.Type, part.Thought = uistate.PartThought, &uistate.ThoughtPart{
						Text:      block.Text,
						Signature: block.Signature,
					}
				case api.BlockToolCall:
					call := *block.ToolCall
					call.Args = maps.Clone(call.Args)

					part.Type, part.Tool = uistate.PartTool, &uistate.ToolPart{
						ID:   call.ID,
						Call: &call,
					}
					if call.ID != "" {
						tools[call.ID] = part.Tool
					}
				case api.BlockImage, api.BlockDocument, api.BlockAudio, api.BlockVideo:
					if block.Media == nil || len(message.Attachments) > 0 {
						continue
					}
					part.Type, part.Media = uistate.PartMedia, &uistate.MediaPart{
						BlockType: block.Type,
						Media:     *block.Media,
					}
				}

				if part.Type == "" {
					continue
				}
				message.Parts = append(message.Parts, part)
			}

			if message.Streaming && len(message.Parts) > 0 {
				if thought := message.Parts[len(message.Parts)-1].Thought; thought != nil {
					thought.Streaming = true
				}
			}
		}
		messages[i] = message
	}

	for i, record := range acc.messages {
		if record.message.Role != api.RoleTool {
			continue
		}

		response := cloneConversationMessage(record.message)
		if tool := tools[response.ToolCallID]; tool != nil {
			tool.Response = &response
			tool.PermissionReview = response.PermissionReview
		} else if acc.flushedToolCalls[response.ToolCallID] {
			continue
		} else {
			messages[i].Parts = []uistate.MessagePart{
				{
					ID:   "tool:" + response.ToolCallID,
					Type: uistate.PartTool,
					Tool: &uistate.ToolPart{
						ID:               response.ToolCallID,
						Response:         &response,
						PermissionReview: response.PermissionReview,
					},
				},
			}
		}
	}

	for id, record := range acc.questionRecords {
		if tool := tools[id]; tool != nil {
			copy := record
			tool.Question = &copy
		}
	}

	for id, review := range acc.permissionReviews {
		if tool := tools[id]; tool != nil && tool.PermissionReview == nil {
			copy := review
			tool.PermissionReview = &copy
		}
	}

	isActive := acc.status == uistate.StreamRunning || acc.status == uistate.StreamWaitingPermission ||
		acc.status == uistate.StreamWaitingQuestion ||
		acc.status == uistate.StreamWaitingPlanReview
	mutableSuffix := false

	for i, message := range messages {
		if message.Role == api.RoleTool && len(message.Parts) == 0 {
			continue
		}
		mutable := acc.messages[i].draft

		for j := range message.Parts {
			tool := message.Parts[j].Tool
			if tool == nil {
				continue
			}

			for _, request := range acc.permissions {
				if request.ToolCallID == tool.ID {
					tool.Permissions = append(tool.Permissions, request)
				}
			}

			switch {
			case tool.Response != nil && tool.Response.IsError:
				tool.Status = uistate.ToolFailed
			case tool.Response != nil:
				tool.Status = uistate.ToolSucceeded
			case tool.Response == nil && !isActive:
				tool.Status = uistate.ToolInterrupted
			case acc.status == uistate.StreamFailed:
				tool.Status = uistate.ToolInterrupted
			case len(tool.Permissions) > 0:
				tool.Status = uistate.ToolWaitingPermission
			case acc.messages[i].draft:
				tool.Status = uistate.ToolReceiving
			case acc.status == uistate.StreamRunning:
				tool.Status = uistate.ToolRunning
			default:
				tool.Status = uistate.ToolPending
			}
			mutable = mutable || (isActive && (tool.Call == nil || tool.Response == nil || len(tool.Permissions) > 0))
		}

		mutableSuffix = mutableSuffix || mutable
		if mutableSuffix {
			streamMsgs = append(streamMsgs, message)
		} else {
			history = append(history, message)
		}
	}

	if acc.pendingUser != nil {
		streamMsgs = append([]uistate.Message{*acc.pendingUser}, streamMsgs...)
	}

	return history, streamMsgs
}

func validateConversationBlock(block api.Block, partial bool) error {
	switch block.Type {
	case api.BlockText, api.BlockReasoning:
		return nil
	case api.BlockImage, api.BlockDocument, api.BlockAudio, api.BlockVideo:
		if block.Media == nil {
			return fmt.Errorf("conversation: %s block requires media descriptor", block.Type)
		}

		return nil
	case api.BlockToolCall:
		if block.ToolCall == nil || !partial && block.ToolCall.ID == "" {
			return errors.New("conversation: tool block requires a call and a final call ID")
		}

		return nil
	default:
		return fmt.Errorf("conversation: unsupported block type %q", block.Type)
	}
}

func (acc *conversationAccumulator) appendConversationBlock(blocks []api.Block, block api.Block) []api.Block {
	if block.Type == api.BlockToolCall {
		for i, block0 := range slices.Backward(blocks) {
			call := block0.ToolCall
			if block0.Type != api.BlockToolCall || call == nil {
				continue
			}
			sameID := block.ToolCall.ID != "" && call.ID == block.ToolCall.ID

			adjacentPartial := i == len(blocks)-1 && (call.ID == "" || block.ToolCall.ID == "") &&
				(call.Name == "" || block.ToolCall.Name == "" || call.Name == block.ToolCall.Name)
			if !sameID && !adjacentPartial {
				continue
			}

			if block.ToolCall.ID != "" {
				call.ID = block.ToolCall.ID
			}

			if block.ToolCall.Name != "" {
				call.Name = block.ToolCall.Name
			}

			if block.ToolCall.Args != nil {
				call.Args = maps.Clone(block.ToolCall.Args)
			}

			return blocks
		}
	}

	if block.Media != nil {
		delta := *block.Media
		if delta.ID != "" {
			for _, prev := range slices.Backward(blocks) {
				m := prev.Media
				if prev.Type != block.Type || m == nil || m.ID != delta.ID {
					continue
				}

				m.Transcript += delta.Transcript
				m.Thought = m.Thought || delta.Thought
				m.SHA256 = cmp.Or(delta.SHA256, m.SHA256)
				m.ByteSize = cmp.Or(delta.ByteSize, m.ByteSize)
				m.MIMEType = cmp.Or(delta.MIMEType, m.MIMEType)
				m.DisplayName = cmp.Or(delta.DisplayName, m.DisplayName)
				m.Pages = cmp.Or(delta.Pages, m.Pages)
				m.FileID = cmp.Or(delta.FileID, m.FileID)
				m.URL = cmp.Or(delta.URL, m.URL)

				return blocks
			}
		}

		block.Media = &delta
	}

	if block.Type == api.BlockText {
		block.Annotations = api.CloneAnnotations(block.Annotations)
	}

	if len(blocks) > 0 {
		last := &blocks[len(blocks)-1]
		if last.Type == block.Type {
			switch block.Type {
			case api.BlockText, api.BlockReasoning:
				acc.textBuilder.WriteString(block.Text)
				acc.signatureBuilder.WriteString(block.Signature)
				last.Text = acc.textBuilder.String()
				last.Signature = acc.signatureBuilder.String()

				if block.Type == api.BlockText {
					last.Annotations = append(last.Annotations, block.Annotations...)
				}

				return blocks
			}
		}
	}

	if block.ToolCall != nil {
		call := *block.ToolCall
		call.Args = maps.Clone(call.Args)
		block.ToolCall = &call
	}
	acc.textBuilder.Reset()
	acc.signatureBuilder.Reset()
	acc.textBuilder.WriteString(block.Text)
	acc.signatureBuilder.WriteString(block.Signature)

	return append(blocks, block)
}

func cloneConversationMessage(message api.Message) api.Message {
	message.Content = slices.Clone(message.Content)
	message.StructuredContent = slices.Clone(message.StructuredContent)

	message.Attachments = slices.Clone(message.Attachments)
	if message.PermissionReview != nil {
		review := *message.PermissionReview
		message.PermissionReview = &review
	}

	for i := range message.Content {
		message.Content[i].Annotations = api.CloneAnnotations(message.Content[i].Annotations)

		if call := message.Content[i].ToolCall; call != nil {
			cloned := *call
			cloned.Args = maps.Clone(call.Args)
			message.Content[i].ToolCall = &cloned
		}

		if media := message.Content[i].Media; media != nil {
			cloned := *media
			message.Content[i].Media = &cloned
		}
	}

	return message
}
