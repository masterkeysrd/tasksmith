package harness_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/media"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
)

func TestAttachmentResolverMediaAndUnsupportedOmission(t *testing.T) {
	ctx := context.Background()
	cfg, _, workDir := setupTestResolver(t)

	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4}
	pdfBytes := []byte("%PDF-1.7\n")

	wavBytes := []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00")
	for name, data := range map[string][]byte{
		"screenshot.png": pngBytes,
		"spec.pdf":       pdfBytes,
		"clip.wav":       wavBytes,
	} {
		if err := os.WriteFile(filepath.Join(workDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mediaStore, err := media.NewStore(filepath.Join(t.TempDir(), "media"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MediaStore = mediaStore
	cfg.SupportsModality = func(mod media.Modality) (string, bool) {
		return "google/gemini-2.5", mod == media.ModalityImage || mod == media.ModalityPDF
	}

	resolver := attachmentResolver(t, cfg)
	msg := message.NewUserText("check @screenshot.png @spec.pdf @clip.wav")
	harness.SetAttachments(msg, []api.Attachment{
		{Kind: api.AttachmentFile, Ref: "@screenshot.png", Target: "screenshot.png"},
		{Kind: api.AttachmentFile, Ref: "@spec.pdf", Target: "spec.pdf"},
		{Kind: api.AttachmentFile, Ref: "@clip.wav", Target: "clip.wav"},
	})

	_, reminder, _ := resolver.ResolveUserMessage(ctx, msg, harness.State{})
	if reminder == nil {
		t.Fatal("expected <system_reminders> reminder message")
	}

	remText := reminder.Content.Text()
	if !strings.Contains(remText, "<context_media") || strings.Contains(remText, "<context_file") {
		t.Fatalf("unexpected reminder content:\n%s", remText)
	}

	if !strings.Contains(remText, `status="omitted"`) || !strings.Contains(remText, "does not support audio input") {
		t.Fatalf("expected audio omission notice in reminder:\n%s", remText)
	}

	// User message should carry image + pdf descriptors, and NO audio block.
	if len(msg.Content) != 3 {
		t.Fatalf("len(msg.Content) = %d, want 3 (text + image + pdf)", len(msg.Content))
	}

	if _, ok := msg.Content[1].(*message.ImageBlock); !ok {
		t.Fatalf("msg.Content[1] = %T, want *message.ImageBlock", msg.Content[1])
	}

	if _, ok := msg.Content[2].(*message.DocumentBlock); !ok {
		t.Fatalf("msg.Content[2] = %T, want *message.DocumentBlock", msg.Content[2])
	}

	st := harness.State{Messages: message.MessageList{msg}}

	mods := st.ActiveModalities()
	if len(mods) != 2 || mods[0] != media.ModalityImage || mods[1] != media.ModalityPDF {
		t.Fatalf("ActiveModalities = %v, want [image pdf]", mods)
	}

	// Compaction replaces Messages with text summary, clearing active modalities.
	st.Messages = message.MessageList{
		summaryFor(t, []string{"check"}, nil, "summary", "manual", ""),
	}

	st = st.ApplyCompaction(harness.StaticContext{}, models.Limits{})
	if got := st.ActiveModalities(); len(got) != 0 {
		t.Fatalf("ActiveModalities after compaction = %v, want empty", got)
	}
}

func modelMessages(
	t *testing.T,
	store harness.MediaReader,
	model models.Model,
	msgs []message.Message,
) []message.Message {
	t.Helper()
	_, reg, perms := newTestToolsRegistry(t)
	var got []message.Message
	provider := &fakeProvider{handler: func(_ context.Context, req *llm.Request) ([]string, string, error) {
		got = req.Messages
		return []string{"answer"}, "reply", nil
	}}
	node := harness.NewAgentNode(harness.AgentNodeConfig{Permissions: perms, Logger: log.Default()})
	node.Configure(harness.NodeOptions{Model: newTestModel(t, provider), Tools: reg, ModelInfo: model, Media: store})

	_, err := node.Execute(t.Context(), harness.State{Mode: perms.Mode(), Messages: msgs})
	if err != nil {
		t.Fatal(err)
	}

	return got
}

type mediaTools struct {
	tools.Container
	content message.Content
}

func (m mediaTools) Execute(_ context.Context, call *message.ToolCall) (*message.Tool, error) {
	return &message.Tool{
		ID:         "tool-result",
		Name:       call.Name,
		ToolCallID: call.ID,
		Content:    message.CloneContent(m.content),
	}, nil
}

func TestMediaIngressRoundTrip(t *testing.T) {
	store, err := media.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	png := []byte("\x89PNG\r\n\x1a\n")
	wav := []byte("RIFF\x00\x00\x00\x00WAVE")
	pdf := []byte("%PDF-1.7\n%%EOF")
	image := &message.ImageBlock{
		MIMEType: "image/png",
		Data:     png,
		Extras: map[string]any{
			media.ExtraSHA256:   strings.Repeat("a", 64),
			media.ExtraByteSize: 1,
			"filename":          "capture.png",
		},
	}
	audio := &message.AudioBlock{MIMEType: "audio/wave", Data: wav}
	document := &message.DocumentBlock{
		MIMEType: "application/pdf",
		Data:     pdf,
		Extras: map[string]any{
			media.ExtraDisplayName: "notes.pdf",
			media.ExtraPages:       "1-2",
		},
	}
	provider := &fakeProvider{
		stepHandler: func(_ context.Context, _ *llm.Request, turn int) ([]message.AssistantChunk, error) {
			content := message.Content{image, audio}
			if turn == 1 {
				content = message.Content{
					&message.ToolCall{
						ID:   "capture",
						Name: "view",
						Args: map[string]any{"path": "capture.png"},
					},
				}
			}

			return []message.AssistantChunk{{Content: content, Done: true}}, nil
		},
	}
	_, reg, perms := newTestToolsRegistry(t)
	queue := &fakeQueue{}
	queue.items = append(queue.items, fakeQueueItem{msg: message.NewUser(audio)})

	h, err := harness.New(harness.Config{
		ID:          t.Name(),
		DB:          openTestSQLite(t),
		Permissions: perms,
		Queue:       queue,
		Bash:        &fakeBashRunner{},
		Spiller:     newTestSpiller(t),
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatal(err)
	}

	model := models.Model{
		ProviderType: "genai",
		Modalities:   models.Modalities{Input: []string{"text", "image", "audio", "pdf"}},
	}
	if err := h.Configure(harness.NodeOptions{
		Model:     newTestModel(t, provider),
		Tools:     mediaTools{Container: reg, content: message.Content{image, audio, document}},
		Media:     store,
		ModelInfo: model,
	}); err != nil {
		t.Fatal(err)
	}

	var emitted message.MessageList

	for event, err := range h.Stream(t.Context(), harness.Input{Message: message.NewUser(image)}) {
		if err != nil {
			t.Fatal(err)
		}

		switch ev := event.(type) {
		case message.Message:
			emitted = append(emitted, ev)
		case *message.AssistantChunk:
			assertNoInlineData(t, ev.Content)
		}
	}

	state, err := h.LoadState(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	for _, msgs := range []message.MessageList{emitted, state.Messages} {
		if len(msgs) != 5 {
			t.Fatalf("expected five messages, got %d: %+v", len(msgs), msgs)
		}

		for _, msg := range msgs {
			assertNoInlineData(t, msg.GetContent())
		}

		tool := msgs[3].(*message.Tool)
		if tool.IsError || len(tool.Content) != 3 {
			t.Fatalf("unexpected media result: %+v", tool)
		}

		for i, data := range [][]byte{png, wav, pdf} {
			desc, _, ok := media.DescriptorFromBlock(tool.Content[i])

			stored, err := store.Read(desc.SHA256)
			if !ok ||
				err != nil ||
				desc.ByteSize != int64(len(data)) ||
				!bytes.Equal(stored, data) {
				t.Fatalf("invalid descriptor %d: %+v, read: %v", i, desc, err)
			}
		}

		if tool.Content[0].(*message.ImageBlock).Extras["filename"] != "capture.png" {
			t.Error("image filename not preserved")
		}

		doc, _, _ := media.DescriptorFromBlock(tool.Content[2])
		if doc.DisplayName != "notes.pdf" || doc.Pages != "1-2" {
			t.Errorf("document metadata lost: %+v", doc)
		}
	}

	got := modelMessages(t, store, model, state.Messages)
	for _, index := range []int{3, 4} {
		content := got[index].GetContent()
		if !bytes.Equal(content[0].(*message.ImageBlock).Data, png) ||
			!bytes.Equal(content[1].(*message.AudioBlock).Data, wav) {
			t.Fatalf("missing hydrated media in %s", got[index].Role())
		}
	}

	if !bytes.Equal(got[3].GetContent()[3].(*message.DocumentBlock).Data, pdf) ||
		!bytes.Equal(got[0].GetContent()[0].(*message.ImageBlock).Data, png) ||
		!bytes.Equal(got[1].GetContent()[0].(*message.AudioBlock).Data, wav) {
		t.Fatal("document or user media did not round trip")
	}
}

func TestGeneratedImageIsTaggedAndSaved(t *testing.T) {
	store, err := media.NewStore(filepath.Join(t.TempDir(), "media"))
	if err != nil {
		t.Fatal(err)
	}

	png := []byte("\x89PNG\r\n\x1a\ngenerated")
	uploaded := []byte("\x89PNG\r\n\x1a\nuploaded")
	provider := &fakeProvider{
		stepHandler: func(_ context.Context, _ *llm.Request, _ int) ([]message.AssistantChunk, error) {
			image := &message.ImageBlock{MIMEType: "image/png", Data: png}

			return []message.AssistantChunk{{Content: message.Content{image}, Done: true}}, nil
		},
	}
	_, reg, perms := newTestToolsRegistry(t)

	h, err := harness.New(harness.Config{
		ID:          t.Name(),
		DB:          openTestSQLite(t),
		Permissions: perms,
		Queue:       &fakeQueue{},
		Bash:        &fakeBashRunner{},
		Spiller:     newTestSpiller(t),
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatal(err)
	}

	err = h.Configure(harness.NodeOptions{
		Model:     newTestModel(t, provider),
		Tools:     reg,
		Media:     store,
		ModelInfo: models.Model{ProviderType: "genai", Modalities: models.Modalities{Input: []string{"text", "image"}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	var (
		chunkImages   []message.Block
		emittedImages []message.Block
		userImages    []message.Block
	)

	userMsg := message.NewUser(&message.ImageBlock{MIMEType: "image/png", Data: uploaded})

	for event, err := range h.Stream(t.Context(), harness.Input{Message: userMsg}) {
		if err != nil {
			t.Fatal(err)
		}

		switch ev := event.(type) {
		case *message.AssistantChunk:
			chunkImages = append(chunkImages, imageBlocks(ev.Content)...)
		case *message.Assistant:
			emittedImages = append(emittedImages, imageBlocks(ev.Content)...)
		case *message.User:
			userImages = append(userImages, imageBlocks(ev.Content)...)
		}
	}

	if len(chunkImages) == 0 || len(emittedImages) == 0 || len(userImages) == 0 {
		t.Fatalf("images: chunks=%d assistant=%d user=%d", len(chunkImages), len(emittedImages), len(userImages))
	}

	savedName := regexp.MustCompile(`^image-\d{8}-\d{6}-[0-9a-f]{8}\.png$`)

	for name, blocks := range map[string][]message.Block{"chunk": chunkImages, "assistant message": emittedImages} {
		for _, block := range blocks {
			desc, _, _ := media.DescriptorFromBlock(block)
			if desc.Source != api.MediaSourceGenerated {
				t.Errorf("%s source = %q, want %q", name, desc.Source, api.MediaSourceGenerated)
			}

			if !savedName.MatchString(desc.DisplayName) {
				t.Errorf("%s display name = %q, want image-<date>-<time>-<hash>.png", name, desc.DisplayName)
			}

			entry, ok := store.Lookup(desc.SHA256)
			if !ok || entry.File != desc.DisplayName || entry.Source != api.MediaSourceGenerated {
				t.Errorf("%s index entry = %+v (found %v), want file %q", name, entry, ok, desc.DisplayName)
			}

			if saved, err := os.ReadFile(filepath.Join(store.Dir(), desc.DisplayName)); err != nil ||
				!bytes.Equal(saved, png) {
				t.Errorf("%s file does not hold the generated image: %v", name, err)
			}
		}
	}

	generated, err := store.List(media.ListOptions{Source: api.MediaSourceGenerated})
	if err != nil || len(generated.Entries) != 1 {
		t.Errorf("generated entries = %+v, err %v; the chunk and final message must share one file", generated, err)
	}

	for _, block := range userImages {
		desc, _, _ := media.DescriptorFromBlock(block)
		if desc.Source != "" || desc.Path != "" {
			t.Errorf("user upload was announced: source=%q path=%q", desc.Source, desc.Path)
		}

		if entry, ok := store.Lookup(desc.SHA256); !ok || entry.File != desc.SHA256 {
			t.Errorf("user upload entry = %+v (found %v), want the bare hash name", entry, ok)
		}
	}
}

func imageBlocks(content message.Content) []message.Block {
	var images []message.Block

	for _, block := range content {
		if _, ok := block.(*message.ImageBlock); ok {
			images = append(images, block)
		}
	}

	return images
}

func assertNoInlineData(t *testing.T, content message.Content) {
	t.Helper()

	encoded, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}

	if bytes.Contains(encoded, []byte(`"data":`)) {
		t.Fatal("serialized message contains inline media")
	}
}

type failingMediaStore struct{ harness.MediaReader }

func (failingMediaStore) Put(context.Context, []byte) (string, int64, error) {
	return "", 0, errors.New("disk full")
}

func TestMediaIngressPassThroughAndErrors(t *testing.T) {
	descriptor, err := media.BlockFromDescriptor(api.Media{
		MIMEType: "image/png",
		SHA256:   strings.Repeat("b", 64),
		ByteSize: 3,
	})
	if err != nil {
		t.Fatal(err)
	}

	inline := &message.ImageBlock{MIMEType: "image/png", Data: []byte("png")}
	process := func(store harness.MediaReader, blocks ...message.Block) *message.Tool {
		q := &fakeQueue{}
		q.items = append(q.items, fakeQueueItem{msg: &message.Tool{Content: blocks}})
		node := harness.NewInboxNode(harness.InboxNodeConfig{Queue: q, Logger: log.Default()})
		node.Configure(harness.NodeOptions{Media: store})

		cmd, err := node.Execute(t.Context(), harness.State{})
		if err != nil {
			t.Fatal(err)
		}

		return cmd.Apply(harness.State{}).Messages[0].(*message.Tool)
	}

	if got := process(nil, inline); string(got.Content[0].(*message.ImageBlock).Data) != "png" {
		t.Fatal("nil store changed inline image")
	}

	got := process(failingMediaStore{}, descriptor,
		&message.AudioBlock{URL: "clip.wav"},
		&message.VideoBlock{FileID: "file-1"},
		inline,
		&message.ImageBlock{MIMEType: "image/png", Data: make([]byte, media.MaxImageBytes+1)},
		&message.DocumentBlock{MIMEType: "text/plain", Data: []byte("notes")},
		&message.ImageBlock{MIMEType: "audio/wav", Data: []byte("wav")},
	)

	desc, _, ok := media.DescriptorFromBlock(got.Content[0])
	if !ok ||
		desc.SHA256 != strings.Repeat("b", 64) ||
		got.Content[1].(*message.AudioBlock).URL != "clip.wav" ||
		got.Content[2].(*message.VideoBlock).FileID != "file-1" {
		t.Fatal("descriptor, URL or video unexpectedly changed")
	}

	unsupported := media.ErrUnsupportedType.Error()
	for i, want := range []string{"disk full", media.ErrTooLarge.Error(), unsupported, unsupported} {
		if !got.IsError || !strings.Contains(got.Content[i+3].(*message.TextBlock).Text, want) {
			t.Fatalf("expected error %q, got %q", want, got.Content.Text())
		}
	}
}

func TestHydrateMessagesForLLM(t *testing.T) {
	ctx := context.Background()

	store, err := media.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4}

	sha, sz, err := store.Put(ctx, pngBytes)
	if err != nil {
		t.Fatal(err)
	}

	blk, err := media.BlockFromDescriptor(api.Media{
		SHA256:      sha,
		MIMEType:    "image/png",
		ByteSize:    sz,
		DisplayName: "ui.png",
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("hydrates descriptor without mutating state message", func(t *testing.T) {
		m := models.Model{
			ID:           "anthropic/claude-sonnet",
			ProviderType: "anthropic",
			Modalities:   models.Modalities{Input: []string{"text", "image"}},
		}
		userMsg := message.NewUser(&message.TextBlock{Text: "check"}, blk)
		got := modelMessages(t, store, m, []message.Message{userMsg, userMsg})

		if ib := userMsg.Content[1].(*message.ImageBlock); len(ib.Data) != 0 {
			t.Fatalf("original state block mutated with %d raw bytes", len(ib.Data))
		}

		gotImg := got[0].GetContent()[1].(*message.ImageBlock)
		if &gotImg.Data[0] != &got[1].GetContent()[1].(*message.ImageBlock).Data[0] {
			t.Fatal("duplicate digest allocated twice")
		}

		if string(gotImg.Data) != string(pngBytes) {
			t.Fatalf("hydrated bytes = %x, want %x", gotImg.Data, pngBytes)
		}
	})

	t.Run("preserves tool media for providers with native support", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			provider string
			modelID  models.ID
		}{
			{name: "antigravity gemini", provider: "antigravity", modelID: "antigravity/gemini-2.5-pro"},
			{name: "ollama", provider: "ollama", modelID: "ollama/llava"},
			{name: "codex", provider: "codex", modelID: "codex/gpt-5-codex"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				m := models.Model{
					ID:           tc.modelID,
					ProviderType: tc.provider,
					Modalities:   models.Modalities{Input: []string{"text", "image"}},
				}
				asst := &message.Assistant{Content: message.Content{&message.ToolCall{ID: "call-1", Name: "view"}}}
				toolRes := &message.Tool{
					ToolCallID: "call-1",
					Name:       "view",
					Content:    message.Content{&message.TextBlock{Text: "Viewed ui.png (image/png, 12 B)"}, blk},
				}

				got := modelMessages(t, store, m, []message.Message{message.NewUserText("view it"), asst, toolRes})
				if len(got) != 3 {
					t.Fatalf("len(Messages) = %d, want 3 (media kept inside tool message)", len(got))
				}

				gotImg, ok := got[2].GetContent()[1].(*message.ImageBlock)
				if !ok || string(gotImg.Data) != string(pngBytes) {
					t.Fatalf("expected hydrated *message.ImageBlock inside tool message, got %#v", got[2].GetContent())
				}
			})
		}
	})

	t.Run("promotes tool media for providers without native support", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			provider string
			modelID  models.ID
		}{
			{name: "openai", provider: "openai", modelID: "openai/gpt-4o"},
			{name: "antigravity claude", provider: "antigravity", modelID: "antigravity/claude-sonnet-5-5"},
			{name: "claudecode", provider: "claudecode", modelID: "claudecode/claude-sonnet-5-5"},
			{name: "github-copilot", provider: "github-copilot", modelID: "github-copilot/gpt-5"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				m := models.Model{
					ID:           tc.modelID,
					ProviderType: tc.provider,
					Modalities:   models.Modalities{Input: []string{"text", "image"}},
				}
				asst := &message.Assistant{Content: message.Content{&message.ToolCall{ID: "call-1", Name: "view"}}}
				toolRes := &message.Tool{
					ToolCallID: "call-1",
					Name:       "view",
					Content:    message.Content{&message.TextBlock{Text: "Viewed ui.png (image/png, 12 B)"}, blk},
				}

				got := modelMessages(t, store, m, []message.Message{message.NewUserText("view it"), asst, toolRes})
				if len(got) != 4 {
					t.Fatalf("len(Messages) = %d, want 4 (with promoted user media message)", len(got))
				}

				for _, b := range got[2].GetContent() {
					if _, isImg := b.(*message.ImageBlock); isImg {
						t.Fatalf("provider %q kept *message.ImageBlock inside tool message", tc.provider)
					}
				}

				promoted, ok := got[3].(*message.User)
				if !ok {
					t.Fatalf("expected trailing *message.User, got %T", got[3])
				}

				gotImg := promoted.Content[1].(*message.ImageBlock)
				if string(gotImg.Data) != string(pngBytes) {
					t.Fatalf("promoted bytes = %x, want %x", gotImg.Data, pngBytes)
				}
			})
		}
	})

	t.Run("degrades unsupported historical media to text placeholder", func(t *testing.T) {
		m := models.Model{
			ID:           "anthropic/text-only",
			ProviderType: "anthropic",
			Modalities:   models.Modalities{Input: []string{"text"}},
		}
		userMsg := message.NewUser(&message.TextBlock{Text: "earlier image"}, blk)
		got := modelMessages(t, store, m, []message.Message{userMsg})

		tb := got[0].GetContent()[1].(*message.TextBlock)
		if !strings.Contains(tb.Text, "[image ui.png omitted: unsupported by current model]") {
			t.Fatalf("degraded placeholder = %q", tb.Text)
		}
	})

	t.Run("missing media on disk degrades to unavailable placeholder", func(t *testing.T) {
		m := models.Model{
			ID:           "anthropic/claude-sonnet",
			ProviderType: "anthropic",
			Modalities:   models.Modalities{Input: []string{"text", "image"}},
		}

		missingBlk, err := media.BlockFromDescriptor(api.Media{
			SHA256:      strings.Repeat("b", 64),
			MIMEType:    "image/png",
			ByteSize:    64,
			DisplayName: "missing.png",
		})
		if err != nil {
			t.Fatal(err)
		}
		userMsg := message.NewUser(&message.TextBlock{Text: "check"}, missingBlk)
		got := modelMessages(t, store, m, []message.Message{userMsg})

		tb := got[0].GetContent()[1].(*message.TextBlock)
		if !strings.Contains(tb.Text, "[image missing.png omitted: media unavailable on disk]") {
			t.Fatalf("unavailable placeholder = %q", tb.Text)
		}
	})

	t.Run("hydrates PDF with pages annotation", func(t *testing.T) {
		pdfBytes := []byte("%PDF-1.7\n")

		pdfSHA, pdfSz, err := store.Put(ctx, pdfBytes)
		if err != nil {
			t.Fatal(err)
		}

		pdfBlk, err := media.BlockFromDescriptor(api.Media{
			SHA256:      pdfSHA,
			MIMEType:    "application/pdf",
			ByteSize:    pdfSz,
			DisplayName: "spec.pdf",
			Pages:       "1-5",
		})
		if err != nil {
			t.Fatal(err)
		}
		m := models.Model{
			ID:           "anthropic/claude-sonnet",
			ProviderType: "anthropic",
			Modalities:   models.Modalities{Input: []string{"text", "pdf"}},
		}
		userMsg := message.NewUser(&message.TextBlock{Text: "summarize"}, pdfBlk)
		got := modelMessages(t, store, m, []message.Message{userMsg})

		gotContent := got[0].GetContent()
		if len(gotContent) != 3 {
			t.Fatalf("len(Content) = %d, want 3 (text + page note + document)", len(gotContent))
		}

		note := gotContent[1].(*message.TextBlock).Text
		if !strings.Contains(note, "[Document spec.pdf: examine pages 1-5]") {
			t.Fatalf("expected page range annotation, got %q", note)
		}

		doc := gotContent[2].(*message.DocumentBlock)
		if string(doc.Data) != string(pdfBytes) {
			t.Fatalf("hydrated PDF bytes = %q, want %q", doc.Data, pdfBytes)
		}
	})
}

func TestHydrateAssistantAndVideoReplayPolicy(t *testing.T) {
	store, err := media.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	openai := models.Model{
		ID:           "openai/gpt",
		ProviderType: "openai",
		Modalities:   models.Modalities{Input: []string{"text", "image", "audio", "video"}},
	}
	future := time.Now().Add(time.Hour).Unix()
	past := time.Now().Add(-time.Hour).Unix()

	assistantContent := func(blocks ...message.Block) []message.Message {
		return []message.Message{message.NewUserText("hi"), &message.Assistant{Content: blocks}}
	}

	t.Run("keeps live audio id and degrades expired audio to transcript", func(t *testing.T) {
		live := &message.AudioBlock{
			ID:         "audio_live",
			MIMEType:   "audio/pcm;rate=24000",
			Transcript: "live words",
			Extras:     map[string]any{media.ExtraAudioExpiresAt: future},
		}
		expired := &message.AudioBlock{
			ID:         "audio_old",
			MIMEType:   "audio/pcm;rate=24000",
			Transcript: "old words",
			Extras:     map[string]any{media.ExtraAudioExpiresAt: past},
		}
		silent := &message.AudioBlock{MIMEType: "audio/pcm;rate=24000"}

		got := modelMessages(t, store, openai, assistantContent(live, expired, silent))
		content := got[1].GetContent()

		kept, ok := content[0].(*message.AudioBlock)
		if !ok || kept.ID != "audio_live" {
			t.Fatalf("live audio block = %#v, want kept AudioBlock", content[0])
		}

		if tb, ok := content[1].(*message.TextBlock); !ok || tb.Text != "old words" {
			t.Fatalf("expired audio block = %#v, want transcript text", content[1])
		}

		if tb, ok := content[2].(*message.TextBlock); !ok || !strings.Contains(tb.Text, "audio output omitted") {
			t.Fatalf("silent audio block = %#v, want omitted placeholder", content[2])
		}
	})

	t.Run("degrades assistant generated images and video for openai", func(t *testing.T) {
		image := &message.ImageBlock{MIMEType: "image/png", Data: []byte("\x89PNG\r\n\x1a\n")}
		video := &message.VideoBlock{MIMEType: "video/mp4", Data: []byte("video")}

		got := modelMessages(t, store, openai, assistantContent(image, video))
		for i, blk := range got[1].GetContent() {
			if _, ok := blk.(*message.TextBlock); !ok {
				t.Fatalf("assistant block %d = %T, want TextBlock placeholder", i, blk)
			}
		}
	})

	t.Run("openai video requires an uploaded file id", func(t *testing.T) {
		inline := &message.VideoBlock{MIMEType: "video/mp4", Data: []byte("video")}
		uploaded := &message.VideoBlock{MIMEType: "video/mp4", FileID: "file-1"}

		got := modelMessages(t, store, openai, []message.Message{message.NewUser(inline, uploaded)})
		content := got[0].GetContent()

		if _, ok := content[0].(*message.TextBlock); !ok {
			t.Fatalf("inline video = %T, want TextBlock placeholder", content[0])
		}

		if v, ok := content[1].(*message.VideoBlock); !ok || v.FileID != "file-1" {
			t.Fatalf("uploaded video = %#v, want kept VideoBlock", content[1])
		}
	})

	t.Run("unsupported audio falls back to transcript", func(t *testing.T) {
		textOnly := models.Model{
			ID:           "anthropic/text-only",
			ProviderType: "anthropic",
			Modalities:   models.Modalities{Input: []string{"text"}},
		}
		audio := &message.AudioBlock{ID: "a1", MIMEType: "audio/pcm;rate=24000", Transcript: "spoken"}

		got := modelMessages(t, store, textOnly, assistantContent(audio))

		tb, ok := got[1].GetContent()[0].(*message.TextBlock)
		if !ok || tb.Text != "[Audio transcript]: spoken" {
			t.Fatalf("audio fallback = %#v", got[1].GetContent()[0])
		}
	})
}

func TestActiveModalitiesIgnoresAssistantMedia(t *testing.T) {
	image := &message.ImageBlock{MIMEType: "image/png", Extras: map[string]any{media.ExtraSHA256: "x"}}
	video := &message.VideoBlock{MIMEType: "video/mp4", Extras: map[string]any{media.ExtraSHA256: "y"}}
	st := harness.State{
		Messages: []message.Message{
			&message.Assistant{Content: message.Content{image}},
			message.NewUser(video),
		},
	}

	got := st.ActiveModalities()
	if len(got) != 1 || got[0] != media.ModalityVideo {
		t.Fatalf("ActiveModalities = %v, want [video]", got)
	}
}

func TestStreamedAudioChunksStripBytesAndPersistOnce(t *testing.T) {
	store, err := media.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	pcm := []byte("0123456789abcdef")
	provider := &fakeProvider{
		stepHandler: func(_ context.Context, _ *llm.Request, _ int) ([]message.AssistantChunk, error) {
			return []message.AssistantChunk{
				{
					Content: message.Content{
						&message.AudioBlock{
							ID:         "a1",
							MIMEType:   "audio/pcm;rate=24000",
							Data:       pcm[:8],
							Transcript: "he",
						},
					},
				},
				{
					Content: message.Content{
						&message.AudioBlock{ID: "a1", Data: pcm[8:], Transcript: "llo"},
					},
					Done: true,
				},
			}, nil
		},
	}

	_, reg, perms := newTestToolsRegistry(t)
	h := newStreamHarness(t, openTestSQLite(t), reg, perms, provider)

	err = h.Configure(harness.NodeOptions{
		Model:     newTestModel(t, provider),
		ModelInfo: models.Model{ID: "test/audio"},
		Limits:    models.Limits{Context: 128000, Output: 2048},
		Tools:     reg,
		Media:     store,
	})
	if err != nil {
		t.Fatal(err)
	}

	var transcripts []string

	var completed *message.Assistant

	for ev, err := range h.Stream(t.Context(), harness.Input{Message: message.NewUserText("speak")}) {
		if err != nil {
			t.Fatal(err)
		}

		switch val := ev.(type) {
		case *message.AssistantChunk:
			for _, blk := range val.Content {
				audio, ok := blk.(*message.AudioBlock)
				if !ok {
					continue
				}

				if len(audio.Data) != 0 {
					t.Fatalf("streamed audio chunk kept %d raw bytes", len(audio.Data))
				}

				if audio.ID != "a1" {
					t.Fatalf("streamed audio chunk id = %q, want a1", audio.ID)
				}

				transcripts = append(transcripts, audio.Transcript)
			}
		case harness.Completed:
			completed, _ = val.Message.(*message.Assistant)
		}
	}

	if strings.Join(transcripts, "") != "hello" {
		t.Fatalf("streamed transcript deltas = %v, want he+llo", transcripts)
	}

	if completed == nil || len(completed.Content) != 1 {
		t.Fatalf("completed message = %#v, want one aggregated audio block", completed)
	}

	desc, mod, ok := media.DescriptorFromBlock(completed.Content[0])
	if !ok || mod != media.ModalityAudio {
		t.Fatalf("completed block = %#v, want audio descriptor", completed.Content[0])
	}

	if desc.ID != "a1" || desc.Transcript != "hello" || desc.MIMEType != "audio/pcm;rate=24000" ||
		desc.ByteSize != int64(len(pcm)) {
		t.Fatalf("completed descriptor = %+v", desc)
	}

	stored, err := store.Read(desc.SHA256)
	if err != nil || !bytes.Equal(stored, pcm) {
		t.Fatalf("stored audio = %q (%v), want full aggregated pcm", stored, err)
	}
}
