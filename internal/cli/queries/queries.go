package queries

import (
	"context"
	"errors"
	"time"

	"github.com/masterkeysrd/kite/extras/wind"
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
	return useClientQueryWithOptions(c, key, enabled, wind.Options{}, fetch)
}

func useClientQueryWithOptions[K comparable, T any](
	c *client.Client,
	key K,
	enabled bool,
	opts wind.Options,
	fetch func(context.Context) (T, error),
) wind.Result[T] {
	opts.Enabled = wind.Some(c != nil && enabled)
	res := wind.Use(key, func(ctx context.Context, _ K) (T, error) {
		if c == nil {
			var zero T
			return zero, ErrClientUnavailable
		}

		return fetch(ctx)
	}, opts)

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
	return wind.UseMutation(func(ctx context.Context, p P) (R, error) {
		if c == nil {
			var zero R
			return zero, ErrClientUnavailable
		}

		return run(ctx, p)
	}, opts)
}

type action[P, R any] struct {
	params P
	done   func(R, error)
}

func useAction[P, R any](timeout time.Duration, run func(context.Context, P) (R, error)) func(P, func(R, error)) {
	mutation := wind.UseMutation(func(ctx context.Context, a action[P, R]) (R, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		return run(ctx, a.params)
	}, wind.MutationOptions[action[P, R], R]{
		OnSettled: func(result R, err error, a action[P, R], _ wind.MutationContext) {
			a.done(result, err)
		},
	})

	return func(p P, done func(R, error)) { mutation.Mutate(action[P, R]{params: p, done: done}) }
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
