package auth_test

import (
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"golang.org/x/oauth2"
)

func TestEvaluateStatusStatic(t *testing.T) {
	m := auth.NewManager(auth.ManagerConfig{CredentialsDir: auth.CredentialsDir(t.TempDir())})
	ref := auth.ProviderRef{Name: "alias", Type: "openai"}
	source := &auth.CredentialSource{Env: "TEST_GATEWAY_CREDENTIAL"}
	t.Setenv(source.Env, "")

	for _, scheme := range []auth.Type{auth.TypeAPIKey, auth.TypeBearer, auth.TypeBasic, auth.TypeOAuth2} {
		cfg := &auth.Config{Type: scheme, Token: source}
		secret := "value"

		if scheme == auth.TypeBasic {
			cfg.Token = nil
			cfg.Username = "user"
			cfg.Password = source
			secret = "user:value"
		}

		if s := m.EvaluateStatus(ref, cfg, nil); s.Available() || !s.Required || s.Present {
			t.Fatalf("missing %s: %+v", scheme, s)
		}

		env := map[string]string{source.Env: "value"}
		m.RecordAuthFailure(ref, auth.HealthInvalid, auth.SecretRevision(secret), "rejected")

		if s := m.EvaluateStatus(ref, cfg, env); s.Available() || !s.Present || s.Health != auth.HealthInvalid {
			t.Fatalf("rejected %s: %+v", scheme, s)
		}

		env[source.Env] = "rotated"
		if s := m.EvaluateStatus(ref, cfg, env); !s.Available() || !s.Present || s.ManagedOAuth {
			t.Fatalf("rotated %s: %+v", scheme, s)
		}
	}

	for _, cfg := range []*auth.Config{nil, {Type: auth.TypeNone}} {
		if s := m.EvaluateStatus(ref, cfg, nil); !s.Available() || s.Required || s.Present {
			t.Errorf("credential-free provider: %+v", s)
		}
	}
}

func TestEvaluateStatusOAuth(t *testing.T) {
	dir := auth.CredentialsDir(t.TempDir())
	m := auth.NewManager(auth.ManagerConfig{CredentialsDir: dir})
	store := auth.NewCredentialStore(dir)
	ref := auth.ProviderRef{Name: "account", Type: "antigravity"}
	cfg := &auth.Config{Type: auth.TypeOAuth2}
	token := &oauth2.Token{AccessToken: "sample"}

	for _, expired := range []bool{false, true} {
		if expired {
			token.Expiry = time.Now().Add(-time.Hour)
		}

		if err := store.SaveProviderToken(ref.Name, token, "member"); err != nil {
			t.Fatal(err)
		}

		s := m.EvaluateStatus(ref, cfg, nil)
		if !s.ManagedOAuth || !s.Present || s.Account != "member" || s.Available() == expired ||
			(s.Health == auth.HealthExpired) != expired {
			t.Fatalf("expired=%v: %+v", expired, s)
		}
	}
}
