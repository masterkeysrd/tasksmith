package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/hash"
	"github.com/masterkeysrd/tasksmith/internal/core/mentions"
)

// Send sends a user prompt message to the active session. If no session exists yet,
// one is created lazily.
// Send sends a prompt to the active session, creating one lazily if needed.
func Send(text string, attachments ...api.Attachment) {
	SendWithUserText(text, text, attachments...)
}

// SendWithUserText sends text to the active session while scanning only userText
// (rather than any server-rendered prompt or MCP resource body in text) for
// structured @-mention reconciliation and 3.4 fallback lookup.
func SendWithUserText(text, userText string, attachments ...api.Attachment) {
	sendWithUserText(text, userText, "", attachments...)
}

// SetModeAndSend switches the session permission mode synchronously (canceling
// any pending mode debounce) and immediately submits text as a turn in that mode.
func SetModeAndSend(mode api.PermissionMode, text string, attachments ...api.Attachment) {
	if mode == "" {
		mode = api.ModeDefault
	}
	sessMu.Lock()
	cancelModeDebounceLocked()
	sessMu.Unlock()

	session.Set(func(s SessionState) SessionState {
		s.Config.Mode = mode
		return s
	})
	sendWithUserText(text, text, mode, attachments...)
}

func sendWithUserText(text, userText string, modeOverride api.PermissionMode, attachments ...api.Attachment) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	navigation.Lock()
	defer navigation.Unlock()
	reconciled := mentions.Resolve(userText, attachments, nil)
	sessMu.Lock()
	for _, att := range reconciled {
		if item, ok := stagedMedia[att.Target]; ok && att.Kind == api.AttachmentMedia {
			item.submitted = true
			stagedMedia[att.Target] = item
		}
	}
	sessMu.Unlock()
	FreezeTranscript()
	msgID := uuid.Must(uuid.NewV7()).String()
	globalConversation.addPendingUser(msgID, text, reconciled)

	if status := GetApp().DaemonStatus; status == DaemonDisconnected || status == DaemonRestarting {
		globalConversation.cancelPendingUser(msgID, errors.New("daemon is not running (run /daemon start or /daemon restart)"))
		return
	}

	sessMu.Lock()
	c := activeClient
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

	if c == nil {
		globalConversation.cancelPendingUser(msgID, errors.New("repl: no active client"))
		return
	}

	generation := navigation.generation
	lc.goRun(func(ctx context.Context) {
		sess, err := getOrCreateSession(ctx, lc, generation)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
				globalConversation.cancelPendingUser(msgID, err)
			}
			return
		}
		if modeOverride != "" && cmp.Or(sess.Config.Mode, api.ModeDefault) != modeOverride {
			updated, uerr := c.UpdateSession(ctx, sess.ID, api.UpdateSessionRequest{
				Config: api.SessionConfig{Mode: modeOverride},
			})
			if uerr != nil {
				if ctx.Err() == nil {
					globalConversation.cancelPendingUser(msgID, uerr)
				}
				return
			}
			if updated != nil {
				sess = updated
			}
			session.Set(func(s SessionState) SessionState {
				if s.Session != nil && s.Session.ID == sess.ID {
					s.Session.Config.Mode = modeOverride
				}
				return s
			})
		}

		finalAttachments := c.ResolveMentions(ctx, sess.ID, userText, reconciled)
		if len(finalAttachments) > len(reconciled) {
			globalConversation.setPendingUserAttachments(msgID, finalAttachments)
		}

		for i := range finalAttachments {
			att := &finalAttachments[i]
			if att.Kind != api.AttachmentMedia {
				continue
			}
			staged, ok := readStagedMedia(att.Target)
			if !ok {
				continue
			}
			uploaded, uerr := c.UploadMedia(ctx, sess.ID, staged.Data, staged.MIMEType, staged.DisplayName)
			if uerr != nil {
				if ctx.Err() == nil {
					globalConversation.cancelPendingUser(msgID, uerr)
				}
				return
			}
			sessMu.Lock()
			if item, ok := stagedMedia[att.Target]; ok {
				if item.drafts == 0 {
					delete(stagedMedia, att.Target)
				} else {
					item.submitted = false
					stagedMedia[att.Target] = item
				}
			}
			sessMu.Unlock()
			att.Target = uploaded.SHA256
			att.Media = uploaded
		}

		err = c.Send(ctx, sess.ID, api.SendRequest{
			ID:          msgID,
			Content:     text,
			Attachments: finalAttachments,
		})
		if err != nil && ctx.Err() == nil {
			globalConversation.cancelPendingUser(msgID, err)
		}
	})
}

