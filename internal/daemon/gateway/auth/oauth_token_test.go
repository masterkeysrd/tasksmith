package auth_test

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"golang.org/x/oauth2"
)

func TestProviderTokenLifecycleAndMultiAccount(t *testing.T) {
	store := auth.NewCredentialStore("")
	testutils.SetupXDG(t, "tasksmith-test")
	prov := "testoauth"

	// 1. Initial state: not exists
	if store.HasProviderToken(prov) {
		t.Fatal("expected HasProviderToken to be false initially")
	}

	tok, email, err := store.LoadProviderToken(prov)
	if err == nil || tok != nil {
		t.Fatalf("expected error on load non-existent token, got tok=%v, email=%q, err=%v", tok, email, err)
	}

	// 2. Save first account
	tok1 := &oauth2.Token{
		AccessToken:  "access_token_1",
		RefreshToken: "refresh_token_1",
		TokenType:    "Bearer",
		Expiry:       time.Now().Add(1 * time.Hour).UTC(),
	}
	if err := store.SaveProviderToken(prov, tok1, "alice@example.com"); err != nil {
		t.Fatalf("SaveProviderToken failed: %v", err)
	}

	if !store.HasProviderToken(prov) {
		t.Fatal("expected HasProviderToken to be true after save")
	}

	loadedTok, activeEmail, err := store.LoadProviderToken(prov)
	if err != nil {
		t.Fatalf("LoadProviderToken failed: %v", err)
	}

	if loadedTok.AccessToken != "access_token_1" || activeEmail != "alice@example.com" {
		t.Fatalf("unexpected loaded token: %+v, email: %s", loadedTok, activeEmail)
	}

	// 3. Save second account
	tok2 := &oauth2.Token{
		AccessToken:  "access_token_2",
		RefreshToken: "refresh_token_2",
		TokenType:    "Bearer",
		Expiry:       time.Now().Add(2 * time.Hour).UTC(),
	}
	if err := store.SaveProviderToken(prov, tok2, "bob@example.com"); err != nil {
		t.Fatalf("SaveProviderToken failed for second account: %v", err)
	}

	accounts, active, err := store.ListProviderAccounts(prov)
	if err != nil {
		t.Fatalf("ListProviderAccounts failed: %v", err)
	}

	if len(accounts) != 2 {
		t.Fatalf("expected 2 accounts, got %d", len(accounts))
	}

	if active != "bob@example.com" {
		t.Fatalf("expected active account to be bob@example.com, got %s", active)
	}

	// 4. Switch back to first account
	if err := store.SwitchProviderAccount(prov, "alice@example.com"); err != nil {
		t.Fatalf("SwitchProviderAccount failed: %v", err)
	}

	loadedTok, activeEmail, err = store.LoadProviderToken(prov)
	if err != nil {
		t.Fatalf("LoadProviderToken after switch failed: %v", err)
	}

	if activeEmail != "alice@example.com" || loadedTok.AccessToken != "access_token_1" {
		t.Fatalf("expected alice active with access_token_1, got %s and %s", activeEmail, loadedTok.AccessToken)
	}
}

