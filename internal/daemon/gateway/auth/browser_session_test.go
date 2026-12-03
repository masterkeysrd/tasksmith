package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"golang.org/x/oauth2"
)

type browserTestTokenSource func() (*oauth2.Token, error)

func (f browserTestTokenSource) Token() (*oauth2.Token, error) { return f() }

func TestBrowserSessionReloadsExternalRotation(t *testing.T) {
	root := auth.CredentialsDir(t.TempDir())

	built := 0
	factory := func(_ context.Context, account *string, _ func(string) error) (oauth2.TokenSource, error) {
		built++

		return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: *account}), nil
	}
	name := func(s string) string { return s }
	store := auth.NewBrowserSessionStore(root, "test", name, factory)
	external := auth.NewBrowserSessionStore(root, "test", name, factory)

	if err := external.Save("first"); err != nil {
		t.Fatal(err)
	}

	source, err := store.TokenSource()
	if err != nil {
		t.Fatal(err)
	}

	if err := external.Save("second"); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		token, err := source.Token()
		if err != nil || token.AccessToken != "second" {
			t.Fatalf("rotated token: %v, %v", token, err)
		}
	}

	if built != 2 {
		t.Fatalf("built %d sources, want 2", built)
	}

	if _, err := external.Logout(); err != nil {
		t.Fatal(err)
	}

	if _, err := source.Token(); !errors.Is(err, auth.ErrMissingCredential) {
		t.Fatalf("external logout: %v", err)
	}
}

func TestForceRefreshUsesExternalToken(t *testing.T) {
	root := auth.CredentialsDir(t.TempDir())

	name := func(s string) string { return s }
	factory := func(_ context.Context, account *string, _ func(string) error) (oauth2.TokenSource, error) {
		return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: *account}), nil
	}
	store := auth.NewBrowserSessionStore(root, "test", name, factory, auth.WithBrowserSessionExpire(func(*string) {
		t.Fatal("unexpected forced expiry")
	}))
	peer := auth.NewBrowserSessionStore(root,
		"test",
		name,
		func(_ context.Context, account *string, save func(string) error) (oauth2.TokenSource, error) {
			return browserTestTokenSource(func() (*oauth2.Token, error) {
				if *account == "expired" {
					*account = "refreshed"
					if err := save(*account); err != nil {
						return nil, err
					}
				}

				return &oauth2.Token{AccessToken: *account}, nil
			}), nil
		},
		auth.WithBrowserSessionExpire(func(account *string) {
			*account = "expired"
		}),
	)

	if err := store.Save("initial"); err != nil {
		t.Fatal(err)
	}

	source, err := store.TokenSource()
	if err != nil {
		t.Fatal(err)
	}

	initial, err := source.Token()
	if err != nil {
		t.Fatal(err)
	}

	if err := peer.Save("replacement"); err != nil {
		t.Fatal(err)
	}

	replacement, err := source.ForceRefresh(t.Context(), initial.AccessToken)
	if err != nil || replacement.AccessToken != "replacement" {
		t.Fatalf("after external Save: %v, %v", replacement, err)
	}

	peerSource, err := peer.TokenSource()
	if err != nil {
		t.Fatal(err)
	}

	if peerRefreshed, err := peerSource.ForceRefresh(
		t.Context(),
		replacement.AccessToken,
	); err != nil || peerRefreshed.AccessToken != "refreshed" {
		t.Fatalf("peer ForceRefresh: %v, %v", peerRefreshed, err)
	}

	refreshed, err := source.ForceRefresh(t.Context(), replacement.AccessToken)
	if err != nil || refreshed.AccessToken != "refreshed" {
		t.Fatalf("after peer refresh: %v, %v", refreshed, err)
	}
}

func TestBrowserSessionSharesRefreshAndRevokesOldSources(t *testing.T) {
	testutils.SetupXDG(t, "tasksmith-browser-session-test")

	store := auth.NewBrowserSessionStore("",
		"test-provider",
		func(account string) string { return account },
		func(_ context.Context, account *string, save func(string) error) (oauth2.TokenSource, error) {
			return browserTestTokenSource(func() (*oauth2.Token, error) {
				refreshed := *account + "-refreshed"
				if err := save(refreshed); err != nil {
					return nil, err
				}

				return &oauth2.Token{AccessToken: refreshed}, nil
			}), nil
		},
	)
	if err := store.Save("initial"); err != nil {
		t.Fatal(err)
	}

	revision := store.CredentialRevision()
	if revision == "" {
		t.Fatal("saved registration has no revision")
	}

	first, err := store.TokenSource()
	if err != nil {
		t.Fatal(err)
	}

	if token, err := first.Token(); err != nil || token.AccessToken != "initial-refreshed" {
		t.Fatalf("refresh returned %+v, %v", token, err)
	}

	savedAccount, err := store.LoadAccount()
	if err != nil || savedAccount != "initial-refreshed" || store.CredentialRevision() != revision {
		t.Fatalf("refresh persisted account %q, revision %q, error %v", savedAccount, store.CredentialRevision(), err)
	}

	if account, ok := store.Account(); !ok || account != savedAccount {
		t.Fatalf("account reported %q, %v", account, ok)
	}

	if second, err := store.TokenSource(); err != nil || second != first {
		t.Fatalf("refresh rebuilt the shared token source: %v", err)
	}

	if err := store.Save("replacement"); err != nil {
		t.Fatal(err)
	}

	if _, err := first.Token(); !errors.Is(err, auth.ErrMissingCredential) {
		t.Fatalf("old source after reauthorization: %v", err)
	}

	if _, err := first.ForceRefresh(t.Context(), savedAccount); !errors.Is(err, auth.ErrMissingCredential) {
		t.Fatalf("old source refresh after reauthorization: %v", err)
	}

	replacement, err := store.TokenSource()
	if err != nil {
		t.Fatal(err)
	}

	if deleted, err := store.Logout(); err != nil || !deleted {
		t.Fatalf("logout returned %v, %v", deleted, err)
	}

	if _, err := replacement.ForceRefresh(t.Context(), "replacement"); !errors.Is(err, auth.ErrMissingCredential) {
		t.Fatalf("replacement source refresh after sign-out: %v", err)
	}

	if _, err := replacement.Token(); !errors.Is(err, auth.ErrMissingCredential) {
		t.Fatalf("replacement source after sign-out: %v", err)
	}
}
