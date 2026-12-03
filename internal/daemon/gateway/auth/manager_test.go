package auth_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"golang.org/x/oauth2"
)

type managerFakeOAuthDriver struct {
	tokenURL string
	account  string
}

func (d managerFakeOAuthDriver) OAuthConfig() *oauth2.Config {
	return &oauth2.Config{
		ClientID:     "fake-client",
		ClientSecret: "fake-secret",
		RedirectURL:  "http://localhost:0/callback",
		Scopes:       []string{"openid"},
		Endpoint: oauth2.Endpoint{
			AuthURL:  "https://authorize.invalid/authorize",
			TokenURL: d.tokenURL,
		},
	}
}

func (d managerFakeOAuthDriver) ExtractAccount(*oauth2.Token) string { return d.account }

type managerFakeBrowserDriver struct {
	label     string
	account   string
	signedIn  bool
	revision  string
	authorize func(context.Context) (func() (string, error), error)
	logout    func() (bool, error)
	closeWait <-chan struct{}
	closeErr  error
	closed    atomic.Int32
}

func (d *managerFakeBrowserDriver) LoginLabel() string {
	if d.label != "" {
		return d.label
	}

	return "Fake browser sign-in"
}

func (d *managerFakeBrowserDriver) Authorize(ctx context.Context) (func() (string, error), error) {
	return d.authorize(ctx)
}

func (d *managerFakeBrowserDriver) Account() (string, bool)    { return d.account, d.signedIn }
func (d *managerFakeBrowserDriver) CredentialRevision() string { return d.revision }
func (d *managerFakeBrowserDriver) Logout() (bool, error) {
	if d.logout != nil {
		return d.logout()
	}

	return false, nil
}

func (d *managerFakeBrowserDriver) Close() error {
	d.closed.Add(1)

	if d.closeWait != nil {
		<-d.closeWait
	}

	return d.closeErr
}

func TestManagerCloseBoundsConcurrentDrivers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)

		first := &managerFakeBrowserDriver{closeWait: release}
		second := &managerFakeBrowserDriver{closeWait: release}
		m := auth.NewManager(auth.ManagerConfig{
			BrowserDrivers: map[string]auth.BrowserOAuthDriver{"first": first, "second": second},
		})
		done := make(chan error, 1)

		go func() { done <- m.Close() }()

		select {
		case err := <-done:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Close returned %v, want timeout", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Close blocked on stalled drivers")
		}

		if first.closed.Load() != 1 || second.closed.Load() != 1 {
			t.Fatal("both drivers must start closing before either is released")
		}
	})
}

func awaitChannel[T any](t *testing.T, ch <-chan T, operation string) T {
	t.Helper()

	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", operation)
		var zero T

		return zero
	}
}

