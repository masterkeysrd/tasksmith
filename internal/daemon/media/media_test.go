package media

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/hash"
)

func TestDetectMagicAndSVGTextPath(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		data     []byte
		wantOK   bool
		wantMIME string
		wantMod  Modality
	}{
		{
			name:     "png",
			filename: "shot.png",
			data:     []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0},
			wantOK:   true,
			wantMIME: "image/png",
			wantMod:  ModalityImage,
		},
		{
			name:     "jpeg",
			filename: "photo.jpg",
			data:     []byte{0xff, 0xd8, 0xff, 0xe0, 0},
			wantOK:   true,
			wantMIME: "image/jpeg",
			wantMod:  ModalityImage,
		},
		{
			name:     "webp",
			filename: "pic.webp",
			data:     []byte("RIFF\x00\x00\x00\x00WEBP"),
			wantOK:   true,
			wantMIME: "image/webp",
			wantMod:  ModalityImage,
		},
		{
			name:     "gif",
			filename: "anim.gif",
			data:     []byte("GIF89a\x01\x00"),
			wantOK:   true,
			wantMIME: "image/gif",
			wantMod:  ModalityImage,
		},
		{
			name:     "pdf",
			filename: "spec.pdf",
			data:     []byte("%PDF-1.7\n"),
			wantOK:   true,
			wantMIME: "application/pdf",
			wantMod:  ModalityPDF,
		},
		{
			name:     "wav",
			filename: "clip.wav",
			data:     []byte("RIFF\x00\x00\x00\x00WAVEfmt "),
			wantOK:   true,
			wantMIME: "audio/wav",
			wantMod:  ModalityAudio,
		},
		{
			name:     "mp3 id3",
			filename: "clip.mp3",
			data:     []byte("ID3\x04\x00"),
			wantOK:   true,
			wantMIME: "audio/mpeg",
			wantMod:  ModalityAudio,
		},
		{
			name:     "m4a",
			filename: "clip.m4a",
			data:     []byte("\x00\x00\x00\x20ftypM4A "),
			wantOK:   true,
			wantMIME: "audio/mp4",
			wantMod:  ModalityAudio,
		},
		{
			name:     "mp4 video",
			filename: "clip.mp4",
			data:     []byte("\x00\x00\x00\x20ftypisom"),
			wantOK:   true,
			wantMIME: "video/mp4",
			wantMod:  ModalityVideo,
		},
		{
			name:     "ogg",
			filename: "clip.ogg",
			data:     []byte("OggS\x00\x02"),
			wantOK:   true,
			wantMIME: "audio/ogg",
			wantMod:  ModalityAudio,
		},
		{
			name:     "flac",
			filename: "clip.flac",
			data:     []byte("fLaC\x00\x00"),
			wantOK:   true,
			wantMIME: "audio/flac",
			wantMod:  ModalityAudio,
		},
		{
			name:     "svg stays text",
			filename: "icon.svg",
			data:     []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`),
			wantOK:   false,
		},
		{
			name:     "plain text",
			filename: "main.go",
			data:     []byte("package main\n"),
			wantOK:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			info, ok := Detect(tc.filename, tc.data)
			if ok != tc.wantOK {
				t.Fatalf("Detect(%q) ok = %v, want %v", tc.filename, ok, tc.wantOK)
			}

			if ok && (info.MIMEType != tc.wantMIME || info.Modality != tc.wantMod) {
				t.Fatalf("Detect(%q) = %+v, want (%s, %s)", tc.filename, info, tc.wantMIME, tc.wantMod)
			}
		})
	}
}

func TestParsePages(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"", ""},
		{" 1 - 10 ", "1-10"},
		{"3", "3"},
		{"2-2", "2"},
		{"1-3, 5, 8-10", "1-3,5,8-10"},
	}
	for _, tc := range valid {
		got, err := ParsePages(tc.in)
		if err != nil {
			t.Fatalf("ParsePages(%q) unexpected error: %v", tc.in, err)
		}

		if got != tc.want {
			t.Fatalf("ParsePages(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	for _, bad := range []string{"0", "-1", "10-5", "1-a", "1,,2", "1-"} {
		if _, err := ParsePages(bad); !errors.Is(err, ErrInvalidPages) {
			t.Fatalf("ParsePages(%q) error = %v, want ErrInvalidPages", bad, err)
		}
	}
}

func TestStorePutReadAndHardlinkFork(t *testing.T) {
	ctx := context.Background()
	srcDir := filepath.Join(t.TempDir(), "media")
	dstDir := filepath.Join(t.TempDir(), "media-fork")

	src, err := NewStore(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4}

	sha, sz, err := src.Put(ctx, payload)
	if err != nil {
		t.Fatal(err)
	}

	if !hash.IsValidSHA256(sha) || sz != int64(len(payload)) {
		t.Fatalf("Put = (%q, %d)", sha, sz)
	}

	// Put again should deduplicate cleanly.
	sha2, sz2, err := src.Put(ctx, payload)
	if err != nil || sha2 != sha || sz2 != sz {
		t.Fatalf("second Put = (%q, %d, %v)", sha2, sz2, err)
	}

	dst, err := NewStore(dstDir)
	if err != nil {
		t.Fatal(err)
	}

	if err := dst.LinkAllFrom(src.Dir()); err != nil {
		t.Fatal(err)
	}

	srcInfo, err := os.Stat(filepath.Join(srcDir, sha))
	if err != nil {
		t.Fatal(err)
	}

	dstInfo, err := os.Stat(filepath.Join(dstDir, sha))
	if err != nil {
		t.Fatal(err)
	}

	if !os.SameFile(srcInfo, dstInfo) {
		t.Fatalf("expected hardlinked file on fork, got different inodes")
	}

	got, err := dst.Read(sha)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("Read = (%x, %v)", got, err)
	}

	// Traversal sha must be rejected.
	if _, err := dst.Read("../escape"); err == nil {
		t.Fatal("expected traversal sha to be rejected")
	}
}

func TestDescriptorRoundTripThroughJSON(t *testing.T) {
	sha := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	desc := api.Media{
		SHA256:      sha,
		MIMEType:    "application/pdf",
		ByteSize:    4096,
		DisplayName: "spec.pdf",
		Pages:       "1-5",
	}

	blk, err := BlockFromDescriptor(desc)
	if err != nil {
		t.Fatal(err)
	}
	msg := message.NewUser(blk)

	raw, err := json.Marshal(message.MessageList{msg})
	if err != nil {
		t.Fatal(err)
	}

	var decoded message.MessageList
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}

	got, mod, ok := DescriptorFromBlock(decoded[0].GetContent()[0])
	if !ok || mod != ModalityPDF {
		t.Fatalf("DescriptorFromBlock = (%+v, %q, %v)", got, mod, ok)
	}

	if got != desc {
		t.Fatalf("got descriptor %+v, want %+v", got, desc)
	}
}

func TestBlobOperationsStayInStore(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("blob")
	digest := hash.SHA256Hex(data)

	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(outside, filepath.Join(s.Dir(), digest)); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported: %v", err)
		}

		t.Fatal(err)
	}

	if _, err := s.Read(digest); err == nil || s.Exists(digest) {
		t.Fatal("external symlink treated as a blob")
	}

	if _, _, err := s.Put(t.Context(), data); err != nil {
		t.Fatal(err)
	}

	if got, err := s.Read(digest); err != nil || string(got) != "blob" {
		t.Fatalf("read blob: %q, %v", got, err)
	}

	if got, err := os.ReadFile(outside); err != nil || string(got) != "keep" {
		t.Fatalf("external file changed: %q, %v", got, err)
	}
}

func TestStoreReadLRU(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.limit = 4
	read := func(text string) string {
		t.Helper()

		id, _, err := s.Put(t.Context(), []byte(text))
		if err != nil {
			t.Fatal(err)
		}

		data, err := s.Read(id)
		if err != nil || string(data) != text {
			t.Fatalf("read=%q, err=%v", data, err)
		}
		data[0] = 0

		return id
	}
	first := read("aa")
	second := read("bb")
	read("aa")
	read("cc")

	large := read("large")
	if s.size != 4 || s.entries[first] == nil || s.entries[second] != nil || s.entries[large] != nil {
		t.Fatalf("cache size=%d, entries=%v", s.size, s.entries)
	}
}

func TestDescriptorRoundTripPreservesProviderMetadata(t *testing.T) {
	sha := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	tests := []struct {
		name string
		desc api.Media
		mod  Modality
	}{
		{
			name: "audio with replay metadata",
			desc: api.Media{
				SHA256:     sha,
				MIMEType:   "audio/pcm;rate=24000",
				ByteSize:   2048,
				ID:         "audio_123",
				Transcript: "hello there",
				Thought:    true,
			},
			mod: ModalityAudio,
		},
		{
			name: "video with file id",
			desc: api.Media{
				SHA256:   sha,
				MIMEType: "video/mp4",
				ByteSize: 4096,
				FileID:   "file-abc",
				URL:      "https://example.test/clip.mp4",
			},
			mod: ModalityVideo,
		},
		{
			name: "remote image without content hash",
			desc: api.Media{
				MIMEType: "image/png",
				URL:      "https://example.test/a.png",
			},
			mod: ModalityImage,
		},
		{
			name: "generated image",
			desc: api.Media{
				SHA256:      sha,
				MIMEType:    "image/png",
				ByteSize:    1024,
				DisplayName: "image-20261219-183208-01234567.png",
				Source:      api.MediaSourceGenerated,
			},
			mod: ModalityImage,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			blk, err := BlockFromDescriptor(tc.desc)
			if err != nil {
				t.Fatal(err)
			}

			got, mod, ok := DescriptorFromBlock(blk)
			if !ok || mod != tc.mod {
				t.Fatalf("DescriptorFromBlock = (%+v, %q, %v), want modality %q", got, mod, ok, tc.mod)
			}

			if got != tc.desc {
				t.Fatalf("got descriptor %+v, want %+v", got, tc.desc)
			}
		})
	}
}

func TestTagSourceMarksOnlyImages(t *testing.T) {
	image := &message.ImageBlock{MIMEType: "image/png"}
	taggedImage := &message.ImageBlock{MIMEType: "image/png", Extras: map[string]any{"filename": "a.png"}}
	audio := &message.AudioBlock{MIMEType: "audio/wav"}
	document := &message.DocumentBlock{MIMEType: "application/pdf"}

	for _, block := range []message.Block{image, taggedImage, audio, document, &message.TextBlock{Text: "x"}} {
		TagSource(block, api.MediaSourceTool)
	}

	for _, img := range []*message.ImageBlock{image, taggedImage} {
		if got, _, _ := DescriptorFromBlock(img); got.Source != api.MediaSourceTool {
			t.Errorf("image source = %q, want %q", got.Source, api.MediaSourceTool)
		}
	}

	if taggedImage.Extras["filename"] != "a.png" {
		t.Error("TagSource dropped existing extras")
	}

	if audio.Extras != nil || document.Extras != nil {
		t.Errorf("non-image blocks were tagged: audio=%v document=%v", audio.Extras, document.Extras)
	}
}

func TestFileNameGrowsHashPrefixWhenAnotherFileUsesTheName(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	sha := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	other := "01234567ffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	at := time.Date(2026, 12, 19, 18, 32, 8, 0, time.UTC)

	s.files = map[string]string{}
	if got, want := s.fileName(sha, "image", "image/png", at), "image-20261219-183208-01234567.png"; got != want {
		t.Fatalf("fileName = %q, want %q", got, want)
	}

	s.files["image-20261219-183208-01234567.png"] = other
	if got, want := s.fileName(sha, "image", "image/png", at), "image-20261219-183208-0123456789ab.png"; got != want {
		t.Fatalf("fileName with a collision = %q, want %q", got, want)
	}

	if got := s.fileName(sha, "image", "image/png", at); got == s.fileName(other, "image", "image/png", at) {
		t.Fatalf("different content produced the same name %q", got)
	}
}

func TestVideoSizeCap(t *testing.T) {
	if err := CheckSize(ModalityVideo, MaxVideoBytes); err != nil {
		t.Fatalf("CheckSize at cap: %v", err)
	}

	if err := CheckSize(ModalityVideo, MaxVideoBytes+1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("CheckSize over cap = %v, want ErrTooLarge", err)
	}

	if MaxUploadBytes != MaxVideoBytes {
		t.Fatalf("MaxUploadBytes = %d, want %d", MaxUploadBytes, MaxVideoBytes)
	}
}
