package clipboard

import (
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/core/event"
	coremime "github.com/masterkeysrd/tasksmith/internal/core/mime"
)

// MaxImageBytes is the maximum byte size accepted for pasted or dropped images.
const MaxImageBytes = 20 << 20

var preferredImageMIMEs = []string{"image/png", "image/jpeg", "image/webp", "image/gif"}

// ImageCandidate describes an image resolved from a paste or file drop event.
type ImageCandidate struct {
	MIMEType    string
	Data        []byte
	DisplayName string
	TooLarge    int64
}

// ResolvePaste intercepts a paste event that may carry images using kite's
// lazy clipboard API and invokes onDone with resolved image candidates or
// fallbackText when default paste was prevented before an async read finished.
func ResolvePaste(ce *event.ClipboardEvent, onDone func(candidates []ImageCandidate, fallbackText string)) bool {
	text := ce.Text()
	if paths := parseDroppedLocalPaths(text); len(paths) > 0 {
		candidates := readLocalImageCandidates(paths)
		if len(candidates) == 0 {
			return false
		}

		ce.PreventDefault()
		ce.StopPropagation()
		onDone(candidates, "")

		return true
	}

	target := firstPreferredFormat(ce.Formats())
	if target == "" {
		return false
	}

	ce.PreventDefault()
	ce.StopPropagation()

	ce.Read(target).Then(
		func(data []byte) {
			if target == "text/uri-list" {
				if candidates := readLocalImageCandidates(parseURIListPaths(string(data))); len(candidates) > 0 {
					onDone(candidates, "")
					return
				}
			} else if cand, ok := imageCandidateFromData(data); ok {
				onDone([]ImageCandidate{cand}, "")
				return
			}

			onDone(nil, text)
		},
		func(error) {
			onDone(nil, text)
		},
	)

	return true
}

func firstPreferredFormat(formats []string) string {
	if slices.Contains(formats, "text/uri-list") {
		return "text/uri-list"
	}

	for _, pref := range preferredImageMIMEs {
		if slices.Contains(formats, pref) {
			return pref
		}
	}

	for _, f := range formats {
		if strings.HasPrefix(f, "image/") {
			return f
		}
	}

	return ""
}

func imageCandidateFromData(data []byte) (ImageCandidate, bool) {
	if len(data) == 0 {
		return ImageCandidate{}, false
	}

	detected, kind, ok := coremime.Detect("", data)
	if !ok || kind != coremime.KindImage {
		return ImageCandidate{}, false
	}

	if int64(len(data)) > MaxImageBytes {
		return ImageCandidate{TooLarge: int64(len(data))}, true
	}

	return ImageCandidate{
		MIMEType: detected,
		Data:     data,
	}, true
}

// ResolvePastedImages extracts image candidates from a clipboard event's MIME
// items and text payload using strict source precedence:
//  1. Dropped local file paths in text (so stale clipboard data cannot hijack drops).
//  2. OS file-manager copies in items["text/uri-list"] (ignoring Finder icon thumbnails).
//  3. Raw image payloads in items (screenshots, Preview copies, browser images).
func ResolvePastedImages(items map[string][]byte, text string) []ImageCandidate {
	if paths := parseDroppedLocalPaths(text); len(paths) > 0 {
		return readLocalImageCandidates(paths)
	}

	if rawURIs := items["text/uri-list"]; len(rawURIs) > 0 {
		return readLocalImageCandidates(parseURIListPaths(string(rawURIs)))
	}

	if _, data, ok := firstClipboardImage(items); ok {
		cand, _ := imageCandidateFromData(data)
		return []ImageCandidate{cand}
	}

	return nil
}

// ExtForImageMIME returns the conventional file extension for a supported image MIME type.
func ExtForImageMIME(mime string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ".png"
	}
}

func parseURIListPaths(raw string) []string {
	var paths []string

	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		if p, ok := resolveFileURI(line); ok {
			paths = append(paths, p)
		}
	}

	return paths
}

func resolveFileURI(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return "", false
	}

	rawPath := u.Path
	if rawPath == "" && u.Opaque != "" {
		rawPath = u.Opaque
	}

	p, err := url.PathUnescape(rawPath)
	if err != nil || p == "" {
		return "", false
	}

	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}

	return filepath.Clean(p), true
}

