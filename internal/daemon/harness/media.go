package harness

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/media"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
)

type MediaReader interface {
	Read(string) ([]byte, error)
}

type mediaWriter interface {
	Put(context.Context, []byte) (string, int64, error)
}

// mediaNamer is implemented by stores that name files after what they hold and
// record where each came from, as the session media store does.
type mediaNamer interface {
	PutNamed(context.Context, []byte, media.PutHint) (media.Entry, error)
}

// mediaOrigin is the provenance recorded with an agent-produced file.
type mediaOrigin struct {
	MessageID  string
	Tool       string
	ToolCallID string
}

func originOf(msg message.Message) mediaOrigin {
	origin := mediaOrigin{MessageID: msg.GetID()}

	if tool, ok := msg.(*message.Tool); ok {
		origin.Tool = tool.Name
		origin.ToolCallID = tool.ToolCallID
	}

	return origin
}

func dehydrateMessageMedia(ctx context.Context, store MediaReader, msg message.Message) {
	writer, ok := store.(mediaWriter)
	if !ok {
		return
	}

	origin := originOf(msg)

	content := msg.GetContent()
	for i, block := range content {
		light, err := persistMediaBlock(ctx, writer, block, origin)
		if err != nil {
			light = &message.TextBlock{Text: fmt.Sprintf("[Media omitted: %v]", err)}

			if tool, ok := msg.(*message.Tool); ok {
				tool.IsError = true
			}
		}

		content[i] = light
	}
}

// dehydrateChunkMedia lightens the media of a transient streamed chunk. Raw
// audio fragments are stripped of their bytes instead of stored, so clients
// still receive the ID, MIME type, and transcript deltas while the complete
// aggregated audio block is persisted once when the turn finishes. Complete
// blocks such as images dehydrate into the media store as usual.
func dehydrateChunkMedia(ctx context.Context, store MediaReader, content message.Content, messageID string) {
	writer, ok := store.(mediaWriter)
	origin := mediaOrigin{MessageID: messageID}

	for i, block := range content {
		if audio, isAudio := block.(*message.AudioBlock); isAudio {
			audio.Data = nil

			continue
		}

		if !ok {
			continue
		}

		light, err := persistMediaBlock(ctx, writer, block, origin)
		if err != nil {
			light = &message.TextBlock{Text: fmt.Sprintf("[Media omitted: %v]", err)}
		}

		content[i] = light
	}
}

// tagGeneratedMedia marks the images in model output as generated so clients
// can announce them. Call it before the content is dehydrated, so the marker
// and the saved file name land in the same persisted descriptor.
func tagGeneratedMedia(content message.Content) {
	for _, block := range content {
		media.TagSource(block, api.MediaSourceGenerated)
	}
}

func mediaParts(block message.Block) ([]byte, map[string]any) {
	switch b := block.(type) {
	case *message.ImageBlock:
		return b.Data, b.Extras
	case *message.AudioBlock:
		return b.Data, b.Extras
	case *message.VideoBlock:
		return b.Data, b.Extras
	case *message.DocumentBlock:
		return b.Data, b.Extras
	default:
		return nil, nil
	}
}

func persistMediaBlock(
	ctx context.Context,
	store mediaWriter,
	block message.Block,
	origin mediaOrigin,
) (message.Block, error) {
	desc, mod, ok := media.DescriptorFromBlock(block)
	if !ok {
		return block, nil
	}

	data, extras := mediaParts(block)
	if len(data) == 0 {
		return block, nil
	}

	if kind, supported := media.ModalityForMIME(desc.MIMEType); !supported || kind != mod {
		return nil, fmt.Errorf("%w: %q for %s", media.ErrUnsupportedType, desc.MIMEType, block.Kind())
	}

	if err := media.CheckSize(mod, int64(len(data))); err != nil {
		return nil, err
	}

	if err := putMedia(ctx, store, data, mod, origin, &desc); err != nil {
		return nil, fmt.Errorf("store media: %w", err)
	}

	light, err := media.BlockFromDescriptor(desc)
	if err != nil {
		return nil, err
	}

	_, metadata := mediaParts(light)
	for key, value := range extras {
		if _, reserved := metadata[key]; !reserved {
			metadata[key] = value
		}
	}

	return light, nil
}

// putMedia stores data and fills in the descriptor's hash, size and, for
// agent-produced media, the name of the file it was saved as.
func putMedia(
	ctx context.Context,
	store mediaWriter,
	data []byte,
	mod media.Modality,
	origin mediaOrigin,
	desc *api.Media,
) error {
	namer, ok := store.(mediaNamer)
	if !ok || desc.Source == "" {
		sha, size, err := store.Put(ctx, data)
		if err != nil {
			return err
		}

		desc.SHA256 = sha
		desc.ByteSize = size

		return nil
	}

	entry, err := namer.PutNamed(ctx, data, media.PutHint{
		Kind:       fileKind(mod),
		MIMEType:   desc.MIMEType,
		At:         time.Now(),
		Source:     desc.Source,
		MessageID:  origin.MessageID,
		Tool:       origin.Tool,
		ToolCallID: origin.ToolCallID,
	})
	if err != nil {
		return err
	}

	desc.SHA256 = entry.SHA256
	desc.ByteSize = entry.ByteSize
	desc.DisplayName = entry.File

	return nil
}

