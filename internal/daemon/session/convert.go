package session

import (
	"fmt"
	"maps"
	"slices"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/media"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
)

// ToAPISession converts an internal [Session] into the public [api.Session]
// representation used for HTTP responses and published events.
func ToAPISession(sess *Session) api.Session {
	if sess == nil {
		return api.Session{}
	}
	sess = sess.Clone()
	status := api.StatusIdle
	var perms []api.PermissionRequest
	var questions []api.QuestionRequest
	var planReviews []api.PlanReviewRequest
	var ts []api.Task
	var todos []api.TodoItem
	var queueItems []api.QueueItem
	var ctxState api.ContextState

	if sess.State != nil {
		if sess.Status != "" {
			status = sess.Status
		}
		perms = sess.PendingPermissions
		questions = sess.PendingQuestions
		planReviews = sess.PendingPlanReviews
		ts = slices.Clone(sess.State.Tasks)
		todos = sess.Todos
		queueItems = sess.VisibleQueue()
		ctxState = sess.Context
	}
	var resolvedModel *api.Model

	if m, thinking, ok := sess.ResolvedModel(); ok {
		converted := m.ToAPI()
		converted.ThinkingDefault = thinking
		resolvedModel = &converted
	}

	var subagents []api.Session
	for _, child := range sess.Children() {
		subagents = append(subagents, ToAPISession(child))
	}

	activity := sess.Activity
	switch {
	case status == api.StatusWaitingPermission:
		activity = "Waiting for permission"
	case status == api.StatusWaitingQuestion:
		activity = "Waiting for answer"
	case status == api.StatusWaitingPlanReview:
		activity = "Waiting for plan review"
	case status == api.StatusIdle:
		activity = ""
	case status == api.StatusThinking && activity == "":
		activity = "Thinking..."
	case status == api.StatusGenerating && activity == "":
		activity = "Generating"
	}

	var sandboxMode api.SandboxMode
	if sess.Sandbox != nil {
		sandboxMode = sess.Sandbox.Mode()
	}

	return api.Session{
		Model:              resolvedModel,
		ID:                 sess.ID,
		Title:              sess.Title,
		Config:             sess.Config,
		Status:             status,
		Diagnostics:        slices.Concat(sess.Diagnostics, sess.sandboxDiagnostics),
		Context:            ctxState,
		PendingPermissions: perms,
		PendingQuestions:   questions,
		PendingPlanReviews: planReviews,
		Tasks:              ts,
		Todos:              todos,
		Queue:              queueItems,
		ParentID:           sess.ParentID,
		CommandDelegated:   sess.IsCommandDelegated(),
		ForkedFrom:         sess.ForkedFrom,
		WorkDir:            sess.WorkDir,
		Subagents:          subagents,
		Activity:           activity,
		SandboxMode:        sandboxMode,
		CreatedAt:          sess.CreatedAt,
		UpdatedAt:          sess.UpdatedAt,
	}
}

func cloneAttachments(atts []api.Attachment) []api.Attachment {
	if len(atts) == 0 {
		return nil
	}

	out := slices.Clone(atts)
	for i := range out {
		if out[i].Media != nil {
			m := *out[i].Media
			out[i].Media = &m
		}
	}

	return out
}

func toAPIQueueItem(it queueItem) (api.QueueItem, bool) {
	switch it.Kind {
	case api.QueueKindMessage:
		if it.Message == nil {
			return api.QueueItem{}, false
		}

		apiMsg, err := ToAPIMessage(it.Message)
		if err != nil || apiMsg == nil {
			return api.QueueItem{}, false
		}

		return api.QueueItem{
			ID:          it.ID,
			Kind:        api.QueueKindMessage,
			Message:     apiMsg,
			Prompt:      it.Prompt,
			Attachments: cloneAttachments(it.Attachments),
			CreatedAt:   it.CreatedAt,
		}, true
	case api.QueueKindCommand:
		return api.QueueItem{
			ID:        it.ID,
			Kind:      api.QueueKindCommand,
			Command:   it.Command,
			CreatedAt: it.CreatedAt,
		}, true
	default:
		return api.QueueItem{}, false
	}
}