func TestManagerPKCELifecycleAndQueries(t *testing.T) {
	testutils.SetupXDG(t, "tasksmith-auth-manager-test")

	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(
			[]byte(
				`{"access_token":"fresh-access","refresh_token":"fresh-refresh","token_type":"Bearer",` +
					`"expires_in":3600}`,
			),
		)
	}))
	defer tokenSrv.Close()

	var authHooks atomic.Int32
	browser := &managerFakeBrowserDriver{
		label:    "Continue with Fake",
		account:  "browser@example.test",
		signedIn: true,
		revision: "rev-1",
		closeErr: errors.New("browser close failed"),
	}
	mgr := auth.NewManager(auth.ManagerConfig{
		OnAuthenticated: func(context.Context) { authHooks.Add(1) },
		OAuthDrivers: map[string]auth.OAuthDriver{
			"pkce": managerFakeOAuthDriver{tokenURL: tokenSrv.URL, account: "pkce@example.test"},
		},
		BrowserDrivers: map[string]auth.BrowserOAuthDriver{
			"browser": browser,
		},
	})

	if !mgr.HasOAuth("pkce") || !mgr.HasOAuth("browser") || mgr.HasOAuth("unknown") {
		t.Fatal("unexpected HasOAuth results")
	}

	if mgr.IsCanonicalBrowserOnly("pkce") || !mgr.IsCanonicalBrowserOnly("browser") {
		t.Fatal("unexpected IsCanonicalBrowserOnly results")
	}

	if mgr.LoginLabel("browser") != "Continue with Fake" || mgr.LoginLabel("pkce") != "" {
		t.Fatal("unexpected LoginLabel results")
	}

	if acct, ok := mgr.Account(
		auth.ProviderRef{Name: "browser", Type: "browser"},
	); !ok ||
		acct != "browser@example.test" {
		t.Fatalf("browser Account = (%q, %t)", acct, ok)
	}

	if rev := mgr.CredentialRevision(auth.ProviderRef{Name: "browser", Type: "browser"}); rev != "rev-1" {
		t.Fatalf("browser CredentialRevision = %q", rev)
	}

	ctx := t.Context()
	if _, err := mgr.Complete(ctx, "pkce", "code=early"); !errors.Is(err, auth.ErrNoFlowInProgress) {
		t.Fatalf("Complete before Start = %v, want ErrNoFlowInProgress", err)
	}

	if _, err := mgr.Complete(ctx, "browser", "code=x"); !errors.Is(err, auth.ErrBrowserHostOnly) {
		t.Fatalf("Complete browser driver = %v, want ErrBrowserHostOnly", err)
	}

	if _, err := mgr.Start(ctx, "unknown"); !errors.Is(err, auth.ErrUnsupportedProvider) {
		t.Fatalf("Start unknown = %v, want ErrUnsupportedProvider", err)
	}

	started, err := mgr.Start(ctx, "pkce")
	if err != nil || started.Status != "authorizing" ||
		!strings.HasPrefix(started.AuthURL, "https://authorize.invalid/authorize?") {
		t.Fatalf("Start(pkce) = %+v, %v", started, err)
	}
	state, _, _ := strings.Cut(strings.SplitN(started.AuthURL, "state=", 2)[1], "&")

	done, err := mgr.Complete(ctx, "pkce", "http://localhost:0/callback?code=the-code&state="+state)
	if err != nil || done.Status != "authenticated" || done.Account != "pkce@example.test" {
		t.Fatalf("Complete(pkce) = %+v, %v", done, err)
	}

	if authHooks.Load() != 1 {
		t.Fatalf("OnAuthenticated calls = %d, want 1", authHooks.Load())
	}

	if acct, ok := mgr.Account(auth.ProviderRef{Name: "pkce", Type: "pkce"}); !ok || acct != "pkce@example.test" {
		t.Fatalf("pkce Account after Complete = (%q, %t)", acct, ok)
	}

	if rev := mgr.CredentialRevision(auth.ProviderRef{Name: "pkce", Type: "pkce"}); rev == "" || rev == "missing" {
		t.Fatalf("pkce CredentialRevision after Complete = %q", rev)
	}

	deleted, err := mgr.Logout(auth.ProviderRef{Name: "pkce", Type: "pkce"})
	if err != nil || !deleted {
		t.Fatalf("Logout(pkce) = (%t, %v), want (true, nil)", deleted, err)
	}

	if _, ok := mgr.Account(auth.ProviderRef{Name: "pkce", Type: "pkce"}); ok {
		t.Fatal("pkce account still present after Logout")
	}

	if err := mgr.Close(); !errors.Is(err, browser.closeErr) || browser.closed.Load() != 1 {
		t.Fatalf("Close() = %v (closed=%d), want %v", err, browser.closed.Load(), browser.closeErr)
	}
}

func TestManagerFlowCancellationKeepsOutcome(t *testing.T) {
	testutils.SetupXDG(t, "tasksmith-auth-keepoutcome-test")

	var exchanges atomic.Int32

	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exchanges.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"a","refresh_token":"r","token_type":"Bearer","expires_in":3600}`))
	}))
	defer tokenSrv.Close()

	driver := managerFakeOAuthDriver{tokenURL: tokenSrv.URL, account: "keep@example.com"}
	mgr := auth.NewManager(auth.ManagerConfig{
		OAuthDrivers:   map[string]auth.OAuthDriver{"keepoutcome": driver},
		BrowserDrivers: map[string]auth.BrowserOAuthDriver{},
	})
	t.Cleanup(func() { _ = mgr.Close() })

	ctx := t.Context()

	snap, err := mgr.Start(ctx, "keepoutcome")
	if err != nil {
		t.Fatalf("beginPKCEFlow: %v", err)
	}
	state, _, _ := strings.Cut(strings.SplitN(snap.AuthURL, "state=", 2)[1], "&")

	callback := "code=code&state=" + state
	for range 2 {
		if _, err := mgr.Complete(ctx, "keepoutcome", callback); err != nil {
			t.Fatal(err)
		}
	}

	if exchanges.Load() != 1 {
		t.Fatalf("exchanges = %d, want 1", exchanges.Load())
	}

	got, err := mgr.Status("keepoutcome")
	if err != nil {
		t.Fatal(err)
	}

	if got.Status != "authenticated" || got.Account != "keep@example.com" || got.Error != "" {
		t.Fatalf("flow after late listener failure = %+v, want authenticated/keep@example.com", got)
	}

	deleted, err := mgr.Logout(auth.ProviderRef{Name: "keepoutcome", Type: "keepoutcome"})
	if err != nil || !deleted {
		t.Fatalf("Logout = (%t, %v), want (true, nil)", deleted, err)
	}
}

func TestLogoutDuringManualExchange(t *testing.T) {
	testutils.SetupXDG(t, "pkce-race")
	entered := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"old","token_type":"Bearer"}`))
	}))
	defer server.Close()
	defer unblock()

	driver := managerFakeOAuthDriver{tokenURL: server.URL, account: "old"}
	mgr := auth.NewManager(auth.ManagerConfig{OAuthDrivers: map[string]auth.OAuthDriver{"pkce": driver}})

	started, err := mgr.Start(t.Context(), "pkce")
	if err != nil {
		t.Fatal(err)
	}
	state, _, _ := strings.Cut(strings.SplitN(started.AuthURL, "state=", 2)[1], "&")
	done := make(chan error, 1)

	go func() {
		_, err := mgr.Complete(t.Context(), "pkce", "http://localhost/callback?code=test&state="+state)
		done <- err
	}()

	awaitChannel(t, entered, "manual exchange")

	if _, err := mgr.Logout(auth.ProviderRef{Name: "pkce", Type: "pkce"}); err != nil {
		t.Fatal(err)
	}
	unblock()

	if err := awaitChannel(
		t,
		done,
		"manual completion",
	); err == nil ||
		auth.NewCredentialStore("").HasProviderToken("pkce") {
		t.Fatal("stale manual exchange survived logout", err)
	}
}

func TestManagerBrowserAuthBlockedCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const provider, other = "blocked-browser-commit", "other-browser-auth"
		ctx := t.Context()
		firstCtx := make(chan context.Context, 1)
		commitEntered := make(chan struct{})
		commitFinished := make(chan struct{})
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		t.Cleanup(unblock)

		var callCount atomic.Int32
		var notifications atomic.Int32
		nextCommit := make(chan struct{})
		unblockNext := sync.OnceFunc(func() { close(nextCommit) })
		t.Cleanup(unblockNext)

		var mgr *auth.Manager
		mgr = auth.NewManager(auth.ManagerConfig{
			OnAuthenticated: func(context.Context) {
				if snap, err := mgr.Status(provider); err != nil || snap.Status != "authorizing" {
					t.Errorf("Status(provider) during OnAuthenticated = %+v, %v; want authorizing", snap, err)
				}

				notifications.Add(1)
			},
			OAuthDrivers: map[string]auth.OAuthDriver{},
			BrowserDrivers: map[string]auth.BrowserOAuthDriver{
				provider: &managerFakeBrowserDriver{
					authorize: func(ctx context.Context) (func() (string, error), error) {
						if callCount.Add(1) == 1 {
							firstCtx <- ctx

							return func() (string, error) {
								defer close(commitFinished)
								close(commitEntered)
								<-release

								return "old@example.test", nil
							}, nil
						}

						return func() (string, error) {
							select {
							case <-commitFinished:
								<-nextCommit
								return "new@example.test", nil
							default:
								return "", errors.New("replacement commit overlapped the first commit")
							}
						}, nil
					},
				},
				other: &managerFakeBrowserDriver{
					authorize: func(context.Context) (func() (string, error), error) {
						return func() (string, error) { return "other@example.test", nil }, nil
					},
					logout: func() (bool, error) { return true, nil },
				},
			},
		})
		t.Cleanup(func() { _ = mgr.Close() })

		if snap, err := mgr.Start(ctx, provider); err != nil || snap.Status != "authorizing" {
			t.Fatalf("Start(provider) = %+v, %v", snap, err)
		}
		awaitChannel(t, commitEntered, "first commit entry")

		if snap, err := mgr.Status(provider); err != nil || snap.Status != "authorizing" {
			t.Fatalf("Status(provider) = %+v, %v", snap, err)
		}

		if snap, err := mgr.Start(ctx, other); err != nil || snap.Status != "authorizing" {
			t.Fatalf("Start(other) = %+v, %v", snap, err)
		}
		synctest.Wait()

		if snap, err := mgr.Status(other); err != nil || snap.Status != "authenticated" {
			t.Fatalf("Status(other) = %+v, %v", snap, err)
		}

		if deleted, err := mgr.Logout(auth.ProviderRef{Name: other, Type: other}); err != nil || !deleted {
			t.Fatalf("Logout(other) = %t, %v", deleted, err)
		}

		if snap, err := mgr.Start(ctx, provider); err != nil || snap.Status != "authorizing" {
			t.Fatalf("replacement Start(provider) = %+v, %v", snap, err)
		}

		awaitChannel(t, (<-firstCtx).Done(), "replaced flow cancellation")
		mgr.RecordFailure(provider, auth.HealthInvalid, "new", "newer failure")
		unblock()
		synctest.Wait()

		if health, ok := mgr.Health(provider, "new"); !ok || health.Reason != "newer failure" {
			t.Fatalf("stale flow cleared health: %+v", health)
		}

		if got := notifications.Load(); got != 1 {
			t.Fatalf("notifications = %d, want only other provider", got)
		}
		unblockNext()
		synctest.Wait()

		if _, ok := mgr.Health(provider, "new"); ok {
			t.Fatal("accepted flow did not clear health")
		}

		if got := notifications.Load(); got != 2 {
			t.Fatalf("notifications = %d, want both accepted flows", got)
		}

		if out, err := mgr.Status(
			provider,
		); err != nil || out.Status != "authenticated" ||
			out.Account != "new@example.test" {
			t.Fatalf("replacement flow = %+v; want authenticated as new@example.test", out)
		}
	})
}

