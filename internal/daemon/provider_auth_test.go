package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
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
	d := &Daemon{auth: auth.NewManager(auth.ManagerConfig{})}

	res, err := d.VerifyProvider(t.Context(), api.VerifyProviderRequest{Provider: "openai"})
	if err != nil || !res.Valid {
		t.Fatalf("verify provider: %+v, %v", res, err)
	}
}

func TestProviderAuthAPIErrorMapping(t *testing.T) {
	for _, sentinel := range []error{
		auth.ErrUnsupportedProvider,
		auth.ErrInvalidCallback,
		auth.ErrNoFlowInProgress,
		auth.ErrBrowserHostOnly,
		auth.ErrInvalidProviderName,
	} {
		err := providerAuthAPIError(sentinel)

		var apiErr *errs.Error
		if !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindInvalid || apiErr.Code != "bad_request" {
			t.Errorf("providerAuthAPIError(%v) = %v, want 400 bad_request APIError", sentinel, err)
		}
	}
}

func TestVerifyOllamaRejectsInvalidEndpoints(t *testing.T) {
	for _, endpoint := range []string{"file:relative", "gopher://example.org", "http://user@example.org", "http://:80"} {
		res, err := new(Daemon).VerifyProvider(t.Context(), api.VerifyProviderRequest{
			Provider: "ollama",
			Endpoint: endpoint,
		})
		if err != nil || res.Valid || res.ErrorMessage != "invalid Ollama endpoint" {
			t.Errorf("endpoint %q: response %+v, error %v", endpoint, res, err)
		}
	}
}