// FromAPIBlock converts a single [api.Block] into an internal [message.Block].
// The boolean reports whether the block was successfully converted.
func FromAPIBlock(b api.Block) (message.Block, bool) {
	switch b.Type {
	case api.BlockText:
		anns := fromAPIAnnotations(b.Annotations)
		if b.Text == "" && len(anns) == 0 {
			return nil, false
		}

		return &message.TextBlock{
			Text:        b.Text,
			Annotations: anns,
		}, true

	case api.BlockReasoning:
		if b.Text == "" {
			return nil, false
		}

		var extras map[string]any
		if b.Signature != "" {
			extras = map[string]any{"signature": b.Signature}
		}

		return &message.ThinkingBlock{
			Thinking: b.Text,
			Extras:   extras,
		}, true

	case api.BlockToolCall:
		if b.ToolCall == nil {
			return nil, false
		}

		return &message.ToolCall{
			ID:   b.ToolCall.ID,
			Name: b.ToolCall.Name,
			Args: maps.Clone(b.ToolCall.Args),
		}, true

	case api.BlockImage, api.BlockDocument, api.BlockAudio, api.BlockVideo:
		if b.Media == nil {
			return nil, false
		}

		blk, err := media.BlockFromDescriptor(*b.Media)
		if err != nil {
			return nil, false
		}

		return blk, true

	default:
		return nil, false
	}
}

// ConvertOption customizes how internal values become public API values.
type ConvertOption func(*convertOptions)

type convertOptions struct {
	mediaPath func(sha256 string) string
}

// WithMediaPaths fills in [api.Media].Path for images the agent produced by
// asking resolve where the file for a content hash was saved. The path is
// computed per response and never persisted, so it is correct for the session
// being served even after a fork or a move of the data directory.
func WithMediaPaths(resolve func(sha256 string) string) ConvertOption {
	return func(o *convertOptions) { o.mediaPath = resolve }
}

func newConvertOptions(opts []ConvertOption) convertOptions {
	var o convertOptions

	for _, opt := range opts {
		opt(&o)
	}

	return o
}

// ToAPIMessage converts an internal [message.Message] into the public
// [api.Message] representation. It returns an error when a structured tool
// payload cannot be serialized.
func ToAPIMessage(msg message.Message, opts ...ConvertOption) (*api.Message, error) {
	if msg == nil {
		return nil, nil
	}

	createdAt, _ := uuid.ExtractTime(msg.GetID())
	out := &api.Message{
		ID:        msg.GetID(),
		Role:      api.Role(msg.Role()),
		Content:   toAPIBlocks(msg.GetContent(), opts),
		CreatedAt: createdAt,
	}

	if tm, ok := msg.(*message.Tool); ok && tm != nil {
		out.ToolCallID = tm.ToolCallID
		out.Name = tm.Name

		out.IsError = tm.IsError
		if review := harness.PermissionReviewOf(tm); review != nil {
			out.PermissionReview = review
		}

		if tm.StructuredContent != nil {
			data, err := tm.CanonicalStructuredContent()
			if err != nil {
				return nil, fmt.Errorf("daemon: marshal structured content for message %q: %w", msg.GetID(), err)
			}
			out.StructuredContent = data
		}
	}

	if atts := harness.AttachmentsOf(msg); len(atts) > 0 {
		out.Attachments = slices.Clone(atts)
	}

	return out, nil
}

func toAPIBlocks(blocks []message.Block, opts []ConvertOption) []api.Block {
	if len(blocks) == 0 {
		return nil
	}

	out := make([]api.Block, 0, len(blocks))
	for _, b := range blocks {
		if converted, ok := ToAPIBlock(b, opts...); ok {
			out = append(out, converted)
		}
	}

	return out
}

// ToAPIBlock converts a single internal [message.Block] into the public
// [api.Block] representation. The boolean reports whether the block type is
// supported by the public API.
func ToAPIBlock(b message.Block, opts ...ConvertOption) (api.Block, bool) {
	if b == nil {
		return api.Block{}, false
	}

	options := newConvertOptions(opts)

	switch v := b.(type) {
	case *message.TextBlock:
		return api.Block{
			Type:        api.BlockText,
			Text:        v.Text,
			Annotations: toAPIAnnotations(v.Annotations),
		}, true

	case *message.TextAnnotationChunk:
		anns := toAPIAnnotations(v.Annotations)
		if len(anns) == 0 {
			return api.Block{}, false
		}

		return api.Block{Type: api.BlockText, Annotations: anns}, true

	case *message.ThinkingBlock:
		sig, _ := v.Extras["signature"].(string)

		return api.Block{
			Type:      api.BlockReasoning,
			Text:      v.Thinking,
			Signature: sig,
		}, true

	case *message.ToolCall:
		return api.Block{
			Type: api.BlockToolCall,
			ToolCall: &api.ToolCall{
				ID:   v.ID,
				Name: v.Name,
				Args: maps.Clone(v.Args),
			},
		}, true

	case *message.ToolCallChunk:
		var args map[string]any
		if tc, err := v.ToToolCall(); err == nil && tc != nil {
			args = tc.Args
		}

		return api.Block{
			Type: api.BlockToolCall,
			ToolCall: &api.ToolCall{
				ID:   v.ID,
				Name: v.Name,
				Args: args,
			},
		}, true

	case *message.ImageBlock, *message.DocumentBlock, *message.AudioBlock, *message.VideoBlock:
		desc, mod, ok := media.DescriptorFromBlock(v)
		if !ok {
			return api.Block{}, false
		}

		blockType, known := blockTypeFor(mod)
		if !known {
			return api.Block{}, false
		}

		if options.mediaPath != nil && desc.Source != "" && desc.SHA256 != "" {
			desc.Path = options.mediaPath(desc.SHA256)
		}

		return api.Block{
			Type:  blockType,
			Media: &desc,
		}, true

	default:
		return api.Block{}, false
	}
}

