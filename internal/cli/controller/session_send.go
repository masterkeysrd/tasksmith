package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/core/hash"
	"github.com/masterkeysrd/tasksmith/internal/core/mentions"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
)

// Send sends a user prompt message to the active session. If no session exists yet,
// one is created lazily.
// Send sends a prompt to the active session, creating one lazily if needed.
func (s *Controller) Send(text string, attachments ...api.Attachment) {
	s.SendWithUserText(text, text, attachments...)
}

// SendWithUserText sends text to the active session while scanning only userText
// (rather than any server-rendered prompt or MCP resource body in text) for
// structured @-mention reconciliation and 3.4 fallback lookup.
func (s *Controller) SendWithUserText(text, userText string, attachments ...api.Attachment) {
	s.sendWithUserText(text, userText, "", attachments...)
}

// SetModeAndSend switches the session permission mode synchronously (canceling
// any pending mode debounce) and immediately submits text as a turn in that mode.
func (s *Controller) SetModeAndSend(mode api.PermissionMode, text string, attachments ...api.Attachment) {
	if mode == "" {
		mode = api.ModeDefault
	}
	s.sessMu.Lock()
	s.cancelModeDebounceLocked()
	s.sessMu.Unlock()

	s.Session.Set(func(state uistate.SessionState) uistate.SessionState {
		state.Config.Mode = mode
		return state
	})
	s.sendWithUserText(text, text, mode, attachments...)
}

func (s *Controller) sendWithUserText(
	text, userText string,
	modeOverride api.PermissionMode,
	attachments ...api.Attachment,
) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	s.navigation.Lock()
	defer s.navigation.Unlock()
	reconciled := mentions.Resolve(userText, attachments, nil)
	s.sessMu.Lock()
	for _, att := range reconciled {
		if item, ok := s.stagedMedia[att.Target]; ok && att.Kind == api.AttachmentMedia {
			item.submitted = true
			s.stagedMedia[att.Target] = item
		}
	}
	s.sessMu.Unlock()
	s.FreezeTranscript()
	msgID := uuid.NewString()
	s.conversation.addPendingUser(msgID, text, reconciled)

	if status := s.App.Get().DaemonStatus; status == uistate.DaemonDisconnected ||
		status == uistate.DaemonRestarting {
		s.conversation.cancelPendingUser(
			msgID,
			errors.New("daemon is not running (run /daemon start or /daemon restart)"),
		)

		return
	}

	s.sessMu.Lock()
	c := s.activeClient
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	if c == nil {
		s.conversation.cancelPendingUser(msgID, errors.New("repl: no active client"))
		return
	}

	generation := s.navigation.generation
	lc.goRun(func(ctx context.Context) {
		sess, err := s.getOrCreateSession(ctx, lc, generation)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
				s.conversation.cancelPendingUser(msgID, err)
			}

			return
		}

		if modeOverride != "" && cmp.Or(sess.Config.Mode, api.ModeDefault) != modeOverride {
			updated, uerr := c.UpdateSession(ctx, sess.ID, api.UpdateSessionRequest{
				Config: api.SessionConfig{Mode: modeOverride},
			})
			if uerr != nil {
				if ctx.Err() == nil {
					s.conversation.cancelPendingUser(msgID, uerr)
				}

				return
			}

			if updated != nil {
				sess = updated
			}
			s.Session.Set(func(state uistate.SessionState) uistate.SessionState {
				if state.Session != nil && state.Session.ID == sess.ID {
					state.Session.Config.Mode = modeOverride
				}

				return state
			})
		}

		finalAttachments := c.ResolveMentions(ctx, sess.ID, userText, reconciled)
		if len(finalAttachments) > len(reconciled) {
			s.conversation.setPendingUserAttachments(msgID, finalAttachments)
		}

		for i := range finalAttachments {
			att := &finalAttachments[i]
			if att.Kind != api.AttachmentMedia {
				continue
			}

			staged, ok := s.readStagedMedia(att.Target)
			if !ok {
				continue
			}

			uploaded, uerr := c.UploadMedia(ctx, sess.ID, staged.Data, staged.MIMEType, staged.DisplayName)
			if uerr != nil {
				if ctx.Err() == nil {
					s.conversation.cancelPendingUser(msgID, uerr)
				}

				return
			}
			s.sessMu.Lock()
			if item, ok := s.stagedMedia[att.Target]; ok {
				if item.drafts == 0 {
					delete(s.stagedMedia, att.Target)
				} else {
					item.submitted = false
					s.stagedMedia[att.Target] = item
				}
			}
			s.sessMu.Unlock()
			att.Target = uploaded.SHA256
			att.Media = uploaded
		}

		err = c.Send(ctx, sess.ID, api.SendRequest{
			ID:          msgID,
			Content:     text,
			Attachments: finalAttachments,
		})
		if err != nil && ctx.Err() == nil {
			s.conversation.cancelPendingUser(msgID, err)
		}
	})
}