// fileKind is the word that starts the name of a saved file of modality mod.
func fileKind(mod media.Modality) string {
	if mod == media.ModalityPDF {
		return "document"
	}

	return string(mod)
}

// hydrateMessagesForLLM builds a transient copy of msgs for an LLM invocation,
// hydrating lightweight media descriptors from store, degrading unsupported or
// missing blobs to text placeholders, annotating PDF page ranges, and promoting
// tool-result media to a trailing user message for providers whose adapters do
// not preserve media inside role: tool. The checkpointed State.Messages slice
// is never mutated.
func hydrateMessagesForLLM(store MediaReader, model models.Model, msgs []message.Message) []message.Message {
	if !messagesHaveMediaBlocks(msgs) {
		return msgs
	}

	blobs := make(map[string][]byte)
	read := func(digest string) []byte {
		if data, ok := blobs[digest]; ok {
			return data
		}

		if store == nil || digest == "" {
			return nil
		}

		data, err := store.Read(digest)
		if err != nil {
			return nil
		}
		blobs[digest] = data

		return data
	}

	now := time.Now()
	out := make([]message.Message, 0, len(msgs))

	var pendingToolMedia []message.Block

	flushToolMedia := func() {
		if len(pendingToolMedia) == 0 {
			return
		}
		blocks := make(message.Content, 0, len(pendingToolMedia)+1)
		blocks = append(blocks, &message.TextBlock{Text: "Attached media from tool output:"})
		blocks = append(blocks, pendingToolMedia...)
		out = append(out, message.NewUser(blocks...))
		pendingToolMedia = nil
	}

	for _, msg := range msgs {
		if msg == nil {
			continue
		}

		if msg.Role() != message.RoleTool {
			flushToolMedia()
		}

		cloned := message.CloneMessage(msg)

		content := cloned.GetContent()
		if len(content) == 0 {
			out = append(out, cloned)
			continue
		}

		nextContent := make(message.Content, 0, len(content))
		changed := false

		for _, blk := range content {
			desc, mod, isMedia := media.DescriptorFromBlock(blk)
			if !isMedia {
				nextContent = append(nextContent, blk)
				continue
			}
			changed = true

			if msg.Role() == message.RoleAssistant && replaysAssistantMediaByID(model.ProviderType) {
				nextContent = append(nextContent, assistantReplayBlock(blk, desc, mod, now))
				continue
			}

			if mod != "" && !model.SupportsInputModality(string(mod)) {
				nextContent = append(nextContent, unsupportedMediaBlock(blk, desc, mod))
				continue
			}

			if mod == media.ModalityVideo && requiresUploadedVideo(model.ProviderType) && desc.FileID == "" {
				nextContent = append(nextContent, &message.TextBlock{Text: media.OmittedPlaceholder(mod, desc)})
				continue
			}

			hydratedBlk, ok := hydrateSingleBlock(blk, desc, read)
			if !ok {
				nextContent = append(nextContent, unavailableMediaBlock(blk, desc, mod))
				continue
			}

			var pageNote *message.TextBlock
			if mod == media.ModalityPDF && desc.Pages != "" && !strings.Contains(content.Text(), "pages "+desc.Pages) {
				pageNote = &message.TextBlock{
					Text: fmt.Sprintf("[Document %s: examine pages %s]", cmp.Or(desc.DisplayName, "PDF"), desc.Pages),
				}
			}

			if msg.Role() == message.RoleTool &&
				!providerPreservesToolMedia(model, hydratedBlk, desc.MIMEType) {
				if pageNote != nil {
					pendingToolMedia = append(pendingToolMedia, pageNote)
				}
				pendingToolMedia = append(pendingToolMedia, hydratedBlk)

				continue
			}

			if pageNote != nil {
				nextContent = append(nextContent, pageNote)
			}
			nextContent = append(nextContent, hydratedBlk)
		}

		if changed {
			if len(nextContent) == 0 {
				nextContent = append(nextContent, &message.TextBlock{Text: "[Media attached]"})
			}
			setMessageContent(cloned, nextContent)
		}
		out = append(out, cloned)
	}
	flushToolMedia()

	return out
}

func messagesHaveMediaBlocks(msgs []message.Message) bool {
	for _, msg := range msgs {
		if msg == nil {
			continue
		}

		for _, blk := range msg.GetContent() {
			if _, _, ok := media.DescriptorFromBlock(blk); ok {
				return true
			}
		}
	}

	return false
}

