package api

import (
	"fmt"
	"slices"
)

type ErrorKind string

const (
	ErrKindOther        ErrorKind = ""
	ErrKindInvalid      ErrorKind = "invalid"
	ErrKindNotFound     ErrorKind = "not_found"
	ErrKindConflict     ErrorKind = "conflict"
	ErrKindPermission   ErrorKind = "permission"
	ErrKindUnauthorized ErrorKind = "unauthorized"
	ErrKindTooLarge     ErrorKind = "too_large"
	ErrKindUnavailable  ErrorKind = "unavailable"
	ErrKindInternal     ErrorKind = "internal"
)

type ErrorCode string

const (
	ErrCodeNeedSync              ErrorCode = "need_sync"
	ErrCodeUnknownCommand        ErrorCode = "unknown_command"
	ErrCodeCapabilityMismatch    ErrorCode = "capability_mismatch"
	ErrCodeProviderAuthExpired   ErrorCode = "provider_auth_expired"
	ErrCodeProviderAuthInvalid   ErrorCode = "provider_auth_invalid"
	ErrCodeMCPAuthStatic         ErrorCode = "mcp_auth_static"
	ErrCodeMCPUnavailable        ErrorCode = "mcp_unavailable"
	ErrCodeMCPPolicyProhibited   ErrorCode = "mcp_policy_prohibited"
	ErrCodeManifestReadOnly      ErrorCode = "manifest_read_only"
	ErrCodePolicyPatternConflict ErrorCode = "policy_pattern_conflict"
	ErrCodeAlreadyExists         ErrorCode = "already_exists"
	ErrCodePayloadTooLarge       ErrorCode = "payload_too_large"
	ErrCodeRouteNotFound         ErrorCode = "route_not_found"
	ErrCodeMCPDisabled           ErrorCode = "mcp_disabled"
	ErrCodeBadRequest            ErrorCode = "bad_request"
	ErrCodeNotFound              ErrorCode = "not_found"
	ErrCodeForbidden             ErrorCode = "forbidden"
	ErrCodeConflict              ErrorCode = "conflict"
	ErrCodeUnauthorized          ErrorCode = "unauthorized"
	ErrCodeUnavailable           ErrorCode = "unavailable"
	ErrCodeInternal              ErrorCode = "internal_error"
	ErrCodeError                 ErrorCode = "error"
)

type Error struct {
	Kind    ErrorKind      `json:"kind,omitempty"`
	Code    ErrorCode      `json:"code,omitempty"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func (e *Error) Error() string {
	switch {
	case e == nil:
		return ""
	case e.Code != "" && e.Kind != "" && string(e.Code) != string(e.Kind):
		return fmt.Sprintf("api: %s (%s): %s", e.Code, e.Kind, e.Message)
	case e.Code != "":
		return fmt.Sprintf("api: %s: %s", e.Code, e.Message)
	case e.Kind != "":
		return fmt.Sprintf("api: %s: %s", e.Kind, e.Message)
	default:
		return "api: " + e.Message
	}
}

func (e *Error) DetailString(key string) string {
	if e == nil {
		return ""
	}
	s, _ := e.Details[key].(string)

	return s
}

func (e *Error) DetailStrings(key string) []string {
	if e == nil {
		return nil
	}
	switch v := e.Details[key].(type) {
	case []string:
		return slices.Clone(v)
	case []any:
		out := make([]string, len(v))
		for i, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil
			}
			out[i] = s
		}

		return out
	default:
		return nil
	}
}

func (e *Error) CapabilityMismatch() (model string, missing []string, ok bool) {
	if e == nil || e.Code != ErrCodeCapabilityMismatch {
		return "", nil, false
	}

	return e.DetailString("model"), e.DetailStrings("missing_modalities"), true
}
