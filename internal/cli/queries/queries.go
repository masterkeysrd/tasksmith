package queries

import (
	"context"
	"errors"
	"time"

	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/kite/promise"
	"github.com/masterkeysrd/tasksmith/client"
)

var ErrClientUnavailable = errors.New("client unavailable")

func UseCache() *wind.Client { return wind.UseClient() }

func useClientQuery[K comparable, T any](
	c *client.Client,
	key K,
	enabled bool,
	fetch func(context.Context) (T, error),
) wind.Result[T] {
	res := wind.Use(key, promise.WrapWithProps(func(ctx context.Context, _ K) (T, error) {
		if c == nil {
			var zero T
			return zero, ErrClientUnavailable
		}

		return fetch(ctx)
	}), wind.Options{Enabled: wind.Some(c != nil && enabled)})

	if !enabled {
		res.Refetch = func() {}
	} else if c == nil {
		res.IsLoading = false
		res.IsFetching = false
		res.IsError = true
		res.Error = ErrClientUnavailable
		res.Refetch = func() {}
	}

	return res
}

func useMutation[P, R any](
	c *client.Client,
	run func(context.Context, P) (R, error),
	opts wind.MutationOptions[P, R],
) wind.MutationResult[P] {
	return wind.UseMutation(promise.WrapWithProps(func(ctx context.Context, p P) (R, error) {
		if c == nil {
			var zero R
			return zero, ErrClientUnavailable
		}

		return run(ctx, p)
	}), opts)
}

func invalidateOnSuccess[P any](key any, done func(error)) wind.MutationOptions[P, struct{}] {
	return wind.MutationOptions[P, struct{}]{
		OnSuccess: func(_ struct{}, _ P, mc wind.MutationContext) {
			mc.Client.InvalidateQueries(key)
			done(nil)
		},
		OnError: func(err error, _ P, _ wind.MutationContext) { done(err) },
	}
}

func useTimedClientQuery[K comparable, T any](
	c *client.Client,
	key K,
	enabled bool,
	timeout time.Duration,
	fetch func(context.Context) (T, error),
) wind.Result[T] {
	return useClientQuery(c, key, enabled, func(ctx context.Context) (T, error) {
		requestCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		return fetch(requestCtx)
	})
}
