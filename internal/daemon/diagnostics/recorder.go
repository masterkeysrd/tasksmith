package diagnostics

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/log"
)

const defaultExtension = "txt"

// Diagnostic describes one recognized failure.
type Diagnostic struct {
	// Kind is a short slug naming the failure, used in the artifact file name
	// (for example "toolcall-bash"). Characters outside [A-Za-z0-9_-] are
	// replaced.
	Kind string

	// Summary is the short, user-facing description of the failure.
	Summary string

	// Artifact is the complete data worth keeping for debugging. It is saved
	// unmodified. Empty means there is nothing to save.
	Artifact []byte

	// Extension is the artifact file extension without a leading dot. It
	// defaults to "txt".
	Extension string
}

// Extractor recognizes one kind of error. It returns false when err is not the
// kind it handles.
type Extractor func(err error) (Diagnostic, bool)

// Recorder saves the artifacts of recognized failures into a directory.
type Recorder struct {
	dir        string
	logger     log.Interface
	extractors []Extractor
}

// NewRecorder returns a Recorder that tries extractors in order and saves
// artifacts under dir. The directory is created on first use.
func NewRecorder(dir string, logger log.Interface, extractors ...Extractor) *Recorder {
	return &Recorder{
		dir:        dir,
		logger:     logger,
		extractors: extractors,
	}
}

// Describe returns the user-facing message for err when an extractor
// recognizes it, saving the artifact first. The message is the summary, with
// the artifact path appended when one was saved. A failure to save the
// artifact is logged and the summary is still returned. It returns false when
// no extractor recognizes err.
func (r *Recorder) Describe(err error) (string, bool) {
	for _, extract := range r.extractors {
		diag, ok := extract(err)
		if !ok {
			continue
		}

		if len(diag.Artifact) == 0 {
			return diag.Summary, true
		}

		path, saveErr := r.save(diag)
		if saveErr != nil {
			r.logger.Warn(
				"failed to save diagnostic artifact",
				log.String("kind", diag.Kind),
				log.String("error", saveErr.Error()),
			)

			return diag.Summary, true
		}

		r.logger.Error(
			"diagnostic artifact saved",
			log.String("kind", diag.Kind),
			log.String("path", path),
		)

		return fmt.Sprintf("%s; details saved to %s", diag.Summary, path), true
	}

	return "", false
}

func (r *Recorder) save(diag Diagnostic) (string, error) {
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return "", fmt.Errorf("create diagnostics directory: %w", err)
	}

	ext := strings.TrimPrefix(diag.Extension, ".")
	if ext == "" {
		ext = defaultExtension
	}

	name := fmt.Sprintf("%s-%d.%s", sanitize(diag.Kind), time.Now().UnixNano(), ext)
	path := filepath.Join(r.dir, name)

	if err := os.WriteFile(path, diag.Artifact, 0o600); err != nil {
		return "", fmt.Errorf("write diagnostic artifact: %w", err)
	}

	return path, nil
}

func sanitize(kind string) string {
	var sb strings.Builder

	for _, r := range kind {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			sb.WriteRune(r)
		default:
			sb.WriteByte('_')
		}
	}

	if sb.Len() == 0 {
		return "unknown"
	}

	return sb.String()
}
