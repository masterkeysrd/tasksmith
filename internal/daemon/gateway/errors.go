package gateway

import (
	"context"
	"errors"
	"strings"

	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
)

var ErrContextLengthExceeded = errors.New("context length exceeded")

type contextExceededError struct{ cause error }

func (e contextExceededError) Error() string        { return e.cause.Error() }
func (e contextExceededError) Unwrap() error        { return e.cause }
func (e contextExceededError) Is(target error) bool { return target == ErrContextLengthExceeded }

func IsContextLengthExceeded(err error) bool {
	if err == nil ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) {
		return false
	}

	if errors.Is(err, ErrContextLengthExceeded) || llm.IsContextOverflow(err) {
		return true
	}

	if upstream, ok := providers.InspectError(err); ok {
		return upstream.ContextExceeded
	}

	message := strings.ToLower(err.Error())
	for _, marker := range []string{
		"context_length_exceeded", "exceeds the context window", "maximum context length", "context window exceeded",
		"context length exceeded", "prompt is too long", "input is too long", "exceeds the maximum number of tokens",
		"input token count exceeds", "request too large for model",
	} {
		if strings.Contains(message, marker) {
			_, authRejected := ClassifyAuthError(err)

			return !authRejected && !IsRateLimited(err)
		}
	}

	return false
}

// errorEnrichingLLMMiddleware builds the error middleware. readQuota, when
// non-nil, supplies the model's live quota so a rate-limited call can state
// objective facts about when capacity returns instead of just relaying the
// provider's message.
func errorEnrichingLLMMiddleware(readQuota quotaReader, inst *providerInstance, observer AuthObserver) llm.Middleware {
	enrich := func(ctx context.Context, err error) error {
		formatted := wrapProviderAuthError(inst, observer, providers.FormatError(err))
		if IsContextLengthExceeded(formatted) {
			return contextExceededError{cause: formatted}
		}

		return enrichRateLimit(ctx, formatted, readQuota)
	}

	return func(next llm.Streamer) llm.Streamer {
		return func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			resp, err := next(ctx, req)
			if err != nil {
				return nil, enrich(ctx, err)
			}

			if resp == nil {
				return nil, nil
			}
			wrappedStream := func(yield func(message.AssistantChunk, error) bool) {
				hadError := false

				for chunk, sErr := range resp {
					if sErr != nil {
						hadError = true

						if !yield(chunk, enrich(ctx, sErr)) {
							return
						}
					} else if !yield(chunk, nil) {
						return
					}
				}

				if !hadError && ctx.Err() == nil && observer != nil && inst != nil {
					observer.RecordAuthSuccess(inst.cfg.ref(), inst.credRevision)
				}
			}

			return wrappedStream, nil
		}
	}
}

func errorEnrichingDecisionMiddleware(inst *providerInstance, observer AuthObserver) decision.Middleware {
	return func(next decision.Evaluator) decision.Evaluator {
		return func(ctx context.Context, req *decision.Request) (*decision.Response, error) {
			resp, err := next(ctx, req)
			if err != nil {
				return nil, wrapProviderAuthError(inst, observer, providers.FormatError(err))
			}

			if observer != nil && inst != nil {
				observer.RecordAuthSuccess(inst.cfg.ref(), inst.credRevision)
			}

			return resp, nil
		}
	}
}

func errorEnrichingEmbeddingMiddleware(inst *providerInstance, observer AuthObserver) embedding.Middleware {
	return func(next embedding.Embedder) embedding.Embedder {
		return func(ctx context.Context, req *embedding.Request) (*embedding.Response, error) {
			resp, err := next(ctx, req)
			if err != nil {
				return nil, wrapProviderAuthError(inst, observer, providers.FormatError(err))
			}

			if observer != nil && inst != nil {
				observer.RecordAuthSuccess(inst.cfg.ref(), inst.credRevision)
			}

			return resp, nil
		}
	}
}
