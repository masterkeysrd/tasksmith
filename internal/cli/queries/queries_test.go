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
	"time"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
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
		sessionsKey{}, rulesKey{}, toolsKey{agent: "a"}, toolsKey{agent: "b"},
		modelsKey{}, agentsKey{}, permissionsKey{}, sandboxKey{},
		changesListKey{"x"}, changeDiffKey{"x", "a"}, changeDiffKey{"x", "b"},
		subagentTimelineKey{"x"}, taskOutputKey{"x"}, daemonHealthKey{"x"},
		workspaceProvidersKey{}, providerPresetsKey{}, providerCatalogKey{}, modelAliasesKey{},
		aliasAssignmentsKey{}, statsKey{}, usageKey{},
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
	st := controller.New()
	t.Cleanup(st.Close)
	view := kitex.FC("Disabled", func(kitex.NoProps) kitex.Node {
		models := UseModels()
		output := UseTaskOutput("task")
		save := UseDeleteSession()
		kitex.UseEffect(func() { save.Mutate("session") })

		return kitex.Textf("fetching=%t unavailable=%t", models.IsFetching || output.IsFetching,
			errors.Is(save.Error, ErrClientUnavailable))
	})
	app := testutils.NewApp(t, controller.Provider(st, view()), 60, 4)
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

func testStore(t *testing.T, respond transport) *controller.Controller {
	t.Helper()

	c, err := client.New(
		"test.sock",
		client.WithCWD(t.TempDir()),
		client.WithHTTPClient(&http.Client{Transport: respond}),
	)
	if err != nil {
		t.Fatal(err)
	}

	st := controller.New()
	t.Cleanup(st.Close)
	st.SetClient(c)

	return st
}

func TestWorkspaceListings(t *testing.T) {
	st := testStore(t, func(req *http.Request) (string, error) {
		switch req.URL.Path {
		case "/v1/workspace/rules":
			return `[{"name":"workspace-rule"}]`, nil
		case "/v1/workspace/tools":
			agent := req.URL.Query().Get("agent")
			switch agent {
			case "missing":
				return "", errors.New("unknown agent")
			case "":
				return `[{"name":"unclassified"}]`, nil
			default:
				return fmt.Sprintf(`[{"name":%q}]`, agent), nil
			}
		default:
			return "", fmt.Errorf("unexpected path %s", req.URL.Path)
		}
	})
	view := kitex.FC("WorkspaceListings", func(kitex.NoProps) kitex.Node {
		rules := UseRules()
		main := UseTools("main")
		reviewer := UseTools("reviewer")
		missing := UseTools("missing")

		if len(rules.Data) != 1 ||
			len(main.Data) != 1 ||
			len(reviewer.Data) != 1 ||
			len(missing.Data) != 1 {
			return kitex.Text("waiting")
		}

		return kitex.Textf("%s %s %s %s",
			rules.Data[0].Name, main.Data[0].Name, reviewer.Data[0].Name, missing.Data[0].Name)
	})
	app := testutils.NewApp(t, controller.Provider(st, view()), 80, 4)
	app.WaitFor(func(s string) bool { return strings.Contains(s, "workspace-rule main reviewer unclassified") })
}

func TestSetToolEnabledRefresh(t *testing.T) {
	for _, tc := range []struct {
		name        string
		agent       string
		failRefresh bool
		want        string
	}{
		{name: "updated cache", agent: "reviewer", want: "enabled=true refreshError=false"},
		{name: "fallback refresh", agent: "missing", want: "enabled=true refreshError=false"},
		{name: "listing failed", agent: "reviewer", failRefresh: true, want: "enabled=false refreshError=true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var patched atomic.Bool
			st := testStore(t, func(req *http.Request) (string, error) {
				switch {
				case req.Method == http.MethodPatch && req.URL.Path == "/v1/workspace/tools/view/enabled":
					patched.Store(true)
					return `[]`, nil
				case req.URL.Path == "/v1/workspace/tools":
					agent := req.URL.Query().Get("agent")
					if agent == "missing" {
						return "", errors.New("unknown agent")
					}

					if tc.failRefresh && patched.Load() {
						return "", errors.New("listing failed")
					}

					if agent != tc.agent && agent != "" {
						return "", fmt.Errorf("unexpected agent %q", agent)
					}

					return fmt.Sprintf(`[{"name":"view","enabled":%t}]`, patched.Load()), nil
				default:
					return "", fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
				}
			})
			view := kitex.FC("ToolToggle", func(kitex.NoProps) kitex.Node {
				tools := UseTools(tc.agent)
				save := UseSetToolEnabled(nil, nil)
				ready := len(tools.Data) == 1
				kitex.UseEffect(func() {
					if ready {
						save.Mutate(ToolToggle{
							Name:    "view",
							Agent:   tc.agent,
							Enabled: true,
						})
					}
				}, ready)

				if !ready {
					return kitex.Text("waiting")
				}

				return kitex.Textf("enabled=%t refreshError=%t", tools.Data[0].Enabled,
					errors.Is(save.Error, ErrToolListingRefresh))
			})
			app := testutils.NewApp(t, controller.Provider(st, view()), 80, 4)
			app.WaitFor(func(s string) bool { return strings.Contains(s, tc.want) })
		})
	}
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
	app := testutils.NewApp(t, controller.Provider(st, view()), 80, 4)
	app.WaitFor(func(s string) bool { return strings.Contains(s, "matches=true") })
}

