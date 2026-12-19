package exec

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
)

// turnTracker accumulates the assistant output of the in-flight turn from the
// daemon's event stream. Chunk deltas are merged per message ID exactly like
// the TUI does, and a confirmed assistant entry supersedes the streamed draft
// of the same ID so the reported text is always the persisted one.
type turnTracker struct {
	// streamed holds the merged text of still-streaming assistant drafts.
	streamed      map[string]*replyText
	streamedMedia map[string][]api.Block
	media         []api.Block
	// streamedAnns holds annotations accumulated on still-streaming drafts.
	streamedAnns map[string][]api.Annotation
	// order preserves the order drafts first appeared.
	order []string
	// texts collects the persisted text of every assistant message of the
	// run, in order (a turn with tool calls produces several).
	texts []string
	// confirmed marks that at least one persisted assistant message was observed.
	confirmed bool
	// annotations collects confirmed annotations from persisted assistant messages.
	annotations []api.Annotation
}

func newTurnTracker() *turnTracker {
	return &turnTracker{
		streamed:      make(map[string]*replyText),
		streamedMedia: make(map[string][]api.Block),
		streamedAnns:  make(map[string][]api.Annotation),
	}
}

// observe folds one daemon event into the tracker.
func (t *turnTracker) observe(ev api.Event) (id, delta string) {
	switch p := ev.Payload.(type) {
	case api.ChunkEvent:
		t.addChunk(p.Chunk)

		return p.Chunk.ID, t.streamed[p.Chunk.ID].appendBlocks(p.Chunk.Content)
	case api.EntryAddedEvent:
		if p.Entry.Kind == api.TimelineKindCommand && p.Entry.Command != nil {
			delta = strings.TrimRight(p.Entry.Command.Output, "\n")
			if delta != "" {
				t.texts = append(t.texts, delta)
			}

			return p.Entry.ID, delta
		}

		msg := p.Entry.Message
		if p.Entry.Kind != api.TimelineKindMessage ||
			msg == nil ||
			msg.Role != api.RoleAssistant {
			return "", ""
		}

		t.confirmed = true
		id = msg.ID
		var final replyText

		delta = final.appendBlocks(msg.Content)
		if delta != "" {
			t.texts = append(t.texts, delta)
		}

		if t.streamed[id] == nil && len(t.order) == 1 {
			id = t.order[0]
		}

		if draft := t.streamed[id]; draft != nil {
			delta = strings.TrimPrefix(delta, draft.String())
		}

		t.annotations = append(t.annotations, messageAnnotations(msg)...)
		for _, b := range msg.Content {
			if b.Media != nil {
				t.media = append(t.media, b)
			}
		}

		delete(t.streamedMedia, id)
		delete(t.streamed, id)
		delete(t.streamedAnns, id)
		t.order = slices.DeleteFunc(t.order, func(other string) bool { return other == id })
	}

	return id, delta
}

// addChunk merges an incremental assistant delta into its draft.
func (t *turnTracker) addChunk(chunk api.Chunk) {
	id := chunk.ID
	if t.streamed[id] == nil {
		t.streamed[id] = &replyText{}
		t.order = append(t.order, id)
	}

	for _, b := range chunk.Content {
		if b.Media != nil {
			t.streamedMedia[id] = append(t.streamedMedia[id], b)
		}

		if b.Type == api.BlockText && len(b.Annotations) > 0 {
			t.streamedAnns[id] = append(t.streamedAnns[id], api.CloneAnnotations(b.Annotations)...)
		}
	}
}

func (t *turnTracker) Media() []api.Block {
	out := t.media
	for _, id := range t.order {
		out = append(out, t.streamedMedia[id]...)
	}

	return out
}

// Text returns the run's assistant output: the persisted messages when any
// were confirmed, otherwise whatever streamed without confirmation (a canceled
// turn keeps its partial reply).
func (t *turnTracker) Text() string {
	if len(t.texts) > 0 {
		return strings.Join(t.texts, "\n\n")
	}
	var out strings.Builder

	for _, id := range t.order {
		sb, ok := t.streamed[id]
		if !ok || sb.Len() == 0 {
			continue
		}

		if out.Len() > 0 {
			out.WriteString("\n\n")
		}
		out.WriteString(sb.String())
	}

	return out.String()
}

// Annotations returns the run's assistant annotations: the confirmed ones when
// persisted assistant messages were observed, otherwise whatever streamed
// without confirmation.
func (t *turnTracker) Annotations() []api.Annotation {
	if t.confirmed {
		return api.CloneAnnotations(t.annotations)
	}
	var out []api.Annotation

	for _, id := range t.order {
		out = append(out, t.streamedAnns[id]...)
	}

	return api.CloneAnnotations(out)
}

type replyText struct {
	strings.Builder
	source    api.BlockType
	unmatched int
}

func (r *replyText) appendBlocks(blocks []api.Block) string {
	start := r.Len()

	for _, block := range blocks {
		var text string

		switch block.Type {
		case api.BlockText:
			text = block.Text
		case api.BlockAudio:
			if block.Media != nil {
				text = block.Media.Transcript
			}
		}

		if text == "" {
			continue
		}

		if r.source != block.Type {
			pending := r.String()[r.unmatched:]
			if strings.HasPrefix(pending, text) {
				r.unmatched += len(text)
				continue
			}

			r.source = block.Type
			r.unmatched = r.Len()
		}

		r.WriteString(text)
	}

	return r.String()[start:]
}

