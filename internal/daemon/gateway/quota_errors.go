package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
)

// quotaReader fetches the live quota of the model a call is running on. It may
// contact the provider, so it runs only on the error path, never on the hot
// success path.
type quotaReader func(ctx context.Context) (*api.ModelQuota, error)

// rateLimitMarkers are the phrases a provider leaves in an error once the
// status code has been flattened into a message. They are deliberately
// specific: a bare "429" would also match token counts and request IDs.
var rateLimitMarkers = []string{
	"resource_exhausted",
	"resource exhausted",
	"rate limit",
	"rate_limit",
	"ratelimit",
	"too many requests",
	"quota exceeded",
	"quota exhausted",
	"status 429",
	"(429",
	"429:",
}

// IsRateLimited reports whether err represents a provider rejecting a call for
// lack of capacity: a typed 429 from a provider SDK, or the equivalent wording
// when a provider has already flattened the status into a message string.
func IsRateLimited(err error) bool {
	if err == nil {
		return false
	}

	if u, ok := providers.InspectError(err); ok && u.RateLimited {
		return true
	}

	msg := strings.ToLower(err.Error())
	for _, marker := range rateLimitMarkers {
		if strings.Contains(msg, marker) {
			return true
		}
	}

	return false
}

// enrichRateLimit appends objective quota facts to a rate-limit error from a
// quota-billed provider: how much capacity is left and when the window resets.
// Non-rate-limit errors, providers without quota, and failed quota lookups are
// returned untouched, so a message never claims a reset time the provider did
// not actually report.
func enrichRateLimit(ctx context.Context, err error, readQuota quotaReader) error {
	if err == nil || readQuota == nil || !IsRateLimited(err) {
		return err
	}

	deadline, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	quota, qerr := readQuota(deadline)
	if qerr != nil || quota == nil {
		return err
	}

	fact := quotaFacts(*quota, time.Now())
	if fact == "" || strings.Contains(err.Error(), fact) {
		return err
	}

	return fmt.Errorf("%w · %s", err, fact)
}

// quotaFacts renders the objective state of a model's quota buckets, e.g.
// "0% quota remaining · resets in 42m at 15:20" (or for multi-bucket models,
// "5h: 0% quota remaining · resets in 42m at 15:20 · 7d: 64% remaining").
// A window with no reported reset still states the remaining share. When the
// bottleneck bucket is full or unlimited, it returns empty: a rate-limit error
// contradicts a full window, so a percentage would be noise.
func quotaFacts(q api.ModelQuota, now time.Time) string {
	bottleneck, ok := q.Bottleneck()
	if !ok || bottleneck.Unlimited {
		return ""
	}

	pct := int(bottleneck.RemainingFraction * 100)
	if pct >= 100 {
		return ""
	}
	pct = max(pct, 0)

	multi := len(q.Buckets) > 1
	var parts []string

	head := fmt.Sprintf("%d%% quota remaining", pct)
	if multi && bottleneck.ID != "" {
		head = fmt.Sprintf("%s: %s", bottleneck.ID, head)
	}
	parts = append(parts, head)

	if bottleneck.ResetAt != nil && !bottleneck.ResetAt.IsZero() {
		reset := bottleneck.ResetAt.Local()

		when := "resets at " + reset.Format("15:04")
		if until := reset.Sub(now); until > 0 {
			when = "resets in " + format.Duration(until, format.Compact()) + " at " + reset.Format("15:04")
		}
		parts = append(parts, when)
	}

	if multi {
		for _, b := range q.Buckets {
			if b.ID == bottleneck.ID || b.Unlimited {
				continue
			}

			bpct := int(b.RemainingFraction * 100)
			if bpct >= 100 {
				continue
			}

			bpct = max(bpct, 0)
			if b.ID != "" {
				parts = append(parts, fmt.Sprintf("%s: %d%% remaining", b.ID, bpct))
			}
		}
	}

	return strings.Join(parts, " · ")
}

