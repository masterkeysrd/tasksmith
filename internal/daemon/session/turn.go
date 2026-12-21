package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tasks"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
)

var _ harness.Queue = (*Session)(nil)

// minTurnSummary is the shortest completed turn that gets a summary entry.
const minTurnSummary = 5 * time.Second

// Send initiates an asynchronous conversational turn with a user message or resolves
// a pending permission decision.
func (s *Session) Send(ctx context.Context, req api.SendRequest) error {
	return s.sendWithUserIntent(ctx, req, "")
}

func (s *Session) sendWithUserIntent(ctx context.Context, req api.SendRequest, userIntentOverride string) error {
	if s == nil {
		return errors.New("session: uninitialized session")
	}

	s.forkMu.RLock()
	defer s.forkMu.RUnlock()

	if s.IsClosing() {
		return context.Canceled
	}

	id := strings.TrimSpace(req.ID)
	if id != "" && (req.Question != nil || req.Decision != nil) {
		return fmt.Errorf("%w: cannot combine question/decision with id", ErrInvalidConfig)
	}

	if id != "" && req.PlanReview != nil {
		return fmt.Errorf("%w: cannot combine plan review decision with id", ErrInvalidConfig)
	}

	if id != "" && !uuid.Validate(id) {
		return fmt.Errorf("%w: invalid message id %q", ErrInvalidConfig, id)
	}

	if req.Compact != nil {
		if req.Question != nil || req.Decision != nil || req.PlanReview != nil ||
			strings.TrimSpace(req.Content) != "" ||
			len(req.Blocks) > 0 ||
			strings.TrimSpace(req.Command) != "" {
			return fmt.Errorf("%w: cannot combine compaction request with other input", ErrInvalidConfig)
		}
		s.Lock()
		if s.Running {
			s.Unlock()
			return ErrSessionRunning
		}
		s.Unlock()

		return s.startTurn(harness.Input{Compact: req.Compact})
	}

	if req.Question != nil {
		if req.Decision != nil || req.PlanReview != nil || strings.TrimSpace(req.Content) != "" ||
			len(req.Blocks) > 0 ||
			strings.TrimSpace(req.Command) != "" {
			return fmt.Errorf("%w: cannot combine question response with other input", ErrInvalidConfig)
		}

		return s.resumeInteraction(ctx, func(c context.Context) (bool, error) {
			return s.recordQuestion(c, *req.Question)
		})
	}

	if req.PlanReview != nil {
		if req.Decision != nil || strings.TrimSpace(req.Content) != "" || len(req.Blocks) > 0 ||
			strings.TrimSpace(req.Command) != "" {
			return fmt.Errorf("%w: cannot combine plan review decision with other input", ErrInvalidConfig)
		}

		return s.resumeInteraction(ctx, func(c context.Context) (bool, error) {
			return s.recordPlanReview(c, *req.PlanReview)
		})
	}

	if req.Decision != nil {
		if strings.TrimSpace(req.Content) != "" || len(req.Blocks) > 0 || strings.TrimSpace(req.Command) != "" {
			return fmt.Errorf("%w: cannot specify both message and decision", ErrInvalidConfig)
		}
		// Out-of-band sandbox host approvals resolve while the turn keeps
		// running; they never resume the harness.
		if handled, err := s.resolveHostApproval(*req.Decision); handled {
			return err
		}

		return s.resumeInteraction(ctx, func(c context.Context) (bool, error) {
			return s.recordDecision(c, *req.Decision)
		})
	}

	if cmd := strings.TrimSpace(req.Command); cmd != "" {
		if strings.TrimSpace(req.Content) != "" || len(req.Blocks) > 0 {
			return fmt.Errorf("%w: cannot specify both message and command", ErrInvalidConfig)
		}

		item := queueItem{
			ID:        id,
			Kind:      api.QueueKindCommand,
			Command:   cmd,
			CreatedAt: time.Now().UTC(),
		}
		if item.ID == "" {
			item.ID = uuid.NewString()
		}

		s.Lock()
		if s.closing {
			s.Unlock()
			return context.Canceled
		}
		s.queue = append(s.queue, item)
		running := s.Running
		waiting := s.waitingForInteractionLocked()

		published := running || waiting
		if published {
			s.publishQueueLocked()
		}
		s.Unlock()

		if running {
			return nil
		}

		err := s.startTurn(harness.Input{})
		if errors.Is(err, ErrSessionRunning) {
			if !published {
				s.Lock()
				s.publishQueueLocked()
				s.Unlock()
			}

			return nil
		}

		if err == nil && !published {
			s.Lock()
			if !s.Running && len(s.visibleQueueLocked()) > 0 {
				s.publishQueueLocked()
			}
			s.Unlock()
		}

		return err
	}

	var blocks []message.Block
	if strings.TrimSpace(req.Content) != "" {
		blocks = append(blocks, &message.TextBlock{Text: req.Content})
	}

	for i, b := range req.Blocks {
		switch b.Type {
		case api.BlockText:
		case api.BlockImage, api.BlockDocument, api.BlockAudio, api.BlockVideo:
			if b.Media == nil {
				return fmt.Errorf("%w: invalid or unsupported block %d of type %q", ErrInvalidConfig, i, b.Type)
			}

			if !s.mediaStore.Exists(b.Media.SHA256) {
				return fmt.Errorf(
					"%w: block %d media blob %s not found in session store",
					ErrInvalidConfig,
					i,
					b.Media.SHA256,
				)
			}
		default:
			return fmt.Errorf("%w: block %d of type %q is not supported in user messages", ErrInvalidConfig, i, b.Type)
		}

		converted, ok := FromAPIBlock(b)
		if !ok {
			return fmt.Errorf("%w: invalid or unsupported block %d of type %q", ErrInvalidConfig, i, b.Type)
		}
		blocks = append(blocks, converted)
	}

	if len(blocks) == 0 {
		return ErrEmptyMessage
	}

	userMsg := message.NewUser(blocks...)
	if id != "" {
		userMsg.SetID(id)
	}

	if strings.TrimSpace(userIntentOverride) != "" {
		harness.SetUserIntent(userMsg, userIntentOverride)
	}

	s.Lock()
	attResolver := s.attachments
	s.Unlock()

	var normalizedAtts []api.Attachment

	if len(req.Attachments) > 0 {
		if attResolver == nil {
			return errors.New("session: attachment resolver is unavailable")
		}

		var err error

		normalizedAtts, err = attResolver.Validate(ctx, req.Attachments)
		if err != nil {
			if errors.Is(err, harness.ErrInvalidConfig) {
				return fmt.Errorf("%w: %v", ErrInvalidConfig, err)
			}

			return err
		}
	}

	if len(normalizedAtts) > 0 {
		harness.SetAttachments(userMsg, normalizedAtts)
	}

	var msg message.Message = userMsg

	exec, err := s.resolveCommandExecution(msg)
	if err != nil {
		return err
	}

	if exec != nil && exec.Message != nil {
		if execUser, ok := exec.Message.(*message.User); ok {
			if len(normalizedAtts) > 0 {
				harness.SetAttachments(execUser, normalizedAtts)
			}

			if strings.TrimSpace(userIntentOverride) != "" {
				harness.SetUserIntent(execUser, userIntentOverride)
			}
		}
	}

	// A command that requests a forked subagent (clean/fork context or a
	// different target agent) executes in a child session rather than on the
	// current thread. The invocation itself still belongs to this session's
	// timeline, so record what the caller sent to keep the thread complete. It
	// is best-effort on the daemon-owned context so a client disconnect can
	// never prevent the command from running.
	if exec != nil && exec.Subagent {
		_ = s.appendTimeline(s.bgCtx, timeline.NewMessageEntry(msg))
		return s.dispatchCommandSubagent(ctx, exec)
	}

	if exec != nil {
		msg = exec.Message
	}

	s.Lock()
	if s.closing {
		s.Unlock()
		return context.Canceled
	}

	if strings.TrimSpace(s.Title) == "" && !s.titleGenerating {
		text := msg.GetContent().Text()
		if text != "" {
			s.titleGenerating = true
			s.localWG.Add(1)
			s.wg.Go(func() {
				defer s.localWG.Done()
				s.generateTitle(text)
			})
		}
	}
	running := s.Running
	s.Unlock()

	if running {
		rawPrompt := req.Content
		if strings.TrimSpace(rawPrompt) == "" {
			rawPrompt = userMsg.GetContent().Text()
		}

		if err := s.enqueueItem(queueItem{
			ID:          msg.GetID(),
			Kind:        api.QueueKindMessage,
			Message:     message.CloneMessage(msg),
			Prompt:      rawPrompt,
			Attachments: cloneAttachments(normalizedAtts),
		}); err != nil {
			return err
		}

		return nil
	}

	var hInput harness.Input

	hInput.Message = msg
	if exec != nil && exec.TargetModel != "" && !strings.EqualFold(exec.TargetModel, s.configSnapshot().Model) {
		hInput.ModelOverride = exec.TargetModel
	}

	return s.startTurn(hInput)
}

