package auth_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
)

func TestParseCallbackInput(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "full callback url", raw: "http://localhost:51121/callback?code=abc&state=xyz", wantErr: false},
		{name: "bare query", raw: "code=abc&state=xyz", wantErr: false},
		{name: "fragment params", raw: "http://localhost:51121/callback#code=abc&state=xyz", wantErr: false},
		{name: "empty", raw: "", wantErr: true},
		{name: "url without code", raw: "http://localhost:51121/callback", wantErr: true},
		{name: "query without code", raw: "state=xyz", wantErr: true},
		{name: "provider error", raw: "error=access_denied&state=xyz", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if code := r.FormValue("code"); code != "abc" {
					t.Errorf("code = %q, want abc", code)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"access","token_type":"Bearer"}`))
			}))
			defer srv.Close()

			mgr := auth.NewManager(
				auth.ManagerConfig{
					CredentialsDir: auth.CredentialsDir(t.TempDir()),
					OAuthDrivers:   map[string]auth.OAuthDriver{"test": managerFakeOAuthDriver{tokenURL: srv.URL}},
				},
			)
			defer func() { _ = mgr.Close() }()

			snap, err := mgr.Start(t.Context(), "test")
			if err != nil {
				t.Fatal(err)
			}

			u, err := url.Parse(snap.AuthURL)
			if err != nil {
				t.Fatal(err)
			}

			_, err = mgr.Complete(t.Context(), "test", strings.ReplaceAll(tt.raw, "xyz", u.Query().Get("state")))
			if tt.wantErr {
				if !errors.Is(err, auth.ErrInvalidCallback) {
					t.Fatalf("parseCallbackInput(%q) = %v, want ErrInvalidCallback", tt.raw, err)
				}

				return
			}

			if err != nil {
				t.Fatalf("parseCallbackInput(%q): %v", tt.raw, err)
			}
		})
	}
}
