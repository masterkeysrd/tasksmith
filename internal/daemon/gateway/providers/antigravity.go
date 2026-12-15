package providers

import (
	"context"
	"fmt"
	"golang.org/x/oauth2"
	"maps"
	"net/http"
	"strings"

	"github.com/masterkeysrd/loom/llm"
	loomantigravity "github.com/masterkeysrd/loom/providers/antigravity"

	tsapi "github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
)

func openAntigravity(ctx context.Context, cfg Spec) (*Instance, error) {
	agCfg, err := parseAntigravityConfig(cfg.Name, cfg.Config, cfg.Headers)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}

	inst := &Instance{QuotaCapable: true}

	httpClient, token := inst.httpClient(cfg, []string{"Authorization"})
	if inst.AuthErr != nil {
		return inst, nil
	}

	ts, hasCredentials, err := cfg.Manager.ProviderTokenSource(ctx, cfg.ref(), token)
	if err != nil {
		inst.AuthErr = err
		inst.Warning = err.Error()

		return inst, nil
	}

	if bound, ok := ts.(interface{ CredentialRevision() string }); ok {
		inst.CredRevision = bound.CredentialRevision()
	}

	if !hasCredentials {
		if cfg.Auth != nil && cfg.Auth.Token != nil && cfg.Auth.Token.Env != "" {
			inst.AuthErr = fmt.Errorf(
				"%w: provider %q requires OAuth login (or %s)",
				auth.ErrMissingCredential,
				cfg.Name,
				cfg.Auth.Token.Env,
			)
		} else {
			inst.AuthErr = fmt.Errorf("%w: provider %q requires OAuth login", auth.ErrMissingCredential, cfg.Name)
		}
		inst.Warning = fmt.Sprintf(
			"provider %q: authentication required (run /login %s to sign in)",
			cfg.Name,
			cfg.Name,
		)
	}

	if rts, ok := ts.(auth.RefreshableTokenSource); ok && !hasCustomAuthOverride(cfg) {
		httpClient.Transport = auth.NewRefreshOnUnauthorizedTransport(httpClient.Transport, rts.ForceRefresh)
	}
	agCfg.TokenSource = ts
	agCfg.BaseURL = cfg.Endpoint
	agCfg.HTTPClient = httpClient

	antigravityProv, err := loomantigravity.NewProvider(agCfg)
	if err != nil {
		inst.AuthErr = fmt.Errorf("gateway: antigravity provider error: %w", err)
		inst.Warning = inst.AuthErr.Error()

		return inst, nil
	}
	inst.LLM = antigravityProv
	inst.LLMMiddlewares = []llm.Middleware{antigravitySessionMiddleware()}

	return inst, nil
}

func hasCustomAuthOverride(cfg Spec) bool {
	if cfg.Auth != nil && strings.TrimSpace(cfg.Auth.Header) != "" {
		return true
	}

	for k := range cfg.Headers {
		if http.CanonicalHeaderKey(strings.TrimSpace(k)) == "Authorization" {
			return true
		}
	}

	return false
}

func parseAntigravityConfig(
	provName string,
	raw map[string]any,
	headers map[string]string,
) (*loomantigravity.Config, error) {
	out := &loomantigravity.Config{}

	if v, ok := getMapValue(raw, "projectId", "project_id"); ok {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf(
				"gateway: provider %q: invalid antigravity projectId %v (must be a string)",
				provName,
				v,
			)
		}
		out.ProjectID = strings.TrimSpace(s)
	}

	if v, ok := getMapValue(raw, "companionProject", "companion_project"); ok {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf(
				"gateway: provider %q: invalid antigravity companionProject %v (must be a string)",
				provName,
				v,
			)
		}
		out.CompanionProject = strings.TrimSpace(s)
	}

	// Sync a custom User-Agent HTTP header into RequestEnvelope.UserAgent unless
	// config.userAgent explicitly overrides it.
	for k, v := range headers {
		if http.CanonicalHeaderKey(strings.TrimSpace(k)) == "User-Agent" && strings.TrimSpace(v) != "" {
			out.UserAgent = strings.TrimSpace(v)
		}
	}

	if v, ok := getMapValue(raw, "userAgent", "user_agent"); ok {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf(
				"gateway: provider %q: invalid antigravity userAgent %v (must be a string)",
				provName,
				v,
			)
		}
		out.UserAgent = strings.TrimSpace(s)
	}

	if v, ok := getMapValue(raw, "aliases", "aliases"); ok {
		switch m := v.(type) {
		case map[string]string:
			out.Aliases = make(map[string]string, len(m))
			for k, target := range m {
				key, val := strings.TrimSpace(k), strings.TrimSpace(target)
				if key != "" && val != "" {
					out.Aliases[key] = val
				}
			}
		case map[string]any:
			out.Aliases = make(map[string]string, len(m))
			for k, rawTarget := range m {
				target, ok := rawTarget.(string)
				if !ok {
					return nil, fmt.Errorf(
						"gateway: provider %q: invalid antigravity alias %q target %v (must be a string)",
						provName,
						k,
						rawTarget,
					)
				}

				key, val := strings.TrimSpace(k), strings.TrimSpace(target)
				if key != "" && val != "" {
					out.Aliases[key] = val
				}
			}
		default:
			return nil, fmt.Errorf(
				"gateway: provider %q: invalid antigravity aliases %v (must be a map of strings)",
				provName,
				v,
			)
		}
	}

	return out, nil
}

func antigravitySessionMiddleware() llm.Middleware {
	return func(next llm.Streamer) llm.Streamer {
		return func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			if req != nil {
				sc, ok := scope.From(ctx)
				if ok && sc.Purpose != tsapi.PurposeTitle && (sc.SessionID != "" || sc.TurnID != "") {
					extensions := make(map[string]llm.Extension, len(req.Extensions)+1)
					maps.Copy(extensions, req.Extensions)

					var sess loomantigravity.Session

					if ext, exists := extensions[loomantigravity.SessionExtensionID]; exists {
						switch v := ext.(type) {
						case loomantigravity.Session:
							sess = v
						case *loomantigravity.Session:
							if v != nil {
								sess = *v
							}
						}
					}

					if sess.ID == "" {
						sess.ID = sc.SessionID
					}

					if sess.UserPromptID == "" {
						sess.UserPromptID = sc.TurnID
					}
					extensions[loomantigravity.SessionExtensionID] = sess

					reqCopy := *req
					reqCopy.Extensions = extensions
					req = &reqCopy
				}
			}

			return next(ctx, req)
		}
	}
}

type antigravityOAuthDriver struct{}

func (antigravityOAuthDriver) OAuthConfig() *oauth2.Config {
	return loomantigravity.NewOAuthConfig(loomantigravity.OAuthOptions{})
}

func (antigravityOAuthDriver) ExtractAccount(tok *oauth2.Token) string {
	return auth.ExtractEmailFromToken(tok)
}
