package api

import "time"

type ThinkingValue struct {
	Value       string `json:"value"`
	Description string `json:"description,omitempty"`
}

type ThinkingCapability struct {
	Type      string          `json:"type"`
	Values    []ThinkingValue `json:"values,omitempty"`
	Default   string          `json:"default,omitempty"`
	Min       int             `json:"min,omitempty"`
	Max       int             `json:"max,omitempty"`
	IsDefault bool            `json:"is_default,omitempty"`
}

type ThinkingSetting struct {
	Type    string `json:"type"`
	Effort  string `json:"effort,omitempty"`
	Budget  int    `json:"budget,omitempty"`
	Enabled bool   `json:"enabled,omitempty"`
}

type ModelCapabilities struct {
	Completion       *bool    `json:"completion,omitempty"`
	Decision         *bool    `json:"decision,omitempty"`
	Embedding        *bool    `json:"embedding,omitempty"`
	Tools            *bool    `json:"tools,omitempty"`
	Attachment       *bool    `json:"attachment,omitempty"`
	StructuredOutput *bool    `json:"structured_output,omitempty"`
	Temperature      *bool    `json:"temperature,omitempty"`
	Dimensions       []int    `json:"dimensions,omitempty"`
	InputModalities  []string `json:"input_modalities,omitempty"`
	OutputModalities []string `json:"output_modalities,omitempty"`
}

// SupportsCompletion reports whether a model can serve chat completion. A nil
// flag means the capability was never reported, which counts as supported, the
// same default the daemon applies. Clients use it to keep embedding-only models
// out of model pickers.
func (c ModelCapabilities) SupportsCompletion() bool {
	return c.Completion == nil || *c.Completion
}

type ModelPricing struct {
	Input      float64            `json:"input"`
	Output     float64            `json:"output"`
	CacheRead  float64            `json:"cache_read"`
	CacheWrite float64            `json:"cache_write"`
	Reasoning  float64            `json:"reasoning"`
	Tiers      []ModelPricingTier `json:"tiers,omitempty"`
}

type ModelPricingTier struct {
	Label         string  `json:"label,omitempty"`
	ConditionType string  `json:"condition_type,omitempty"`
	ConditionSize int     `json:"condition_size,omitempty"`
	Input         float64 `json:"input"`
	Output        float64 `json:"output"`
	CacheRead     float64 `json:"cache_read"`
	CacheWrite    float64 `json:"cache_write"`
	Reasoning     float64 `json:"reasoning"`
}

// Model describes a resolved model and its capabilities from a workspace provider.
type Model struct {
	ID              string               `json:"id"`
	Provider        string               `json:"provider,omitempty"`
	Name            string               `json:"name"`
	Label           string               `json:"label,omitempty"`
	Description     string               `json:"description,omitempty"`
	Aliases         []string             `json:"aliases,omitempty"`
	Thinking        []ThinkingCapability `json:"thinking,omitempty"`
	ThinkingDefault *ThinkingSetting     `json:"thinking_default,omitempty"`
	ContextLimit    int                  `json:"context_limit,omitempty"`
	OutputLimit     int                  `json:"output_limit,omitempty"`
	Capabilities    ModelCapabilities    `json:"capabilities"`
	Pricing         *ModelPricing        `json:"pricing,omitempty"`
	// QuotaBilled reports that the model's provider reports subscription/quota
	// capacity instead of per-token spend, so cost readouts should show
	// remaining capacity rather than a dollar figure.
	QuotaBilled bool `json:"quota_billed,omitempty"`
}

// QuotaUnit identifies what a quota bucket counts.
type QuotaUnit string

const (
	QuotaUnitPercent  QuotaUnit = "percent"
	QuotaUnitRequests QuotaUnit = "requests"
	QuotaUnitCredits  QuotaUnit = "credits"
	QuotaUnitTokens   QuotaUnit = "tokens"
)

