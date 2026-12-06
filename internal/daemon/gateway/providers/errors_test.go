package providers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	loomantigravity "github.com/masterkeysrd/loom/providers/antigravity"
	ollama "github.com/ollama/ollama/api"
	"github.com/openai/openai-go/v3"
	"google.golang.org/genai"
	genaiapierrors "google.golang.org/genai/interactions/models/apierrors"
)

func TestInspectError(t *testing.T) {
	for _, status := range []int{401, 429, 500} {
		for _, tc := range []struct {
			provider string
			err      error
		}{
			{"OpenAI", &openai.Error{StatusCode: status}},
			{"Anthropic", &anthropic.Error{StatusCode: status}},
			{"Antigravity", &loomantigravity.APIError{StatusCode: status}},
			{"Gemini", genai.APIError{Code: status}},
			{"Gemini", &genaiapierrors.APIError{StatusCode: status}},
			{"Gemini", &genai.APIError{Code: status}},
			{"Ollama", ollama.StatusError{StatusCode: status}},
			{"Ollama", &ollama.StatusError{StatusCode: status}},
		} {
			want := UpstreamError{
				Provider:     tc.provider,
				StatusCode:   status,
				AuthRejected: status == 401,
				RateLimited:  status == 429,
			}

			got, ok := InspectError(errors.Join(errors.New("request failed"), tc.err))
			if !ok || got != want {
				t.Errorf("InspectError(%T, %d) = %+v, %t; want %+v", tc.err, status, got, ok, want)
			}
		}
	}

	for _, err := range []error{
		ollama.AuthorizationError{StatusCode: 429},
		&ollama.AuthorizationError{StatusCode: 429},
	} {
		want := UpstreamError{
			Provider:     "Ollama",
			StatusCode:   429,
			AuthRejected: true,
		}

		if got, ok := InspectError(err); !ok || got != want {
			t.Errorf("InspectError(%T) = %+v, %t; want %+v", err, got, ok, want)
		}
	}

	for _, err := range []error{
		nil,
		(*genaiapierrors.APIError)(nil),
		(*loomantigravity.APIError)(nil),
		errors.New("401 Unauthorized"),
	} {
		if got, ok := InspectError(err); ok || got != (UpstreamError{}) {
			t.Errorf("InspectError(%v) = %+v, %t; want zero, false", err, got, ok)
		}
	}
}

func TestInspectContextExceeded(t *testing.T) {
	var anthropicErr anthropic.Error

	raw := `{"error":{"type":"invalid_request_error","message":"Prompt is too long"}}`
	if err := json.Unmarshal([]byte(raw), &anthropicErr); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&anthropicErr, true},
		{&openai.Error{Code: "CONTEXT_LENGTH_EXCEEDED"}, true},
		{&openai.Error{Code: "string_above_max_length", Param: "input"}, true},
		{&openai.Error{Code: "string_above_max_length", Param: "name"}, false},
		{&openai.Error{Message: "Your input exceeds the context window"}, true},
		{&openai.Error{StatusCode: 400, Message: "prompt is too long"}, true},
		{&openai.Error{StatusCode: 400, Message: "context window exceeded"}, true},
		{&openai.Error{StatusCode: 413, Message: "request too large for model"}, true},
		{&openai.Error{StatusCode: 422, Message: "exceeds the maximum number of tokens"}, true},
		{&openai.Error{StatusCode: 500, Code: "context_length_exceeded"}, false},
		{&openai.Error{StatusCode: 500, Message: "maximum context length"}, false},
		{genai.APIError{Code: 400, Message: "input token count exceeds 1000"}, true},
		{&genaiapierrors.APIError{StatusCode: 422, Body: `{"error":{"message":"token count exceeds limit"}}`}, true},
		{&loomantigravity.APIError{Status: "INVALID_ARGUMENT", Message: "maximum context length"}, true},
		{ollama.StatusError{StatusCode: 413, ErrorMessage: "input is too long"}, true},
		{&openai.Error{StatusCode: 401, Code: "context_length_exceeded"}, false},
		{&openai.Error{StatusCode: 429, Code: "context_length_exceeded"}, false},
		{genai.APIError{Code: 500, Message: "maximum context length"}, false},
		{genai.APIError{Code: 400, Message: "invalid model name"}, false},
	} {
		got, ok := InspectError(tc.err)
		if !ok || got.ContextExceeded != tc.want {
			t.Errorf("InspectError(%T) = %+v, %t; want ContextExceeded=%t", tc.err, got, ok, tc.want)
		}
	}
}