// Cancel interrupts any currently active turn on this session. For a top-level
// session it also cancels user-invoked delegated slash-command children while
// leaving autonomous invoke_agent subagents and background tasks running. For
// a child subagent it cancels all nested children and kills active background
// tasks so a subagent waiting on background work settles cleanly to idle.
func (s *Session) Cancel(ctx context.Context) error {
	if s == nil {
		return errors.New("session: uninitialized session")
	}
	isSubagent := s.parent != nil

	s.Lock()
	children := slices.Clone(s.children)
	cancel := s.cancel
	done := s.done

	wasWaitingBackground := s.waitingForBackground
	if isSubagent {
		s.waitingForBackground = false
		s.deferredReplyText = ""
	}
	hadVisibleQueue := len(s.visibleQueueLocked()) > 0

	s.queue = slices.DeleteFunc(s.queue, func(it queueItem) bool {
		if isSubagent {
			return true
		}

		return it.Kind == api.QueueKindMessage || it.Kind == api.QueueKindCommand
	})
	if hadVisibleQueue {
		s.publishQueueLocked()
	}
	s.Unlock()

	for _, ch := range children {
		if isSubagent || ch.IsCommandDelegated() {
			_ = ch.Cancel(ctx)
		}
	}

	if isSubagent {
		s.killActiveTasks(ctx)
	}

	s.cancelHostApprovals(context.Canceled)

	if done != nil && cancel != nil {
		cancel()

		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	var (
		settledIdle bool
		canDrain    bool
	)
	s.Lock()
	if isSubagent && wasWaitingBackground && !s.Running && s.done == nil &&
		!s.waitingForInteractionLocked() && s.Status != api.StatusIdle {
		s.Status = api.StatusIdle
		s.Activity = ""
		s.lastAccess = time.Now()
		settledIdle = true
		s.publisher.Publish(api.SessionStreamTopic(s.ID), api.StatusChangedEvent{
			SessionID: s.ID,
			Status:    api.StatusIdle,
		})
	}
	canDrain = len(s.queue) > 0 && !s.Running && !s.waitingForInteractionLocked() && !s.closing
	s.Unlock()

	if settledIdle {
		s.notifyParentUpdate()
		s.appendParentSubagentCompleted(api.SubagentStatusCanceled, "", "")
	}

	if isSubagent {
		s.parent.checkBackgroundSettlement()
	}

	if canDrain {
		_ = s.startTurn(harness.Input{})
	}

	return nil
}

func (s *Session) VisibleQueue() []api.QueueItem {
	s.Lock()
	defer s.Unlock()

	return s.visibleQueueLocked()
}

func (s *Session) visibleQueueLocked() []api.QueueItem {
	if len(s.queue) == 0 {
		return nil
	}
	var vis []api.QueueItem

	for _, it := range s.queue {
		if it.Kind == api.QueueKindMessage || it.Kind == api.QueueKindCommand {
			if apiItem, ok := toAPIQueueItem(it); ok {
				vis = append(vis, apiItem)
			}
		}
	}

	return vis
}

func (s *Session) publishQueueLocked() {
	s.publisher.Publish(api.SessionStreamTopic(s.ID), api.QueueUpdatedEvent{
		SessionID: s.ID,
		Queue:     s.visibleQueueLocked(),
	})
}

func (s *Session) enqueueItem(item queueItem) error {
	if item.ID == "" && !uuid.Validate(item.ID) {
		item.ID = uuid.NewString()
	}

	if item.CreatedAt.IsZero() {
		item.CreatedAt = time.Now().UTC()
	}

	s.Lock()
	if s.closing {
		s.Unlock()
		return context.Canceled
	}
	s.queue = append(s.queue, item)

	if item.Kind == api.QueueKindMessage || item.Kind == api.QueueKindCommand {
		s.publishQueueLocked()
	}
	s.Unlock()

	return nil
}

// PopQueue atomically pops the trailing user command or all trailing contiguous
// user messages from the session's execution queue in FIFO order, skipping any
// non-user items, and publishes [api.QueueUpdatedEvent]. Returns nil when no
// queued user items remain.
func (s *Session) PopQueue() []api.QueueItem {
	if s == nil {
		return nil
	}

	s.Lock()
	if s.closing || len(s.queue) == 0 {
		s.Unlock()
		return nil
	}

	var (
		targetKind api.QueueKind
		popIndices []int
	)

	for i, v := range slices.Backward(s.queue) {
		kind := v.Kind
		if kind != api.QueueKindMessage && kind != api.QueueKindCommand {
			continue
		}

		if targetKind == "" {
			targetKind = kind
			popIndices = append(popIndices, i)

			if targetKind == api.QueueKindCommand {
				break
			}

			continue
		}

		if kind != api.QueueKindMessage {
			break
		}

		popIndices = append(popIndices, i)
	}

	if len(popIndices) == 0 {
		s.Unlock()
		return nil
	}

	slices.Reverse(popIndices)

	popped := make([]api.QueueItem, 0, len(popIndices))
	removeSet := make(map[int]struct{}, len(popIndices))

	for _, idx := range popIndices {
		removeSet[idx] = struct{}{}

		it := s.queue[idx]

		apiItem, ok := toAPIQueueItem(it)
		if !ok {
			apiItem = api.QueueItem{
				ID:          it.ID,
				Kind:        it.Kind,
				Prompt:      it.Prompt,
				Attachments: cloneAttachments(it.Attachments),
				Command:     it.Command,
				CreatedAt:   it.CreatedAt,
			}
		}

		popped = append(popped, apiItem)
	}

	remaining := make([]queueItem, 0, len(s.queue)-len(popIndices))
	for i, it := range s.queue {
		if _, remove := removeSet[i]; !remove {
			remaining = append(remaining, it)
		}
	}

	s.queue = remaining
	s.publishQueueLocked()
	s.Unlock()

	return popped
}

// HasItems reports whether the execution queue has pending items.
func (s *Session) HasItems() bool {
	s.Lock()
	defer s.Unlock()

	return s.turnOverride == "" && len(s.queue) > 0
}

// HasLeadingCommand reports whether the next pending item in the queue is a command.
func (s *Session) HasLeadingCommand() bool {
	s.Lock()
	defer s.Unlock()

	return s.turnOverride == "" && len(s.queue) > 0 && s.queue[0].Kind == api.QueueKindCommand
}

// PopCommand pops and returns the leading command item if present.
func (s *Session) PopCommand() (id, command string, ok bool) {
	s.Lock()
	if s.turnOverride != "" || len(s.queue) == 0 || s.queue[0].Kind != api.QueueKindCommand {
		s.Unlock()
		return "", "", false
	}
	item := s.queue[0]
	s.queue = s.queue[1:]
	s.publishQueueLocked()
	s.Unlock()

	return item.ID, item.Command, true
}

// PopMessages pops and returns all leading messages up to the next command item.
func (s *Session) PopMessages() []message.Message {
	s.Lock()
	if s.turnOverride != "" || len(s.queue) == 0 {
		s.Unlock()
		return nil
	}

	var popped []queueItem
	var hadMessage bool
	for len(s.queue) > 0 {
		if s.queue[0].Kind == api.QueueKindCommand {
			break
		}
		item := s.queue[0]
		s.queue = s.queue[1:]

		if item.Kind == api.QueueKindMessage {
			hadMessage = true
		}
		popped = append(popped, item)
	}

	if hadMessage {
		s.publishQueueLocked()
	}
	s.Unlock()

	if len(popped) == 0 {
		return nil
	}

	msgs := make([]message.Message, 0, len(popped))
	for _, it := range popped {
		if it.Message != nil {
			msgs = append(msgs, it.Message)
		}
	}

	return msgs
}

func (s *Session) waitingForInteractionLocked() bool {
	return len(s.PendingPermissions) > 0 || len(s.PendingQuestions) > 0 || len(s.PendingPlanReviews) > 0 ||
		len(s.hostApprovals) > 0 ||
		s.Status == api.StatusWaitingPermission ||
		s.Status == api.StatusWaitingQuestion ||
		s.Status == api.StatusWaitingPlanReview
}

func (s *Session) startTurn(hInput harness.Input) error {
	s.interactionMu.Lock()
	defer s.interactionMu.Unlock()

	return s.startTurnLocked(hInput)
}

func (s *Session) startTurnLocked(hInput harness.Input) error {
	s.Lock()
	if s.closing {
		s.Unlock()
		return context.Canceled
	}

	if s.Running {
		s.Unlock()
		return ErrSessionRunning
	}

	if s.waitingForInteractionLocked() && !hInput.HasInteractiveContent() {
		s.Unlock()

		if hInput.Compact != nil {
			return fmt.Errorf(
				"%w: resolve pending permissions, questions, or plan reviews before compacting",
				ErrInvalidConfig,
			)
		}

		return nil
	}

	runCtx, cancel := context.WithCancel(s.bgCtx)
	done := make(chan struct{})

	initialStatus := api.StatusThinking
	if hInput.Compact != nil {
		initialStatus = api.StatusCompacting
	} else if hInput.Message == nil &&
		hInput.Decisions == nil &&
		hInput.Answers == nil &&
		hInput.PlanReviews == nil &&
		len(s.queue) > 0 {
		if s.queue[0].Kind == api.QueueKindCommand {
			initialStatus = api.StatusExecuting
		}
	}

	s.Status = initialStatus
	s.Running = true
	s.waitingForBackground = false

	s.deferredReplyText = ""
	if hInput.Message != nil {
		s.PendingPermissions = nil
		s.PendingQuestions = nil
		s.PendingPlanReviews = nil
		clear(s.decisions)
		clear(s.answers)
		clear(s.planReviews)
	}
	s.Error = ""
	s.err = nil

	s.StartedAt = time.Now().UTC()
	if s.parent != nil && s.subagentRunStart.IsZero() {
		s.subagentRunStart = s.StartedAt
	}
	s.cancel = cancel
	s.done = done

	prevOverride := s.turnOverride
	if hInput.HasResponses() {
		hInput.ModelOverride = s.turnOverride
	}
	s.turnOverride = hInput.ModelOverride
	s.wg.Add(1)
	s.localWG.Add(1)
	s.publisher.Publish(api.SessionStreamTopic(s.ID), api.StatusChangedEvent{
		SessionID: s.ID,
		Status:    initialStatus,
	})
	s.Unlock()
	s.notifyParentUpdate()

	go func() {
		defer s.wg.Done()
		defer s.localWG.Done()
		defer func() {
			var statusChanged bool
			s.Lock()
			if s.done == done {
				s.Running = false
				if s.Status != api.StatusWaitingPermission && s.Status != api.StatusWaitingQuestion &&
					s.Status != api.StatusWaitingPlanReview &&
					s.Status != api.StatusIdle {
					s.Status = api.StatusIdle
					statusChanged = true
					s.publisher.Publish(api.SessionStreamTopic(s.ID), api.StatusChangedEvent{
						SessionID: s.ID,
						Status:    api.StatusIdle,
					})
				}
				s.cancel = nil
				s.done = nil
			}
			s.Unlock()

			if statusChanged {
				s.notifyParentUpdate()
			}
			cancel()
			close(done)
		}()

		if hInput.ModelOverride != "" || prevOverride != "" {
			if err := s.configureHarness(runCtx); err != nil {
				if hInput.ModelOverride == "" && prevOverride != "" {
					_ = s.configureHarness(s.bgCtx)
				}
				s.clearTurnOverride(done)
				s.handleAsyncError(runCtx, err)

				return
			}
		}

		s.Lock()
		hErr := s.harnessErr
		s.Unlock()

		if hErr != nil {
			s.clearTurnOverride(done)
			s.handleAsyncError(runCtx, hErr)

			return
		}

		s.Lock()
		agentName := s.Config.Agent
		s.Unlock()
		sCtx := scope.With(runCtx, scope.Scope{
			SessionID:       s.ID,
			ParentSessionID: s.ParentID,
			WorkspaceRoot:   s.workspace.RootDir(),
			Agent:           agentName,
		})
		var lastReply *message.Assistant

		reply, err := s.send(sCtx, s.Harness.Stream(sCtx, hInput))
		if err != nil {
			s.clearTurnOverride(done)
			s.handleAsyncError(runCtx, err)

			return
		}

		if reply != nil {
			lastReply = reply
			s.finishTurn(api.TurnStatusDone)
		}

		s.Lock()
		interrupted := s.waitingForInteractionLocked()
		s.Unlock()

		if !interrupted {
			s.clearTurnOverride(done)
		}

		for {
			var parentPending bool

			if s.parent != nil {
				s.parent.beginPendingDelivery()
				parentPending = true
			}

			s.Lock()
			if s.done != done || s.waitingForInteractionLocked() || runCtx.Err() != nil {
				s.Unlock()

				if parentPending {
					s.parent.endPendingDelivery()
				}

				break
			}

			if len(s.queue) > 0 {
				s.Unlock()

				if parentPending {
					s.parent.endPendingDelivery()
				}

				reply, err := s.send(sCtx, s.Harness.Stream(sCtx, harness.Input{}))
				if err != nil {
					s.handleAsyncError(runCtx, err)
					return
				}

				if reply != nil {
					lastReply = reply
					s.finishTurn(api.TurnStatusDone)
				}

				continue
			}

			s.Running = false
			s.cancel = nil
			s.done = nil
			s.lastAccess = time.Now()

			var outText string
			if lastReply != nil {
				outText = strings.TrimSpace(lastReply.GetContent().Text())
			}

			if s.parent != nil && s.hasActiveBackgroundWorkLocked() {
				prevStatus := s.Status
				s.waitingForBackground = true
				s.deferredReplyText = outText
				s.Status = api.StatusExecuting

				s.Activity = s.backgroundWaitActivityLocked()
				if prevStatus != api.StatusExecuting {
					s.publisher.Publish(api.SessionStreamTopic(s.ID), api.StatusChangedEvent{
						SessionID: s.ID,
						Status:    api.StatusExecuting,
					})
				}
				s.Unlock()

				if parentPending {
					s.parent.endPendingDelivery()
				}
				s.notifyParentUpdate()

				return
			}

			prevStatus := s.Status
			s.waitingForBackground = false
			s.deferredReplyText = ""
			s.Status = api.StatusIdle

			s.Activity = ""
			if prevStatus != api.StatusIdle {
				s.publisher.Publish(api.SessionStreamTopic(s.ID), api.StatusChangedEvent{
					SessionID: s.ID,
					Status:    api.StatusIdle,
				})
			}
			s.publisher.Publish(api.SessionStreamTopic(s.ID), api.CompletedEvent{
				SessionID: s.ID,
			})
			s.Unlock()

			s.notifyParentUpdate()

			if s.parent != nil {
				s.notifyParentCompleted(outText, parentPending)
			}

			return
		}
	}()

	return nil
}

func (s *Session) beginPendingDelivery() {
	if s == nil {
		return
	}
	s.Lock()
	s.pendingDeliveries++
	s.Unlock()
}

func (s *Session) endPendingDelivery() {
	if s == nil {
		return
	}
	var shouldCheck bool
	s.Lock()
	if s.pendingDeliveries > 0 {
		s.pendingDeliveries--
		shouldCheck = s.pendingDeliveries == 0 && s.waitingForBackground
	}
	s.Unlock()

	if shouldCheck {
		s.checkBackgroundSettlement()
	}
}

func (s *Session) hasActiveTasksLocked() bool {
	for _, task := range s.State.Tasks {
		if task.Status == api.TaskStatusPending || task.Status == api.TaskStatusRunning {
			return true
		}
	}

	return false
}

func (s *Session) hasActiveChildrenLocked() bool {
	for _, child := range s.children {
		child.Lock()
		active := child.Running ||
			child.waitingForInteractionLocked() ||
			child.waitingForBackground ||
			child.pendingDeliveries > 0 ||
			child.hasActiveTasksLocked()
		child.Unlock()

		if active {
			return true
		}
	}

	return false
}

func (s *Session) hasActiveBackgroundWorkLocked() bool {
	return s.pendingDeliveries > 0 || s.hasActiveTasksLocked() || s.hasActiveChildrenLocked()
}

func (s *Session) backgroundWaitActivityLocked() string {
	for _, task := range s.State.Tasks {
		if task.Status == api.TaskStatusPending || task.Status == api.TaskStatusRunning {
			if title := strings.TrimSpace(task.Title); title != "" {
				truncated, _ := strutils.TruncateLine(title, 45, "...")
				return "Waiting on task: " + truncated
			}

			return "Waiting on background task"
		}
	}

	return "Waiting on subagent"
}

func (s *Session) killActiveTasks(ctx context.Context) {
	var canceled []*tasks.Task

	for _, snap := range s.Tasks.List() {
		if snap.Status == api.TaskStatusPending || snap.Status == api.TaskStatusRunning {
			if t, ok := s.Tasks.Get(snap.ID); ok {
				t.Cancel()
				canceled = append(canceled, t)
			}
		}
	}

	for _, t := range canceled {
		select {
		case <-t.Done():
		case <-ctx.Done():
			return
		}
	}
}

const maxSubagentCompletedOutputBytes = 16 * 1024

func (s *Session) appendParentSubagentCompleted(status, errMsg, output string) {
	if s.parent == nil || s.IsClosing() || s.parent.IsClosing() {
		return
	}

	s.Lock()
	runStart := s.subagentRunStart
	s.subagentRunStart = time.Time{}

	if runStart.IsZero() {
		runStart = s.StartedAt
	}

	if runStart.IsZero() {
		runStart = s.CreatedAt
	}
	s.Unlock()

	var durationMs int64
	if !runStart.IsZero() {
		durationMs = max(0, time.Since(runStart).Milliseconds())
	}

	cfg := s.configSnapshot()
	modelID := cfg.Model

	var modelLabel string

	if m, _, ok := s.ResolvedModel(); ok {
		converted := m.ToAPI()
		modelLabel = converted.Label
		modelID = cmp.Or(converted.ID, modelID, converted.Name)
	}

	outText, truncated := strutils.TruncateHead(strings.TrimSpace(output), 0, maxSubagentCompletedOutputBytes)
	if truncated {
		outText += "\n... (truncated)"
	}

	rec := api.SubagentCompletedRecord{
		SessionID:  s.ID,
		Agent:      cfg.Agent,
		Title:      s.GetTitle(),
		Model:      modelID,
		ModelLabel: modelLabel,
		Status:     status,
		DurationMs: durationMs,
		Error:      strings.TrimSpace(errMsg),
		Output:     outText,
	}

	if err := s.parent.appendTimeline(s.parent.bgCtx, timeline.NewSubagentCompletedEntry(rec)); err != nil {
		s.logger.Warn(
			"failed to append subagent completion entry",
			log.String("session_id", s.ID),
			log.String("parent_id", s.parent.ID),
			log.String("error", err.Error()),
		)
	}
}

func (s *Session) notifyParentCompleted(outText string, releasePending bool) {
	if s.parent == nil {
		return
	}
	s.appendParentSubagentCompleted(api.SubagentStatusCompleted, "", outText)
	text := fmt.Sprintf(
		"<subagent_completed session_id=%q agent=%q title=%q status=\"completed\" work_dir=%q>\n"+
			"%s\n</subagent_completed>",
		s.ID,
		s.configSnapshot().Agent,
		s.GetTitle(),
		s.WorkDir,
		outText,
	)
	s.parent.enqueueWithPendingRelease(
		message.NewUserTextMeta(text, map[string]any{harness.MetaSystemKind: harness.SystemKindSubagent}),
		releasePending,
	)
}

func (s *Session) checkBackgroundSettlement() {
	if s == nil {
		return
	}
	var parentPending bool

	if s.parent != nil {
		s.parent.beginPendingDelivery()
		parentPending = true
	}

	s.Lock()
	if !s.waitingForBackground || s.Running || s.done != nil || s.closing ||
		s.waitingForInteractionLocked() || len(s.queue) > 0 || s.hasActiveBackgroundWorkLocked() {
		s.Unlock()

		if parentPending {
			s.parent.endPendingDelivery()
		}

		return
	}
	outText := s.deferredReplyText
	prevStatus := s.Status
	s.waitingForBackground = false
	s.deferredReplyText = ""
	s.Status = api.StatusIdle
	s.Activity = ""

	s.lastAccess = time.Now()
	if prevStatus != api.StatusIdle {
		s.publisher.Publish(api.SessionStreamTopic(s.ID), api.StatusChangedEvent{
			SessionID: s.ID,
			Status:    api.StatusIdle,
		})
	}
	s.publisher.Publish(api.SessionStreamTopic(s.ID), api.CompletedEvent{
		SessionID: s.ID,
	})
	s.Unlock()

	s.notifyParentUpdate()

	if s.parent != nil {
		s.notifyParentCompleted(outText, parentPending)
	}
}

func (s *Session) clearTurnOverride(done chan struct{}) {
	s.Lock()
	if s.done != done {
		s.Unlock()
		return
	}
	override := s.turnOverride
	s.turnOverride = ""
	s.Unlock()

	if override != "" {
		_ = s.configureHarness(s.bgCtx)
	}
}

// Enqueue adds a message to the session's execution queue or initiates an immediate turn if idle.
func (s *Session) Enqueue(msg message.Message) {
	s.enqueueWithPendingRelease(msg, false)
}

func (s *Session) enqueueWithPendingRelease(msg message.Message, releasePending bool) {
	if msg == nil {
		if releasePending {
			s.endPendingDelivery()
		}

		return
	}
	kind := api.QueueKindMessage

	switch harness.SystemKindOf(msg) {
	case harness.SystemKindTask:
		kind = api.QueueKindTask
	case harness.SystemKindSubagent:
		kind = api.QueueKindSubagent
	}

	item := queueItem{
		ID:        msg.GetID(),
		Kind:      kind,
		Message:   message.CloneMessage(msg),
		CreatedAt: time.Now().UTC(),
	}
	if item.ID == "" && !uuid.Validate(item.ID) {
		item.ID = uuid.NewString()
	}

	s.forkMu.RLock()
	defer s.forkMu.RUnlock()

	var canStart bool
	s.Lock()
	if releasePending && s.pendingDeliveries > 0 {
		s.pendingDeliveries--
	}

	if !s.closing {
		s.queue = append(s.queue, item)

		if item.Kind == api.QueueKindMessage || item.Kind == api.QueueKindCommand {
			s.publishQueueLocked()
		}
		canStart = !s.Running && !s.waitingForInteractionLocked()
	}
	s.Unlock()

	if canStart {
		_ = s.startTurn(harness.Input{})
	}
}

func (s *Session) onTaskUpdate(snap api.Task) {
	willNotify := snap.Status == api.TaskStatusCompleted || snap.Status == api.TaskStatusFailed
	s.Lock()
	s.State.Tasks = s.Tasks.List()

	if willNotify {
		s.pendingDeliveries++
	}
	s.Unlock()

	s.publisher.Publish(api.SessionStreamTopic(s.ID), api.TaskUpdatedEvent{
		SessionID: s.ID,
		Task:      snap,
	})

	isTerminal := snap.Status == api.TaskStatusCompleted ||
		snap.Status == api.TaskStatusFailed ||
		snap.Status == api.TaskStatusCanceled

	if isTerminal && !s.IsClosing() {
		durationMs := snap.DurationMs
		if durationMs <= 0 && !snap.StartedAt.IsZero() {
			end := snap.FinishedAt
			if end.IsZero() {
				end = time.Now().UTC()
			}
			durationMs = max(0, end.Sub(snap.StartedAt).Milliseconds())
		}

		var errMsg string
		if snap.Status == api.TaskStatusFailed {
			errMsg = strings.TrimSpace(snap.Error)
		}

		rec := api.TaskCompletedRecord{
			TaskID:     snap.ID,
			Kind:       snap.Kind,
			Title:      snap.Title,
			Command:    snap.Command,
			Status:     snap.Status,
			ExitCode:   snap.ExitCode,
			DurationMs: durationMs,
			Error:      errMsg,
		}

		if err := s.appendTimeline(s.bgCtx, timeline.NewTaskCompletedEntry(rec)); err != nil {
			s.logger.Warn(
				"failed to append task completion entry",
				log.String("session_id", s.ID),
				log.String("task_id", snap.ID),
				log.String("error", err.Error()),
			)
		}
	}

	if willNotify {
		var tail string

		if t, ok := s.Tasks.Get(snap.ID); ok {
			tail, _ = t.Tail(100)
		}
		text := fmt.Sprintf(
			"<background_task_completed task_id=%q kind=%q title=%q status=%q exit_code=\"%d\" "+
				"log_path=%q>\n%s\n</background_task_completed>",
			snap.ID,
			snap.Kind,
			snap.Title,
			snap.Status,
			snap.ExitCode,
			snap.LogPath,
			tail,
		)
		s.enqueueWithPendingRelease(
			message.NewUserTextMeta(text, map[string]any{harness.MetaSystemKind: harness.SystemKindTask}),
			true,
		)

		return
	}

	if snap.Status == api.TaskStatusCanceled {
		s.checkBackgroundSettlement()

		if s.parent != nil {
			s.parent.checkBackgroundSettlement()
		}
	}
}

func (s *Session) resumeInteraction(ctx context.Context, record func(context.Context) (bool, error)) error {
	s.interactionMu.Lock()
	defer s.interactionMu.Unlock()
	s.Lock()
	if s.closing {
		s.Unlock()
		return context.Canceled
	}

	if s.Running {
		s.Unlock()
		return ErrSessionRunning
	}
	s.Unlock()

	ready, err := record(ctx)
	if err != nil || !ready {
		return err
	}

	return s.resumeRecordedInteraction()
}

func (s *Session) resumeRecordedInteraction() error {
	s.Lock()
	fullDecisions := maps.Clone(s.decisions)
	fullAnswers := maps.Clone(s.answers)
	fullPlanReviews := maps.Clone(s.planReviews)
	clear(s.decisions)
	clear(s.answers)
	clear(s.planReviews)
	s.Unlock()

	return s.startTurnLocked(
		harness.Input{Decisions: fullDecisions, Answers: fullAnswers, PlanReviews: fullPlanReviews},
	)
}

func (s *Session) reevaluatePermissionTree(ctx context.Context, mode api.PermissionMode) error {
	err := s.reevaluatePendingPermissions(ctx, mode)
	for _, child := range s.Children() {
		err = errors.Join(err, child.reevaluatePermissionTree(ctx, mode))
	}

	return err
}

func (s *Session) reevaluatePendingPermissions(ctx context.Context, mode api.PermissionMode) error {
	s.interactionMu.Lock()
	defer s.interactionMu.Unlock()

	s.Lock()
	if s.Running || s.closing || len(s.PendingPermissions) == 0 || len(s.hostApprovals) != 0 {
		s.Unlock()
		return nil
	}
	pending := slices.Clone(s.PendingPermissions)
	previousStatus := s.Status
	manager, h := s.PermManager, s.Harness
	s.Unlock()

	if manager.Mode() != mode {
		return nil
	}

	state, err := h.LoadState(ctx)
	if err != nil {
		return fmt.Errorf("session: load pending tool plans: %w", err)
	}
	var result error
	var changed, ready bool

	for _, req := range pending {
		plan, ok := state.PendingToolPlans[req.ID]
		if !ok || req.Safety == api.SafetyUnsafe || plan.Safety == api.SafetyUnsafe ||
			plan.BypassSandbox || (plan.Action == api.ActionNet && plan.ToolName == "net") {
			continue
		}

		access, _, err := manager.Evaluate(&plan)
		if err != nil {
			if access == tools.AccessDeny && errors.Is(err, tools.ErrPermissionDenied) {
				continue
			}
			result = errors.Join(
				result,
				fmt.Errorf("session: reevaluate pending permission for %s: %w", req.ToolName, err),
			)

			continue
		}

		if access != tools.AccessAllow {
			continue
		}

		ready, err = s.recordMatchedDecision(
			ctx,
			state.PendingPermissions,
			req,
			api.PermissionDecision{Kind: api.DecisionAllowOnce},
		)
		if err != nil {
			result = errors.Join(result, err)
			break
		}
		changed = true
	}

	if ready {
		result = errors.Join(result, s.resumeRecordedInteraction())
	} else if changed {
		s.Lock()
		status := s.Status
		s.Unlock()

		if status != previousStatus {
			s.publisher.Publish(api.SessionStreamTopic(s.ID), api.StatusChangedEvent{SessionID: s.ID, Status: status})
		}
	}

	if changed {
		s.notifyParentUpdate()
	}

	return result
}

func (s *Session) appendTimeline(ctx context.Context, entry *timeline.Entry) error {
	if err := s.Timeline.Append(ctx, entry); err != nil {
		return err
	}
	s.Lock()
	s.UpdatedAt = entry.CreatedAt
	store := s.metadataStore
	s.Unlock()

	if store != nil {
		if err := store.TouchUpdatedAt(ctx, s.ID, entry.CreatedAt); err != nil {
			return err
		}
	} else if err := s.checkpoint(ctx); err != nil {
		return err
	}
	publishEntryAdded(s.publisher, s.ID, entry, s.MediaPaths())

	return nil
}

func (s *Session) recordDecision(ctx context.Context, decision api.PermissionDecision) (bool, error) {
	switch decision.Kind {
	case api.DecisionAllowOnce, api.DecisionAllowSession, api.DecisionReject:
	default:
		return false, fmt.Errorf("%w: unsupported decision kind %q", ErrInvalidDecision, decision.Kind)
	}

	state, err := s.Harness.LoadState(ctx)
	if err != nil {
		return false, fmt.Errorf("session: load harness state for permissions: %w", err)
	}

	var matched *api.PermissionRequest

	for i := range state.PendingPermissions {
		req := &state.PendingPermissions[i]
		if (decision.RequestID != "" && req.ID == decision.RequestID) ||
			(decision.ToolCallID != "" && req.ToolCallID == decision.ToolCallID) {
			matched = req
			break
		}
	}

	if matched == nil {
		return false, ErrPermissionNotFound
	}

	if err := permissions.ValidatePartDecision(matched, decision); err != nil {
		return false, fmt.Errorf("%w: %v", ErrInvalidDecision, err)
	}

	return s.recordMatchedDecision(ctx, state.PendingPermissions, *matched, decision)
}

func (s *Session) recordMatchedDecision(
	ctx context.Context,
	pending []api.PermissionRequest,
	matched api.PermissionRequest,
	decision api.PermissionDecision,
) (bool, error) {
	decision.RequestID = matched.ID
	decision.ToolCallID = matched.ToolCallID

	s.Lock()
	if _, recorded := s.decisions[matched.ID]; recorded {
		s.Unlock()
		return false, ErrPermissionNotFound
	}

	previousPending, previousStatus := s.PendingPermissions, s.Status
	if s.decisions == nil {
		s.decisions = make(map[string]api.PermissionDecision, len(pending))
	}
	s.decisions[matched.ID] = decision

	var remaining []api.PermissionRequest

	for _, req := range pending {
		if _, ok := s.decisions[req.ID]; !ok {
			req = req.Clone()
			remaining = append(remaining, req)
		}
	}
	s.PendingPermissions = remaining

	allResolved := len(remaining) == 0 && len(s.PendingQuestions) == 0 && len(s.PendingPlanReviews) == 0
	if len(remaining) == 0 {
		if len(s.PendingQuestions) > 0 {
			s.Status = api.StatusWaitingQuestion
		} else if len(s.PendingPlanReviews) > 0 {
			s.Status = api.StatusWaitingPlanReview
		}
	}
	s.Unlock()

	matched = matched.Clone()

	entry := timeline.NewPermissionEntry(api.PermissionRecord{
		Request:  matched,
		Decision: decision,
	})
	if err := s.appendTimeline(ctx, entry); err != nil {
		s.Lock()
		delete(s.decisions, matched.ID)
		s.PendingPermissions, s.Status = previousPending, previousStatus
		s.Unlock()

		return false, err
	}

	return allResolved, nil
}

func (s *Session) recordQuestion(ctx context.Context, response api.QuestionResponse) (bool, error) {
	state, err := s.Harness.LoadState(ctx)
	if err != nil {
		return false, err
	}

	if len(state.PendingQuestions) == 0 {
		return false, ErrNoPendingQuestions
	}
	var matched *api.QuestionRequest

	for i := range state.PendingQuestions {
		req := &state.PendingQuestions[i]
		if (response.RequestID != "" && response.RequestID == req.ID) ||
			(response.ToolCallID != "" && response.ToolCallID == req.ToolCallID) {
			matched = req
			break
		}
	}

	if matched == nil {
		return false, ErrQuestionNotFound
	}

	if !response.Canceled && len(response.Answers) != len(matched.Questions) {
		return false, ErrInvalidQuestion
	}

	for i, answer := range response.Answers {
		if i >= len(matched.Questions) || answer.Question != matched.Questions[i].Question {
			return false, ErrInvalidQuestion
		}
	}
	response = *response.Clone()
	response.RequestID, response.ToolCallID = matched.ID, matched.ToolCallID
	entry := timeline.NewQuestionEntry(api.QuestionRecord{Request: *matched.Clone(), Response: response})

	s.Lock()
	if s.answers == nil {
		s.answers = make(map[string]api.QuestionResponse)
	}
	s.answers[matched.ID] = response
	var remaining []api.QuestionRequest

	for i := range state.PendingQuestions {
		if _, ok := s.answers[state.PendingQuestions[i].ID]; !ok {
			remaining = append(remaining, *state.PendingQuestions[i].Clone())
		}
	}
	s.PendingQuestions = remaining

	ready := len(remaining) == 0 && len(s.PendingPermissions) == 0 && len(s.PendingPlanReviews) == 0
	if len(remaining) == 0 && len(s.PendingPermissions) == 0 && len(s.PendingPlanReviews) > 0 {
		s.Status = api.StatusWaitingPlanReview
	}
	s.Unlock()

	if err := s.appendTimeline(ctx, entry); err != nil {
		s.Lock()
		delete(s.answers, matched.ID)
		s.Unlock()

		return false, err
	}

	return ready, nil
}

func (s *Session) recordPlanReview(ctx context.Context, decision api.PlanReviewDecision) (bool, error) {
	if !decision.Canceled && decision.Approved && decision.Mode != "" {
		switch decision.Mode {
		case api.ModeAcceptEdits, api.ModeDefault, api.ModeAuto:
		default:
			return false, fmt.Errorf("%w: unsupported approval mode %q", ErrInvalidPlanReview, decision.Mode)
		}
	}

	state, err := s.Harness.LoadState(ctx)
	if err != nil {
		return false, err
	}

	if len(state.PendingPlanReviews) == 0 {
		return false, ErrNoPendingPlanReviews
	}
	var matched *api.PlanReviewRequest

	for i := range state.PendingPlanReviews {
		req := &state.PendingPlanReviews[i]
		if (decision.RequestID != "" && decision.RequestID == req.ID) ||
			(decision.ToolCallID != "" && decision.ToolCallID == req.ToolCallID) {
			matched = req
			break
		}
	}

	if matched == nil {
		return false, ErrPlanReviewNotFound
	}
	decision = *decision.Clone()
	decision.RequestID, decision.ToolCallID = matched.ID, matched.ToolCallID
	entry := timeline.NewPlanReviewEntry(api.PlanReviewRecord{Request: *matched.Clone(), Decision: decision})

	s.Lock()
	if s.planReviews == nil {
		s.planReviews = make(map[string]api.PlanReviewDecision)
	}
	s.planReviews[matched.ID] = decision
	var remaining []api.PlanReviewRequest

	for i := range state.PendingPlanReviews {
		if _, ok := s.planReviews[state.PendingPlanReviews[i].ID]; !ok {
			remaining = append(remaining, *state.PendingPlanReviews[i].Clone())
		}
	}
	s.PendingPlanReviews = remaining

	ready := len(remaining) == 0 && len(s.PendingPermissions) == 0 && len(s.PendingQuestions) == 0
	if len(remaining) == 0 && len(s.PendingPermissions) == 0 && len(s.PendingQuestions) > 0 {
		s.Status = api.StatusWaitingQuestion
	}
	s.Unlock()

	if err := s.appendTimeline(ctx, entry); err != nil {
		s.Lock()
		delete(s.planReviews, matched.ID)
		s.Unlock()

		return false, err
	}

	return ready, nil
}

func isTurnCanceled(runCtx context.Context, err error) bool {
	return errors.Is(runCtx.Err(), context.Canceled) && errors.Is(err, context.Canceled)
}

func (s *Session) handleAsyncError(runCtx context.Context, err error) {
	canceled := isTurnCanceled(runCtx, err)

	var (
		errMsg      string
		errCode     api.ErrorCode
		errProvider string
	)

	if !canceled {
		errMsg = err.Error()
		if authErr, isAuth := gateway.ClassifyAuthError(err); isAuth && authErr.Provider != "" {
			errMsg = authErr.UserMessage()
			errCode = authErr.Kind
			errProvider = authErr.Provider
		}

		if described, ok := s.diagnosticsRecorder().Describe(err); ok {
			errMsg = described
		}
	}

	var parentPending bool

	if s.parent != nil && !canceled {
		s.parent.beginPendingDelivery()
		parentPending = true
	}

	if s.parent != nil {
		for _, ch := range s.Children() {
			_ = ch.Cancel(context.Background())
		}
		s.killActiveTasks(context.Background())
	}

	s.Lock()
	s.Running = false
	s.waitingForBackground = false
	s.deferredReplyText = ""
	s.PendingPermissions = nil
	s.PendingQuestions = nil
	s.PendingPlanReviews = nil

	hadVisible := len(s.visibleQueueLocked()) != 0
	if canceled {
		s.queue = slices.DeleteFunc(s.queue, func(it queueItem) bool {
			return it.Kind == api.QueueKindMessage || it.Kind == api.QueueKindCommand
		})
	} else {
		s.queue = nil
	}
	s.Status = api.StatusIdle
	s.Activity = ""
	s.FinishedAt = time.Now().UTC()

	s.err = err
	if !canceled {
		s.Error = errMsg
	}

	if hadVisible {
		s.publisher.Publish(api.SessionStreamTopic(s.ID), api.QueueUpdatedEvent{SessionID: s.ID})
	}
	s.publisher.Publish(api.SessionStreamTopic(s.ID), api.StatusChangedEvent{
		SessionID: s.ID,
		Status:    api.StatusIdle,
	})
	s.Unlock()

	status := api.TurnStatusFailed
	if canceled {
		status = api.TurnStatusCanceled
	}
	defer s.finishTurn(status)

	if canceled {
		_ = s.appendTimeline(s.bgCtx, timeline.NewInterruptedEntry())
	} else {
		s.logger.Error("session turn failed", log.String("session_id", s.ID), log.String("error", err.Error()))
		s.publisher.Publish(api.SessionStreamTopic(s.ID), api.ErrorEvent{
			SessionID: s.ID,
			Error:     errMsg,
			Code:      errCode,
			Provider:  errProvider,
		})
		// A rate limit means the quota window just changed; start the fresh
		// read immediately. The deferred finishTurn refresh above is then
		// dropped by the in-flight guard instead of publishing twice.
		if gateway.IsRateLimited(err) {
			s.publishQuota()
		}
	}
	s.notifyParentUpdate()

	if s.parent != nil && !canceled {
		s.appendParentSubagentCompleted(api.SubagentStatusFailed, errMsg, "")
		text := fmt.Sprintf(
			"<subagent_completed session_id=%q agent=%q title=%q status=\"failed\" error=%q "+
				"work_dir=%q>\n</subagent_completed>",
			s.ID,
			s.configSnapshot().Agent,
			s.GetTitle(),
			errMsg,
			s.WorkDir,
		)
		s.parent.enqueueWithPendingRelease(
			message.NewUserTextMeta(text, map[string]any{harness.MetaSystemKind: harness.SystemKindSubagent}),
			parentPending,
		)
	} else if s.parent != nil && canceled {
		s.appendParentSubagentCompleted(api.SubagentStatusCanceled, "", "")
		s.parent.checkBackgroundSettlement()
	}
}

type thoughtPreview struct {
	id     string
	active bool
	line   []rune
	done   bool
}

func (p *thoughtPreview) add(id, delta string) string {
	if p.active && id != "" && id != p.id {
		*p = thoughtPreview{}
	}

	if !p.active {
		p.id = id
		p.active = true
	}

	if p.done {
		return ""
	}

	for _, r := range delta {
		if len(p.line) == 0 && unicode.IsSpace(r) {
			continue
		}

		if r == '\n' || r == '\r' {
			p.done = true
			return string(p.line) + "\nx"
		}

		if len(p.line) == 60 {
			if unicode.IsSpace(r) {
				continue
			}
			p.done = true

			return string(p.line) + string(r)
		}
		p.line = append(p.line, r)
	}

	return string(p.line)
}

func (s *Session) send(ctx context.Context, stream iter.Seq2[any, error]) (*message.Assistant, error) {
	var reply *message.Assistant
	var interrupted bool
	var pendingTools int
	var preview thoughtPreview
	agg := message.NewAssistantAggregator()

	for raw, err := range stream {
		if err != nil {
			if isTurnCanceled(ctx, err) {
				partialMsg, buildErr := agg.Build()
				if buildErr == nil && partialMsg != nil && len(partialMsg.Content) > 0 {
					if partialMsg.GetID() == "" || !uuid.Validate(partialMsg.GetID()) {
						partialMsg.SetID(uuid.NewString())
					}
					_ = s.appendTimeline(s.bgCtx, timeline.NewMessageEntry(partialMsg))
				}
			}

			return nil, err
		}

		switch ev := raw.(type) {
		case *message.AssistantChunk:
			if ev != nil {
				agg.Add(ev)
				status := api.StatusGenerating

				for _, b := range ev.Content {
					switch block := b.(type) {
					case *message.TextBlock, *message.TextAnnotationChunk, *message.ToolCall, *message.ToolCallChunk:
						status = api.StatusGenerating
						preview = thoughtPreview{}
					case *message.ThinkingBlock:
						status = api.StatusThinking

						if s.ParentID != "" {
							if line := preview.add(block.ID, block.Thinking); line != "" {
								s.updateActivityFromThought(line)
							}
						}
					}
				}
				s.setStatus(status)
				clonedChunk := message.CloneAssistantChunk(*ev)
				apiChunk := toAPIChunk(&clonedChunk, s.MediaPaths())
				s.publisher.Publish(api.SessionStreamTopic(s.ID), api.ChunkEvent{SessionID: s.ID, Chunk: *apiChunk})
			}

		case message.Message:
			if ev != nil {
				agg = message.NewAssistantAggregator()
				preview = thoughtPreview{}

				entry := timeline.NewMessageEntry(ev)
				if err := s.appendTimeline(ctx, entry); err != nil {
					return nil, err
				}

				if user, ok := ev.(*message.User); ok && harness.SystemKindOf(user) == "" {
					s.beginTurn(user.GetID(), entry.CreatedAt)
				}

				if asst, ok := ev.(*message.Assistant); ok {
					if len(asst.ToolCalls()) > 0 {
						pendingTools = len(asst.ToolCalls())
						tc := asst.ToolCalls()[0]
						s.Lock()
						s.Activity = toolActivityLabel(*tc)
						s.Unlock()
						s.setStatus(api.StatusExecuting)
					}
				} else if _, ok := ev.(*message.Tool); ok {
					if pendingTools > 0 {
						pendingTools--
						if pendingTools == 0 {
							s.setStatus(api.StatusThinking)
						}
					} else {
						s.setStatus(api.StatusThinking)
					}
				}
			}

		case api.CommandStartedEvent:
			s.setStatus(api.StatusExecuting)
			ev.SessionID = s.ID
			s.publisher.Publish(api.SessionStreamTopic(s.ID), ev)

		case harness.CommandCompleted:
			entry := timeline.NewCommandEntry(ev.CommandRecord)
			if ev.ID != "" && uuid.Validate(ev.ID) {
				entry.ID = ev.ID
			}

			if err := s.appendTimeline(ctx, entry); err != nil {
				return nil, err
			}

		case harness.Interrupted:
			interrupted = true

			perms := make([]api.PermissionRequest, len(ev.Permissions))
			for i, p := range ev.Permissions {
				perms[i] = p.Clone()
			}

			questions := make([]api.QuestionRequest, len(ev.Questions))
			for i := range ev.Questions {
				questions[i] = *ev.Questions[i].Clone()
			}

			planReviews := make([]api.PlanReviewRequest, len(ev.PlanReviews))
			for i := range ev.PlanReviews {
				planReviews[i] = *ev.PlanReviews[i].Clone()
			}

			nextStatus := api.StatusWaitingQuestion

			switch {
			case len(perms) > 0:
				nextStatus = api.StatusWaitingPermission
			case len(questions) > 0:
				nextStatus = api.StatusWaitingQuestion
			case len(planReviews) > 0:
				nextStatus = api.StatusWaitingPlanReview
			}
			s.interactionMu.Lock()
			s.Lock()
			s.Status = nextStatus
			s.Running = false
			s.PendingPermissions = perms
			s.PendingQuestions = questions
			s.PendingPlanReviews = planReviews
			s.FinishedAt = time.Now().UTC()
			s.Unlock()

			s.publisher.Publish(api.SessionStreamTopic(s.ID), api.StatusChangedEvent{
				SessionID: s.ID,
				Status:    nextStatus,
			})

			if len(perms) > 0 {
				s.publisher.Publish(
					api.SessionStreamTopic(s.ID),
					api.PermissionRequestedEvent{SessionID: s.ID, Permissions: perms},
				)
			}

			if len(questions) > 0 {
				s.publisher.Publish(
					api.SessionStreamTopic(s.ID),
					api.QuestionRequestedEvent{SessionID: s.ID, Questions: questions},
				)
			}

			if len(planReviews) > 0 {
				s.publisher.Publish(
					api.SessionStreamTopic(s.ID),
					api.PlanReviewRequestedEvent{SessionID: s.ID, PlanReviews: planReviews},
				)
			}
			s.notifyParentUpdate()
			s.interactionMu.Unlock()

		case api.TodosUpdatedEvent:
			s.Lock()
			s.Todos = slices.Clone(ev.Todos)
			s.Unlock()

			ev.SessionID = s.ID
			s.publisher.Publish(api.SessionStreamTopic(s.ID), ev)
			s.notifyParentUpdate()

		case api.CompactionStartedEvent:
			s.setStatus(api.StatusCompacting)
			ev.SessionID = s.ID
			s.publisher.Publish(api.SessionStreamTopic(s.ID), ev)

		case harness.CompactionCompleted:
			entry := timeline.NewCompactedEntry(ev.CompactedRecord)
			if ev.ID != "" && uuid.Validate(ev.ID) {
				entry.ID = ev.ID
			}

			if err := s.appendTimeline(ctx, entry); err != nil {
				return nil, err
			}

		case harness.RuleLoaded:
			entry := timeline.NewRuleEntry(api.RuleRecord{
				Rule:    ev.Rule,
				Trigger: ev.Trigger,
				Matched: ev.Matched,
				Path:    ev.Path,
			})
			if ev.ID != "" && uuid.Validate(ev.ID) {
				entry.ID = ev.ID
			}

			if err := s.appendTimeline(ctx, entry); err != nil {
				return nil, err
			}

		case api.CacheBrokenRecord:
			if err := s.appendTimeline(ctx, timeline.NewCacheBrokenEntry(ev)); err != nil {
				return nil, err
			}

		case api.PermissionRecord:
			// Reviewer-approved auto-mode cards arrive from the harness with
			// their receipt attached; human decisions are recorded through the
			// resolve path instead.
			if err := s.appendTimeline(ctx, timeline.NewPermissionEntry(ev)); err != nil {
				return nil, err
			}

		case api.ContextUpdatedEvent:
			s.Lock()
			s.Context = ev.Context
			s.Unlock()

			ev.SessionID = s.ID
			s.publisher.Publish(api.SessionStreamTopic(s.ID), ev)
			s.notifyParentUpdate()

		case harness.Completed:
			if ev.Message != nil {
				if asst, ok := message.CloneMessage(ev.Message).(*message.Assistant); ok {
					reply = asst
				}
			}
		}
	}

	if interrupted {
		return nil, nil
	}

	return reply, nil
}

// Wait blocks until an in-flight background turn completes or ctx cancels.
func (s *Session) Wait(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.Lock()
	done := s.done
	finishedErr := s.err
	s.Unlock()

	if done == nil {
		return finishedErr
	}

	select {
	case <-done:
		s.Lock()
		defer s.Unlock()

		return s.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// beginTurn records that the user message id started (or joined) a turn.
func (s *Session) beginTurn(id string, at time.Time) {
	s.Lock()
	defer s.Unlock()

	if len(s.turnIDs) == 0 {
		s.turnStart = at
	}
	s.turnIDs = append(s.turnIDs, id)
}

// finishTurn appends a turn summary entry to the timeline when the turn in
// progress ends, with the elapsed time and the usage recorded for the turn.
// Completed turns shorter than [minTurnSummary] get no entry.
func (s *Session) finishTurn(status string) {
	s.Lock()
	ids := s.turnIDs
	start := s.turnStart
	s.turnIDs = nil
	s.turnStart = time.Time{}
	s.Unlock()

	if len(ids) == 0 {
		return
	}

	elapsed := time.Since(start)
	// The quota window moved no matter how short the turn was, so refresh
	// before the fast-turn shortcut below skips the timeline entry. When the
	// failure path already started a refresh, the in-flight guard drops this
	// one instead of publishing a duplicate event.
	s.publishQuota()

	if status == api.TurnStatusDone && elapsed < minTurnSummary {
		return
	}

	rec := api.TurnCompletedRecord{TurnID: ids[len(ids)-1], Status: status, ElapsedMs: elapsed.Milliseconds()}

	if s.metrics != nil {
		ctx, cancel := context.WithTimeout(s.bgCtx, 5*time.Second)
		usage, err := s.metrics.TurnUsage(ctx, ids...)
		cancel()

		if err != nil {
			s.logger.Warn("failed to load turn usage", log.String("session_id", s.ID), log.String("error", err.Error()))
		} else {
			rec.InputTokens = usage.Tokens.Input
			rec.OutputTokens = usage.Tokens.Output
			rec.CostNano = usage.CostNano
			rec.Unpriced = usage.UnpricedCalls > 0
			rec.QuotaBilled = usage.Calls > 0 && usage.QuotaCalls == usage.Calls
		}
	}

	if err := s.appendTimeline(s.bgCtx, timeline.NewTurnCompletedEntry(rec)); err != nil {
		s.logger.Warn("failed to append turn summary", log.String("session_id", s.ID), log.String("error", err.Error()))
	}
}
