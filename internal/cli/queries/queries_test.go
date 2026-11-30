package queries

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestFetchQuotaSnapshots(t *testing.T) {
	snap, err := fetchQuotaSnapshots(context.Background(), quotasTransport{})
	if err != nil {
		t.Fatal(err)
	}

	if snap == nil || len(snap.Providers) != 1 || snap.Providers[0].Provider != "pool" {
		t.Fatalf("snap = %+v, want pool snapshot", snap)
	}
}

func TestKeyIsolation(t *testing.T) {
	t.Parallel()

	keys := []any{
		sessionsKey{}, modelsKey{}, agentsKey{}, permissionsKey{}, sandboxKey{},
		changesListKey{"x"}, changeDiffKey{"x", "a"}, changeDiffKey{"x", "b"},
		subagentTimelineKey{"x"}, taskOutputKey{"x"}, daemonHealthKey{"x"},
		workspaceProvidersKey{}, providerPresetsKey{}, providerCatalogKey{}, modelAliasesKey{},
		statsKey{}, usageKey{},
	}
	cache := wind.NewClient()
	t.Cleanup(cache.Close)

	for i, key := range keys {
		wind.SetQueryData(cache, key, i)
	}

	for i, key := range keys {
		if got, ok := wind.GetQueryData[any, int](cache, key); !ok || got != i {
			t.Errorf("key %#v: got (%d,%v), want %d", key, got, ok, i)
		}
	}
}

func TestNilClientDisablesHooks(t *testing.T) {
	st := store.New()
	t.Cleanup(st.Close)
	view := kitex.FC("Disabled", func(kitex.NoProps) kitex.Node {
		models := UseModels()
		output := UseTaskOutput("task")
		save := UseDeleteSession()
		kitex.UseEffect(func() { save.Mutate("session") })

		return kitex.Textf("fetching=%t unavailable=%t", models.IsFetching || output.IsFetching,
			errors.Is(save.Error, ErrClientUnavailable))
	})
	app := testutils.NewApp(t, store.Provider(st, view()), 60, 4)
	app.WaitFor(func(s string) bool { return strings.Contains(s, "fetching=false unavailable=true") })
}

type transport func(*http.Request) (string, error)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := f(req)
	if err != nil {
		return nil, err
	}

	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func testStore(t *testing.T, respond transport) *store.Store {
	t.Helper()

	c, err := client.New(
		"test.sock",
		client.WithCWD(t.TempDir()),
		client.WithHTTPClient(&http.Client{Transport: respond}),
	)
	if err != nil {
		t.Fatal(err)
	}

	st := store.New()
	t.Cleanup(st.Close)
	st.SetClient(c)

	return st
}

func TestTaskOutputTruncatesStream(t *testing.T) {
	lines := make([]string, 1200)
	for i := range lines {
		lines[i] = fmt.Sprintf("line-%04d", i)
	}

	st := testStore(t, func(req *http.Request) (string, error) {
		if !strings.HasSuffix(req.URL.Path, "/session/tasks/task/output") {
			return "", fmt.Errorf("unexpected path %s", req.URL.Path)
		}

		return strings.Join(lines, "\n"), nil
	})
	st.SetSession(&api.Session{ID: "session"})
	want := strings.Join(lines[len(lines)-50:], "\n")
	view := kitex.FC("Output", func(kitex.NoProps) kitex.Node {
		output := UseTaskOutput("task")
		return kitex.Textf("matches=%t error=%v", output.Data == want, output.Error)
	})
	app := testutils.NewApp(t, store.Provider(st, view()), 80, 4)
	app.WaitFor(func(s string) bool { return strings.Contains(s, "matches=true") })
}

func TestAssignUpdatesAliasesAndInvalidatesModels(t *testing.T) {
	var reads atomic.Int32
	st := testStore(t, func(req *http.Request) (string, error) {
		switch req.URL.Path {
		case "/v1/models":
			return fmt.Sprintf(`[{"id":"model-%d"}]`, reads.Add(1)), nil
		case "/v1/workspace/model-aliases/assign":
			return `{"providers":[{"name":"updated"}]}`, nil
		default:
			return "", fmt.Errorf("unexpected path %s", req.URL.Path)
		}
	})
	view := kitex.FC("Mutation", func(kitex.NoProps) kitex.Node {
		cache := UseCache()
		models := UseModels()
		save := UseAssignModelAliases(func(api.AssignModelAliasesRequest, error) {})
		ready := len(models.Data) != 0
		kitex.UseEffect(func() {
			if ready {
				save.Mutate(api.AssignModelAliasesRequest{Provider: "updated"})
			}
		}, ready)

		aliases, _ := wind.GetQueryData[modelAliasesKey, api.AssignModelAliasesResponse](
			cache,
			modelAliasesKey{st.Client()},
		)
		if !ready || len(aliases.Providers) == 0 {
			return kitex.Text("waiting")
		}

		return kitex.Text(models.Data[0].ID + " " + aliases.Providers[0].Name)
	})
	app := testutils.NewApp(t, store.Provider(st, view()), 80, 4)
	app.WaitFor(func(s string) bool { return strings.Contains(s, "model-2 updated") })
}

type quotasTransport struct{}

func (quotasTransport) GetQuotaSnapshots(context.Context) (*api.QuotaSnapshotResponse, error) {
	return &api.QuotaSnapshotResponse{
		Providers: []api.ProviderQuotaSnapshot{
			{
				Provider: "pool",
				Buckets:  map[string]api.QuotaBucket{"5h": {ID: "5h", RemainingFraction: 0.5}},
				Models:   map[string][]string{"pool/a": {"5h"}},
			},
		},
	}, nil
}
