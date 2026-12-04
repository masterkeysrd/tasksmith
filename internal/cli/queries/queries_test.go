package queries_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestFetchQuotaSnapshots(t *testing.T) {
	st := testStore(t, func(req *http.Request) (string, error) {
		if req.URL.Path != "/v1/quotas" {
			return "", fmt.Errorf("unexpected request: %s", req.URL)
		}

		return `{"providers":[{"provider":"pool","models":{"pool/a":["5h"]},
			"buckets":{"5h":{"id":"5h","remaining_fraction":0.5}}}]}`, nil
	})
	view := kitex.FC("Quotas", func(kitex.NoProps) kitex.Node {
		snap := queries.UseUsage(queries.ScopeQuotas, "", "", nil).Data.Quotas
		if snap == nil || len(snap.Providers) != 1 {
			return kitex.Text("waiting")
		}

		provider := snap.Providers[0]
		bucket := provider.Buckets[first(provider.Models["pool/a"])]

		return kitex.Textf("%s %s %.1f", provider.Provider, bucket.ID, bucket.RemainingFraction)
	})
	app := testutils.NewApp(t, controller.Provider(st, view()), 60, 4)
	app.WaitFor(func(s string) bool { return strings.Contains(s, "pool 5h 0.5") })
}

func first[T any](items []T) T {
	if len(items) == 0 {
		var zero T
		return zero
	}

	return items[0]
}

func TestInvalidateToolsAcrossAgents(t *testing.T) {
	var generation atomic.Int32
	st := testStore(t, func(req *http.Request) (string, error) {
		agent := req.URL.Query().Get("agent")
		return fmt.Sprintf(`[{"name":"%s-%d"}]`, agent, generation.Load()), nil
	})
	view := kitex.FC("Tools", func(kitex.NoProps) kitex.Node {
		cache := queries.UseCache()
		a := first(queries.UseTools("a").Data).Name
		b := first(queries.UseTools("b").Data).Name
		ready := a == "a-0" && b == "b-0"
		kitex.UseEffect(func() {
			if ready {
				generation.Store(1)
				queries.InvalidateTools(cache, st.Client())
			}
		}, ready)

		return kitex.Textf("%s %s", a, b)
	})
	app := testutils.NewApp(t, controller.Provider(st, view()), 60, 4)
	app.WaitFor(func(s string) bool { return strings.Contains(s, "a-1 b-1") })
}

func TestKeyIsolation(t *testing.T) {
	responses := map[string]string{
		"/v1/models":                        `[{"id":"model"}]`,
		"/v1/agents":                        `[{"name":"agent"}]`,
		"/v1/sessions":                      `[{"id":"session"}]`,
		"/v1/workspace/rules":               `[{"name":"rule"}]`,
		"/v1/permissions":                   `{"project":{"allow":["permission"]}}`,
		"/v1/sandbox":                       `{"restricted":true}`,
		"/v1/sessions/x/changes":            `[{"path":"changed"}]`,
		"/v1/sessions/x":                    `{"id":"child"}`,
		"/v1/sessions/x/timeline":           `[]`,
		"/v1/sessions/x/tasks/x/output":     "output",
		"/v1/health":                        `{"version":"healthy"}`,
		"/v1/workspace/providers":           `[{"name":"provider"}]`,
		"/v1/providers":                     `[{"name":"preset"}]`,
		"/v1/workspace/providers/x/catalog": `[{"id":"catalog"}]`,
		"/v1/workspace/model-aliases":       `[{"model":"alias"}]`,
		"/v1/metrics/query":                 `{"rows":[{"count":7}]}`,
		"/v1/usage":                         `{"scope":"global"}`,
	}
	st := testStore(t, func(req *http.Request) (string, error) {
		switch req.URL.Path {
		case "/v1/workspace/tools":
			return fmt.Sprintf(`[{"name":%q}]`, "tool-"+req.URL.Query().Get("agent")), nil
		case "/v1/sessions/x/diff":
			return fmt.Sprintf(`{"diff":%q}`, "diff-"+req.URL.Query().Get("path")), nil
		}

		body, ok := responses[req.URL.Path]
		if !ok {
			return "", fmt.Errorf("unexpected request: %s", req.URL)
		}

		return body, nil
	})
	st.SetSession(&api.Session{ID: "x"})
	workspace := kitex.FC("Workspace", func(kitex.NoProps) kitex.Node {
		models := queries.UseModels()
		agents := queries.UseAgents()
		sessions := queries.UseSessions()
		rules := queries.UseRules()
		a := queries.UseTools("a")
		b := queries.UseTools("b")
		permissions := queries.UsePermissions()
		sandbox := queries.UseSandbox()

		return kitex.Textf("%s %s %s %s %s %s %s restricted=%t", first(models.Data).ID, first(agents.Data).Name,
			first(sessions.Data).ID, first(rules.Data).Name, first(a.Data).Name, first(b.Data).Name,
			first(permissions.Data.Project.Allow), sandbox.Data.Restricted)
	})
	session := kitex.FC("Session", func(kitex.NoProps) kitex.Node {
		changes := queries.UseChanges("x")
		a := queries.UseChangeDiff("x", "a")
		b := queries.UseChangeDiff("x", "b")
		detail := queries.UseSubagentDetail("x")
		output := queries.UseTaskOutput("x")
		health := queries.UseDaemonHealth("x")

		if detail.Data.Session == nil || health.Data == nil {
			return kitex.Text("waiting for session")
		}

		return kitex.Textf("%s %s %s %s %s %s", first(changes.Data).Path, a.Data, b.Data,
			detail.Data.Session.ID, output.Data, health.Data.Version)
	})
	providers := kitex.FC("Providers", func(kitex.NoProps) kitex.Node {
		list := queries.UseProviders()
		presets := queries.UseProviderPresets(st.Client())
		catalog := queries.UseProviderCatalog(st.Client(), "x")
		editor := queries.UseModelAliases()
		assignments := queries.UseAliasAssignments()

		return kitex.Textf("%s %s %s %s %s %s", first(list.Data).Name, first(presets.Data).Name,
			first(catalog.Data).ID, first(editor.Data.Providers).Name, first(editor.Data.Aliases).Model,
			first(assignments.Data).Model)
	})
	metrics := kitex.FC("Metrics", func(kitex.NoProps) kitex.Node {
		since := func(time.Time) time.Time { return time.Time{} }
		stats := queries.UseStats(queries.ScopeGlobal, "", "all", since)
		usage := queries.UseUsage(queries.ScopeGlobal, api.UsageGroupByModel, "all", since)

		if stats.Data == nil {
			return kitex.Text("waiting for stats")
		}

		return kitex.Textf("stats=%d usage=%s", first(stats.Data.Summary.Rows).Count, usage.Data.Summary.Scope)
	})
	view := kitex.Box.Style(style.S().FlexDirection(style.FlexColumn),
		kitex.Box(kitex.BoxProps{}, workspace()),
		kitex.Box(kitex.BoxProps{}, session()),
		kitex.Box(kitex.BoxProps{}, providers()),
		kitex.Box(kitex.BoxProps{}, metrics()),
	)
	app := testutils.NewApp(t, controller.Provider(st, view), 100, 8)
	app.WaitFor(func(s string) bool {
		return strings.Contains(s, "model agent session rule tool-a tool-b permission restricted=true") &&
			strings.Contains(s, "changed diff-a diff-b child output healthy") &&
			strings.Contains(s, "provider preset catalog provider alias alias") &&
			strings.Contains(s, "stats=7 usage=global")
	})
}