// SendCommand executes a direct user shell command (!) in the active session sandbox
// without triggering an LLM turn. If no session exists yet, one is created lazily.
func SendCommand(cmd string) {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return
	}
	navigation.Lock()
	defer navigation.Unlock()
	FreezeTranscript()
	msgID := uuid.Must(uuid.NewV7()).String()
	globalConversation.addPendingCommand(msgID, trimmed)

	if status := GetApp().DaemonStatus; status == DaemonDisconnected || status == DaemonRestarting {
		globalConversation.cancelPendingUser(msgID, errors.New("daemon is not running (run /daemon start or /daemon restart)"))
		return
	}

	sessMu.Lock()
	c := activeClient
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

	generation := navigation.generation
	lc.goRun(func(ctx context.Context) {
		sess, err := getOrCreateSession(ctx, lc, generation)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
				globalConversation.cancelPendingUser(msgID, err)
			}
			return
		}

		err = c.Send(ctx, sess.ID, api.SendRequest{
			ID:      msgID,
			Command: trimmed,
		})
		if err != nil && ctx.Err() == nil {
			globalConversation.cancelPendingUser(msgID, err)
		}
	})
}

// SendCompact triggers manual context compaction for the active session.
func SendCompact(focus string) {
	if status := GetApp().DaemonStatus; status == DaemonDisconnected || status == DaemonRestarting {
		AppendError("Error", "daemon is not running (run /daemon start or /daemon restart)")
		return
	}

	sessMu.Lock()
	sess := GetSession().Session
	c := activeClient
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

	if sess == nil || sess.ID == "" {
		AppendNotice("Nothing to compact")
		return
	}

	FreezeTranscript()
	msgID := uuid.Must(uuid.NewV7()).String()

	if c == nil {
		AppendError("Error", "repl: no active client")
		return
	}

	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, sess.ID, api.SendRequest{
			ID:      msgID,
			Compact: &api.CompactRequest{Focus: strings.TrimSpace(focus)},
		})
		if err != nil && ctx.Err() == nil {
			AppendError("Error", err.Error())
		}
	})
}

// Cancel aborts the active turn if streaming.
func Cancel() {
	if !GetStream().Streaming {
		return
	}
	sessMu.Lock()
	c := activeClient
	lc := ensureLifecycleLocked()
	sess := GetSession().Session
	sessMu.Unlock()

	if sess == nil || sess.ID == "" {
		globalConversation.cancelTurn()
		return
	}

	lc.goRun(func(ctx context.Context) {
		_ = c.Cancel(ctx, sess.ID)
		if ctx.Err() == nil {
			globalConversation.cancelTurn()
		}
	})
}

func SubmitQuestion(req api.QuestionRequest, response api.QuestionResponse, done func(error)) {
	sessMu.Lock()
	c, lc := activeClient, ensureLifecycleLocked()
	sess := GetSession().Session
	sessMu.Unlock()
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
			globalConversation.mu.Lock()
			if globalConversation.sessionID == sessionID {
				globalConversation.removeQuestionLocked(req.ID)
				globalConversation.publishLocked()
			}
			globalConversation.mu.Unlock()
		}
		if done != nil {
			done(err)
		}
	})
}

// SubmitPlanReview submits a user approval or keep-planning decision for a pending plan review.
func SubmitPlanReview(req api.PlanReviewRequest, decision api.PlanReviewDecision, done func(error)) {
	sessMu.Lock()
	c, lc := activeClient, ensureLifecycleLocked()
	sess := GetSession().Session
	sessMu.Unlock()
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
			globalConversation.mu.Lock()
			if globalConversation.sessionID == sessionID {
				globalConversation.removePlanReviewLocked(req.ID)
				globalConversation.publishLocked()
			}
			globalConversation.mu.Unlock()
		}
		if done != nil {
			done(err)
		}
	})
}

