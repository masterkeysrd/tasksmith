package daemon_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
)

func TestVerifyPresetFromUserEnv(t *testing.T) {
	testutils.SetupXDG(t, "verify-preset")
	t.Setenv("OPENAI_API_KEY", "")

	path, err := xdg.SubConfigDir(".env")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte("OPENAI_API_KEY=user-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := newTestDaemon(t)

	res, err := d.VerifyProvider(t.Context(), api.VerifyProviderRequest{Provider: "openai"})
	if err != nil || !res.Valid {
		t.Fatalf("verify provider: %+v, %v", res, err)
	}
}

func TestVerifyOllamaRejectsInvalidEndpoints(t *testing.T) {
	for _, endpoint := range []string{"file:relative", "gopher://example.org", "http://user@example.org", "http://:80"} {
		res, err := new(daemon.Daemon).VerifyProvider(t.Context(), api.VerifyProviderRequest{
			Provider: "ollama",
			Endpoint: endpoint,
		})
		if err != nil || res.Valid || res.ErrorMessage != "invalid Ollama endpoint" {
			t.Errorf("endpoint %q: response %+v, error %v", endpoint, res, err)
		}
	}
}

func TestInvalidProviderCallback(t *testing.T) {
	testutils.SetupXDG(t, "invalid-callback")
	d := newTestDaemon(t)
	ctx := t.Context()

	if _, err := d.StartProviderAuth(ctx, "antigravity"); err != nil {
		t.Fatal(err)
	}

	req := api.ProviderAuthCallbackRequest{CallbackURL: "?state=missing-code"}

	_, err := d.CompleteProviderAuth(ctx, "antigravity", req)
	if !errors.Is(err, auth.ErrInvalidCallback) {
		t.Fatalf("callback: %v", err)
	}
	assertAPIError(t, "callback", err, errs.Invalid, api.ErrCodeBadRequest)
}

func TestProviderAuthAPIErrorMapping(t *testing.T) {
	testutils.SetupXDG(t, "auth-errors")

	d := newTestDaemon(t)
	for provider, want := range map[string]error{
		"unknown":     auth.ErrUnsupportedProvider,
		"antigravity": auth.ErrNoFlowInProgress,
		"codex":       auth.ErrBrowserHostOnly,
	} {
		_, err := d.CompleteProviderAuth(t.Context(), provider, api.ProviderAuthCallbackRequest{})
		if !errors.Is(err, want) ||
			errs.KindOf(err) != errs.Invalid ||
			errs.CodeOf(err) != api.ErrCodeBadRequest {
			t.Errorf("%s: got %v, want bad_request wrapping %v", provider, err, want)
		}
	}

	_, err := d.LogoutProviderAuth(t.Context(), "")
	if !errors.Is(err, auth.ErrInvalidProviderName) ||
		errs.KindOf(err) != errs.Invalid ||
		errs.CodeOf(err) != api.ErrCodeBadRequest {
		t.Fatalf("logout: %v", err)
	}
}