// quotaReaderFor binds a quota reader to the model a call runs on.
func (g *gatewayImpl) quotaReaderFor(m models.Model) quotaReader {
	return func(ctx context.Context) (*api.ModelQuota, error) {
		if !g.QuotaCapable(m) {
			return nil, nil
		}

		return g.Quota(ctx, m)
	}
}

// QuotaFetchError wraps a failed quota lookup with a sanitized, structured
// [api.QuotaError]. Its Error method returns the sanitized user-facing message
// so raw upstream or credential details never propagate to logs or clients.
type QuotaFetchError struct {
	Provider string
	Quota    api.QuotaError
	Cause    error
}

func (e *QuotaFetchError) Error() string { return e.Quota.Message }
func (e *QuotaFetchError) Unwrap() error { return e.Cause }

func (g *gatewayImpl) quotaFetchError(inst *providerInstance, err error) error {
	qe := g.classifyQuotaError(inst, err)
	log.Warn(
		"gateway: quota fetch failed",
		log.String("provider", inst.cfg.Name),
		log.String("kind", string(qe.Kind)),
		log.String("error", qe.Message),
	)

	errKind := errs.Unavailable
	errCode := api.ErrCodeQuotaUnavailable

	if qe.Kind == api.QuotaErrorAuth {
		errKind = errs.Unauthorized
		errCode = api.ErrCodeProviderAuthInvalid

		if pae, ok := ClassifyAuthError(err); ok {
			errCode = pae.Kind
		}
	}

	return errs.E(
		errKind,
		errCode,
		errs.Details{
			"provider":           inst.cfg.Name,
			"quota_error_kind":   string(qe.Kind),
			"quota_error_action": string(qe.Action),
		},
		&QuotaFetchError{
			Provider: inst.cfg.Name,
			Quota:    qe,
			Cause:    err,
		},
	)
}

func (g *gatewayImpl) classifyQuotaError(inst *providerInstance, err error) api.QuotaError {
	provName := inst.cfg.Name

	if errors.Is(err, ErrInvalidConfig) {
		return api.QuotaError{
			Kind:    api.QuotaErrorUnknown,
			Message: fmt.Sprintf("Provider %q configuration is invalid.", provName),
			Action:  api.QuotaActionConfigure,
		}
	}

	formatted := providers.FormatError(err)
	wrapped := wrapProviderAuthError(inst, g.authObserver, formatted)

	if pae, ok := ClassifyAuthError(wrapped); ok {
		return classifyQuotaAuthError(provName, inst.isOAuth(), pae)
	}

	if u, ok := providers.InspectError(formatted); ok && u.StatusCode == http.StatusForbidden {
		action := api.QuotaActionConfigure
		if inst.isOAuth() {
			action = api.QuotaActionSignIn
		}

		return api.QuotaError{
			Kind:    api.QuotaErrorAuth,
			Message: fmt.Sprintf("Access denied fetching quota for %q (403 Forbidden).", provName),
			Action:  action,
		}
	}

	if msg, ok := classifyQuotaNetworkError(formatted); ok {
		return api.QuotaError{
			Kind:    api.QuotaErrorNetwork,
			Message: msg,
			Action:  api.QuotaActionRetry,
		}
	}

	if qe, ok := classifyQuotaUpstreamError(provName, formatted); ok {
		return qe
	}

	msg := sanitizeQuotaErrorText(formatted)
	if msg == "" {
		msg = fmt.Sprintf("Failed to fetch quota for provider %q.", provName)
	}

	return api.QuotaError{
		Kind:    api.QuotaErrorUnknown,
		Message: msg,
		Action:  api.QuotaActionRetry,
	}
}