// DecidePermission submits a user decision on a pending permission request.
func DecidePermission(req api.PermissionRequest, dec api.PermissionDecision) {
	if req.ID == "" {
		return
	}
	dec.RequestID = req.ID
	dec.ToolCallID = req.ToolCallID

	RemoveSlot("perm-" + req.ID)
	globalConversation.removePermission(req.ID)

	sessMu.Lock()
	c := activeClient
	lc := ensureLifecycleLocked()
	sess := GetSession().Session
	sessMu.Unlock()

	if c == nil || sess == nil || sess.ID == "" {
		return
	}

	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, sess.ID, api.SendRequest{Decision: &dec})
		if err != nil && ctx.Err() == nil {
			AppendError("Error", err.Error())
			globalConversation.SeedPermissions([]api.PermissionRequest{req})
		}
	})
}

func ApprovePermissionAndAcceptEdits(req api.PermissionRequest) {
	sessMu.Lock()
	c, lc, sess := activeClient, ensureLifecycleLocked(), GetSession().Session
	cancelModeDebounceLocked()
	sessMu.Unlock()

	if c == nil || sess == nil || sess.ID == "" {
		AppendError("Could not switch to accept_edits", "No active session connection")
		return
	}
	lc.goRun(func(ctx context.Context) {
		approvePermissionAndAcceptEdits(ctx, c, sess.ID, req.ID)
	})
}

func approvePermissionAndAcceptEdits(ctx context.Context, c *client.Client, sessionID, requestID string) {
	updated, err := c.UpdateSession(ctx, sessionID, api.UpdateSessionRequest{
		Config: api.SessionConfig{Mode: api.ModeAcceptEdits},
	})
	if err != nil {
		AppendError("Could not switch to accept_edits", err.Error())
		return
	}

	for _, pending := range updated.PendingPermissions {
		if pending.ID != requestID {
			continue
		}
		dec := api.PermissionDecision{RequestID: pending.ID, ToolCallID: pending.ToolCallID, Kind: api.DecisionAllowOnce}
		if err := c.Send(ctx, sessionID, api.SendRequest{Decision: &dec}); err != nil {
			AppendError("Could not approve permission", err.Error())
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

var stagedMedia = make(map[string]stagedMediaItem)

func StagedClipboardBytes() int {
	sessMu.Lock()
	defer sessMu.Unlock()
	return stagedClipboardBytesLocked()
}

func stagedClipboardBytesLocked() int {
	total := 0
	for _, item := range stagedMedia {
		total += len(item.Data)
	}
	return total
}

// StageClipboardMedia buffers pasted media bytes in memory until the turn is
// submitted (avoiding orphaned session creation or disk writes on canceled
// drafts) and returns the corresponding Attachment descriptor.
func StageClipboardMedia(ref string, data []byte, mimeType, displayName string) (api.Attachment, error) {
	sha := hash.SHA256Hex(data)

	sessMu.Lock()
	defer sessMu.Unlock()
	item, exists := stagedMedia[sha]
	if !exists {
		if len(data) > maxStagedMediaBytes-stagedClipboardBytesLocked() {
			return api.Attachment{}, fmt.Errorf("clipboard image exceeds the total staged image limit of %d MiB", maxStagedMediaBytes>>20)
		}
		item = stagedMediaItem{Data: slices.Clone(data), MIMEType: mimeType, DisplayName: displayName}
	}
	item.drafts++
	stagedMedia[sha] = item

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

func RetainClipboardMedia(attachments []api.Attachment) func() {
	sessMu.Lock()
	var held []string
	for _, att := range attachments {
		if item, ok := stagedMedia[att.Target]; ok && att.Kind == api.AttachmentMedia {
			item.drafts++
			stagedMedia[att.Target] = item
			held = append(held, att.Target)
		}
	}
	sessMu.Unlock()
	return sync.OnceFunc(func() {
		for _, sha := range held {
			ReleaseClipboardMedia(sha)
		}
	})
}

func ReleaseClipboardMedia(sha string) {
	sessMu.Lock()
	defer sessMu.Unlock()
	if item, ok := stagedMedia[sha]; ok {
		item.drafts--
		if item.drafts == 0 && !item.submitted {
			delete(stagedMedia, sha)
		} else {
			stagedMedia[sha] = item
		}
	}
}

func readStagedMedia(sha string) (stagedMediaItem, bool) {
	sessMu.Lock()
	defer sessMu.Unlock()
	item, ok := stagedMedia[sha]
	return item, ok
}