// messageAnnotations collects annotations from the text blocks of a persisted message.
func messageAnnotations(msg *api.Message) []api.Annotation {
	var out []api.Annotation

	for _, block := range msg.Content {
		if block.Type != api.BlockText || len(block.Annotations) == 0 {
			continue
		}
		out = append(out, api.CloneAnnotations(block.Annotations)...)
	}

	return out
}

// writer renders a run's output. Implementations own their framing; the runner
// hands them every event, every client-local command result, and the settled
// outcome.
type writer interface {
	// begin announces the resolved session before anything is sent.
	begin(header api.ExecHeaderFrame) error
	// event forwards one daemon event.
	event(ev api.Event) error
	// commandResult reports a client-local `/slash` outcome.
	commandResult(res api.ExecCommandResultFrame) error
	// delta streams an assistant text delta for chunkID (text mode only;
	// framing-aware writers render chunks through event instead).
	delta(chunkID, text string) error
	// finish writes the terminal result and flushes.
	finish(res api.ExecResult) error
}

// newTextWriter builds the writer for a run's output format. In text mode
// live=true streams assistant deltas as they arrive.
func newTextWriter(out io.Writer, format OutputFormat, live bool) writer {
	switch format {
	case OutputJSON:
		return &jsonWriter{out: out}
	case OutputJSONL:
		return &jsonlWriter{out: out}
	default:
		return &textWriter{out: out, live: live}
	}
}

// textWriter prints assistant text on stdout and nothing else; diagnostics go
// to stderr via the runner.
type textWriter struct {
	out         io.Writer
	live        bool
	wrote       bool
	lastChunkID string
	fin         bool
	result      api.ExecResult
}

func (w *textWriter) begin(api.ExecHeaderFrame) error { return nil }

func (w *textWriter) event(api.Event) error { return nil }

func (w *textWriter) commandResult(res api.ExecCommandResultFrame) error {
	if !res.OK {
		if res.Error != "" {
			return writeLine(w.out, res.Error)
		}

		return nil
	}

	if res.Output != "" {
		return writeLine(w.out, res.Output)
	}

	return nil
}

func (w *textWriter) delta(chunkID, text string) error {
	if !w.live || text == "" {
		return nil
	}

	if w.wrote && chunkID != "" && w.lastChunkID != "" && chunkID != w.lastChunkID {
		if _, err := io.WriteString(w.out, "\n\n"); err != nil {
			return err
		}
	}

	if chunkID != "" {
		w.lastChunkID = chunkID
	}
	w.wrote = true
	_, err := io.WriteString(w.out, text)

	return err
}

func (w *textWriter) finish(res api.ExecResult) error {
	w.result = res
	w.fin = true

	switch {
	case !w.live:
		if res.Text != "" {
			if err := writeLine(w.out, res.Text); err != nil {
				return err
			}
			w.wrote = true
		}
	case w.wrote:
		// Live streaming already printed the reply; close the line once.
		if _, err := io.WriteString(w.out, "\n"); err != nil {
			return err
		}
	case res.Text != "":
		if err := writeLine(w.out, res.Text); err != nil {
			return err
		}
		w.wrote = true
	}

	citations := api.UniqueCitations(res.Annotations)
	if len(citations) == 0 {
		return nil
	}

	return writeSources(w.out, citations, w.wrote)
}

func writeSources(w io.Writer, citations []api.Annotation, leadingBlank bool) error {
	if leadingBlank {
		if _, err := io.WriteString(w, "\n"); err != nil {
			return err
		}
	}

	if _, err := io.WriteString(w, "Sources:\n"); err != nil {
		return err
	}

	for i, c := range citations {
		var err error
		if c.Title == "" || c.Title == c.URL {
			_, err = fmt.Fprintf(w, "[%d] %s\n", i+1, c.URL)
		} else {
			_, err = fmt.Fprintf(w, "[%d] %s - %s\n", i+1, c.Title, c.URL)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// jsonWriter buffers everything and prints one [api.ExecResult] envelope.
type jsonWriter struct {
	commands []string
	out      io.Writer
}

func (w *jsonWriter) begin(api.ExecHeaderFrame) error { return nil }

func (w *jsonWriter) event(api.Event) error { return nil }

func (w *jsonWriter) commandResult(res api.ExecCommandResultFrame) error {
	if res.Output != "" {
		w.commands = append(w.commands, res.Output)
	}

	return nil
}

func (w *jsonWriter) delta(string, string) error { return nil }

func (w *jsonWriter) finish(res api.ExecResult) error {
	if len(w.commands) > 0 {
		if res.Text != "" {
			w.commands = append(w.commands, res.Text)
		}
		res.Text = strings.Join(w.commands, "\n\n")
	}

	return api.WriteNDJSON(w.out, res)
}

// jsonlWriter emits NDJSON frames: header, verbatim events, command results,
// and a terminal result frame.
type jsonlWriter struct {
	out io.Writer
}

func (w *jsonlWriter) begin(header api.ExecHeaderFrame) error {
	header.Type = api.ExecHeaderType
	return api.WriteNDJSON(w.out, header)
}

func (w *jsonlWriter) event(ev api.Event) error { return api.WriteEvent(w.out, ev) }

func (w *jsonlWriter) commandResult(res api.ExecCommandResultFrame) error {
	res.Type = api.ExecCommandResultType
	return api.WriteNDJSON(w.out, res)
}

func (w *jsonlWriter) delta(string, string) error { return nil }

func (w *jsonlWriter) finish(res api.ExecResult) error {
	res.Type = api.ExecResultType
	return api.WriteNDJSON(w.out, res)
}

// writeLine writes s followed by a newline.
func writeLine(w io.Writer, s string) error {
	_, err := fmt.Fprintln(w, s)
	return err
}
