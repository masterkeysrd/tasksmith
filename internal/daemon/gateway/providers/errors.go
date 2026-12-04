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
	loomantigravity "github.com/masterkeysrd/loom/providers/antigravity"
	ollama "github.com/ollama/ollama/api"
	"github.com/openai/openai-go/v3"
	"google.golang.org/genai"
	genaiapierrors "google.golang.org/genai/interactions/models/apierrors"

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

type UpstreamError struct {
	Provider     string
	StatusCode   int
	AuthRejected bool
	RateLimited  bool
}

type sdkError struct {
	UpstreamError
	code, kind, param, message string
	request                    *http.Request
}

func InspectError(err error) (UpstreamError, bool) {
	d, ok := extractError(err)

	return d.UpstreamError, ok
}

func extractError(err error) (sdkError, bool) {
	var d sdkError

	for err != nil {
		switch e := err.(type) {
		case *openai.Error:
			if e == nil {
				return sdkError{}, false
			}

			d.Provider, d.StatusCode, d.request = "OpenAI", e.StatusCode, e.Request
			d.code, d.kind, d.param, d.message = e.Code, e.Type, e.Param, e.Message
		case *anthropic.Error:
			if e == nil {
				return sdkError{}, false
			}

			d.Provider, d.StatusCode, d.request = "Anthropic", e.StatusCode, e.Request

			var payload struct {
				Error   struct{ Message string }
				Message string
			}
			if json.Unmarshal([]byte(e.RawJSON()), &payload) == nil {
				d.kind, d.message = string(e.Type()), payload.Error.Message
				if d.message == "" {
					d.message = payload.Message
				}
			}
		case *loomantigravity.APIError:
			if e == nil {
				return sdkError{}, false
			}

			d.Provider, d.StatusCode = "Antigravity", e.StatusCode
			d.code, d.kind, d.message = e.Reason, e.Status, e.Message
		case *genaiapierrors.APIError:
			if e == nil {
				return sdkError{}, false
			}

			d.Provider, d.StatusCode = "Gemini", e.StatusCode
			if e.RawResponse != nil {
				d.request = e.RawResponse.Request
			}

			var payload struct {
				Error   struct{ Status, Message string }
				Message string
			}
			if json.Unmarshal([]byte(e.Body), &payload) == nil {
				d.kind, d.message = payload.Error.Status, payload.Error.Message
				if d.message == "" {
					d.message = payload.Message
				}
			}
		case *genai.APIError:
			if e == nil {
				return sdkError{}, false
			}

			err = *e

			continue
		case genai.APIError:
			d.Provider, d.StatusCode = "Gemini", e.Code
			if !strings.HasPrefix(e.Status, strconv.Itoa(e.Code)) {
				d.kind, d.message = e.Status, e.Message
			}
		case *ollama.StatusError:
			if e == nil {
				return sdkError{}, false
			}

			err = *e

			continue
		case ollama.StatusError:
			d.Provider, d.StatusCode = "Ollama", e.StatusCode
		case *ollama.AuthorizationError:
			if e == nil {
				return sdkError{}, false
			}

			err = *e

			continue
		case ollama.AuthorizationError:
			d.Provider, d.StatusCode = "Ollama", e.StatusCode
			d.AuthRejected = true

			return d, true
		case interface{ Unwrap() []error }:
			for _, child := range e.Unwrap() {
				if found, ok := extractError(child); ok {
					return found, true
				}
			}

			return sdkError{}, false
		default:
			err = errors.Unwrap(err)

			continue
		}

		d.AuthRejected = d.StatusCode == http.StatusUnauthorized
		d.RateLimited = d.StatusCode == http.StatusTooManyRequests

		return d, true
	}

	return sdkError{}, false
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

	d, ok := extractError(err)
	if !ok {
		return err
	}

	provider, status := d.Provider, d.StatusCode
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
		{"code", d.code},
		{"type", d.kind},
		{"param", d.param},
		{"message", d.message},
	} {
		if text := safeDetail(field[1], d.request); text != "" {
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