// SendCommand executes a direct user shell command (!) in the active session sandbox
// without triggering an LLM turn. If no session exists yet, one is created lazily.
func (s *Controller) SendCommand(cmd string) {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return
	}
	s.navigation.Lock()
	defer s.navigation.Unlock()
	s.FreezeTranscript()
	msgID := uuid.NewString()
	s.conversation.addPendingCommand(msgID, trimmed)

	if status := s.App.Get().DaemonStatus; status == uistate.DaemonDisconnected ||
		status == uistate.DaemonRestarting {
		s.conversation.cancelPendingUser(
			msgID,
			errors.New("daemon is not running (run /daemon start or /daemon restart)"),
		)

		return
	}

	s.sessMu.Lock()
	c := s.activeClient
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	generation := s.navigation.generation
	lc.goRun(func(ctx context.Context) {
		sess, err := s.getOrCreateSession(ctx, lc, generation)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
				s.conversation.cancelPendingUser(msgID, err)
			}

			return
		}

		err = c.Send(ctx, sess.ID, api.SendRequest{
			ID:      msgID,
			Command: trimmed,
		})
		if err != nil && ctx.Err() == nil {
			s.conversation.cancelPendingUser(msgID, err)
		}
	})
}

// SendCompact triggers manual context compaction for the active session.
func (s *Controller) SendCompact(focus string) {
	if status := s.App.Get().DaemonStatus; status == uistate.DaemonDisconnected ||
		status == uistate.DaemonRestarting {
		s.AppendError("Error", "daemon is not running (run /daemon start or /daemon restart)")
		return
	}

	s.sessMu.Lock()
	sess := s.Session.Get().Session
	c := s.activeClient
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	if sess == nil || sess.ID == "" {
		s.AppendNotice("Nothing to compact")
		return
	}

	s.FreezeTranscript()
	msgID := uuid.NewString()

	if c == nil {
		s.AppendError("Error", "repl: no active client")
		return
	}

	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, sess.ID, api.SendRequest{
			ID:      msgID,
			Compact: &api.CompactRequest{Focus: strings.TrimSpace(focus)},
		})
		if err != nil && ctx.Err() == nil {
			s.AppendError("Error", err.Error())
		}
	})
}

// Cancel aborts the active turn if streaming.
func (s *Controller) Cancel() {
	if !s.FlushStreamSnapshot().Streaming {
		return
	}
	s.sessMu.Lock()
	c := s.activeClient
	lc := s.ensureLifecycleLocked()
	sess := s.Session.Get().Session
	s.sessMu.Unlock()

	if sess == nil || sess.ID == "" {
		s.conversation.cancelTurn()
		return
	}

	lc.goRun(func(ctx context.Context) {
		_ = c.Cancel(ctx, sess.ID)
		if ctx.Err() == nil {
			s.conversation.cancelTurn()
		}
	})
}

func (s *Controller) SubmitQuestion(req api.QuestionRequest, response api.QuestionResponse, done func(error)) {
	s.sessMu.Lock()
	c, lc := s.activeClient, s.ensureLifecycleLocked()
	sess := s.Session.Get().Session
	s.sessMu.Unlock()

	if sess == nil || sess.ID == "" || req.ID == "" {
		if done != nil {
			done(fmt.Errorf("no active session for question"))
		}

		return
	}
	response.RequestID, response.ToolCallID = req.ID, req.ToolCallID
	sessionID := sess.ID
	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, sessionID, api.SendRequest{Question: &response})
		if err == nil && ctx.Err() == nil {
			s.conversation.mu.Lock()
			if s.conversation.sessionID == sessionID {
				s.conversation.removeQuestionLocked(req.ID)
				s.conversation.publishLocked()
			}
			s.conversation.mu.Unlock()
		}

		if done != nil {
			done(err)
		}
	})
}