func TestRegistryReplacementIsPrivateAndPreservesCorruption(t *testing.T) {
	store := auth.NewCredentialStore("")
	testutils.SetupXDG(t, "registry")

	tok := &oauth2.Token{AccessToken: "first"}
	if err := store.SaveProviderToken("registry", tok, "first"); err != nil {
		t.Fatal(err)
	}

	path, err := store.ProviderTokenPath("registry")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	prior, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	// On Windows, Go loads NTFS file IDs lazily on first os.SameFile call.
	// Prime prior before replacement so os.SameFile(prior, after) compares
	// the pre-replacement file ID against the newly renamed file.
	_ = os.SameFile(prior, prior)

	if err := store.SaveProviderToken("registry", tok, "second"); err != nil {
		t.Fatal(err)
	}

	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if os.SameFile(prior, after) || (runtime.GOOS != "windows" && after.Mode().Perm() != 0o600) {
		t.Fatal("expected private atomic replacement")
	}

	if err := os.WriteFile(path, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := store.SaveProviderToken("registry", tok, "third"); err == nil {
		t.Fatal("accepted corrupt registry")
	}

	if data, err := os.ReadFile(path); err != nil || string(data) != "broken" {
		t.Fatal("corruption was overwritten", err)
	}
}

func TestProviderTokenDoesNotCrossAccounts(t *testing.T) {
	store := auth.NewCredentialStore("")
	testutils.SetupXDG(t, "account-test")

	if err := store.SaveProviderToken(
		"test",
		&oauth2.Token{AccessToken: "a", RefreshToken: "refresh-a"},
		"alice",
	); err != nil {
		t.Fatal(err)
	}

	if err := store.SaveProviderToken("test", &oauth2.Token{AccessToken: "b"}, "bob"); err != nil {
		t.Fatal(err)
	}

	tok, account, err := store.LoadProviderToken("test")
	if err != nil || account != "bob" || tok.RefreshToken != "" {
		t.Fatal("new account inherited old credentials", err)
	}
}

func TestExtractEmailFromToken(t *testing.T) {
	// 1. Nil token
	if got := auth.ExtractEmailFromToken(nil); got != "" {
		t.Fatalf("expected empty for nil, got %q", got)
	}

	// 2. Token without id_token
	tokWithoutID := &oauth2.Token{AccessToken: "abc"}
	if got := auth.ExtractEmailFromToken(tokWithoutID); got != "" {
		t.Fatalf("expected empty for missing id_token, got %q", got)
	}

	// 3. Token with valid id_token JWT
	payloadJSON, _ := json.Marshal(map[string]any{
		"email": "developer@example.com",
		"sub":   "12345",
	})
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString(payloadJSON)
	fakeJWT := header + "." + payload + ".fakesignature"

	tokWithID := (&oauth2.Token{AccessToken: "xyz"}).WithExtra(map[string]any{
		"id_token": fakeJWT,
	})

	if got := auth.ExtractEmailFromToken(tokWithID); got != "developer@example.com" {
		t.Fatalf("expected developer@example.com, got %q", got)
	}
}

func TestDeleteProviderToken(t *testing.T) {
	store := auth.NewCredentialStore("")
	t.Run("MissingFileReportsNothingDeleted", func(t *testing.T) {
		testutils.SetupXDG(t, "tasksmith-test")

		deleted, err := store.DeleteProviderToken("ghost", "")
		if err != nil {
			t.Fatalf("DeleteProviderToken on a missing file: %v", err)
		}

		if deleted {
			t.Error("deleted = true for a provider with no credentials")
		}
	})

	t.Run("FullLogoutRemovesCredentials", func(t *testing.T) {
		testutils.SetupXDG(t, "tasksmith-test")

		tok := &oauth2.Token{AccessToken: "a1", RefreshToken: "r1", Expiry: time.Now().Add(time.Hour).UTC()}
		if err := store.SaveProviderToken("twoprov", tok, "alice@example.com"); err != nil {
			t.Fatalf("SaveProviderToken: %v", err)
		}

		deleted, err := store.DeleteProviderToken("twoprov", "")
		if err != nil {
			t.Fatalf("DeleteProviderToken: %v", err)
		}

		if !deleted {
			t.Error("deleted = false after removing stored credentials")
		}

		if store.HasProviderToken("twoprov") {
			t.Error("HasProviderToken still true after logout")
		}

		if path, err := store.ProviderTokenPath("twoprov"); err == nil {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("credential file %s survived a full logout", path)
			}
		}

		if deleted, err := store.DeleteProviderToken("twoprov", ""); err != nil || deleted {
			t.Errorf("second logout = (%t, %v), want (false, nil)", deleted, err)
		}
	})

	t.Run("AccountLogoutReassignsActiveAccount", func(t *testing.T) {
		testutils.SetupXDG(t, "tasksmith-test")
		alice := &oauth2.Token{AccessToken: "a1", RefreshToken: "r1", Expiry: time.Now().Add(time.Hour).UTC()}
		bob := &oauth2.Token{AccessToken: "b1", RefreshToken: "r2", Expiry: time.Now().Add(2 * time.Hour).UTC()}

		if err := store.SaveProviderToken("multiprov", alice, "alice@example.com"); err != nil {
			t.Fatalf("SaveProviderToken(alice): %v", err)
		}

		if err := store.SaveProviderToken("multiprov", bob, "bob@example.com"); err != nil {
			t.Fatalf("SaveProviderToken(bob): %v", err)
		}

		if err := store.SwitchProviderAccount("multiprov", "alice@example.com"); err != nil {
			t.Fatalf("SwitchProviderAccount(alice): %v", err)
		}

		deleted, err := store.DeleteProviderToken("multiprov", "alice@example.com")
		if err != nil {
			t.Fatalf("DeleteProviderToken(account): %v", err)
		}

		if !deleted {
			t.Error("deleted = false for a known account")
		}

		tok, email, err := store.LoadProviderToken("multiprov")
		if err != nil {
			t.Fatalf("LoadProviderToken after account logout: %v", err)
		}

		if email != "bob@example.com" || tok.AccessToken != "b1" {
			t.Errorf("active account after logout = %s/%s, want bob@example.com/b1", email, tok.AccessToken)
		}

		if deleted, err := store.DeleteProviderToken("multiprov", "nobody@example.com"); err != nil || deleted {
			t.Errorf("unknown account logout = (%t, %v), want (false, nil)", deleted, err)
		}
	})

	t.Run("LastAccountLogoutRemovesFile", func(t *testing.T) {
		testutils.SetupXDG(t, "tasksmith-test")

		tok := &oauth2.Token{AccessToken: "a1", RefreshToken: "r1", Expiry: time.Now().Add(time.Hour).UTC()}
		if err := store.SaveProviderToken("lastprov", tok, "alice@example.com"); err != nil {
			t.Fatalf("SaveProviderToken: %v", err)
		}

		if _, err := store.DeleteProviderToken("lastprov", "alice@example.com"); err != nil {
			t.Fatalf("DeleteProviderToken(last account): %v", err)
		}

		if store.HasProviderToken("lastprov") {
			t.Error("HasProviderToken still true after the last account was forgotten")
		}
	})
}
