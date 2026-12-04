package gateway

import (
	"context"
	"errors"
	"testing"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/openai/openai-go/v3"

	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
)

func TestContextExceededMiddleware(t *testing.T) {
	middleware := errorEnrichingLLMMiddleware(nil, nil, nil)
	check := func(t *testing.T, got, cause error) {
		t.Helper()

		if !errors.Is(got, ErrContextLengthExceeded) || !errors.Is(got, cause) {
			t.Fatalf("error did not preserve classification and cause: %v", got)
		}

		if want := providers.FormatError(cause).Error(); got.Error() != want {
			t.Fatalf("message = %q, want %q", got.Error(), want)
		}
	}

	t.Run("initial", func(t *testing.T) {
		cause := &openai.Error{Code: "context_length_exceeded"}
		_, err := middleware(func(context.Context, *llm.Request) (llm.StreamResponse, error) {
			return nil, cause
		})(t.Context(), &llm.Request{})

		check(t, err, cause)
	})

	t.Run("stream", func(t *testing.T) {
		cause := errors.New(`stream error: received error while streaming: ` +
			`{"message":"Your input exceeds the context window of this model. ` +
			`Please adjust your input and try again.",` +
			`"type":"invalid_request_error","param":"input","code":"context_length_exceeded"}`)

		stream, err := middleware(func(context.Context, *llm.Request) (llm.StreamResponse, error) {
			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{}, cause)
			}, nil
		})(t.Context(), &llm.Request{})
		if err != nil {
			t.Fatal(err)
		}

		for _, got := range stream {
			check(t, got, cause)

			return
		}

		t.Fatal("missing stream error")
	})
}
