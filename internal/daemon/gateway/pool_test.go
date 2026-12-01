package gateway_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
)

func TestPoolWithNilAuthObserver(t *testing.T) {
	const token = "fixture-token"

	var accept atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if !accept.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprint(w, `{"error":{"message":"Incorrect API key"}}`)

			return
		}

		_, _ = fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1]}]}`)
	}))
	t.Cleanup(srv.Close)

	mgr := auth.NewManager(auth.ManagerConfig{})
	pool := gateway.NewPool(gateway.WithAuthManager(mgr), gateway.WithAuthObserver(nil))
	t.Cleanup(func() {
		if err := errors.Join(pool.Close(), mgr.Close()); err != nil {
			t.Error(err)
		}
	})

	ref := auth.ProviderRef{Name: "test-provider", Type: "openai"}

	gw, err := pool.Acquire(t.Context(), gateway.Config{
		Providers: []gateway.ProviderConfig{
			{
				Name:     ref.Name,
				Type:     ref.Type,
				Endpoint: srv.URL,
				Auth: &auth.Config{
					Type:  auth.TypeBearer,
					Token: &auth.CredentialSource{Env: "TEST_TOKEN"},
				},
			},
		},
		Env: map[string]string{"TEST_TOKEN": token},
	})
	if err != nil {
		t.Fatal(err)
	}

	model, err := gw.Embedding(t.Context(), models.Model{
		ID:           models.Normalize(ref.Name, "text-embedding-3-small"),
		Capabilities: models.Capabilities{Embedding: new(true)},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = model.EmbedQuery(t.Context(), "hello")
	if authErr, ok := gateway.ClassifyAuthError(err); !ok || authErr.Kind != gateway.AuthErrorInvalid {
		t.Fatalf("EmbedQuery() error = %v, want invalid auth", err)
	}

	revision := auth.SecretRevision(token)
	if health, ok := mgr.Health(ref.Name, revision); ok {
		t.Errorf("auth failure was recorded: %+v", health)
	}

	mgr.RecordAuthFailure(ref, auth.HealthInvalid, revision, "existing failure")
	accept.Store(true)

	if _, err := model.EmbedQuery(t.Context(), "hello"); err != nil {
		t.Fatalf("EmbedQuery() after accepting requests: %v", err)
	}

	if health, ok := mgr.Health(ref.Name, revision); !ok || health.Reason != "existing failure" {
		t.Errorf("auth success changed existing health: %+v, present = %t", health, ok)
	}
}

func TestManagerPoolIsolation(t *testing.T) {
	const kind = providers.ClaudeCodeName
	bin := t.TempDir()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	script := `#!/bin/sh
case "$1 $2" in
 'auth login') exit 0;;
 'auth status')
 printf '%s\n' '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"fixture@example.test"}'
 exit 0;;
 'auth logout')
 root=$(dirname "$CLAUDE_CONFIG_DIR")
 if test -f "$root/block"; then
   touch "$root/entered"
   while test -f "$root/block"; do sleep 0.02; done
 fi
 exit 0;;
esac
exec '` + strings.ReplaceAll(exe, "'", "'\"'\"'") + `' -test.run '^TestClaudeRuntimeFixture$' -- --fixture-claude "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ref := auth.ProviderRef{Name: kind, Type: kind}
	cfg := gateway.Config{
		Providers: []gateway.ProviderConfig{
			{
				Name: kind,
				Type: kind,
				Auth: &auth.Config{Type: auth.TypeOAuth2},
			},
		},
	}
	type daemon struct {
		manager  *auth.Manager
		pool     gateway.Pool
		root     string
		signedIn chan struct{}
	}
	setup := func(account string) daemon {
		t.Helper()
		root := t.TempDir()

		dir := filepath.Join(root, kind)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}

		record := fmt.Sprintf(`{"profile":"account-%s","account":"%s"}`, account, account)
		if err := os.WriteFile(filepath.Join(dir, "active.json"), []byte(record), 0600); err != nil {
			t.Fatal(err)
		}
		signedIn := make(chan struct{}, 1)
		manager := providers.NewAuthManager(
			auth.ManagerConfig{
				CredentialsDir:  auth.CredentialsDir(root),
				OnAuthenticated: func(context.Context) { signedIn <- struct{}{} },
			},
		)
		pool := gateway.NewPool(gateway.WithAuthManager(manager))
		t.Cleanup(func() {
			if err := errors.Join(pool.Close(), manager.Close()); err != nil {
				t.Error(err)
			}
		})

		return daemon{
			manager:  manager,
			pool:     pool,
			root:     dir,
			signedIn: signedIn,
		}
	}
	left := setup("left")
	right := setup("right")
	acquire := func(d daemon) gateway.Gateway {
		t.Helper()

		gw, err := d.pool.Acquire(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}

		return gw
	}
	leftGW := acquire(left)

	rightGW := acquire(right)
	for _, tc := range []struct {
		d       daemon
		account string
		gw      gateway.Gateway
	}{{left, "left", leftGW}, {right, "right", rightGW}} {
		if got, ok := tc.d.manager.Account(ref); !ok || got != tc.account {
			t.Fatalf("account = %q, want %q", got, tc.account)
		}

		if _, ok, err := tc.gw.ListModels(t.Context(), kind); !ok || err != nil {
			t.Fatalf("runtime unavailable: %v", err)
		}
	}
	rev := right.manager.CredentialRevision(ref)
	left.manager.RecordAuthFailure(ref, auth.HealthExpired, rev, "left failure")

	if _, ok := right.manager.OAuthHealth(ref); ok {
		t.Fatal("peer inherited auth failure")
	}

	block := filepath.Join(left.root, "block")
	if err := os.WriteFile(block, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(block) })
	loggedOut := make(chan error, 1)

	go func() {
		_, err := left.manager.Logout(ref)
		loggedOut <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(left.root, "entered")); err == nil {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("local logout did not enter vendor CLI")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if acquire(right) != rightGW || right.manager.CredentialRevision(ref) != rev {
		t.Fatal("blocked logout invalidated peer lease")
	}

	if _, err := right.manager.Start(t.Context(), kind); err != nil {
		t.Fatal(err)
	}

	select {
	case <-right.signedIn:
	case <-time.After(2 * time.Second):
		t.Fatal("peer sign-in waited for another manager's registration lock")
	}

	replacement := acquire(right)
	if replacement == rightGW {
		t.Fatal("sign-in reused stale gateway")
	}

	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}

	if err := <-loggedOut; err != nil {
		t.Fatal(err)
	}

	if acquire(left) == leftGW {
		t.Fatal("logout reused pre-logout gateway")
	}

	if account, ok := left.manager.Account(ref); ok {
		t.Fatalf("retained account %q", account)
	}

	if err := left.manager.Close(); err != nil {
		t.Fatal(err)
	}

	lease, err := right.manager.OpenBrowserClient(kind)
	if err != nil {
		t.Fatal(err)
	}

	if _, ok, err := replacement.ListModels(t.Context(), kind); !ok || err != nil {
		t.Fatalf("peer manager close disrupted runtime: %v", err)
	}

	if err := right.manager.Close(); err != nil {
		t.Fatal(err)
	}

	req := &llm.Request{Model: "fixture", Messages: []message.Message{message.NewUserText("hello")}}
	if _, err := lease.Client.Stream(
		t.Context(),
		req,
	); err == nil ||
		!strings.Contains(err.Error(), "provider is closed") {
		t.Fatalf("owner did not close runtime: %v", err)
	}
}