func TestManagerBrowserAuthStartDuringLogout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const provider = "blocked-browser-logout"
		ctx := t.Context()
		logoutEntered := make(chan struct{})
		logoutFinished := make(chan struct{})
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		t.Cleanup(unblock)

		mgr := auth.NewManager(auth.ManagerConfig{
			OAuthDrivers: map[string]auth.OAuthDriver{},
			BrowserDrivers: map[string]auth.BrowserOAuthDriver{
				provider: &managerFakeBrowserDriver{
					authorize: func(context.Context) (func() (string, error), error) {
						return func() (string, error) {
							select {
							case <-logoutFinished:
								return "new@example.test", nil
							default:
								return "", errors.New("commit overlapped credential deletion")
							}
						}, nil
					},
					logout: func() (bool, error) {
						defer close(logoutFinished)
						close(logoutEntered)
						<-release

						return true, nil
					},
				},
			},
		})
		t.Cleanup(func() { _ = mgr.Close() })

		logoutDone := make(chan error, 1)

		go func() {
			_, err := mgr.Logout(auth.ProviderRef{Name: provider, Type: provider})
			logoutDone <- err
		}()
		awaitChannel(t, logoutEntered, "logout entry")

		if snap, err := mgr.Status(provider); err != nil || snap.Status != "idle" {
			t.Fatalf("Status during logout = %+v, %v", snap, err)
		}

		if snap, err := mgr.Start(ctx, provider); err != nil || snap.Status != "authorizing" {
			t.Fatalf("Start during logout = %+v, %v", snap, err)
		}

		if snap, err := mgr.Status(provider); err != nil || snap.Status != "authorizing" {
			t.Fatalf("Status after Start = %+v, %v", snap, err)
		}
		unblock()

		if err := awaitChannel(t, logoutDone, "logout completion"); err != nil {
			t.Fatalf("logout: %v", err)
		}
		synctest.Wait()

		if out, err := mgr.Status(
			provider,
		); err != nil || out.Status != "authenticated" ||
			out.Account != "new@example.test" {
			t.Fatalf("flow started during logout = %+v; want authenticated as new@example.test", out)
		}
	})
}

func TestManagerBrowserAuthDiscardsResultAfterLogout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const provider = "stale-browser-flow"
		release := make(chan struct{})
		committed := false
		mgr := auth.NewManager(auth.ManagerConfig{
			OAuthDrivers: map[string]auth.OAuthDriver{},
			BrowserDrivers: map[string]auth.BrowserOAuthDriver{
				provider: &managerFakeBrowserDriver{
					authorize: func(context.Context) (func() (string, error), error) {
						<-release

						return func() (string, error) {
							committed = true
							return "signed-in@example.test", nil
						}, nil
					},
				},
			},
		})
		t.Cleanup(func() { _ = mgr.Close() })

		resp, err := mgr.Start(t.Context(), provider)
		if err != nil || resp.Status != "authorizing" || resp.AuthURL != "" {
			close(release)
			t.Fatalf("Start = %+v, %v", resp, err)
		}

		deleted, err := mgr.Logout(auth.ProviderRef{Name: provider, Type: provider})
		close(release)
		synctest.Wait()

		if err != nil || deleted {
			t.Fatalf("Logout = %t, %v; want false, nil", deleted, err)
		}

		if committed {
			t.Fatal("a canceled browser flow committed the registration")
		}
	})
}

func (*managerFakeBrowserDriver) OpenClient() (auth.BrowserLease, error) {
	return auth.BrowserLease{}, auth.ErrMissingCredential
}
