package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"golang.org/x/oauth2"
)

type CredentialsDir string

func (d CredentialsDir) Path(parts ...string) (string, error) {
	root := string(d)
	if root == "" {
		var err error

		root, err = xdg.SubDataDir("credentials")
		if err != nil {
			return "", err
		}
	}

	for _, part := range parts {
		if !filepath.IsLocal(part) || filepath.Base(part) != part || part == "." {
			return "", errors.New("invalid credential path component")
		}
		root = filepath.Join(root, part)
	}

	return root, nil
}

type CredentialStore struct {
	dir    CredentialsDir
	mu     sync.RWMutex
	fences sync.Map
}

func NewCredentialStore(dir CredentialsDir) *CredentialStore { return &CredentialStore{dir: dir} }

// OAuthToken encapsulates persisted OAuth2 token details, the active account email,
// and any previously authorized accounts for a provider.
type OAuthToken struct {
	AccessToken  string                  `json:"access_token"`
	TokenType    string                  `json:"token_type,omitempty"`
	RefreshToken string                  `json:"refresh_token,omitempty"`
	Expiry       time.Time               `json:"expiry"`
	Email        string                  `json:"email,omitempty"`
	Accounts     map[string]OAuthAccount `json:"accounts,omitempty"`
}

// OAuthAccount stores credentials and metadata for an authorized account.
type OAuthAccount struct {
	Email        string    `json:"email"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	Expiry       time.Time `json:"expiry"`
	LastUsedAt   time.Time `json:"last_used_at"`
}

// ProviderTokenPath returns the absolute path to ~/.local/share/tasksmith/credentials/<provider>.json.
func (s *CredentialStore) ProviderTokenPath(provider string) (string, error) {
	dir, err := s.dir.Path()
	if err != nil {
		return "", fmt.Errorf("resolve credentials dir: %w", err)
	}

	clean := strings.ToLower(strings.TrimSpace(provider))
	if clean == "" || clean == "." || clean == ".." || filepath.Base(clean) != clean {
		return "", errors.New("gateway: invalid provider name")
	}

	return filepath.Join(dir, clean+".json"), nil
}

// SaveProviderToken persists an OAuth2 token and associates it with the active account.
// It also records the account in the multi-account registry.
func (s *CredentialStore) SaveProviderToken(provider string, tok *oauth2.Token, account string) error {
	if tok == nil {
		return fmt.Errorf("gateway: token cannot be nil for provider %q", provider)
	}

	tokenPath, err := s.ProviderTokenPath(provider)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var existing OAuthToken
	if data, rErr := os.ReadFile(tokenPath); rErr == nil {
		if err := json.Unmarshal(data, &existing); err != nil {
			return fmt.Errorf("gateway: parse token registry: %w", err)
		}
	} else if !errors.Is(rErr, os.ErrNotExist) {
		return fmt.Errorf("gateway: read token registry: %w", rErr)
	}

	if existing.Accounts == nil {
		existing.Accounts = make(map[string]OAuthAccount)
	}

	if account == "" {
		account = ExtractEmailFromToken(tok)
	}

	now := time.Now().UTC()

	refreshToken := tok.RefreshToken
	if refreshToken == "" && account != "" {
		if prevAcc, ok := existing.Accounts[account]; ok && prevAcc.RefreshToken != "" {
			refreshToken = prevAcc.RefreshToken
		} else if existing.Email == account {
			refreshToken = existing.RefreshToken
		}
	}

	existing.AccessToken = tok.AccessToken
	existing.TokenType = tok.TokenType
	existing.RefreshToken = refreshToken
	existing.Expiry = tok.Expiry
	existing.Email = account

	if account != "" {
		existing.Accounts[account] = OAuthAccount{
			Email:        account,
			AccessToken:  tok.AccessToken,
			RefreshToken: refreshToken,
			Expiry:       tok.Expiry,
			LastUsedAt:   now,
		}
	}

	dir := filepath.Dir(tokenPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("gateway: create token directory: %w", err)
	}

	if err := fsutils.WriteJSONAtomic(tokenPath, existing, 0o600); err != nil {
		return fmt.Errorf("gateway: write token: %w", err)
	}

	return nil
}

// LoadProviderToken reads the persisted OAuth2 token and active account email.
func (s *CredentialStore) LoadProviderToken(provider string) (*oauth2.Token, string, error) {
	tokenPath, err := s.ProviderTokenPath(provider)
	if err != nil {
		return nil, "", err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	data, err := os.ReadFile(tokenPath)
	if err != nil {
		return nil, "", err
	}

	var stored OAuthToken
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, "", fmt.Errorf("gateway: parse token: %w", err)
	}

	tok := &oauth2.Token{
		AccessToken:  stored.AccessToken,
		TokenType:    stored.TokenType,
		RefreshToken: stored.RefreshToken,
		Expiry:       stored.Expiry,
	}

	return tok, stored.Email, nil
}

// ListProviderAccounts returns all stored accounts and the active email.
func (s *CredentialStore) ListProviderAccounts(provider string) ([]OAuthAccount, string, error) {
	tokenPath, err := s.ProviderTokenPath(provider)
	if err != nil {
		return nil, "", err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	data, err := os.ReadFile(tokenPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", nil
		}

		return nil, "", err
	}

	var stored OAuthToken
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, "", err
	}

	var accounts []OAuthAccount
	for _, acc := range stored.Accounts {
		accounts = append(accounts, acc)
	}

	return accounts, stored.Email, nil
}

// SwitchProviderAccount switches the active token to a previously authorized account.
func (s *CredentialStore) SwitchProviderAccount(provider string, account string) error {
	tokenPath, err := s.ProviderTokenPath(provider)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(tokenPath)
	if err != nil {
		return err
	}

	var stored OAuthToken
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}

	acc, ok := stored.Accounts[account]
	if !ok {
		return fmt.Errorf("gateway: account %q not found for provider %q", account, provider)
	}

	acc.LastUsedAt = time.Now().UTC()
	stored.Accounts[account] = acc
	stored.Email = acc.Email
	stored.AccessToken = acc.AccessToken
	stored.RefreshToken = acc.RefreshToken
	stored.Expiry = acc.Expiry

	return fsutils.WriteJSONAtomic(tokenPath, stored, 0o600)
}

// HasProviderToken reports whether an on-disk OAuth token exists for provider.
func (s *CredentialStore) HasProviderToken(provider string) bool {
	tok, _, err := s.LoadProviderToken(provider)
	return err == nil && tok != nil && (tok.AccessToken != "" || tok.RefreshToken != "")
}

// DeleteProviderToken removes the persisted OAuth credentials for provider.
// When account is non-empty, only that account is forgotten from the
// multi-account registry (and the active token when it was the active
// account); otherwise the entire credential file is removed. It reports
// whether any credential material was actually deleted.
func (s *CredentialStore) DeleteProviderToken(provider string, account string) (bool, error) {
	tokenPath, err := s.ProviderTokenPath(provider)
	if err != nil {
		return false, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(tokenPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}

		return false, err
	}

	if strings.TrimSpace(account) == "" {
		if err := os.Remove(tokenPath); err != nil && !os.IsNotExist(err) {
			return false, fmt.Errorf("gateway: remove token: %w", err)
		}

		return true, nil
	}

	var stored OAuthToken
	if err := json.Unmarshal(data, &stored); err != nil {
		return false, fmt.Errorf("gateway: parse token: %w", err)
	}

	account = strings.TrimSpace(account)
	if _, ok := stored.Accounts[account]; !ok {
		return false, nil
	}
	delete(stored.Accounts, account)

	if stored.Email == account {
		stored.Email = ""
		stored.AccessToken = ""
		stored.RefreshToken = ""
		stored.Expiry = time.Time{}
		var next *OAuthAccount

		for i := range stored.Accounts {
			acc := stored.Accounts[i]
			if next == nil || acc.LastUsedAt.After(next.LastUsedAt) {
				next = &acc
			}
		}

		if next != nil {
			stored.Email = next.Email
			stored.AccessToken = next.AccessToken
			stored.RefreshToken = next.RefreshToken
			stored.Expiry = next.Expiry
		}
	}

	if stored.Email == "" && stored.AccessToken == "" && stored.RefreshToken == "" && len(stored.Accounts) == 0 {
		if err := os.Remove(tokenPath); err != nil && !os.IsNotExist(err) {
			return false, fmt.Errorf("gateway: remove token: %w", err)
		}

		return true, nil
	}

	if err := fsutils.WriteJSONAtomic(tokenPath, stored, 0o600); err != nil {
		return false, fmt.Errorf("gateway: write token: %w", err)
	}

	return true, nil
}

// OAuthCredentialDigest returns a stable hex digest of the stored OAuth identity
// for provider so Config.Fingerprint changes on sign-in, sign-out, or account
// switch without rebuilding pooled gateways on routine access-token refreshes.
func (s *CredentialStore) OAuthCredentialDigest(provider string) string {
	tokenPath, err := s.ProviderTokenPath(provider)
	if err != nil {
		return "invalid-provider"
	}

	s.mu.RLock()
	data, err := os.ReadFile(tokenPath)
	s.mu.RUnlock()

	if err != nil {
		if os.IsNotExist(err) {
			return "missing"
		}

		return "unreadable"
	}

	var stored OAuthToken
	if err := json.Unmarshal(data, &stored); err != nil {
		return "corrupt"
	}

	if stored.AccessToken == "" && stored.RefreshToken == "" {
		return "empty"
	}

	// Key on (email, refresh_token) when a refresh token is present so background
	// access-token rotation keeps the same gateway instance; fall back to
	// access_token only for static/non-refreshable tokens.
	identity := stored.RefreshToken
	if identity == "" {
		identity = stored.AccessToken
	}
	payload := fmt.Sprintf("email=%s\ncredential=%s\nhas_access=%t",
		stored.Email, identity, stored.AccessToken != "")
	sum := sha256.Sum256([]byte(payload))

	return hex.EncodeToString(sum[:])
}

// ExtractEmailFromToken extracts the email address from a Google OAuth2 token if an id_token was included.
func ExtractEmailFromToken(tok *oauth2.Token) string {
	if tok == nil {
		return ""
	}

	rawIDToken := tok.Extra("id_token")
	if rawIDToken == nil {
		return ""
	}

	idTokenStr, ok := rawIDToken.(string)
	if !ok || idTokenStr == "" {
		return ""
	}

	parts := strings.Split(idTokenStr, ".")
	if len(parts) < 2 {
		return ""
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return ""
		}
	}

	var claims struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(payload, &claims); err == nil && claims.Email != "" {
		return claims.Email
	}

	return ""
}