func TestStatsRefetchInterval(t *testing.T) {
	var requests atomic.Int32

	st := testStore(t, func(*http.Request) (string, error) {
		return fmt.Sprintf(`{"rows":[{"count":%d}]}`, requests.Add(1)), nil
	})
	view := kitex.FC("PollingStats", func(kitex.NoProps) kitex.Node {
		since := func(time.Time) time.Time { return time.Time{} }

		stats := queries.UseStats(queries.ScopeGlobal, "", "all", since, 20*time.Millisecond)
		if stats.Data == nil {
			return kitex.Text("waiting")
		}

		return kitex.Textf("refetched=%t", first(stats.Data.Summary.Rows).Count > 1)
	})
	app := testutils.NewApp(t, controller.Provider(st, view()), 60, 4)
	app.WaitFor(func(s string) bool { return strings.Contains(s, "refetched=true") })
}

func TestNilClientDisablesHooks(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)
	view := kitex.FC("Disabled", func(kitex.NoProps) kitex.Node {
		models := queries.UseModels()
		output := queries.UseTaskOutput("task")
		save := queries.UseDeleteSession()
		kitex.UseEffect(func() { save.Mutate("session") })

		return kitex.Textf("fetching=%t unavailable=%t", models.IsFetching || output.IsFetching,
			errors.Is(save.Error, queries.ErrClientUnavailable))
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
		rules := queries.UseRules()
		main := queries.UseTools("main")
		reviewer := queries.UseTools("reviewer")
		missing := queries.UseTools("missing")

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
				tools := queries.UseTools(tc.agent)
				save := queries.UseSetToolEnabled(nil, nil)
				ready := len(tools.Data) == 1
				kitex.UseEffect(func() {
					if ready {
						save.Mutate(queries.ToolToggle{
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
					errors.Is(save.Error, queries.ErrToolListingRefresh))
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
		output := queries.UseTaskOutput("task")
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
		case "/v1/workspace/providers":
			return `[{"name":"previous"}]`, nil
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
		aliases := queries.UseModelAliases()
		models := queries.UseModels()
		assignments := queries.UseAliasAssignments()
		save := queries.UseAssignModelAliases(func(api.AssignModelAliasesRequest, error) {})
		ready := len(models.Data) != 0 && len(assignments.Data) == 1 && len(aliases.Data.Providers) == 1
		kitex.UseEffect(func() {
			if ready {
				save.Mutate(api.AssignModelAliasesRequest{Provider: "updated"})
			}
		}, ready)

		if !ready {
			return kitex.Text("waiting")
		}

		return kitex.Textf("%s %s %s", models.Data[0].ID, aliases.Data.Providers[0].Name, assignments.Data[0].Model)
	})
	app := testutils.NewApp(t, controller.Provider(st, view()), 80, 4)
	app.WaitFor(func(s string) bool { return strings.Contains(s, "model-2 updated assigned") })

	if got := aliasReads.Load(); got != 2 {
		t.Fatalf("alias reads = %d, want 2 initial reads", got)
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
				list := queries.UseProviders()
				toggle := queries.UseSetProviderEnabled()
				update := queries.UseUpdateProviderModels()
				create := queries.UseCreateProvider(st.Client())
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
						toggle(queries.ProviderToggle{Name: "old", Enabled: true}, done)
					case "models":
						update(queries.ProviderModels{Name: "old"}, done)
					case "create":
						p := queries.ProviderCreate{Request: api.CreateProviderRequest{Name: "new"}}

						r, err := create(t.Context(), p)
						if err != nil {
							setNote(err.Error())
							return
						}

						setNote(r.Provider.Name + r.Verdict)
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
		restart := queries.UseRestartMCPServer(func(name string, server api.MCPServer, err error) {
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
