package mcp_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/mcp"
	"github.com/masterkeysrd/warp"
)

type oauthTestServer struct {
	srv         *httptest.Server
	endpoint    string
	rejectToken atomic.Bool
	lastAuth    atomic.Value
}

func newOAuthTestServer(t *testing.T, withIssuer bool) *oauthTestServer {
	t.Helper()

	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	ts := &oauthTestServer{
		srv:      srv,
		endpoint: srv.URL + "/mcp",
	}

	metadata := func(path string, doc map[string]any) {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")

			if err := json.NewEncoder(w).Encode(doc); err != nil {
				t.Error(err)
			}
		})
	}

	metadata("/.well-known/oauth-protected-resource", map[string]any{
		"resource":              ts.endpoint,
		"authorization_servers": []string{srv.URL},
	})
	metadata("/.well-known/oauth-authorization-server", map[string]any{
		"authorization_response_iss_parameter_supported": withIssuer,
		"issuer":                           srv.URL,
		"authorization_endpoint":           srv.URL + "/authorize",
		"token_endpoint":                   srv.URL + "/token",
		"response_types_supported":         []string{"code"},
		"code_challenge_methods_supported": []string{"S256"},
	})

	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("code") != "pasted-code" {
			http.Error(w, "wrong code", http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"test-token","token_type":"Bearer"}`))
	})

	handler := resourceHandler()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		authHeader := r.Header.Get("Authorization")
		ts.lastAuth.Store(authHeader)

		if ts.rejectToken.Load() || authHeader != "Bearer test-token" {
			challenge := `Bearer resource_metadata="` + srv.URL + `/.well-known/oauth-protected-resource"`
			w.Header().Set("WWW-Authenticate", challenge)
			w.WriteHeader(http.StatusUnauthorized)

			return
		}

		handler.ServeHTTP(w, r)
	})

	return ts
}

func callbackFlow(t *testing.T, name string) (*mcp.Manager, url.Values, string) {
	t.Helper()

	ts := newOAuthTestServer(t, name == "issuer")
	def := remoteDef(name, ts.endpoint, func(d *warp.MCP) {
		d.Spec.Auth = &warp.ProviderAuth{
			Type:  "oauth2",
			OAuth: &warp.ProviderAuthOAuth{ClientID: "test-client"},
		}
	})

	mgr, _, _ := workspaceManager(t, def)

	flow, err := mgr.AuthenticateMCP(t.Context(), name)
	if err != nil || flow.Status != api.MCPStatusAuthRequired {
		t.Fatalf("AuthenticateMCP = %+v, %v", flow, err)
	}

	authURL, err := url.Parse(flow.AuthURL)
	if err != nil {
		t.Fatal(err)
	}

	query := authURL.Query()
	if query.Get("state") == "" || query.Get("redirect_uri") == "" {
		t.Fatalf("missing callback parameters: %s", authURL)
	}

	if server := statusOf(mgr, name); server == nil || server.Status != flow.Status || server.AuthURL != flow.AuthURL {
		t.Fatalf("pending flow: %+v", server)
	}

	return mgr, query, ts.srv.URL
}

func TestCallbackPastes(t *testing.T) {
	for _, form := range []string{"full", "issuer", "query", "parameters", "fragment", "bare", "denied"} {
		t.Run(form, func(t *testing.T) {
			t.Parallel()

			name := "notes"
			if form == "issuer" {
				name = "issuer"
			}

			mgr, q, issuer := callbackFlow(t, name)

			for paste, want := range map[string]string{
				"   ":                 "paste the redirect URL",
				q.Get("redirect_uri"): "carries no authorization code",
				"?state=x":            "carries no authorization code",
			} {
				err := mgr.SubmitMCPAuthCallback(t.Context(), name, paste)
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("invalid paste %q: %v", paste, err)
				}
			}

			params := "code=pasted-code&state=" + url.QueryEscape(q.Get("state"))
			paste := q.Get("redirect_uri") + "?" + params

			switch form {
			case "issuer":
				paste += "&iss=" + url.QueryEscape(issuer)
			case "query":
				paste = "?" + params
			case "parameters":
				paste = params
			case "fragment":
				paste = q.Get("redirect_uri") + "#" + params
			case "bare":
				paste = "  pasted-code  "
			case "denied":
				paste = q.Get("redirect_uri") + "?error=access_denied"
			}

			results := make(chan error, 8)
			for range cap(results) {
				go func() { results <- mgr.SubmitMCPAuthCallback(t.Context(), name, paste) }()
			}

			successes := 0

			for range cap(results) {
				if <-results == nil {
					successes++
				}
			}

			if successes != 1 {
				t.Fatalf("accepted %d pastes, want one", successes)
			}

			if form == "bare" || form == "denied" {
				want := "state"
				if form == "denied" {
					want = "access_denied"
				}

				server := waitCallbackError(t, mgr, name, want)
				if server.Status != api.MCPStatusAuthRequired {
					t.Fatalf("failed callback status = %q, want %q", server.Status, api.MCPStatusAuthRequired)
				}

				if server.AuthURL != "" {
					t.Fatalf("failed callback must clear stale AuthURL, got %q", server.AuthURL)
				}

				// Starting a fresh authorization after a failed callback must create
				// a new active flow and accept a valid paste on that new flow.
				retry, err := mgr.AuthenticateMCP(t.Context(), name)
				if err != nil || retry.Status != api.MCPStatusAuthRequired || retry.AuthURL == "" {
					t.Fatalf("retry AuthenticateMCP = %+v, %v", retry, err)
				}

				retryURL, err := url.Parse(retry.AuthURL)
				if err != nil {
					t.Fatal(err)
				}

				retryPaste := "code=pasted-code&state=" + url.QueryEscape(retryURL.Query().Get("state"))
				if err := mgr.SubmitMCPAuthCallback(t.Context(), name, retryPaste); err != nil {
					t.Fatalf("SubmitMCPAuthCallback on retry flow: %v", err)
				}

				waitForStatus(t, mgr, name, api.MCPStatusConnected)
			} else {
				waitForStatus(t, mgr, name, api.MCPStatusConnected)
			}

			if err := mgr.SubmitMCPAuthCallback(t.Context(), name, "code=late"); err == nil ||
				!strings.Contains(err.Error(), name) {
				t.Fatalf("late paste after completion = %v, want rejection naming %q", err, name)
			}
		})
	}
}

func waitCallbackError(t *testing.T, mgr *mcp.Manager, name, want string) api.MCPServer {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s := statusOf(mgr, name)
		if s != nil && strings.Contains(strings.ToLower(s.Error), want) {
			return *s
		}

		time.Sleep(10 * time.Millisecond)
	}

	t.Fatalf("missing %q: %+v", want, statusOf(mgr, name))

	return api.MCPServer{}
}

func TestBrowserCallback(t *testing.T) {
	cases := []struct {
		name        string
		serverName  string
		failure     string
		description string
	}{
		{
			name:       "success",
			serverName: "<img src=x>",
		},
		{
			name:        "denied_with_description",
			serverName:  "<img src=x>",
			failure:     "access_denied",
			description: "user said <no>",
		},
		{
			name:       "whitespace_error_omits_details",
			serverName: "<img src=x>",
			failure:    " ",
		},
		{
			name:       "error_code_without_description",
			serverName: "<img src=x>",
			failure:    "invalid_grant",
		},
		{
			name:       "escaped_error_code",
			serverName: "<img src=x>",
			failure:    `err"><script>x`,
		},
		{
			name:       "unnamed_server_fallback",
			serverName: "   ",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			mgr, q, _ := callbackFlow(t, tc.serverName)

			params := url.Values{
				"code":  {"pasted-code"},
				"state": {q.Get("state")},
			}
			if tc.failure != "" {
				params.Set("error", tc.failure)
			}

			if tc.description != "" {
				params.Set("error_description", tc.description)
			}

			resp, err := http.Get(q.Get("redirect_uri") + "?" + params.Encode())
			if err != nil {
				t.Fatal(err)
			}

			defer func() { _ = resp.Body.Close() }()

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}

			page := string(body)
			status := http.StatusOK

			wants := []string{
				"<svg xmlns",
				`viewBox="0 0 240 160"`,
				`rel="icon" type="image/svg+xml" href="data:image/svg+xml,`,
				"#2ac3de",
				"#1abc9c",
				"#ff5f5f",
				"@media (prefers-color-scheme: light)",
				"#16161e",
				"#1a1b26",
				"#c0caf5",
				"#9aa5ce",
			}

			if strings.TrimSpace(tc.serverName) == "" {
				wants = append(wants, "<strong>MCP server</strong>")
			} else {
				wants = append(wants, "&lt;img src=x&gt;")
			}

			if tc.failure == "" {
				wants = append(
					wants,
					"Authentication Complete",
					"You can close this tab and return to your terminal.",
					`onclick="window.close()"`,
					"Close Window",
					"Return to TaskSmith in your terminal to continue.",
					"#9ece6a",
				)

				if strings.TrimSpace(tc.serverName) != "" {
					wants = append(wants, "Connected <strong>&lt;img src=x&gt;</strong> to TaskSmith.")
				}

				if strings.Contains(page, "Authentication Failed") {
					t.Fatal("failure heading on success")
				}

				waitForStatus(t, mgr, tc.serverName, api.MCPStatusConnected)
			} else {
				status = http.StatusBadRequest

				wants = append(wants, "Authentication Failed", "#f7768e")

				switch tc.failure {
				case " ":
					if strings.Contains(page, `<div class="details">`) {
						t.Errorf("empty error details block must be omitted:\n%s", page)
					}
				case "invalid_grant":
					wants = append(wants, "<code>invalid_grant</code>")

					if strings.Contains(page, "<span>") {
						t.Errorf("error code alone must not render a description span:\n%s", page)
					}
				case `err"><script>x`:
					wants = append(wants, "&lt;script&gt;")

					if strings.Contains(page, "<script>") {
						t.Fatalf("error code echoed unescaped markup:\n%s", page)
					}
				default:
					wants = append(wants, "<code>"+tc.failure+"</code>")
				}

				if tc.description != "" {
					wants = append(wants, "<span>user said &lt;no&gt;</span>")
				}

				waitCallbackError(t, mgr, tc.serverName, "authorization was rejected")
			}

			if resp.StatusCode != status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, status)
			}

			if got := resp.Header.Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Fatalf("Content-Type = %q, want text/html; charset=utf-8", got)
			}

			if got := resp.Header.Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", got)
			}

			if strings.TrimSpace(tc.serverName) != "" && strings.Contains(page, tc.serverName) {
				t.Fatalf("callback page echoed unescaped server name:\n%s", page)
			}

			for _, want := range wants {
				if !strings.Contains(page, want) {
					t.Errorf("page missing %q", want)
				}
			}

			_, uri, ok := strings.Cut(page, `href="data:image/svg+xml,`)
			uri, _, _ = strings.Cut(uri, `"`)

			if !ok ||
				strings.ContainsAny(uri, "<>#\"\n") ||
				!strings.Contains(uri, "%3C") ||
				!strings.Contains(uri, "%3E") ||
				!strings.Contains(uri, "%23") ||
				!strings.Contains(uri, "'") {
				t.Fatalf("invalid embedded icon: %q", uri)
			}

			if err := mgr.SubmitMCPAuthCallback(t.Context(), tc.serverName, "another-code"); err == nil {
				t.Fatal("paste succeeded after browser redirect")
			}
		})
	}
}

func TestSubmitMCPAuthCallbackExplainsWhenNothingIsWaiting(t *testing.T) {
	mgr := newManager(t, "https://mcp.example.invalid/mcp", &warp.ProviderAuth{Type: "oauth2"})

	err := mgr.SubmitMCPAuthCallback(t.Context(), "notes", "code=abc")
	if err == nil || !strings.Contains(err.Error(), "/mcp auth notes") {
		t.Fatalf("paste before authorization = %v, want guidance to start authorization", err)
	}

	err = mgr.SubmitMCPAuthCallback(t.Context(), "absent", "code=abc")
	if !errors.Is(err, mcp.ErrServerNotFound) {
		t.Fatalf("unknown server = %v, want not found", err)
	}

	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := mgr.SubmitMCPAuthCallback(t.Context(), "notes", "code=abc"); !errors.Is(err, mcp.ErrManagerClosed) {
		t.Fatalf("paste after Close = %v, want ErrManagerClosed", err)
	}
}
