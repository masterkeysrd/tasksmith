package session_test

import (
	"context"
	"errors"
	"iter"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

type recordingPublisher struct {
	discardPublisher
	mu    sync.Mutex
	quota []api.QuotaUpdatedEvent
}

func (p *recordingPublisher) Publish(topic string, event broker.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if e, ok := event.(api.QuotaUpdatedEvent); ok && topic == api.SessionStreamTopic(e.SessionID) {
		p.quota = append(p.quota, e)
	}
}

type quotaGateway struct {
	session.Gateway
	reads    int
	gate     chan struct{}
	canceled bool
	err      error
}

func (g *quotaGateway) Quota(ctx context.Context, _ models.Model) (*api.ModelQuota, error) {
	g.reads++
	if g.gate != nil {
		select {
		case <-ctx.Done():
			g.canceled = true
			return nil, ctx.Err()
		case <-g.gate:
		}
	}

	if g.err != nil {
		return nil, g.err
	}

	return &api.ModelQuota{
		Model:    "pool/free",
		Provider: "pool",
		Buckets:  []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.92}},
	}, nil
}

type quotaProfile struct{}

func (quotaProfile) GetProfile(string) (profile.Profile, bool) { return profile.Profile{}, false }
func (quotaProfile) QuotaCapable(m models.Model) bool          { return m.ID.Name() == "free" }

func quotaConfig(t *testing.T, model string, gw *quotaGateway, pub *recordingPublisher) session.Config {
	t.Helper()
	cfg := sessionConfig(t)
	reg := warp.NewRegistry(nil)
	provider := &warp.ModelProvider{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindModelProvider,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "pool"},
		Spec:       warp.ModelProviderSpec{Type: "fake", Models: []warp.ProviderModel{{ID: "free"}, {ID: "priced"}}},
	}
	reg.Set(provider.QualifiedName(), provider)

	cat, err := models.Build(workspace.NewCatalog(reg, cfg.WorkDir, cfg.WorkDir), quotaProfile{})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Catalog = func() session.ModelCatalog { return cat }
	cfg.Session.Model = model
	cfg.Gateway = func() session.Gateway { return gw }
	cfg.Publisher = pub

	return cfg
}

type quotaMetrics struct {
	metrics.Service
	usage api.UsageGroup
}

func (m *quotaMetrics) TurnUsage(context.Context, ...string) (api.UsageGroup, error) {
	return m.usage, nil
}
func (m *quotaMetrics) Record(context.Context, metrics.Record) error { return nil }

func TestSessionQuotaOnTurnCompletion(t *testing.T) {
	for _, tc := range []struct {
		name         string
		model        string
		duration     time.Duration
		fail         bool
		cancel       bool
		closeSession bool
		calls        int
		summaries    int
		allQuota     bool
	}{
		{name: "fast", model: "pool/free", calls: 1},
		{name: "long all quota", model: "pool/free", duration: 8 * time.Second, calls: 1, summaries: 1, allQuota: true},
		{name: "long mixed", model: "pool/free", duration: 8 * time.Second, calls: 1, summaries: 1},
		{name: "priced", model: "pool/priced", duration: 8 * time.Second, summaries: 1},
		{name: "rate limited", model: "pool/free", fail: true, calls: 1, summaries: 1},
		{name: "context canceled during read", model: "pool/free", cancel: true, calls: 1},
		{name: "close during read", model: "pool/free", cancel: true, closeSession: true, calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				gw := &quotaGateway{gate: make(chan struct{})}
				pub := &recordingPublisher{}
				cfg := quotaConfig(t, tc.model, gw, pub)

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				cfg.Context = ctx

				usage := api.UsageGroup{Calls: 2, QuotaCalls: 1}
				if tc.allQuota {
					usage.QuotaCalls = usage.Calls
				}
				cfg.Metrics = &quotaMetrics{usage: usage}
				cfg.Harness = scriptedHarness{stream: func(_ context.Context, in harness.Input) iter.Seq2[any, error] {
					return func(yield func(any, error) bool) {
						if !yield(in.Message, nil) {
							return
						}
						time.Sleep(tc.duration)

						if tc.fail {
							yield(nil, errors.New("status 429: rate limit exceeded"))
							return
						}
						yield(harness.Completed{Message: message.NewAssistantText("done")}, nil)
					}
				}}

				s := openSession(t, cfg)
				if err := s.Send(t.Context(), api.SendRequest{Content: "hello"}); err != nil {
					t.Fatal(err)
				}

				if err := s.Wait(t.Context()); (err != nil) != tc.fail {
					t.Fatalf("Wait = %v", err)
				}
				synctest.Wait()

				if tc.closeSession {
					if err := s.Close(); err != nil {
						t.Fatal(err)
					}
				} else if tc.cancel {
					cancel()
				}
				synctest.Wait()
				close(gw.gate)
				synctest.Wait()

				if gw.reads != tc.calls || gw.canceled != tc.cancel {
					t.Fatalf("reads=%d canceled=%t", gw.reads, gw.canceled)
				}

				expected := tc.calls
				if tc.cancel {
					expected = 0
				}

				if len(pub.quota) != expected {
					t.Fatalf("quota events = %v, want %d", pub.quota, expected)
				}

				for _, e := range pub.quota {
					if e.SessionID != s.ID || e.Quota.Model != tc.model || len(e.Quota.Buckets) != 1 ||
						e.Quota.Buckets[0].RemainingFraction != 0.92 {
						t.Fatalf("quota event = %+v", e)
					}
				}

				entries, err := s.Timeline.List(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				count := 0

				for _, e := range entries {
					if e.TurnCompleted != nil {
						count++

						if e.TurnCompleted.QuotaBilled != tc.allQuota {
							t.Fatalf("summary = %+v", e.TurnCompleted)
						}
					}
				}

				if count != tc.summaries {
					t.Errorf("turn summaries = %d, want %d", count, tc.summaries)
				}
			})
		})
	}
}

func TestSessionQuotaPublishesErrorEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gw := &quotaGateway{
			err: errs.E(
				errs.Unauthorized,
				api.ErrCodeProviderAuthExpired,
				errs.Details{
					"quota_error_kind":   string(api.QuotaErrorAuth),
					"quota_error_action": string(api.QuotaActionSignIn),
				},
				`Authentication for provider "pool" has expired.`,
			),
		}
		pub := &recordingPublisher{}
		cfg := quotaConfig(t, "pool/free", gw, pub)
		cfg.Harness = scriptedHarness{stream: func(_ context.Context, in harness.Input) iter.Seq2[any, error] {
			return func(yield func(any, error) bool) {
				if !yield(in.Message, nil) {
					return
				}
				yield(harness.Completed{Message: message.NewAssistantText("done")}, nil)
			}
		}}

		s := openSession(t, cfg)
		if err := s.Send(t.Context(), api.SendRequest{Content: "hello"}); err != nil {
			t.Fatal(err)
		}

		if err := s.Wait(t.Context()); err != nil {
			t.Fatalf("Wait = %v", err)
		}
		synctest.Wait()

		if len(pub.quota) != 1 {
			t.Fatalf("quota events = %d, want 1", len(pub.quota))
		}

		ev := pub.quota[0]
		if ev.Quota.Model != "pool/free" || ev.Error == nil {
			t.Fatalf("quota event = %+v, want model pool/free with Error", ev)
		}

		if ev.Error.Kind != api.QuotaErrorAuth || ev.Error.Action != api.QuotaActionSignIn {
			t.Fatalf("quota event error = %+v", ev.Error)
		}
	})
}