func classifyQuotaAuthError(provName string, oauth bool, pae *ProviderAuthError) api.QuotaError {
	useOAuth := oauth || pae.OAuth

	var msg string

	switch {
	case useOAuth && errors.Is(pae, ErrMissingCredential):
		msg = fmt.Sprintf("Provider %q requires sign-in.", provName)
	case useOAuth:
		msg = fmt.Sprintf("Authentication for provider %q has expired.", provName)
	case errors.Is(pae, ErrMissingCredential):
		msg = fmt.Sprintf("Provider %q is missing its credential.", provName)
	default:
		msg = fmt.Sprintf("Authentication failed for provider %q.", provName)
	}

	action := api.QuotaActionConfigure
	if useOAuth {
		action = api.QuotaActionSignIn
	}

	return api.QuotaError{
		Kind:    api.QuotaErrorAuth,
		Message: msg,
		Action:  action,
	}
}

func classifyQuotaNetworkError(err error) (string, bool) {
	if errors.Is(err, context.DeadlineExceeded) {
		return "Quota request timed out.", true
	}

	if dnsErr, ok := errors.AsType[*net.DNSError](err); ok && dnsErr != nil {
		return "Network error contacting provider (DNS lookup failed).", true
	}

	if urlErr, ok := errors.AsType[*url.Error](err); ok && urlErr != nil {
		if urlErr.Timeout() {
			return "Quota request timed out.", true
		}

		if inner := sanitizeQuotaErrorText(urlErr.Err); inner != "" {
			return fmt.Sprintf("Network error (%s): %s", urlErr.Op, inner), true
		}

		return "Network error contacting provider.", true
	}

	if netErr, ok := errors.AsType[net.Error](err); ok && netErr != nil {
		if netErr.Timeout() {
			return "Quota request timed out.", true
		}

		return "Network error contacting provider.", true
	}

	lower := strings.ToLower(err.Error())
	for _, marker := range []string{
		"connection refused",
		"no such host",
		"network is unreachable",
		"i/o timeout",
		"tls handshake timeout",
		"dial tcp",
		"connection reset by peer",
		"unexpected eof",
		"context deadline exceeded",
	} {
		if strings.Contains(lower, marker) {
			msg := sanitizeQuotaErrorText(err)
			if msg == "" {
				msg = "Network error contacting provider."
			}

			return msg, true
		}
	}

	return "", false
}

func classifyQuotaUpstreamError(provName string, err error) (api.QuotaError, bool) {
	if u, ok := providers.InspectError(err); ok {
		msg := sanitizeQuotaErrorText(err)
		if msg == "" {
			msg = fmt.Sprintf("Upstream quota error for provider %q (HTTP %d).", provName, u.StatusCode)
		}

		return api.QuotaError{
			Kind:    api.QuotaErrorUpstream,
			Message: msg,
			Action:  api.QuotaActionRetry,
		}, true
	}

	lower := strings.ToLower(err.Error())
	if IsRateLimited(err) {
		msg := sanitizeQuotaErrorText(err)
		if msg == "" {
			msg = fmt.Sprintf("Provider %q rate-limited the quota check.", provName)
		}

		return api.QuotaError{
			Kind:    api.QuotaErrorUpstream,
			Message: msg,
			Action:  api.QuotaActionRetry,
		}, true
	}

	for _, marker := range []string{
		"status 500",
		"status 502",
		"status 503",
		"status 504",
		"internal server error",
		"bad gateway",
		"service unavailable",
		"gateway timeout",
	} {
		if strings.Contains(lower, marker) {
			msg := sanitizeQuotaErrorText(err)
			if msg == "" {
				msg = fmt.Sprintf("Provider %q quota service returned an error.", provName)
			}

			return api.QuotaError{
				Kind:    api.QuotaErrorUpstream,
				Message: msg,
				Action:  api.QuotaActionRetry,
			}, true
		}
	}

	return api.QuotaError{}, false
}

func sanitizeQuotaErrorText(err error) string {
	if err == nil {
		return ""
	}

	sanitized := providers.SanitizeMessage(err.Error())
	if sanitized == "[redacted]" {
		return "Quota request failed (upstream details redacted)."
	}

	return sanitized
}
