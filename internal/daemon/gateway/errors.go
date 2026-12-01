package gateway

import (
	"context"

	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
)

// errorEnrichingLLMMiddleware builds the error middleware. readQuota, when
// non-nil, supplies the model's live quota so a rate-limited call can state
// objective facts about when capacity returns instead of just relaying the
// provider's message.
func errorEnrichingLLMMiddleware(readQuota quotaReader, inst *providerInstance, observer AuthObserver) llm.Middleware {
	return func(next llm.Streamer) llm.Streamer {
		return func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			resp, err := next(ctx, req)
			if err != nil {
				formatted := wrapProviderAuthError(inst, observer, providers.FormatError(err))
				return nil, enrichRateLimit(ctx, formatted, readQuota)
			}

			if resp == nil {
				return nil, nil
			}
			wrappedStream := func(yield func(message.AssistantChunk, error) bool) {
				hadError := false

				for chunk, sErr := range resp {
					if sErr != nil {
						hadError = true
						formatted := wrapProviderAuthError(inst, observer, providers.FormatError(sErr))

						enriched := enrichRateLimit(ctx, formatted, readQuota)
						if !yield(chunk, enriched) {
							return
						}
					} else {
						if !yield(chunk, nil) {
							return
						}
					}
				}

				if !hadError && ctx.Err() == nil && observer != nil && inst != nil {
					observer.RecordAuthSuccess(inst.cfg.Name, inst.cfg.Type, inst.credRevision)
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
				observer.RecordAuthSuccess(inst.cfg.Name, inst.cfg.Type, inst.credRevision)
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
				observer.RecordAuthSuccess(inst.cfg.Name, inst.cfg.Type, inst.credRevision)
			}

			return resp, nil
		}
	}
}
