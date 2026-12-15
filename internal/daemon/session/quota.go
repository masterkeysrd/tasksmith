package session

import (
	"context"
	"errors"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
)

// quotaPublishTimeout bounds one post-turn quota read. Quota is display
// metadata: a slow provider must never delay the event stream.
const quotaPublishTimeout = 8 * time.Second

// publishQuota refreshes the active model's quota and publishes a
// QuotaUpdatedEvent on the session stream. It runs only for models whose
// provider bills against a subscription window, so per-token providers never
// pay a quota round trip. The read is bound to the session lifecycle context
// — never a per-turn context, which a rate-limited failure cancels while the
// quota read is the one thing that must still succeed — so it is also cut
// short when the session closes. A single read is in flight at a time: when
// finishTurn and the rate-limit path race, one of them wins and the other is
// dropped rather than publishing a duplicate event.
func (s *Session) publishQuota() {
	model, ok := s.quotaBilledModel()
	if !ok {
		return
	}

	gw := s.gateway()
	if gw == nil {
		return
	}

	s.Lock()
	if s.closing || !s.quotaInFlight.CompareAndSwap(false, true) {
		s.Unlock()
		return
	}

	s.wg.Add(1)
	s.localWG.Add(1)
	s.Unlock()

	go func() {
		defer s.wg.Done()
		defer s.localWG.Done()
		defer s.quotaInFlight.Store(false)

		ctx, cancel := context.WithTimeout(s.lifeCtx, quotaPublishTimeout)
		defer cancel()

		quota, err := gw.Quota(ctx, model)
		if err != nil {
			if s.lifeCtx.Err() != nil {
				return
			}

			qe := quotaErrorFromGateway(err)
			s.logger.Warn(
				"session: quota refresh failed",
				log.String("session_id", s.ID),
				log.String("model", string(model.ID)),
				log.String("kind", string(qe.Kind)),
				log.String("error", qe.Message),
			)
			s.publisher.Publish(api.SessionStreamTopic(s.ID), api.QuotaUpdatedEvent{
				SessionID: s.ID,
				Quota: api.ModelQuota{
					Model:    string(model.ID),
					Provider: model.ID.Provider(),
				},
				Error: &qe,
			})

			return
		}

		if quota == nil {
			return
		}

		s.publisher.Publish(api.SessionStreamTopic(s.ID), api.QuotaUpdatedEvent{
			SessionID: s.ID,
			Quota:     *quota,
		})
	}()
}

func quotaErrorFromGateway(err error) api.QuotaError {
	apiErr := &api.Error{
		Kind:    errs.KindOf(err),
		Code:    errs.CodeOf(err),
		Message: err.Error(),
		Details: errs.DetailsOf(err),
	}

	if qe, ok := apiErr.QuotaError(); ok {
		return *qe
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return api.QuotaError{
			Kind:    api.QuotaErrorNetwork,
			Message: "Quota request timed out.",
			Action:  api.QuotaActionRetry,
		}
	}

	if apiErr.Kind != api.ErrKindOther || apiErr.Code != "" {
		return api.QuotaErrorFromError(apiErr)
	}

	return api.QuotaError{
		Kind:    api.QuotaErrorUnknown,
		Message: "Failed to fetch quota.",
		Action:  api.QuotaActionRetry,
	}
}

// quotaBilledModel resolves the session's active model and reports whether it
// is billed against a subscription window.
func (s *Session) quotaBilledModel() (models.Model, bool) {
	m, _, ok := s.ResolvedModel()
	if !ok || !m.QuotaBilled {
		return models.Model{}, false
	}

	return m, true
}
