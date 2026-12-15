package providers

import (
	"context"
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
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
)

// ErrInvalidConfig indicates that a provider rejected its configuration.
var ErrInvalidConfig = errs.E(errs.Invalid, "gateway: invalid configuration")

const maxDiagnosticDetailBytes = 1024

// DiagnosticError wraps an upstream provider API error with a sanitized,
// structured diagnostic message while preserving the original cause for
// [errors.As] and [errors.Is] inspection.
type DiagnosticError struct {
	text  string
	cause error
}

func (d *DiagnosticError) Error() string { return d.text }
func (d *DiagnosticError) Unwrap() error { return d.cause }

var sensitiveDetail = regexp.MustCompile(
	`(?i:authorization|bearer\s|\bbasic\s+[A-Za-z0-9+/]{8,}={0,2}\b|cookie|` +
		`\bapi[ _-]?key|(?:access|refresh|id)[ _-]?token|password|secret|` +
		`<(?:!doctype|html|head|body|script)\b)|` +
		`\bsk-[A-Za-z0-9]|AIza|gh[pousr]_|\beyJ|[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]`,
)

var sensitiveHeaderNames = regexp.MustCompile(`(?i)auth|key|token|secret|cookie|pass|cred`)

var sensitiveURLDetail = regexp.MustCompile(
	`(?i)://[^\s/@]+:[^\s/@]+@|[?&](?:key|token|code|secret|auth|signature|sig)=`,
)

// SanitizeMessage normalizes an arbitrary upstream or transport error string
// into a single-line, length-bounded diagnostic with credentials, tokens,
// cookies, URL userinfo, and HTML bodies redacted.
func SanitizeMessage(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}

	if sensitiveURLDetail.MatchString(trimmed) {
		return "[redacted]"
	}

	return safeDetail(trimmed, nil)
}

func safeDetail(value string, request *http.Request) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}

	if sensitiveDetail.MatchString(trimmed) {
		return "[redacted]"
	}

	normalized := strings.Join(strings.Fields(trimmed), " ")

	if request != nil && (containsSensitiveHeaderValue(trimmed, request.Header) ||
		containsSensitiveHeaderValue(normalized, request.Header)) {
		return "[redacted]"
	}

	out, _ := strutils.TruncateLine(normalized, maxDiagnosticDetailBytes, "...")

	return out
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

			for _, part := range sensitiveHeaderFragments(name, header) {
				if len(part) >= 6 && strings.Contains(value, part) {
					return true
				}
			}
		}
	}

	return false
}

func sensitiveHeaderFragments(name, header string) []string {
	isAuthHeader := strings.EqualFold(name, "Authorization") ||
		strings.EqualFold(name, "Proxy-Authorization")

	var out []string

	for segment := range strings.SplitSeq(header, ";") {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			continue
		}

		if _, val, ok := strings.Cut(segment, "="); ok {
			segment = strings.TrimSpace(val)
		}

		for token := range strings.FieldsSeq(segment) {
			if isAuthHeader && isAuthSchemeKeyword(token) {
				continue
			}

			out = append(out, token)
		}
	}

	return out
}

func isAuthSchemeKeyword(token string) bool {
	switch strings.ToLower(token) {
	case "bearer", "basic", "digest", "token", "negotiate", "ntlm":
		return true
	default:
		return false
	}
}

type UpstreamError struct {
	Provider        string
	StatusCode      int
	AuthRejected    bool
	RateLimited     bool
	ContextExceeded bool
}

type sdkError struct {
	UpstreamError
	code, kind, param, message string
	request                    *http.Request
}

func InspectError(err error) (UpstreamError, bool) {
	d, ok := extractError(err)
	if d.ContextExceeded && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		d.ContextExceeded = false
	}

	return d.UpstreamError, ok
}

func containsMarker(message string, markers ...string) bool {
	lower := strings.ToLower(message)
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}

	return false
}

func isOverflowStatus(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return true
	default:
		return false
	}
}

func tokenOverflow(status int, kind, message string) bool {
	return (isOverflowStatus(status) || strings.EqualFold(kind, "INVALID_ARGUMENT")) &&
		hasContextOverflowMarker(message)
}

func hasContextOverflowMarker(message string) bool {
	return containsMarker(message, "exceeds the maximum number of tokens", "input token count", "token count exceeds",
		"maximum context length", "context_length_exceeded", "exceeds the context window", "context window exceeded",
		"context length exceeded", "input is too long", "prompt is too long", "request too large for model")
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

			if e.StatusCode == 0 || isOverflowStatus(e.StatusCode) {
				d.ContextExceeded = strings.EqualFold(d.code, "context_length_exceeded") ||
					(strings.EqualFold(d.code, "string_above_max_length") && d.param == "input") ||
					hasContextOverflowMarker(d.message)
			}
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

			d.ContextExceeded = strings.EqualFold(d.kind, "invalid_request_error") &&
				containsMarker(d.message, "prompt is too long", "input is too long", "exceeds the context window")
		case *loomantigravity.APIError:
			if e == nil {
				return sdkError{}, false
			}

			d.Provider, d.StatusCode = "Antigravity", e.StatusCode
			d.code, d.kind, d.message = e.Reason, e.Status, e.Message
			d.ContextExceeded = tokenOverflow(d.StatusCode, d.kind, d.message)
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

			d.ContextExceeded = tokenOverflow(d.StatusCode, d.kind, d.message)
		case *genai.APIError:
			if e == nil {
				return sdkError{}, false
			}

			err = *e

			continue
		case genai.APIError:
			d.Provider, d.StatusCode = "Gemini", e.Code
			d.ContextExceeded = tokenOverflow(e.Code, e.Status, e.Message)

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
			d.ContextExceeded = tokenOverflow(e.StatusCode, "", e.ErrorMessage)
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

		if d.AuthRejected || d.RateLimited {
			d.ContextExceeded = false
		}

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
