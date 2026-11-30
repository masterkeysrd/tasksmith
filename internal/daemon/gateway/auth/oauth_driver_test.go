package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"golang.org/x/oauth2"
)

type browserOAuthTestCloser struct {
	BrowserOAuthDriver
	closeFunc func() error
}

func (d *browserOAuthTestCloser) Close() error { return d.closeFunc() }

func TestCloseBrowserOAuthDrivers(t *testing.T) {
	oauthDriversMu.Lock()
	original := browserOAuthDrivers
	browserOAuthDrivers = make(map[string]BrowserOAuthDriver)
	oauthDriversMu.Unlock()
	t.Cleanup(func() {
		oauthDriversMu.Lock()
		browserOAuthDrivers = original
		oauthDriversMu.Unlock()
	})

	firstErr := errors.New("first driver close failed")
	secondErr := errors.New("second driver close failed")
	var probeMu sync.Mutex

	calls := make(map[error]int)
	newCloser := func(err error) *browserOAuthTestCloser {
		return &browserOAuthTestCloser{closeFunc: func() error {
			probeMu.Lock()
			defer probeMu.Unlock()

			calls[err]++

			if oauthDriversMu.TryLock() {
				oauthDriversMu.Unlock()
			} else {
				t.Error("driver Close called while the registry was locked")
			}

			return err
		}}
	}

	drivers := map[string]BrowserOAuthDriver{
		"first":  newCloser(firstErr),
		"second": newCloser(secondErr),
		"plain":  struct{ BrowserOAuthDriver }{},
	}
	for name, driver := range drivers {
		RegisterBrowserOAuthDriver(name, driver)
	}

	err := CloseBrowserOAuthDrivers()
	for _, want := range []error{firstErr, secondErr} {
		if calls[want] != 1 || !errors.Is(err, want) {
			t.Errorf("driver error %v: got %d closes and joined error %v", want, calls[want], err)
		}
	}

	for name, want := range drivers {
		if got, ok := GetBrowserOAuthDriver(name); !ok || got != want {
			t.Errorf("registration %q changed after shutdown", name)
		}
	}
}

type refreshOAuthTestDriver struct {
	tokenURL string
}

