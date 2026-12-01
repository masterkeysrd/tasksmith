package providers

import (
	"context"
	"fmt"

	loomtypesafe "github.com/masterkeysrd/loom/providers/typesafe"
)

func openTypeSafe(ctx context.Context, cfg Spec) (*Instance, error) {
	inst := &Instance{}

	httpClient, token := inst.httpClient(cfg, []string{"Authorization"})
	if inst.AuthErr != nil {
		return inst, nil
	}

	var opts []loomtypesafe.Option
	if token != "" {
		opts = append(opts, loomtypesafe.WithAPIKey(token))
	}

	if cfg.Endpoint != "" {
		opts = append(opts, loomtypesafe.WithBaseURL(cfg.Endpoint))
	}
	opts = append(opts, loomtypesafe.WithHTTPClient(httpClient))

	typesafeProv, err := loomtypesafe.NewProvider(opts...)
	if err != nil {
		inst.AuthErr = fmt.Errorf("gateway: typesafe provider error: %w", err)
		inst.Warning = inst.AuthErr.Error()

		return inst, nil
	}
	inst.Decision = typesafeProv

	return inst, nil
}
