package format

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
)

// GeneratedImage describes an image the agent produced, such as model output
// or an MCP tool result, for clients that announce it to the user.
type GeneratedImage struct {
	// Name is the file name when known; empty falls back to "image".
	Name     string
	MIMEType string
	// Size is the image size in bytes; zero omits it.
	Size int64
	// Saved reports that the image is on disk at Path.
	Saved bool
	// Path is where the image was saved; empty omits it.
	Path string
}

// GeneratedImageOf reports whether block is an image the agent produced and,
// if so, describes it. Images the daemon did not tag, such as files opened by
// the view tool or user uploads, and interim thought images are not announced.
func GeneratedImageOf(block api.Block) (GeneratedImage, bool) {
	media := block.Media
	if block.Type != api.BlockImage || media == nil || media.Source == "" || media.Thought {
		return GeneratedImage{}, false
	}

	return GeneratedImage{
		Name:     media.DisplayName,
		MIMEType: media.MIMEType,
		Size:     media.ByteSize,
		Saved:    media.Path != "",
		Path:     media.Path,
	}, true
}

// Header returns the summary line, for example "Image generated (664 KB, JPEG)".
func (g GeneratedImage) Header() string {
	var meta []string

	if g.Size > 0 {
		meta = append(meta, Bytes(g.Size))
	}

	if label := mimeShortLabel(g.MIMEType); label != "" {
		meta = append(meta, label)
	}

	if len(meta) == 0 {
		return "Image generated"
	}

	return fmt.Sprintf("Image generated (%s)", strings.Join(meta, ", "))
}

// SavedLine returns the destination line when the image is on disk, for
// example "Saved to ~/media/image.jpg", or "" otherwise.
func (g GeneratedImage) SavedLine() string {
	if !g.Saved {
		return ""
	}

	if g.Path == "" {
		return "Saved"
	}

	return "Saved to " + g.Path
}

// String renders the one-line announcement, for example
// "Image generated (412 KB, PNG) · Saved to /tmp/logo.png".
func (g GeneratedImage) String() string {
	header := g.Header()
	saved := g.SavedLine()

	if saved == "" {
		return header
	}

	return header + " · " + saved
}

func mimeShortLabel(mimeType string) string {
	base, _, _ := strings.Cut(strings.TrimSpace(mimeType), ";")
	if base == "" {
		return ""
	}

	_, sub, ok := strings.Cut(base, "/")
	if !ok || sub == "" {
		return strings.ToUpper(base)
	}

	return strings.ToUpper(sub)
}