func parseDroppedLocalPaths(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}

	var lines []string

	for line := range strings.SplitSeq(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			lines = append(lines, line)
		}
	}

	if len(lines) == 0 {
		return nil
	}

	if len(lines) == 1 {
		if p, ok := resolveExistingRegularFile(lines[0]); ok {
			return []string{p}
		}
		// Terminals separate multi-file drops with unescaped spaces.
		tokens := splitShellDropTokens(lines[0])
		if len(tokens) > 1 {
			var paths []string

			for _, tok := range tokens {
				p, ok := resolveExistingRegularFile(tok)
				if !ok {
					return nil
				}
				paths = append(paths, p)
			}

			return paths
		}

		return nil
	}

	var paths []string

	for _, line := range lines {
		p, ok := resolveExistingRegularFile(line)
		if !ok {
			return nil
		}
		paths = append(paths, p)
	}

	return paths
}

func resolveExistingRegularFile(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}

	if len(s) >= 2 && ((s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"')) {
		s = s[1 : len(s)-1]
	} else {
		s = unescapePOSIXPath(s)
	}

	if strings.HasPrefix(strings.ToLower(s), "file://") {
		var ok bool

		s, ok = resolveFileURI(s)
		if !ok {
			return "", false
		}
	} else if strings.HasPrefix(s, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", false
		}
		s = filepath.Join(home, s[2:])
	}

	if !filepath.IsAbs(s) {
		return "", false
	}

	info, err := os.Stat(s)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}

	return filepath.Clean(s), true
}

func unescapePOSIXPath(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}

	if runtime.GOOS == "windows" {
		return strings.ReplaceAll(s, `\ `, " ")
	}

	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}

	return b.String()
}

func splitShellDropTokens(s string) []string {
	var tokens []string
	var cur strings.Builder
	var quote byte
	escaped := false
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]

		if escaped {
			cur.WriteByte('\\')
			cur.WriteByte(ch)
			escaped = false

			continue
		}

		if quote != 0 {
			if ch == quote {
				quote = 0
			} else {
				cur.WriteByte(ch)
			}

			continue
		}

		switch ch {
		case '\\':
			escaped = true
		case '\'', '"':
			quote = ch
		case ' ', '\t':
			flush()
		default:
			cur.WriteByte(ch)
		}
	}

	if escaped {
		cur.WriteByte('\\')
	}
	flush()

	return tokens
}

func readLocalImageCandidates(paths []string) []ImageCandidate {
	var out []ImageCandidate

	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}

		f, err := openRegularNoBlock(p)
		if err != nil {
			continue
		}

		info, err = f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			_ = f.Close()
			continue
		}

		if info.Size() > MaxImageBytes {
			_ = f.Close()

			if kind, ok := coremime.KindFor(mime.TypeByExtension(filepath.Ext(p))); ok && kind == coremime.KindImage {
				out = append(out, ImageCandidate{DisplayName: filepath.Base(p), TooLarge: info.Size()})
			}

			continue
		}
		var header [512]byte

		n, _ := io.ReadFull(f, header[:])
		if n == 0 {
			_ = f.Close()
			continue
		}

		mimeType, kind, ok := coremime.Detect(p, header[:n])
		if !ok || kind != coremime.KindImage {
			_ = f.Close()
			continue
		}
		rest, err := io.ReadAll(io.LimitReader(f, MaxImageBytes+1-int64(n)))
		_ = f.Close()

		if err != nil {
			continue
		}
		data := make([]byte, n+len(rest))
		copy(data, header[:n])
		copy(data[n:], rest)

		if int64(len(data)) > MaxImageBytes {
			out = append(out, ImageCandidate{
				DisplayName: filepath.Base(p),
				TooLarge:    int64(len(data)),
			})

			continue
		}

		if detected, dkind, dok := coremime.Detect(p, data); dok && dkind == coremime.KindImage {
			mimeType = detected
		}
		out = append(out, ImageCandidate{
			MIMEType:    mimeType,
			Data:        data,
			DisplayName: filepath.Base(p),
		})
	}

	return out
}

func firstClipboardImage(items map[string][]byte) (string, []byte, bool) {
	for _, mime := range []string{"image/png", "image/jpeg", "image/webp", "image/gif"} {
		if data := items[mime]; len(data) > 0 {
			if detected, kind, ok := coremime.Detect("", data); ok && kind == coremime.KindImage {
				return detected, data, true
			}
		}
	}

	for _, data := range items {
		if len(data) == 0 {
			continue
		}

		if detected, kind, ok := coremime.Detect("", data); ok && kind == coremime.KindImage {
			return detected, data, true
		}
	}

	return "", nil, false
}