func toAPIAnnotations(anns message.Annotations) []api.Annotation {
	var out []api.Annotation

	for _, ann := range anns {
		var a api.Annotation

		switch v := ann.(type) {
		case message.Citation:
			a = toAPICitation(v)
		case *message.Citation:
			if v == nil {
				continue
			}

			a = toAPICitation(*v)
		case message.GenericAnnotation:
			a = api.Annotation{Type: api.AnnotationKind(v.Type), Fields: v.Fields}
		case *message.GenericAnnotation:
			if v == nil {
				continue
			}

			a = api.Annotation{Type: api.AnnotationKind(v.Type), Fields: v.Fields}
		default:
			continue
		}

		out = append(out, a)
	}

	return api.CloneAnnotations(out)
}

func toAPICitation(c message.Citation) api.Annotation {
	return api.Annotation{
		Type:  api.AnnotationCitation,
		URL:   c.URL,
		Title: c.Title,
		Span:  (*api.CitationSpan)(c.Span),
	}
}

func fromAPIAnnotations(anns []api.Annotation) message.Annotations {
	var out message.Annotations

	for _, a := range api.CloneAnnotations(anns) {
		switch a.Type {
		case api.AnnotationCitation:
			out = append(out, &message.Citation{
				URL:   a.URL,
				Title: a.Title,
				Span:  (*message.CitationSpan)(a.Span),
			})
		case "":
			continue
		default:
			out = append(out, &message.GenericAnnotation{Type: message.AnnotationKind(a.Type), Fields: a.Fields})
		}
	}

	return out
}

func toAPIChunk(ch *message.AssistantChunk, opts ...ConvertOption) *api.Chunk {
	if ch == nil {
		return nil
	}

	out := &api.Chunk{
		ID:      ch.ID,
		Content: toAPIBlocks(ch.Content, opts),
		Done:    ch.Done,
	}
	if ch.Metrics != nil && (ch.Metrics.Tokens.Input > 0 || ch.Metrics.Tokens.Output > 0) {
		out.Usage = &api.ChunkUsage{
			Input:  ch.Metrics.Tokens.Input,
			Output: ch.Metrics.Tokens.Output,
		}
	}

	return out
}

// ToAPIQuestionResponse converts an internal [api.QuestionResponse] into the
// public [api.QuestionResponse] representation, attaching confirmation flags for
// confirm-typed questions.
func ToAPIQuestionResponse(r api.QuestionResponse, questions []api.Question) api.QuestionResponse {
	out := api.QuestionResponse{
		RequestID:  r.RequestID,
		ToolCallID: r.ToolCallID,
		Canceled:   r.Canceled,
	}
	for i, a := range r.Answers {
		answer := api.QuestionAnswer{
			Question: a.Question,
			Selected: slices.Clone(a.Selected),
			Text:     a.Text,
		}
		if i < len(questions) && questions[i].Type == string(api.QuestionTypeConfirm) {
			answer.Confirmed = a.Confirmed
		}
		out.Answers = append(out.Answers, answer)
	}

	return out
}

// publishEntryAdded converts a freshly-persisted timeline entry into the public
// [api.EntryAddedEvent] and publishes it. If the conversion fails (for example
// an un-marshalable structured message payload) it publishes an
// [api.ErrorEvent] on the same topic instead of dropping the notification.
func publishEntryAdded(p Publisher, sessionID string, entry *timeline.Entry, opts ...ConvertOption) {
	if entry == nil {
		return
	}

	apiEntry, err := ToAPITimelineEntry(*entry, opts...)
	if err != nil {
		p.Publish(api.SessionStreamTopic(sessionID), api.ErrorEvent{SessionID: sessionID, Error: err.Error()})
		return
	}
	p.Publish(api.SessionStreamTopic(sessionID), api.EntryAddedEvent{SessionID: sessionID, Entry: apiEntry})
}

