package gateway_test

import (
	"context"
	"errors"
	"testing"

	"github.com/masterkeysrd/loom/llm"
	"github.com/openai/openai-go/v3"

	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
)

func TestIsContextLengthExceeded(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{gateway.ErrContextLengthExceeded, true},
		{errors.Join(context.Canceled, gateway.ErrContextLengthExceeded), false},
		{errors.Join(context.DeadlineExceeded, gateway.ErrContextLengthExceeded), false},
		{errors.New("context deadline exceeded"), false},
		{errors.New("status 401: context_length_exceeded"), false},
		{errors.New("status 429: context_length_exceeded"), false},
		{&openai.Error{StatusCode: 401, Code: "context_length_exceeded"}, false},
		{&openai.Error{StatusCode: 429, Code: "context_length_exceeded"}, false},
		{&openai.Error{Code: "string_above_max_length", Param: "input"}, true},
		{errors.New("CONTEXT_LENGTH_EXCEEDED"), true},
		{errors.New("exceeds the context window"), true},
		{errors.New("maximum context length"), true},
		{errors.New("context window exceeded"), true},
		{errors.New("prompt is too long"), true},
		{errors.New("input is too long"), true},
		{errors.New("exceeds the maximum number of tokens"), true},
		{errors.New("input token count exceeds"), true},
		{errors.New("request too large for model"), true},
		{&llm.ContextOverflowError{Provider: "copilot", Err: errors.New("boom")}, true},
		{errors.Join(context.Canceled, &llm.ContextOverflowError{Provider: "copilot"}), false},
	} {
		if got := gateway.IsContextLengthExceeded(tc.err); got != tc.want {
			t.Errorf("IsContextLengthExceeded(%v) = %t, want %t", tc.err, got, tc.want)
		}
	}
}