func TestFormatGenAIDecisionError(t *testing.T) {
	req := httptest.NewRequest("POST", "/", nil)
	req.Header.Set("X-Goog-Api-Key", "fixture-value")

	for _, tc := range []struct{ body, detail string }{
		{
			`{"error":{"status":"INVALID_ARGUMENT","message":"unknown model"},"message":"ignored"}`,
			"; type: INVALID_ARGUMENT; message: unknown model",
		},
		{`{"message":"invalid input"}`, "; message: invalid input"},
		{`{"error":{"message":"unexpected fixture-value"}}`, "; message: [redacted]"},
		{`{"message":"Bearer private-token"}`, "; message: [redacted]"},
		{`<html>private-body</html>`, ""},
		{`{"debug":"private-body"}`, ""},
	} {
		cause := genaiapierrors.NewAPIError("private-sdk-message", 400, tc.body, &http.Response{Request: req})
		got := FormatError(cause)

		if want := "Gemini API error: 400 Bad Request" + tc.detail; got.Error() != want {
			t.Errorf("FormatError(%q) = %q, want %q", tc.body, got, want)
		}

		if !errors.Is(got, cause) {
			t.Error("formatted diagnostic lost the original SDK error")
		}
	}
}

func TestFormatAntigravityError(t *testing.T) {
	for _, tc := range []struct{ message, want string }{
		{"try later", "try later"},
		{"Bearer private-token", "[redacted]"},
	} {
		cause := &loomantigravity.APIError{
			StatusCode: 429,
			Reason:     "QUOTA_LIMIT",
			Status:     "RESOURCE_EXHAUSTED",
			Message:    tc.message,
		}

		formatted := FormatError(fmt.Errorf("stream failed: %w", cause))
		want := "Antigravity API error: 429 Too Many Requests; code: QUOTA_LIMIT; " +
			"type: RESOURCE_EXHAUSTED; message: " + tc.want

		if formatted.Error() != want {
			t.Errorf("diagnostic = %q, want %q", formatted, want)
		}

		if got, ok := errors.AsType[*loomantigravity.APIError](formatted); !ok || got != cause {
			t.Fatal("formatted diagnostic lost the original Antigravity error")
		}
	}
}

func TestFormatErrorTokenPrefixRedaction(t *testing.T) {
	for _, detail := range []string{"task-1", "task-runner", "ask-user", "disk-0", "mask-1", "keyJson"} {
		got := FormatError(&openai.Error{StatusCode: 400, Message: detail}).Error()
		want := "message: " + detail

		if !strings.Contains(got, want) {
			t.Errorf("FormatError(%q) = %q, want substring %q", detail, got, want)
		}
	}

	for _, detail := range []string{"sk-proj123", "AIzaSyTest", "ghp_secret", "ghp_fixture", "eyJhbGciOi"} {
		got := FormatError(&openai.Error{StatusCode: 400, Message: detail}).Error()

		if !strings.Contains(got, "message: [redacted]") || strings.Contains(got, detail) {
			t.Errorf("FormatError(%q) = %q, want redacted message", detail, got)
		}
	}
}

func TestFormatErrorExcludesUnsafeDetails(t *testing.T) {
	req := httptest.NewRequest("POST", "/", nil)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Cookie", "session=private-cookie")
	req.Header.Set("X-Api-Key", "private-key")

	var anthropicErr anthropic.Error

	raw := `{"unknown":"private-body","error":{"type":"invalid_request_error","message":"unsupported model"}}`
	if err := json.Unmarshal([]byte(raw), &anthropicErr); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		err  error
		want string
	}{
		{
			err:  &anthropicErr,
			want: "type: invalid_request_error; message: unsupported model",
		},
		{
			err: &openai.Error{
				StatusCode: 400,
				Request:    req,
				Code:       "invalid_request_error",
				Type:       "invalid_request_error",
				Param:      "response_format",
				Message:    "Invalid json schema",
			},
			want: "OpenAI API error: 400 Bad Request; code: invalid_request_error; " +
				"type: invalid_request_error; param: response_format; message: Invalid json schema",
		},
		{
			err:  &openai.Error{Request: req, Message: "incorrect value private-key"},
			want: "message: [redacted]",
		},
		{
			err:  &openai.Error{Request: req, Code: "private-cookie"},
			want: "code: [redacted]",
		},
		{
			err:  &openai.Error{Message: "Bearer private-token", Code: "invalid_api_key"},
			want: "code: invalid_api_key; message: [redacted]",
		},
		{
			err: genai.APIError{
				Code:    400,
				Status:  "400 Bad Request",
				Message: "private-body",
			},
			want: "400 Bad Request",
		},
		{
			err:  &genai.APIError{Status: "INVALID_ARGUMENT", Message: "unknown model"},
			want: "type: INVALID_ARGUMENT; message: unknown model",
		},
		{
			err:  ollama.StatusError{StatusCode: 403, ErrorMessage: "private-body"},
			want: "403 Forbidden",
		},
		{
			err:  ollama.AuthorizationError{StatusCode: 401, SigninURL: "private-url"},
			want: "401 Unauthorized",
		},
	}

	for _, tc := range cases {
		got := FormatError(tc.err).Error()
		if !strings.Contains(got, tc.want) || strings.Contains(got, "private-") {
			t.Errorf("%T: unexpected diagnostic %q (want substring %q)", tc.err, got, tc.want)
		}
	}
}

