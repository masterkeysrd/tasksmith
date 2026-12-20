package format_test

import (
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
)

func TestGeneratedImageOf(t *testing.T) {
	tests := []struct {
		name   string
		block  api.Block
		wantOK bool
	}{
		{
			name:   "model image",
			block:  api.Block{Type: api.BlockImage, Media: &api.Media{Source: api.MediaSourceGenerated}},
			wantOK: true,
		},
		{
			name:   "tool image",
			block:  api.Block{Type: api.BlockImage, Media: &api.Media{Source: api.MediaSourceTool}},
			wantOK: true,
		},
		{
			name:  "untagged image such as view output or an upload",
			block: api.Block{Type: api.BlockImage, Media: &api.Media{SHA256: "abc"}},
		},
		{
			name:  "thought image",
			block: api.Block{Type: api.BlockImage, Media: &api.Media{Source: api.MediaSourceGenerated, Thought: true}},
		},
		{
			name:  "tagged non-image",
			block: api.Block{Type: api.BlockAudio, Media: &api.Media{Source: api.MediaSourceTool}},
		},
		{
			name:  "image without descriptor",
			block: api.Block{Type: api.BlockImage},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := format.GeneratedImageOf(tc.block); ok != tc.wantOK {
				t.Errorf("GeneratedImageOf() ok = %v, want %v", ok, tc.wantOK)
			}
		})
	}
}

func TestGeneratedImageOfDescribesSavedImage(t *testing.T) {
	got, ok := format.GeneratedImageOf(api.Block{
		Type: api.BlockImage,
		Media: &api.Media{
			SHA256:      "3f9a",
			MIMEType:    "image/png",
			ByteSize:    2048,
			DisplayName: "logo.png",
			Source:      api.MediaSourceGenerated,
			Path:        "/media/3f9a",
		},
	})
	if !ok {
		t.Fatal("GeneratedImageOf() ok = false, want true")
	}

	want := "Image generated (2 KB, PNG) · Saved to /media/3f9a"
	if got.String() != want {
		t.Errorf("String() = %q, want %q", got.String(), want)
	}
}

func TestGeneratedImageString(t *testing.T) {
	tests := []struct {
		name  string
		image format.GeneratedImage
		want  string
	}{
		{
			name: "saved with path",
			image: format.GeneratedImage{
				Name:     "logo.png",
				MIMEType: "image/png",
				Size:     412 * 1024,
				Saved:    true,
				Path:     "~/media/3f9a",
			},
			want: "Image generated (412 KB, PNG) · Saved to ~/media/3f9a",
		},
		{
			name: "saved without path",
			image: format.GeneratedImage{
				Name:     "logo.png",
				MIMEType: "image/png",
				Saved:    true,
			},
			want: "Image generated (PNG) · Saved",
		},
		{
			name:  "unsaved",
			image: format.GeneratedImage{MIMEType: "image/jpeg; charset=binary", Size: 512},
			want:  "Image generated (512 B, JPEG)",
		},
		{
			name:  "bare",
			image: format.GeneratedImage{},
			want:  "Image generated",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.image.String(); got != tc.want {
				t.Errorf("String() = %q, want %q", got, tc.want)
			}
		})
	}
}