// SubmitPlanReview submits a user approval or keep-planning decision for a pending plan review.
func (s *Controller) SubmitPlanReview(req api.PlanReviewRequest, decision api.PlanReviewDecision, done func(error)) {
	s.sessMu.Lock()
	c, lc := s.activeClient, s.ensureLifecycleLocked()
	sess := s.Session.Get().Session
	s.sessMu.Unlock()

	if sess == nil || sess.ID == "" || req.ID == "" {
		if done != nil {
			done(fmt.Errorf("no active session for plan review"))
		}

		return
	}
	decision.RequestID, decision.ToolCallID = req.ID, req.ToolCallID
	sessionID := sess.ID
	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, sessionID, api.SendRequest{PlanReview: &decision})
		if err == nil && ctx.Err() == nil {
			s.conversation.mu.Lock()
			if s.conversation.sessionID == sessionID {
				s.conversation.removePlanReviewLocked(req.ID)
				s.conversation.publishLocked()
			}
			s.conversation.mu.Unlock()
		}

		if done != nil {
			done(err)
		}
	})
}

// DecidePermission submits a user decision on a pending permission request.
func (s *Controller) DecidePermission(req api.PermissionRequest, dec api.PermissionDecision) {
	if req.ID == "" {
		return
	}
	dec.RequestID = req.ID
	dec.ToolCallID = req.ToolCallID

	s.Slot.Update(kites.Bind((*uistate.SlotState).Remove, "perm-"+req.ID))
	s.conversation.removePermission(req.ID)

	s.sessMu.Lock()
	c := s.activeClient
	lc := s.ensureLifecycleLocked()
	sess := s.Session.Get().Session
	s.sessMu.Unlock()

	if c == nil || sess == nil || sess.ID == "" {
		return
	}

	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, sess.ID, api.SendRequest{Decision: &dec})
		if err != nil && ctx.Err() == nil {
			s.AppendError("Error", err.Error())
			s.conversation.SeedPermissions([]api.PermissionRequest{req})
		}
	})
}

func (s *Controller) ApprovePermissionAndAcceptEdits(req api.PermissionRequest) {
	s.sessMu.Lock()
	c, lc, sess := s.activeClient, s.ensureLifecycleLocked(), s.Session.Get().Session
	s.cancelModeDebounceLocked()
	s.sessMu.Unlock()

	if c == nil || sess == nil || sess.ID == "" {
		s.AppendError("Could not switch to accept_edits", "No active session connection")
		return
	}
	lc.goRun(func(ctx context.Context) {
		s.approvePermissionAndAcceptEdits(ctx, c, sess.ID, req.ID)
	})
}

func (s *Controller) approvePermissionAndAcceptEdits(
	ctx context.Context,
	c *client.Client,
	sessionID, requestID string,
) {
	updated, err := c.UpdateSession(ctx, sessionID, api.UpdateSessionRequest{
		Config: api.SessionConfig{Mode: api.ModeAcceptEdits},
	})
	if err != nil {
		s.AppendError("Could not switch to accept_edits", err.Error())
		return
	}

	for _, pending := range updated.PendingPermissions {
		if pending.ID != requestID {
			continue
		}

		dec := api.PermissionDecision{
			RequestID:  pending.ID,
			ToolCallID: pending.ToolCallID,
			Kind:       api.DecisionAllowOnce,
		}
		if err := c.Send(ctx, sessionID, api.SendRequest{Decision: &dec}); err != nil {
			s.AppendError("Could not approve permission", err.Error())
		}

		return
	}
}

type stagedMediaItem struct {
	Data        []byte
	MIMEType    string
	DisplayName string
	drafts      int
	submitted   bool
}

const maxStagedMediaBytes = 64 << 20

func (s *Controller) StagedClipboardBytes() int {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()

	return s.stagedClipboardBytesLocked()
}

func (s *Controller) stagedClipboardBytesLocked() int {
	total := 0
	for _, item := range s.stagedMedia {
		total += len(item.Data)
	}

	return total
}