func hydrateSingleBlock(blk message.Block, desc api.Media, read func(string) []byte) (message.Block, bool) {
	switch b := blk.(type) {
	case *message.ImageBlock:
		if len(b.Data) > 0 || b.URL != "" || b.FileID != "" {
			return b, true
		}

		data := read(desc.SHA256)
		if len(data) == 0 {
			return nil, false
		}

		cp := *b
		cp.Data = data

		return &cp, true

	case *message.DocumentBlock:
		if len(b.Data) > 0 || b.URL != "" || b.FileID != "" {
			return b, true
		}

		data := read(desc.SHA256)
		if len(data) == 0 {
			return nil, false
		}

		cp := *b
		cp.Data = data

		return &cp, true

	case *message.AudioBlock:
		if len(b.Data) > 0 || b.URL != "" || b.FileID != "" {
			return b, true
		}

		data := read(desc.SHA256)
		if len(data) == 0 {
			return nil, false
		}

		cp := *b
		cp.Data = data

		return &cp, true

	case *message.VideoBlock:
		if len(b.Data) > 0 || b.URL != "" || b.FileID != "" {
			return b, true
		}

		data := read(desc.SHA256)
		if len(data) == 0 {
			return nil, false
		}

		cp := *b
		cp.Data = data

		return &cp, true

	default:
		return blk, true
	}
}

func isOpenAIFamily(provider string) bool {
	return provider == "openai" || provider == "codex"
}

// replaysAssistantMediaByID reports providers that cannot accept model-generated
// media bytes in assistant history and only reference audio by provider ID.
func replaysAssistantMediaByID(provider string) bool {
	return isOpenAIFamily(provider)
}

// requiresUploadedVideo reports providers that reject inline video bytes and
// only accept a previously uploaded file ID.
func requiresUploadedVideo(provider string) bool {
	return isOpenAIFamily(provider)
}

// assistantReplayBlock rewrites model-generated media in assistant history so
// providers that cannot replay it never fail the request: audio with a live
// provider ID is kept for ID-based replay, everything else degrades to text.
func assistantReplayBlock(blk message.Block, desc api.Media, mod media.Modality, now time.Time) message.Block {
	audio, isAudio := blk.(*message.AudioBlock)
	if !isAudio {
		return &message.TextBlock{Text: media.AssistantOutputPlaceholder(mod, desc)}
	}

	if audio.ID != "" && !media.AudioExpired(audio, now) {
		return audio
	}

	if audio.Transcript != "" {
		return &message.TextBlock{Text: audio.Transcript}
	}

	return &message.TextBlock{Text: media.AssistantOutputPlaceholder(mod, desc)}
}

// unsupportedMediaBlock degrades media the current model cannot accept to text,
// keeping the spoken words of audio when a transcript is known.
func unsupportedMediaBlock(blk message.Block, desc api.Media, mod media.Modality) message.Block {
	if audio, ok := blk.(*message.AudioBlock); ok && strings.TrimSpace(audio.Transcript) != "" {
		return &message.TextBlock{Text: media.TranscriptPlaceholder(audio.Transcript)}
	}

	return &message.TextBlock{Text: media.OmittedPlaceholder(mod, desc)}
}

// unavailableMediaBlock degrades media whose stored bytes are missing to text,
// keeping the spoken words of audio when a transcript is known.
func unavailableMediaBlock(blk message.Block, desc api.Media, mod media.Modality) message.Block {
	if audio, ok := blk.(*message.AudioBlock); ok && strings.TrimSpace(audio.Transcript) != "" {
		return &message.TextBlock{Text: media.TranscriptPlaceholder(audio.Transcript)}
	}

	return &message.TextBlock{Text: media.UnavailablePlaceholder(mod, desc)}
}

func providerPreservesToolMedia(model models.Model, block message.Block, mime string) bool {
	switch model.ProviderType {
	case "", "genai", "google-genai", "gemini":
		return true
	case "antigravity":
		return !strings.HasPrefix(strings.ToLower(model.ID.Name()), "claude-")
	case "anthropic":
		switch block.(type) {
		case *message.ImageBlock:
			return true
		case *message.DocumentBlock:
			return mime == "application/pdf"
		}

		return false
	case "codex":
		switch block.(type) {
		case *message.ImageBlock, *message.DocumentBlock:
			return true
		}

		return false
	case "ollama":
		_, isImage := block.(*message.ImageBlock)

		return isImage
	default:
		return false
	}
}

func setMessageContent(msg message.Message, content message.Content) {
	switch m := msg.(type) {
	case *message.User:
		m.Content = content
	case *message.Assistant:
		m.Content = content
	case *message.Tool:
		m.Content = content
	case *message.System:
		m.Content = content
	}
}