// ToAPITimelineEntry converts an internal [timeline.Entry] into the public
// [api.TimelineEntry] representation used by the API.
func ToAPITimelineEntry(entry timeline.Entry, opts ...ConvertOption) (api.TimelineEntry, error) {
	out := entry.TimelineEntry
	if entry.Message != nil {
		msg, err := ToAPIMessage(entry.Message, opts...)
		if err != nil {
			return api.TimelineEntry{}, err
		}
		out.Message = msg
	}

	return out, nil
}

const (
	eventSizerBaselineBytes = 128
	maxSizerDepth           = 8
)

func init() {
	broker.RegisterSizer(entryAddedEventBytes)
	broker.RegisterSizer(chunkEventBytes)
	broker.RegisterSizer(permissionRequestedEventBytes)
	broker.RegisterSizer(questionRequestedEventBytes)
	broker.RegisterSizer(planReviewRequestedEventBytes)
	broker.RegisterSizer(queueUpdatedEventBytes)
	broker.RegisterSizer(sessionCreatedEventBytes)
	broker.RegisterSizer(sessionUpdatedEventBytes)
}

func entryAddedEventBytes(e api.EntryAddedEvent) int {
	return eventSizerBaselineBytes + len(e.SessionID) + timelineEntryBytes(e.Entry)
}

func chunkEventBytes(e api.ChunkEvent) int {
	return eventSizerBaselineBytes + len(e.SessionID) + len(e.Chunk.ID) + blocksBytes(e.Chunk.Content)
}

func permissionRequestedEventBytes(e api.PermissionRequestedEvent) int {
	n := eventSizerBaselineBytes + len(e.SessionID)
	for _, req := range e.Permissions {
		n += permissionRequestBytes(req)
	}

	return n
}

func questionRequestedEventBytes(e api.QuestionRequestedEvent) int {
	n := eventSizerBaselineBytes + len(e.SessionID)
	for _, req := range e.Questions {
		n += questionRequestBytes(req)
	}

	return n
}

func planReviewRequestedEventBytes(e api.PlanReviewRequestedEvent) int {
	n := eventSizerBaselineBytes + len(e.SessionID)
	for _, req := range e.PlanReviews {
		n += planReviewRequestBytes(req)
	}

	return n
}

func queueUpdatedEventBytes(e api.QueueUpdatedEvent) int {
	return eventSizerBaselineBytes + len(e.SessionID) + queueItemsBytes(e.Queue)
}

func sessionCreatedEventBytes(e api.SessionCreatedEvent) int {
	return eventSizerBaselineBytes + len(e.Workspace) + sessionBytes(e.Session, 0)
}

func sessionUpdatedEventBytes(e api.SessionUpdatedEvent) int {
	return eventSizerBaselineBytes + len(e.Workspace) + sessionBytes(e.Session, 0)
}

func queueItemsBytes(items []api.QueueItem) int {
	n := 0

	for _, item := range items {
		n += len(item.ID) + len(item.Kind) + len(item.Command) + len(item.Prompt) + 32
		if item.Message != nil {
			n += messageBytes(*item.Message)
		}

		for _, att := range item.Attachments {
			n += len(att.Ref) + len(att.Target) + 32
			if att.Media != nil {
				n += len(att.Media.SHA256) +
					len(att.Media.MIMEType) +
					len(att.Media.DisplayName) +
					len(att.Media.Pages) + 24
			}
		}

		if item.Compact != nil {
			n += len(item.Compact.Focus)
		}
	}

	return n
}

func sessionBytes(s api.Session, depth int) int {
	if depth >= maxSizerDepth {
		return 128
	}

	n := 256 + len(s.ID) + len(s.Title) + len(s.ParentID) + len(s.ForkedFrom) + len(s.WorkDir) + len(s.Activity)
	n += queueItemsBytes(s.Queue)

	for _, p := range s.PendingPermissions {
		n += permissionRequestBytes(p)
	}

	for _, q := range s.PendingQuestions {
		n += questionRequestBytes(q)
	}

	for _, pr := range s.PendingPlanReviews {
		n += planReviewRequestBytes(pr)
	}

	for _, todo := range s.Todos {
		n += len(todo.Content) + len(todo.ActiveText) + len(todo.Status) + 48
	}

	for _, task := range s.Tasks {
		n += len(task.ID) + len(task.Title) + len(task.Command) + len(task.Error) + len(task.LogPath) + 64
	}

	for _, diag := range s.Diagnostics {
		n += len(diag.Code) + len(diag.Setting) + len(diag.Message) + 32
	}

	for _, sub := range s.Subagents {
		n += sessionBytes(sub, depth+1)
	}

	return n
}

