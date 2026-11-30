package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

// resourceAPIError maps the workspace tool/MCP patch layer's sentinel errors
// onto HTTP semantics so clients can distinguish "no such resource" from
// "read-only manifest" or "an exclusion pattern still matches" without parsing
// message text.
func resourceAPIError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, workspace.ErrToolNotFound), errors.Is(err, workspace.ErrMCPNotFound):
		return errs.E(errs.NotFound, api.ErrCodeNotFound, err)
	case errors.Is(err, workspace.ErrManifestReadOnly):
		return errs.E(errs.Conflict, api.ErrCodeManifestReadOnly, err)
	case errors.Is(err, workspace.ErrNoSafePolicyEdit):
		return errs.E(errs.Conflict, api.ErrCodePolicyPatternConflict, err)
	default:
		return err
	}
}

// SetToolEnabled patches availability for the named tool — spec.enabled on its
// own manifest when writable, otherwise a WORKSPACE.md tools policy exclusion —
// and hot-reloads the workspace so sessions, listings, and the deferred tool
// catalog agree immediately.
func (d *Daemon) SetToolEnabled(ctx context.Context, rawWS, name string, enabled bool) ([]api.Tool, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(name) == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "tool name is required")
	}
	var result []api.Tool
	err = rt.ApplyReload(ctx, func(reload func() error) error {
		if err := resourceAPIError(rt.Workspace().SetToolEnabled(name, enabled)); err != nil {
			return err
		}

		if err := reload(); err != nil {
			return fmt.Errorf("daemon: reload workspace after tool update: %w", err)
		}
		result, err = d.ListTools(ctx, rawWS, "")

		return err
	})

	return result, err
}

// SetMCPEnabled patches availability for the named MCP server and hot-reloads
// the workspace. The reload's MCP sync closes a newly disabled server (and
// unregisters its tools), while re-enabling spawns and connects it.
func (d *Daemon) SetMCPEnabled(ctx context.Context, rawWS, name string, enabled bool) ([]api.MCPServer, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(name) == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "MCP server name is required")
	}
	var result []api.MCPServer
	err = rt.ApplyReload(ctx, func(reload func() error) error {
		if err := resourceAPIError(rt.RootWorkspace().SetMCPEnabled(name, enabled)); err != nil {
			return err
		}

		if err := reload(); err != nil {
			return fmt.Errorf("daemon: reload workspace after MCP update: %w", err)
		}
		result, err = d.ListMCPs(ctx, rawWS)

		return err
	})

	return result, err
}
