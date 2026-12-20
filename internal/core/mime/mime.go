package mime

import (
	"bytes"
	"net/http"
	"path/filepath"
	"strings"
)

// Kind categorizes a detected media MIME type without coupling to AI model profiles.
type Kind string

const (
	KindImage Kind = "image"
	KindPDF   Kind = "pdf"
	KindAudio Kind = "audio"
	KindVideo Kind = "video"
)

// Detect inspects filename and header bytes (magic bytes + extension) to
// identify supported image, PDF, audio, and video MIME types. SVG files
// deliberately return false so callers keep them on the UTF-8 text path.
func Detect(filename string, data []byte) (string, Kind, bool) {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	if ext == ".svg" {
		return "", "", false
	}

	// http.DetectContentType handles PNG, JPEG, GIF, WebP (14+ bytes), PDF, WAVE,
	// ID3 MP3, and OGG. Check formats it lacks (12-byte WebP, FLAC, MP4/M4A/MOV,
	// Matroska/WebM, headerless MP3) and whitespace-prefixed PDFs first.
	switch {
	case hasPDFMagic(data):
		return "application/pdf", KindPDF, true
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp", KindImage, true
	case len(data) >= 4 && bytes.Equal(data[:4], []byte("fLaC")):
		return "audio/flac", KindAudio, true
	case ext == ".mp3" && len(data) >= 2 && data[0] == 0xff && (data[1]&0xe0) == 0xe0:
		return "audio/mpeg", KindAudio, true
	case len(data) >= 12 && bytes.Equal(data[4:8], []byte("ftyp")):
		if mimeType, ok := detectFtyp(ext, data[8:12]); ok {
			return mimeType, kindOrZero(mimeType), true
		}
	case hasEBMLMagic(data):
		if mimeType, ok := detectEBML(ext, data); ok {
			return mimeType, KindVideo, true
		}
	}

	sniffed := Canonical(http.DetectContentType(data))
	if sniffed == "application/ogg" && ext != ".ogv" && ext != ".ogx" {
		sniffed = "audio/ogg"
	}

	if kind, ok := KindFor(sniffed); ok {
		return sniffed, kind, true
	}

	return "", "", false
}

func kindOrZero(mimeType string) Kind {
	kind, _ := KindFor(mimeType)

	return kind
}

func hasPDFMagic(data []byte) bool {
	trimmed := bytes.TrimLeft(data[:min(len(data), 64)], " \t\r\n")
	return bytes.HasPrefix(trimmed, []byte("%PDF-"))
}

func hasEBMLMagic(data []byte) bool {
	return len(data) >= 4 && bytes.Equal(data[:4], []byte{0x1a, 0x45, 0xdf, 0xa3})
}

// detectFtyp classifies an ISO base media file by extension first and the
// ftyp major brand second: audio-only containers (.m4a, .aac, "M4A ") are
// audio/mp4, QuickTime (.mov, "qt  ") is video/quicktime, and every other
// MP4 family brand is video/mp4.
func detectFtyp(ext string, brand []byte) (string, bool) {
	switch {
	case ext == ".m4a" || ext == ".aac" || bytes.Equal(brand, []byte("M4A ")):
		return "audio/mp4", true
	case ext == ".mov" || bytes.Equal(brand, []byte("qt  ")):
		return "video/quicktime", true
	case ext == ".mp4" || ext == ".m4v":
		return "video/mp4", true
	}

	switch string(brand) {
	case "isom", "iso2", "mp41", "mp42", "avc1", "M4V ", "M4VH", "M4VP", "dash":
		return "video/mp4", true
	default:
		return "", false
	}
}

// detectEBML classifies an EBML container by its DocType (webm or matroska)
// and falls back to the extension when the header is truncated.
func detectEBML(ext string, data []byte) (string, bool) {
	header := data[:min(len(data), 64)]

	switch {
	case bytes.Contains(header, []byte("webm")):
		return "video/webm", true
	case bytes.Contains(header, []byte("matroska")):
		return "video/x-matroska", true
	case ext == ".webm":
		return "video/webm", true
	case ext == ".mkv":
		return "video/x-matroska", true
	default:
		return "", false
	}
}

// KindFor maps a supported MIME type to its media kind. MIME parameters
// (such as ;rate=24000) are ignored.
func KindFor(mimeType string) (Kind, bool) {
	switch Canonical(mimeType) {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return KindImage, true
	case "application/pdf":
		return KindPDF, true
	case "audio/wav", "audio/mpeg", "audio/mp4", "audio/ogg", "audio/flac",
		"audio/pcm", "audio/l16", "audio/opus", "audio/aac":
		return KindAudio, true
	case "video/mp4", "video/webm", "video/quicktime", "video/mpeg", "video/x-matroska", "video/x-msvideo":
		return KindVideo, true
	default:
		return "", false
	}
}

// Extension returns the file extension, with its leading dot, conventionally
// used for a supported MIME type, or "" when the type has none. MIME
// parameters are ignored.
func Extension(mimeType string) string {
	switch Canonical(mimeType) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "application/pdf":
		return ".pdf"
	case "audio/wav":
		return ".wav"
	case "audio/mpeg":
		return ".mp3"
	case "audio/mp4":
		return ".m4a"
	case "audio/ogg":
		return ".ogg"
	case "audio/flac":
		return ".flac"
	case "audio/opus":
		return ".opus"
	case "audio/aac":
		return ".aac"
	case "audio/pcm", "audio/l16":
		return ".pcm"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "video/quicktime":
		return ".mov"
	case "video/mpeg":
		return ".mpeg"
	case "video/x-matroska":
		return ".mkv"
	case "video/x-msvideo":
		return ".avi"
	default:
		return ""
	}
}

// Canonical normalizes equivalent MIME spellings (such as audio/wave ->
// audio/wav) and strips MIME parameters. Use [CanonicalWithParams] when the
// parameters carry meaning, as with audio/pcm;rate=24000.
func Canonical(mimeType string) string {
	clean := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	switch clean {
	case "image/jpg":
		return "image/jpeg"
	case "audio/wave", "audio/x-wav":
		return "audio/wav"
	case "audio/mp3":
		return "audio/mpeg"
	case "audio/m4a", "audio/x-m4a":
		return "audio/mp4"
	case "audio/x-aac":
		return "audio/aac"
	case "video/avi", "video/msvideo":
		return "video/x-msvideo"
	case "video/mov":
		return "video/quicktime"
	case "video/mpg":
		return "video/mpeg"
	case "video/x-m4v":
		return "video/mp4"
	default:
		return clean
	}
}

// CanonicalWithParams behaves like [Canonical] for the type and subtype but
// keeps MIME parameters, lower-cased and joined without spaces, so raw PCM
// audio retains its sample rate (audio/pcm;rate=24000).
func CanonicalWithParams(mimeType string) string {
	base, rest, hasParams := strings.Cut(mimeType, ";")

	clean := Canonical(base)
	if !hasParams {
		return clean
	}

	params := make([]string, 0, 2)

	for param := range strings.SplitSeq(rest, ";") {
		param = strings.ToLower(strings.TrimSpace(param))
		if param != "" {
			params = append(params, param)
		}
	}

	if len(params) == 0 {
		return clean
	}

	return clean + ";" + strings.Join(params, ";")
}
