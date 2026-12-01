package providers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	ollama "github.com/ollama/ollama/api"
	"github.com/openai/openai-go/v3"
	"google.golang.org/genai"

	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
)

// ErrInvalidConfig indicates that a provider rejected its configuration.
var ErrInvalidConfig = errs.E(errs.Invalid, "gateway: invalid configuration")

// DiagnosticError wraps an upstream provider API error with a sanitized,
// structured diagnostic message while preserving the original cause for
// [errors.As] and [errors.Is] inspection.
type DiagnosticError struct {
	text  string
	cause error
}

func (d *DiagnosticError) Error() string { return d.text }
func (d *DiagnosticError) Unwrap() error { return d.cause }

var sensitiveDetail = regexp.MustCompile(`(?i:authorization|bearer\s|basic\s|cookie|\bapi[ _-]?key|` +
	`(?:access|refresh|id)[ _-]?token|password|secret)|\bsk-[A-Za-z0-9]|AIza|gh[pousr]_|\beyJ|[\x00-\x1f{}<>]`)

var sensitiveHeaderNames = regexp.MustCompile(`(?i)auth|key|token|secret|cookie|pass|cred`)

func safeDetail(value string, request *http.Request) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}

	if sensitiveDetail.MatchString(trimmed) || len(trimmed) > 1024 {
		return "[redacted]"
	}

	if request != nil && containsSensitiveHeaderValue(trimmed, request.Header) {
		return "[redacted]"
	}

	return trimmed
}

func containsSensitiveHeaderValue(value string, headers http.Header) bool {
	for name, values := range headers {
		if !sensitiveHeaderNames.MatchString(name) {
			continue
		}

		for _, header := range values {
			if header != "" && strings.Contains(value, header) {
				return true
			}

			parts := strings.FieldsFunc(header, func(r rune) bool {
				return strings.ContainsRune(" ;=", r)
			})

			for _, part := range parts {
				if len(part) >= 6 && strings.Contains(value, part) {
					return true
				}
			}
		}
	}

	return false
}

func sdkValue[T error, P interface {
	*T
	error
}](err error) (T, bool) {
	if v, ok := errors.AsType[T](err); ok {
		return v, true
	}

	if ptr, ok := errors.AsType[P](err); ok && ptr != nil {
		return *ptr, true
	}

	var zero T

	return zero, false
}

// FormatError unwraps known upstream provider SDK error types into a
// [*DiagnosticError] carrying safe, non-secret status and structured detail
// fields. Unknown errors and already-formatted diagnostics are returned as-is.
func FormatError(err error) error {
	if err == nil {
		return nil
	}

	if _, ok := errors.AsType[*DiagnosticError](err); ok {
		return err
	}

	var (
		provider, code, kind, param, message string
		status                               int
		request                              *http.Request
	)

	switch {
	case func() bool {
		e, ok := errors.AsType[*openai.Error](err)
		if !ok || e == nil {
			return false
		}

		provider, status, request = "OpenAI", e.StatusCode, e.Request
		code, kind, param, message = e.Code, e.Type, e.Param, e.Message

		return true
	}():
	case func() bool {
		e, ok := errors.AsType[*anthropic.Error](err)
		if !ok || e == nil {
			return false
		}

		provider, status, request = "Anthropic", e.StatusCode, e.Request

		var payload struct {
			Error   struct{ Message string }
			Message string
		}
		if json.Unmarshal([]byte(e.RawJSON()), &payload) == nil {
			kind, message = string(e.Type()), payload.Error.Message
			if message == "" {
				message = payload.Message
			}
		}

		return true
	}():
	case func() bool {
		e, ok := sdkValue[genai.APIError](err)
		if !ok {
			return false
		}

		provider, status = "Gemini", e.Code
		if !strings.HasPrefix(e.Status, strconv.Itoa(e.Code)) {
			kind, message = e.Status, e.Message
		}

		return true
	}():
	case func() bool {
		e, ok := sdkValue[ollama.StatusError](err)
		if !ok {
			return false
		}

		provider, status = "Ollama", e.StatusCode

		return true
	}():
	case func() bool {
		e, ok := sdkValue[ollama.AuthorizationError](err)
		if !ok {
			return false
		}

		provider, status = "Ollama", e.StatusCode

		return true
	}():
	default:
		return err
	}

	header := fmt.Sprintf("%s API error", provider)

	if status > 0 {
		if statusText := http.StatusText(status); statusText != "" {
			header = fmt.Sprintf("%s API error: %d %s", provider, status, statusText)
		} else {
			header = fmt.Sprintf("%s API error: %d", provider, status)
		}
	}

	parts := []string{header}

	for _, field := range [][2]string{
		{"code", code},
		{"type", kind},
		{"param", param},
		{"message", message},
	} {
		if text := safeDetail(field[1], request); text != "" {
			parts = append(parts, field[0]+": "+text)
		}
	}

	return &DiagnosticError{
		text:  strings.Join(parts, "; "),
		cause: err,
	}
}

func requireBrowserOAuth(expectedName, name string, credentials *auth.Config, hasOverrides bool) error {
	hasAuthOverride := credentials != nil &&
		(credentials.Token != nil || credentials.Header != "" ||
			credentials.Username != "" || credentials.Password != nil)
	if name != expectedName || credentials.Scheme() != auth.TypeOAuth2 || hasOverrides || hasAuthOverride {
		return fmt.Errorf(
			"%w: %s requires the provider name %q and browser OAuth without endpoint, header, or config overrides",
			ErrInvalidConfig,
			expectedName,
			expectedName,
		)
	}

	return nil
}