// QuotaBucket describes a single rate-limit or billing quota bucket
// constraining a model or provider pool (e.g. a 5h burst window, a 7d weekly
// window, or a monthly premium-request pool).
type QuotaBucket struct {
	ID                string        `json:"id"`
	Scope             string        `json:"scope,omitempty"`
	Window            time.Duration `json:"window,omitempty"`
	Unit              QuotaUnit     `json:"unit,omitempty"`
	Limit             float64       `json:"limit,omitempty"`
	Used              float64       `json:"used,omitempty"`
	RemainingFraction float64       `json:"remaining_fraction"`
	Unlimited         bool          `json:"unlimited,omitempty"`
	Overage           float64       `json:"overage,omitempty"`
	ResetAt           *time.Time    `json:"reset_at,omitempty"`
}

// Remaining returns Limit - Used clamped at zero, or zero when Limit <= 0.
func (b QuotaBucket) Remaining() float64 {
	if b.Limit <= 0 {
		return 0
	}

	if rem := b.Limit - b.Used; rem > 0 {
		return rem
	}

	return 0
}

// Exhausted reports whether this bucket has no remaining capacity.
func (b QuotaBucket) Exhausted() bool {
	return !b.Unlimited && b.RemainingFraction <= 0
}

// ModelQuota reports the remaining subscription/quota buckets for a model.
// It is only returned for providers that bill by quota rather than per token.
type ModelQuota struct {
	Model string `json:"model"`
	// Provider is the workspace provider name the quota was read from.
	Provider string `json:"provider,omitempty"`
	// Account is the authenticated account identity when known (e.g. OAuth email).
	Account string `json:"account,omitempty"`
	// Buckets lists the quota windows/pools constraining this model.
	Buckets []QuotaBucket `json:"buckets"`
}

// Bottleneck returns the most constraining bucket in Buckets (preferring
// metered buckets over unlimited ones, then selecting the lowest RemainingFraction).
func (q ModelQuota) Bottleneck() (QuotaBucket, bool) {
	if len(q.Buckets) == 0 {
		return QuotaBucket{}, false
	}

	best := q.Buckets[0]
	for _, b := range q.Buckets[1:] {
		if best.Unlimited && !b.Unlimited {
			best = b
			continue
		}

		if b.Unlimited && !best.Unlimited {
			continue
		}

		if b.RemainingFraction < best.RemainingFraction {
			best = b
		}
	}

	return best, true
}

// QuotaErrorKind classifies why a provider's quota could not be fetched.
type QuotaErrorKind string

const (
	QuotaErrorAuth     QuotaErrorKind = "auth"
	QuotaErrorNetwork  QuotaErrorKind = "network"
	QuotaErrorUpstream QuotaErrorKind = "upstream"
	QuotaErrorUnknown  QuotaErrorKind = "unknown"
)

// QuotaErrorAction identifies the client-agnostic recovery action for a failed
// quota lookup so each frontend can render its native instructions.
type QuotaErrorAction string

const (
	QuotaActionSignIn    QuotaErrorAction = "sign_in"
	QuotaActionConfigure QuotaErrorAction = "configure"
	QuotaActionRetry     QuotaErrorAction = "retry"
)

// QuotaError describes a sanitized, user-facing failure when reading a
// quota-capable provider's remaining capacity.
type QuotaError struct {
	Kind    QuotaErrorKind   `json:"kind"`
	Message string           `json:"message"`
	Action  QuotaErrorAction `json:"action,omitempty"`
}

// ProviderQuotaSnapshot reports the full point-in-time multi-bucket quota
// snapshot for one workspace provider, separating shared buckets from per-model
// bucket bindings. When fetching quota fails for a quota-capable provider,
// Error carries the sanitized diagnostic while healthy providers still populate
// Buckets and Models.
type ProviderQuotaSnapshot struct {
	Provider    string                 `json:"provider"`
	Account     string                 `json:"account,omitempty"`
	CollectedAt time.Time              `json:"collected_at"`
	Buckets     map[string]QuotaBucket `json:"buckets,omitempty"`
	Models      map[string][]string    `json:"models,omitempty"`
	Error       *QuotaError            `json:"error,omitempty"`
}

// QuotaSnapshotResponse is returned by GET /v1/quotas (without ?model=).
type QuotaSnapshotResponse struct {
	Providers []ProviderQuotaSnapshot `json:"providers"`
}
