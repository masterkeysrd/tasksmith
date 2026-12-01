package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/masterkeysrd/loom/llm"
	loomcodex "github.com/masterkeysrd/loom/providers/codex"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"

	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
)

// CodexName identifies the ChatGPT plan provider and its shared registration.
const CodexName = "codex"

func newCodexDriver(dir auth.CredentialsDir) *codexDriver {
	return &codexDriver{
		dir: dir,
		BrowserSessionStore: auth.NewBrowserSessionStore(
			dir,
			CodexName,
			func(account loomcodex.Credentials) string { return account.Email },
			loomcodex.NewTokenSource,
			auth.WithBrowserSessionExpire(func(c *loomcodex.Credentials) {
				c.Token.Expiry = time.Unix(1, 0).UTC()
			}),
			auth.WithBrowserSessionExpiredCheck(func(c loomcodex.Credentials) bool {
				return !c.Token.Expiry.IsZero() && c.Token.Expiry.Before(time.Now()) && c.Token.RefreshToken == ""
			}),
		),
	}
}

// codexDriver manages the daemon's ChatGPT registration.
type codexDriver struct {
	*auth.BrowserSessionStore[loomcodex.Credentials]
	dir    auth.CredentialsDir
	hostMu sync.Mutex
}

func (*codexDriver) LoginLabel() string { return "Continue with ChatGPT" }

func (d *codexDriver) Authorize(ctx context.Context) (func() (string, error), error) {
	hostID, err := d.hostID()
	if err != nil {
		return nil, fmt.Errorf("prepare ChatGPT host ID: %w", err)
	}

	opts := loomcodex.LoginOptions{AgentName: "TaskSmith", HostID: hostID}
	if previous, err := d.LoadAccount(); err == nil {
		opts.Previous = &previous
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	account, err := loomcodex.Login(ctx, opts)
	if err != nil {
		return nil, err
	}

	return func() (string, error) {
		return account.Email, d.Save(*account)
	}, nil
}

func (d *codexDriver) hostID() (string, error) {
	d.hostMu.Lock()
	defer d.hostMu.Unlock()

	path, err := d.dir.Path(CodexName, "host-id")
	if err != nil {
		return "", err
	}

	if data, err := os.ReadFile(path); err == nil {
		id := strings.TrimSpace(string(data))
		if id == "" {
			return "", errors.New("ChatGPT host ID is empty")
		}

		return id, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}

	id := loomcodex.NewHostID()
	if err := fsutils.WriteFileAtomic(path, []byte(id), 0o600); err != nil {
		return "", err
	}

	return id, nil
}

// codexProvider wraps a Loom Codex client together with its cloned HTTP
// transport so closing the provider releases idle connections.
type codexProvider struct {
	*loomcodex.Provider
	transport *http.Transport
}

// Close releases idle connections on the provider's cloned HTTP transport.
func (p *codexProvider) Close() error {
	if p != nil && p.transport != nil {
		p.transport.CloseIdleConnections()
	}

	return nil
}

// newCodex builds a Loom client using the active ChatGPT registration.
func (d *codexDriver) newCodex() (*codexProvider, error) {
	source, err := d.TokenSource()
	if err != nil {
		return nil, err
	}
	baseClient := *http.DefaultClient
	base := codexBaseTransport(baseClient.Transport)
	baseClient.Transport = auth.NewRefreshOnUnauthorizedTransport(base, source.ForceRefresh)

	provider, err := loomcodex.NewProvider(source, &baseClient)
	if err != nil {
		return nil, fmt.Errorf("%w: initialize Codex: %w", ErrInvalidConfig, err)
	}

	owned, _ := base.(*http.Transport)

	return &codexProvider{
		Provider:  provider,
		transport: owned,
	}, nil
}

func codexBaseTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}

	if transport, ok := base.(*http.Transport); ok {
		return transport.Clone()
	}

	return base
}

func openCodex(_ context.Context, spec Spec) (*Instance, error) {
	inst := &Instance{
		CredRevision:   spec.Manager.CredentialRevision(spec.ref()),
		LLMMiddlewares: []llm.Middleware{openAIStrictResponseSchemaMiddleware()},
	}

	return inst.openBrowser(spec, CodexName)
}

func (d *codexDriver) OpenClient() (auth.BrowserLease, error) {
	client, err := d.newCodex()
	if err != nil {
		return auth.BrowserLease{}, err
	}

	return auth.BrowserLease{Client: client, Release: func() { _ = client.Close() }}, nil
}
