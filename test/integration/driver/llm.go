package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
)

type Handler func(context.Context, *llm.Request) (llm.StreamResponse, error)
type FakeLLM struct {
	mu              sync.Mutex
	Handler         Handler
	Profiles        map[string]profile.Profile
	Providers       []gateway.ProviderInfo
	Models          map[string][]profile.Profile
	DecisionHandler func(context.Context, *decision.Request) (*decision.Response, error)
	queue           []Handler
	history         []string
	nextID          atomic.Uint64
}

func (p *FakeLLM) History() []string {
	p.mu.Lock()
	defer p.mu.Unlock()

	return slices.Clone(p.history)
}

func (p *FakeLLM) Acquire(ctx context.Context, _ gateway.Config) (gateway.Gateway, error) {
	return p, ctx.Err()
}

func (p *FakeLLM) Release(gateway.Gateway) error { return nil }

func (p *FakeLLM) Evaluate(ctx context.Context, r *decision.Request) (*decision.Response, error) {
	if p.DecisionHandler != nil {
		return p.DecisionHandler(ctx, r)
	}

	return nil, errors.New("unscripted decision")
}

type Turn struct{ fake *FakeLLM }

func (p *FakeLLM) NextTurn() Turn { return Turn{p} }

func (t Turn) Handle(h Handler) {
	p := t.fake
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = append(p.queue, h)
}

func (t Turn) Reply(chunks ...string) {
	t.Handle(func(ctx context.Context, r *llm.Request) (llm.StreamResponse, error) {
		return textStream(ctx, r, chunks)
	})
}

func (t Turn) Fail(err error) {
	t.Handle(func(context.Context, *llm.Request) (llm.StreamResponse, error) { return nil, err })
}

func (t Turn) CallTool(name string, args map[string]any) {
	t.Handle(func(_ context.Context, r *llm.Request) (llm.StreamResponse, error) {
		return func(yield func(message.AssistantChunk, error) bool) {
			yield(
				message.AssistantChunk{
					ID:    uuid.NewString(),
					Model: r.Model,
					Content: []message.Block{
						&message.ToolCall{
							ID:   fmt.Sprint(t.fake.nextID.Add(1)),
							Name: name,
							Args: args,
						},
					},
					Done: true,
				},
				nil,
			)
		}, nil
	})
}

func (p *FakeLLM) Name() string { return "fake" }

func (p *FakeLLM) ListProfiles() []profile.Profile { return nil }

func (p *FakeLLM) profile(id string) (profile.Profile, bool) {
	prof, ok := p.Profiles[id]
	return prof, ok
}

func (p *FakeLLM) SearchProfiles(string) []profile.Profile { return nil }

func (p *FakeLLM) OverrideProfile(string, profile.Profile) {}

func (p *FakeLLM) Stream(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	data, err := json.Marshal(req.Messages)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.history = append(p.history, req.Model+": "+string(data))

	fn := p.Handler

	call, _ := scope.From(ctx)
	if len(p.queue) > 0 && call.Purpose != api.PurposeTitle {
		fn = p.queue[0]
		p.queue = p.queue[1:]
	}
	p.mu.Unlock()

	if fn != nil {
		return fn(ctx, req)
	}

	return textStream(ctx, req, []string{"Hello", " from ", "daemon!"})
}

func textStream(ctx context.Context, req *llm.Request, chunks []string) (llm.StreamResponse, error) {
	respID := uuid.NewString()

	return func(yield func(message.AssistantChunk, error) bool) {
		for i, text := range chunks {
			if err := ctx.Err(); err != nil {
				yield(message.AssistantChunk{}, err)
				return
			}

			ch := message.AssistantChunk{
				ID:    respID,
				Model: req.Model,
				Content: []message.Block{
					&message.TextBlock{Text: text},
				},
				Done: i == len(chunks)-1,
			}
			if !yield(ch, nil) {
				return
			}
		}
	}, nil
}

func (g *FakeLLM) LLM(ctx context.Context, model models.Model, cfg llm.ModelConfig) (*llm.Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return llm.NewModel(g, string(model.ID), &cfg)
}

func (g *FakeLLM) Decision(_ context.Context, m models.Model, _ llm.ModelConfig) (*decision.Model, error) {
	return decision.NewModel(g, m.ID.Name(), nil)
}

func (g *FakeLLM) Embedding(context.Context, models.Model) (*embedding.Model, error) {
	return nil, gateway.ErrUnsupportedCapability
}

func (g *FakeLLM) ListProviders() []gateway.ProviderInfo {
	return g.Providers
}

func (g *FakeLLM) ListModels(_ context.Context, provider string) ([]profile.Profile, bool, error) {
	models, ok := g.Models[provider]
	return models, ok, nil
}

func (g *FakeLLM) GetProfileContext(_ context.Context, id string) (profile.Profile, bool) {
	return g.GetProfile(id)
}

func (g *FakeLLM) GetProfile(qualifiedID string) (profile.Profile, bool) {
	id := models.ID(qualifiedID)
	if prof, found := g.profile(id.Name()); found {
		return prof, true
	}

	return g.profile(string(id))
}

func (g *FakeLLM) Quota(context.Context, models.Model) (*api.ModelQuota, error) {
	return nil, nil
}

func (g *FakeLLM) QuotaSnapshots(context.Context) (*api.QuotaSnapshotResponse, error) {
	return &api.QuotaSnapshotResponse{}, nil
}

func (g *FakeLLM) QuotaCapable(models.Model) bool { return false }

func (g *FakeLLM) Close() error { return nil }
