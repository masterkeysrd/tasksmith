package queries

import (
	"context"
	"time"

	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/kite/promise"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
)

type daemonHealthKey struct{ socket string }

func UseDaemonHealth(socket string) wind.Result[*api.HealthResponse] {
	c := controller.Use().Client()

	return useTimedClientQuery(
		c,
		daemonHealthKey{socket},
		true,
		time.Second,
		func(ctx context.Context) (*api.HealthResponse, error) {
			return c.Health(ctx)
		},
	)
}

func UseDaemonAction(socket string) wind.MutationResult[string] {
	st := controller.Use()
	key := daemonHealthKey{socket}
	runAction := func(ctx context.Context, action string) (*api.HealthResponse, error) {
		timeout := 10 * time.Second
		if action == "stop" {
			timeout = 15 * time.Second
		}

		// Detach unmount cancellation so closing /daemon mid-restart never aborts
		// a shutdown/respawn handoff after the old daemon was already stopped.
		actionCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()

		switch action {
		case "start":
			return st.StartDaemon(actionCtx)
		case "restart":
			return st.RestartDaemon(actionCtx)
		default:
			return nil, st.StopDaemon(actionCtx)
		}
	}
	actionOptions := wind.MutationOptions[string, *api.HealthResponse]{
		OnSuccess: func(h *api.HealthResponse, _ string, mc wind.MutationContext) {
			wind.SetQueryData(mc.Client, key, h)
		},
		OnError: func(_ error, _ string, mc wind.MutationContext) {
			wind.SetQueryData(mc.Client, key, (*api.HealthResponse)(nil))
		},
	}

	return wind.UseMutation(promise.WrapWithProps(runAction), actionOptions)
}