func timelineEntryBytes(entry api.TimelineEntry) int {
	n := len(entry.ID) + len(entry.SessionID) + len(entry.Kind) + 64
	if entry.Message != nil {
		n += messageBytes(*entry.Message)
	}

	if entry.Command != nil {
		n += len(entry.Command.Command) + len(entry.Command.Output)
	}

	if entry.Permission != nil {
		n += permissionRequestBytes(entry.Permission.Request) + len(entry.Permission.Decision.Feedback)
	}

	if entry.Question != nil {
		n += questionRequestBytes(entry.Question.Request)
		for _, ans := range entry.Question.Response.Answers {
			n += len(ans.Question) + len(ans.Text)
		}
	}

	if entry.PlanReview != nil {
		n += planReviewRequestBytes(entry.PlanReview.Request) + len(entry.PlanReview.Decision.Feedback)
	}

	if entry.Compacted != nil {
		n += len(entry.Compacted.Focus) + len(entry.Compacted.Summary)
	}

	if entry.SubagentCompleted != nil {
		sub := entry.SubagentCompleted
		n += len(sub.SessionID) +
			len(sub.Agent) +
			len(sub.Title) +
			len(sub.Model) +
			len(sub.ModelLabel) +
			len(sub.Status) +
			len(sub.Error) +
			len(sub.Output) +
			64
	}

	if entry.TaskCompleted != nil {
		task := entry.TaskCompleted
		n += len(task.TaskID) +
			len(task.Kind) +
			len(task.Title) +
			len(task.Command) +
			len(task.Status) +
			len(task.Error) +
			64
	}

	return n
}

func messageBytes(msg api.Message) int {
	n := len(msg.ID) + len(msg.Role) + len(msg.StructuredContent) + len(msg.ToolCallID) + len(msg.Name) + 64
	n += blocksBytes(msg.Content)

	for _, att := range msg.Attachments {
		n += len(att.Ref) + len(att.Target) + 32
	}

	return n
}

func blocksBytes(blocks []api.Block) int {
	n := 0
	for _, block := range blocks {
		n += len(block.Type) + len(block.Text) + len(block.Signature) + 32
		if block.ToolCall != nil {
			n += len(block.ToolCall.ID) + len(block.ToolCall.Name) + mapBytes(block.ToolCall.Args, 0)
		}

		if m := block.Media; m != nil {
			n += len(m.SHA256) + len(m.MIMEType) + len(m.DisplayName) + len(m.Pages) +
				len(m.ID) + len(m.Transcript) + len(m.FileID) + len(m.URL) + 32
		}

		for _, ann := range block.Annotations {
			n += len(ann.URL) + len(ann.Title) + mapBytes(ann.Fields, 0)
		}
	}

	return n
}

func permissionRequestBytes(req api.PermissionRequest) int {
	n := len(req.ID) + len(req.ToolCallID) + len(req.Target) + len(req.Summary) + len(req.Diff) + 64
	for _, part := range req.Parts {
		n += len(part.Command) + 32
	}

	return n
}

func questionRequestBytes(req api.QuestionRequest) int {
	n := len(req.ID) + len(req.Title) + len(req.Description) + 64
	for _, q := range req.Questions {
		n += len(q.Question) + len(q.Description) + 32
		for _, opt := range q.Options {
			n += len(opt.Label) + len(opt.Description) + 24
		}
	}

	return n
}

func planReviewRequestBytes(req api.PlanReviewRequest) int {
	return len(req.ID) + len(req.ToolCallID) + len(req.Path) + len(req.Content) + 64
}

func mapBytes(m map[string]any, depth int) int {
	if len(m) == 0 {
		return 0
	}

	if depth >= maxSizerDepth {
		return len(m) * 16
	}

	n := 0
	for k, v := range m {
		n += len(k) + anyBytes(v, depth+1) + 16
	}

	return n
}

func anyBytes(v any, depth int) int {
	if depth >= maxSizerDepth {
		return 16
	}

	switch val := v.(type) {
	case string:
		return len(val)
	case []byte:
		return len(val)
	case []string:
		n := 0
		for _, s := range val {
			n += len(s) + 16
		}

		return n
	case []any:
		n := 0
		for _, item := range val {
			n += anyBytes(item, depth+1) + 16
		}

		return n
	case map[string]any:
		return mapBytes(val, depth+1)
	default:
		return 8
	}
}
