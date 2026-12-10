package session

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/internal/daemon/diagnostics"
)

const (
	diagnosticsDirName = "diagnostics"
	argsExcerptRadius  = 60
)

// diagnosticsDir returns the session-scoped directory for failure artifacts
// kept for debugging (<session-dir>/diagnostics).
func (s *Session) diagnosticsDir() string {
	return filepath.Join(s.Root, diagnosticsDirName)
}

// diagnosticsRecorder returns the recorder that turns known failures into a
// short message and a saved artifact. Register new extractors here.
func (s *Session) diagnosticsRecorder() *diagnostics.Recorder {
	return diagnostics.NewRecorder(
		s.diagnosticsDir(),
		s.logger,
		toolCallArgsDiagnostic,
	)
}

// toolCallArgsDiagnostic recognizes tool-call arguments that failed to parse
// and keeps the complete raw arguments as the artifact.
func toolCallArgsDiagnostic(err error) (diagnostics.Diagnostic, bool) {
	var argsErr *message.ToolCallArgsError
	if !errors.As(err, &argsErr) {
		return diagnostics.Diagnostic{}, false
	}

	return diagnostics.Diagnostic{
		Kind: "toolcall-" + argsErr.Name,
		Summary: fmt.Sprintf(
			"the model returned malformed arguments for tool call %q (%d bytes%s): %v",
			argsErr.Name,
			len(argsErr.RawArgs),
			offsetNote(argsErr),
			argsErr.Err,
		),
		Artifact:  []byte(argsErr.RawArgs),
		Extension: "args.txt",
	}, true
}

// offsetNote describes where parsing failed, with a short quoted excerpt around
// the failure so the error is useful without opening the saved file.
func offsetNote(argsErr *message.ToolCallArgsError) string {
	offset := argsErr.Offset()
	if offset < 0 {
		return ""
	}

	start := max(0, offset-argsExcerptRadius)
	end := min(len(argsErr.RawArgs), offset+argsExcerptRadius)
	excerpt := strings.ToValidUTF8(argsErr.RawArgs[start:end], "")

	return fmt.Sprintf(", invalid at byte %d near %q", offset, excerpt)
}
