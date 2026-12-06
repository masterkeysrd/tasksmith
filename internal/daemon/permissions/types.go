package permissions

import (
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
)

// Sentinel errors returned by the permissions package.
var (
	ErrInvalidConfig = errs.E(errs.Invalid, "permissions: invalid configuration")
	ErrInvalidRule   = errs.E(errs.Invalid, "permissions: invalid rule")
	ErrInvalidScope  = errs.E(errs.Invalid, "permissions: invalid scope")

	ErrInvalidDecision = errs.E(errs.Invalid, "permissions: invalid permission decision")
)

// ValidatePermissions checks that every rule in Allow and Deny conforms to the "tool(pattern)" syntax.
func ValidatePermissions(p api.Permissions) error {
	for _, r := range p.Allow {
		if _, _, err := ParseRule(r); err != nil {
			return err
		}
	}

	for _, r := range p.Deny {
		if _, _, err := ParseRule(r); err != nil {
			return err
		}
	}

	return nil
}
