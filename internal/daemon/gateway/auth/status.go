package auth

type CredentialStatus struct {
	Present      bool
	Required     bool
	Health       HealthState
	Account      string
	LoginLabel   string
	ManagedOAuth bool
}

func (s CredentialStatus) Available() bool {
	return (!s.Required || s.Present) && s.Health == HealthOK
}

func (m *Manager) EvaluateStatus(ref ProviderRef, cfg *Config, env map[string]string) CredentialStatus {
	status := CredentialStatus{
		Required:   cfg != nil && cfg.Scheme() != TypeNone,
		LoginLabel: m.LoginLabel(ref.Type),
	}
	if !status.Required {
		return status
	}

	secret, err := ResolveCredential(cfg, env)
	if err != nil {
		return status
	}

	if revision := SecretRevision(secret); revision != "" {
		status.Present = true
		health, _ := m.Health(ref.Name, revision)
		status.Health = health.State

		return status
	}

	if cfg.Scheme() == TypeOAuth2 {
		status.ManagedOAuth = true

		status.Account, status.Present = m.Account(ref)
		if status.Present {
			health, _ := m.OAuthHealth(ref)
			status.Health = health.State
		}
	}

	return status
}