func TestAssignUpdatesAliasesAndInvalidatesModels(t *testing.T) {
	var reads, aliasReads atomic.Int32
	st := testStore(t, func(req *http.Request) (string, error) {
		switch req.URL.Path {
		case "/v1/models":
			return fmt.Sprintf(`[{"id":"model-%d"}]`, reads.Add(1)), nil
		case "/v1/workspace/model-aliases":
			aliasReads.Add(1)
			return `[{"model":"previous"}]`, nil
		case "/v1/workspace/model-aliases/assign":
			return `{"providers":[{"name":"updated"}],"aliases":[{"model":"assigned"}]}`, nil
		default:
			return "", fmt.Errorf("unexpected path %s", req.URL.Path)
		}
	})
	view := kitex.FC("Mutation", func(kitex.NoProps) kitex.Node {
		cache := UseCache()
		models := UseModels()
		assignments := UseAliasAssignments()
		save := UseAssignModelAliases(func(api.AssignModelAliasesRequest, error) {})
		ready := len(models.Data) != 0 && len(assignments.Data) == 1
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

		return kitex.Textf("%s %s %s", models.Data[0].ID, aliases.Providers[0].Name, assignments.Data[0].Model)
	})
	app := testutils.NewApp(t, controller.Provider(st, view()), 80, 4)
	app.WaitFor(func(s string) bool { return strings.Contains(s, "model-2 updated assigned") })

	if got := aliasReads.Load(); got != 1 {
		t.Fatalf("alias reads = %d, want 1", got)
	}
}

func TestProviderMutations(t *testing.T) {
	for _, action := range []string{"enabled", "models", "create"} {
		t.Run(action, func(t *testing.T) {
			var reads atomic.Int32
			st := testStore(t, func(req *http.Request) (string, error) {
				switch req.URL.Path {
				case "/v1/workspace":
					return `{"default_agent":"reviewer"}`, nil
				case "/v1/workspace/providers":
					if req.Method == http.MethodPost {
						return `{"name":"new"}`, nil
					}

					if reads.Add(1) == 1 {
						return `[{"name":"old"}]`, nil
					}

					return `[{"name":"new"}]`, nil
				case "/v1/workspace/providers/old/" + action:
					return `[{"name":"new"}]`, nil
				case "/v1/workspace/providers/new/catalog":
					return `[{"id":"m"}]`, nil
				default:
					return "", fmt.Errorf("unexpected path %s", req.URL.Path)
				}
			})
			view := kitex.FC("ProviderMutation", func(kitex.NoProps) kitex.Node {
				list := UseProviders()
				toggle := UseSetProviderEnabled()
				update := UseUpdateProviderModels()
				create := UseCreateProvider(st.Client())
				note, setNote := kitex.UseState("")
				ready := len(list.Data) == 1 && list.Data[0].Name == "old"
				kitex.UseEffect(func() {
					if !ready {
						return
					}
					done := func(err error) {
						if err != nil {
							setNote(err.Error())
							return
						}
						setNote("saved")
					}

					switch action {
					case "enabled":
						toggle(ProviderToggle{Name: "old", Enabled: true}, done)
					case "models":
						update(ProviderModels{Name: "old"}, done)
					case "create":
						create(
							ProviderCreate{Request: api.CreateProviderRequest{Name: "new"}},
							func(r CreatedProvider, err error) {
								if err != nil {
									setNote(err.Error())
									return
								}
								setNote(r.Provider.Name + r.Verdict)
							},
						)
					}
				}, ready)

				if len(list.Data) == 0 {
					return kitex.Text("waiting")
				}

				return kitex.Textf("%s %s %s", list.Data[0].Name, st.Workspace.Get().DefaultAgent, note())
			})
			app := testutils.NewApp(t, controller.Provider(st, view()), 80, 4)
			want := "new reviewer saved"
			wantReads := int32(1)

			if action == "create" {
				want = "new reviewer new · 1 catalog models visible"
				wantReads = 2
			}
			app.WaitFor(func(s string) bool { return strings.Contains(s, want) })

			if reads.Load() != wantReads {
				t.Errorf("listing reads = %d, want %d", reads.Load(), wantReads)
			}
		})
	}
}

func TestMCPRestartSurvivesViewDismissal(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	results := make(chan string, 1)
	st := testStore(t, func(req *http.Request) (string, error) {
		if strings.HasSuffix(req.URL.Path, "/restart") {
			close(started)

			select {
			case <-req.Context().Done():
				return "", req.Context().Err()
			case <-release:
				return `{"name":"notes"}`, nil
			}
		}

		return `[{"name":"notes"}]`, nil
	})
	view := kitex.FC("Restart", func(kitex.NoProps) kitex.Node {
		restart := UseRestartMCPServer(func(name string, server api.MCPServer, err error) {
			results <- fmt.Sprintf("%s:%s:%v", name, server.Name, err)
		})
		kitex.UseEffect(func() { restart("notes") })

		return kitex.Text("restarting")
	})
	env := testutils.NewEnv(t, 80, 4)
	env.Render(controller.Provider(st, view()))

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("restart not started")
	}
	env.Render(kitex.Text("closed"))
	close(release)

	select {
	case got := <-results:
		if got != "notes:notes:<nil>" {
			t.Fatalf("restart outcome = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("restart did not report after dismissal")
	}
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