// StageClipboardMedia buffers pasted media bytes in memory until the turn is
// submitted (avoiding orphaned session creation or disk writes on canceled
// drafts) and returns the corresponding Attachment descriptor.
func (s *Controller) StageClipboardMedia(
	ref string,
	data []byte,
	mimeType, displayName string,
) (api.Attachment, error) {
	sha := hash.SHA256Hex(data)

	s.sessMu.Lock()
	defer s.sessMu.Unlock()

	item, exists := s.stagedMedia[sha]
	if !exists {
		if len(data) > maxStagedMediaBytes-s.stagedClipboardBytesLocked() {
			return api.Attachment{}, fmt.Errorf(
				"clipboard image exceeds the total staged image limit of %d MiB",
				maxStagedMediaBytes>>20,
			)
		}
		item = stagedMediaItem{Data: slices.Clone(data), MIMEType: mimeType, DisplayName: displayName}
	}
	item.drafts++
	s.stagedMedia[sha] = item

	return api.Attachment{
		Kind:   api.AttachmentMedia,
		Ref:    ref,
		Target: sha,
		Media: &api.Media{
			SHA256:      sha,
			MIMEType:    mimeType,
			ByteSize:    int64(len(data)),
			DisplayName: displayName,
		},
	}, nil
}

func (s *Controller) RetainClipboardMedia(attachments []api.Attachment) func() {
	s.sessMu.Lock()
	var held []string

	for _, att := range attachments {
		if item, ok := s.stagedMedia[att.Target]; ok && att.Kind == api.AttachmentMedia {
			item.drafts++
			s.stagedMedia[att.Target] = item
			held = append(held, att.Target)
		}
	}
	s.sessMu.Unlock()

	return sync.OnceFunc(func() {
		for _, sha := range held {
			s.ReleaseClipboardMedia(sha)
		}
	})
}

func (s *Controller) ReleaseClipboardMedia(sha string) {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()

	if item, ok := s.stagedMedia[sha]; ok {
		item.drafts--
		if item.drafts == 0 && !item.submitted {
			delete(s.stagedMedia, sha)
		} else {
			s.stagedMedia[sha] = item
		}
	}
}

func (s *Controller) readStagedMedia(sha string) (stagedMediaItem, bool) {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	item, ok := s.stagedMedia[sha]

	return item, ok
}

// RecallQueuedItems atomically pops the trailing queued command or contiguous
// user messages from the daemon queue and populates RecalledDraft for editing.
func (s *Controller) RecallQueuedItems() {
	if status := s.App.Get().DaemonStatus; status == uistate.DaemonDisconnected ||
		status == uistate.DaemonRestarting {
		return
	}

	s.sessMu.Lock()
	c := s.activeClient
	lc := s.ensureLifecycleLocked()
	sess := s.Session.Get().Session
	s.sessMu.Unlock()

	if c == nil || sess == nil || sess.ID == "" {
		return
	}

	sessionID := sess.ID
	lc.goRun(func(ctx context.Context) {
		items, err := c.PopQueue(ctx, sessionID)
		if err != nil {
			if ctx.Err() == nil {
				s.AppendError("Error", err.Error())
			}

			return
		}

		if ctx.Err() != nil || len(items) == 0 {
			return
		}

		s.conversation.removeQueueItems(items)

		text, atts := recalledDraftFromQueueItems(items)
		if text == "" && len(atts) == 0 {
			return
		}

		s.App.Update(func(appState *uistate.AppState) {
			appState.SetRecalledDraft(text, atts)
		})
	})
}

func recalledDraftFromQueueItems(items []api.QueueItem) (string, []api.Attachment) {
	if len(items) == 0 {
		return "", nil
	}

	if len(items) == 1 && items[0].Kind == api.QueueKindCommand {
		cmd := strings.TrimSpace(items[0].Command)
		if cmd == "" {
			return "", nil
		}

		return "!" + cmd, nil
	}

	var (
		texts []string
		atts  []api.Attachment
	)

	for _, item := range items {
		text := item.Prompt
		if text == "" {
			text = queueItemText(item)
		}

		if text != "" {
			texts = append(texts, text)
		}

		itemAtts := item.Attachments
		if len(itemAtts) == 0 && item.Message != nil {
			itemAtts = item.Message.Attachments
		}

		atts = append(atts, itemAtts...)
	}

	return strings.Join(texts, "\n"), slices.Clone(atts)
}

func queueItemText(item api.QueueItem) string {
	switch item.Kind {
	case api.QueueKindCommand:
		return strings.TrimSpace(item.Command)
	case api.QueueKindMessage:
		if item.Message == nil {
			return ""
		}

		var sb strings.Builder

		for _, b := range item.Message.Content {
			if b.Text != "" {
				sb.WriteString(b.Text)
			}
		}

		return sb.String()
	default:
		return ""
	}
}
