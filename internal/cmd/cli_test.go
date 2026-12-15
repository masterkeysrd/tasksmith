package cmd

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestResolveExitQuota(t *testing.T) {
	sess := &api.Session{
		ID: "s1",
		Model: &api.Model{
			ID:          "antigravity/gemini-pro",
			Provider:    "antigravity",
			QuotaBilled: true,
		},
	}

	t.Run("surfaces auth error when no reading and on stale cached reading", func(t *testing.T) {
		c, err := client.New("test.sock", client.WithCWD("."), client.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				body, _ := json.Marshal(api.Error{
					Kind:    api.ErrKindUnauthorized,
					Code:    api.ErrCodeProviderAuthExpired,
					Message: `Authentication for provider "antigravity" has expired.`,
					Details: map[string]any{
						"quota_error_kind":   string(api.QuotaErrorAuth),
						"quota_error_action": string(api.QuotaActionSignIn),
					},
				})

				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(string(body))),
				}, nil
			}),
		}))
		if err != nil {
			t.Fatal(err)
		}

		cached := &api.ModelQuota{
			Model:   "antigravity/gemini-pro",
			Buckets: []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.9}},
		}

		quota, qErr := resolveExitQuota(t.Context(), c, sess, cached, nil)
		if quota != nil || qErr == nil || qErr.Kind != api.QuotaErrorAuth || qErr.Action != api.QuotaActionSignIn {
			t.Fatalf("resolveExitQuota = (%+v, %+v), want nil quota and sign_in auth error", quota, qErr)
		}
	})

	t.Run("falls back to cached reading on transient failure but surfaces error when uncached", func(t *testing.T) {
		c, err := client.New("test.sock", client.WithCWD("."), client.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				body, _ := json.Marshal(api.Error{
					Kind:    api.ErrKindUnavailable,
					Code:    api.ErrCodeQuotaUnavailable,
					Message: "Quota request timed out.",
					Details: map[string]any{
						"quota_error_kind":   string(api.QuotaErrorNetwork),
						"quota_error_action": string(api.QuotaActionRetry),
					},
				})

				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(string(body))),
				}, nil
			}),
		}))
		if err != nil {
			t.Fatal(err)
		}

		cached := &api.ModelQuota{
			Model:   "antigravity/gemini-pro",
			Buckets: []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.9}},
		}

		quota, qErr := resolveExitQuota(t.Context(), c, sess, cached, nil)
		if quota == nil || qErr != nil {
			t.Fatalf("with cached reading: got (%+v, %+v), want cached fallback", quota, qErr)
		}

		quota, qErr = resolveExitQuota(t.Context(), c, sess, nil, nil)
		if quota != nil || qErr == nil || qErr.Kind != api.QuotaErrorNetwork || qErr.Action != api.QuotaActionRetry {
			t.Fatalf("without cached reading: got (%+v, %+v), want network retry error", quota, qErr)
		}
	})

	t.Run("fresh reading clears prior cached error", func(t *testing.T) {
		c, err := client.New("test.sock", client.WithCWD("."), client.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				body, _ := json.Marshal(api.ModelQuota{
					Model:   "antigravity/gemini-pro",
					Buckets: []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.72}},
				})

				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(string(body))),
				}, nil
			}),
		}))
		if err != nil {
			t.Fatal(err)
		}

		quota, qErr := resolveExitQuota(t.Context(), c, sess, nil, &api.QuotaError{
			Kind:    api.QuotaErrorNetwork,
			Message: "Quota request timed out.",
		})
		if qErr != nil || quota == nil || len(quota.Buckets) != 1 {
			t.Fatalf("fresh reading: got (%+v, %+v), want live quota without error", quota, qErr)
		}
	})
}