func TestFormatErrorPreservesUnwrapAndIdempotency(t *testing.T) {
	rawJSON := `{"type":"error","error":{"type":"invalid_request_error","message":"model not found: claude-custom-4"}}`

	var anthropicErr anthropic.Error
	if err := json.Unmarshal([]byte(rawJSON), &anthropicErr); err != nil {
		t.Fatalf("json.Unmarshal anthropic.Error: %v", err)
	}

	wrapped := fmt.Errorf("provider failure: %w", &anthropicErr)
	enriched := FormatError(wrapped)

	if !strings.Contains(enriched.Error(), "model not found: claude-custom-4") {
		t.Errorf("expected enriched anthropic error to contain message, got: %q", enriched.Error())
	}

	if FormatError(enriched) != enriched {
		t.Errorf("expected FormatError to be idempotent on *DiagnosticError")
	}

	var target *anthropic.Error
	if !errors.As(enriched, &target) || target == nil {
		t.Fatalf("expected errors.As for *anthropic.Error to succeed")
	}

	plain := errors.New("plain error")
	if FormatError(plain) != plain {
		t.Errorf("expected unknown error to be returned unchanged")
	}

	if FormatError(nil) != nil {
		t.Errorf("expected nil error to return nil")
	}
}

func TestFormatErrorPreservesSafeStructuredAndMultilineMessages(t *testing.T) {
	req := httptest.NewRequest("POST", "/", nil)
	req.Header.Set("Authorization", "Bearer my-live-credential")
	req.Header.Set("Cookie", "session=private-cookie")

	cases := []struct {
		name    string
		message string
		want    string
	}{
		{
			name:    "multiline message collapsed to single line",
			message: "Model conflict:\n\tanother model is currently loading",
			want:    "message: Model conflict: another model is currently loading",
		},
		{
			name:    "json and braces preserved",
			message: `Conflict for {"model": "Qwen4-35B"}: already unloading`,
			want:    `message: Conflict for {"model": "Qwen4-35B"}: already unloading`,
		},
		{
			name:    "angle brackets and comparisons preserved",
			message: "temperature must be >= 0 and <= 2; unexpected <tool_call>",
			want:    "message: temperature must be >= 0 and <= 2; unexpected <tool_call>",
		},
		{
			name:    "prose containing basic preserved",
			message: "basic chat template validation failed",
			want:    "message: basic chat template validation failed",
		},
		{
			name:    "cookie key name does not trigger false redaction",
			message: "active session already running on this slot",
			want:    "message: active session already running on this slot",
		},
		{
			name:    "long safe message truncated instead of redacted",
			message: strings.Repeat("a", maxDiagnosticDetailBytes+50),
			want:    "message: " + strings.Repeat("a", maxDiagnosticDetailBytes) + "...",
		},
		{
			name:    "secret past truncation boundary is still redacted",
			message: strings.Repeat("a", maxDiagnosticDetailBytes+20) + " sk-live123456",
			want:    "message: [redacted]",
		},
		{
			name:    "basic auth header credentials still redacted",
			message: "rejected Basic dXNlcjpwYXNz",
			want:    "message: [redacted]",
		},
		{
			name:    "ansi escape sequence still redacted",
			message: "bad input \x1b[31mred\x1b[0m",
			want:    "message: [redacted]",
		},
		{
			name:    "raw html error page still redacted",
			message: "<html><body>502 Bad Gateway</body></html>",
			want:    "message: [redacted]",
		},
		{
			name:    "actual authorization token still redacted",
			message: "invalid credential my-live-credential",
			want:    "message: [redacted]",
		},
		{
			name:    "actual cookie value still redacted",
			message: "unexpected private-cookie in payload",
			want:    "message: [redacted]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := &openai.Error{
				StatusCode: 409,
				Request:    req,
				Type:       "invalid_request_error",
				Message:    tc.message,
			}

			got := FormatError(err).Error()
			if !strings.Contains(got, tc.want) {
				t.Fatalf("FormatError() = %q, want substring %q", got, tc.want)
			}

			if strings.Contains(got, "my-live-credential") ||
				strings.Contains(got, "private-cookie") ||
				strings.Contains(got, "sk-live123456") {
				t.Fatalf("FormatError() leaked sensitive value: %q", got)
			}
		})
	}
}