func (d refreshOAuthTestDriver) OAuthConfig() *oauth2.Config {
	return &oauth2.Config{
		ClientID: "test-client",
		Endpoint: oauth2.Endpoint{
			TokenURL:  d.tokenURL,
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}
}

func (d refreshOAuthTestDriver) AuthCodeOptions() []oauth2.AuthCodeOption { return nil }
func (d refreshOAuthTestDriver) ExtractAccount(*oauth2.Token) string      { return "" }

func TestForcedRefreshAfterReplacement(t *testing.T) {
	testutils.SetupXDG(t, "refresh-race")
	const provider = "refresh-race"
	entered := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)

		select {
		case <-release:
		case <-t.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"stale-result","token_type":"Bearer"}`))
	}))
	t.Cleanup(srv.Close)

	old := &oauth2.Token{AccessToken: "old", RefreshToken: "refresh"}
	if err := SaveProviderToken(provider, old, "old"); err != nil {
		t.Fatal(err)
	}
	source := newRefreshableOAuthTokenSource(t.Context(), provider, refreshOAuthTestDriver{tokenURL: srv.URL})
	done := make(chan error, 1)

	go func() {
		_, err := source.ForceRefresh(t.Context(), "old")
		done <- err
	}()

	awaitChannel(t, entered, "forced refresh")

	mgr := NewManager(ManagerConfig{})
	if _, err := mgr.Logout(provider, provider); err != nil {
		t.Fatal(err)
	}

	if err := SaveProviderToken(provider, &oauth2.Token{AccessToken: "new"}, "replacement"); err != nil {
		t.Fatal(err)
	}
	close(release)

	if err := awaitChannel(t, done, "forced refresh completion"); err == nil {
		t.Fatal("stale refresh succeeded")
	}

	tok, account, err := LoadProviderToken(provider)
	if err != nil || account != "replacement" || tok.AccessToken != "new" {
		t.Fatal("replacement lost", err)
	}
}

func TestRefreshSurvivesConcurrentPKCEStart(t *testing.T) {
	testutils.SetupXDG(t, "refresh-pkce-start")
	const provider = "refresh-pkce-start"

	entered := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)

		select {
		case <-release:
		case <-t.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(
			[]byte(
				`{"access_token":"rotated-access","refresh_token":"rotated-refresh","token_type":"Bearer",` +
					`"expires_in":3600}`,
			),
		)
	}))
	t.Cleanup(srv.Close)

	initial := &oauth2.Token{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		Expiry:       time.Now().Add(-time.Minute),
	}
	if err := SaveProviderToken(provider, initial, "user@example.test"); err != nil {
		t.Fatal(err)
	}

	driver := refreshOAuthTestDriver{tokenURL: srv.URL}
	source := newRefreshableOAuthTokenSource(t.Context(), provider, driver)

	type result struct {
		tok *oauth2.Token
		err error
	}
	done := make(chan result, 1)

	go func() {
		tok, err := source.Token()
		done <- result{tok: tok, err: err}
	}()

	awaitChannel(t, entered, "refresh start")

	// Starting a new PKCE browser flow without committing credentials must not
	// abort an active refresh for the current registration.
	mgr := NewManager(ManagerConfig{})
	t.Cleanup(func() { _ = mgr.Close() })

	if _, err := mgr.beginPKCEFlow(provider, driver); err != nil {
		t.Fatalf("beginPKCEFlow: %v", err)
	}

	close(release)

	res := awaitChannel(t, done, "refresh completion")
	if res.err != nil {
		t.Fatalf("Token() failed during concurrent PKCE start: %v", res.err)
	}

	if res.tok.AccessToken != "rotated-access" {
		t.Fatalf("AccessToken = %q, want rotated-access", res.tok.AccessToken)
	}

	stored, account, err := LoadProviderToken(provider)
	if err != nil {
		t.Fatalf("LoadProviderToken: %v", err)
	}

	if account != "user@example.test" || stored.RefreshToken != "rotated-refresh" {
		t.Fatalf("stored = (%q, %q), want (user@example.test, rotated-refresh)", account, stored.RefreshToken)
	}
}

func TestRefreshableOAuthTokenSourcePreservesAccountWhenIDTokenOmitted(t *testing.T) {
	testutils.SetupXDG(t, "oauth-refresh-account")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "fresh-access-token",
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}))
	defer srv.Close()

	const provider = "refresh-acct-test"

	expired := &oauth2.Token{
		AccessToken:  "stale-access-token",
		RefreshToken: "keep-refresh-token",
		TokenType:    "Bearer",
		Expiry:       time.Now().Add(-time.Hour),
	}
	if err := SaveProviderToken(provider, expired, "alice@example.com"); err != nil {
		t.Fatalf("SaveProviderToken: %v", err)
	}

	ts := newRefreshableOAuthTokenSource(context.Background(), provider, refreshOAuthTestDriver{tokenURL: srv.URL})

	gotTok, err := ts.Token()
	if err != nil {
		t.Fatalf("Token: %v", err)
	}

	if gotTok.AccessToken != "fresh-access-token" {
		t.Fatalf("AccessToken = %q, want fresh-access-token", gotTok.AccessToken)
	}

	reloaded, account, err := LoadProviderToken(provider)
	if err != nil {
		t.Fatalf("LoadProviderToken: %v", err)
	}

	if account != "alice@example.com" {
		t.Fatalf("stored account = %q, want alice@example.com", account)
	}

	if reloaded.AccessToken != "fresh-access-token" || reloaded.RefreshToken != "keep-refresh-token" {
		t.Fatalf("unexpected reloaded token: %+v", reloaded)
	}
}
