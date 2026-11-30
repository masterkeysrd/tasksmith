package errs

import (
	"errors"
	"fmt"
	"iter"
	"maps"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
)

type Kind = api.ErrorKind

type Code = api.ErrorCode

const (
	Other        = api.ErrKindOther
	Invalid      = api.ErrKindInvalid
	NotFound     = api.ErrKindNotFound
	Conflict     = api.ErrKindConflict
	Permission   = api.ErrKindPermission
	Unauthorized = api.ErrKindUnauthorized
	TooLarge     = api.ErrKindTooLarge
	Internal     = api.ErrKindInternal
	Unavailable  = api.ErrKindUnavailable
)

type Details map[string]any

type Error struct {
	Kind    Kind
	Code    Code
	Msg     string
	Details Details
	Err     error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}

	switch {
	case e.Err != nil && e.Msg != "":
		return e.Msg + ": " + e.Err.Error()
	case e.Err != nil:
		return e.Err.Error()
	case e.Msg != "":
		return e.Msg
	default:
		return kindMessage(e.Kind)
	}
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}

	return e.Err
}

func E(args ...any) error {
	if len(args) == 0 {
		panic("errs.E: no arguments")
	}

	e := new(Error)
	var messages []string

	for _, arg := range args {
		switch v := arg.(type) {
		case nil:
		case Kind:
			if v != Other {
				e.Kind = v
			}
		case Code:
			if v != "" {
				e.Code = v
			}
		case Details:
			if e.Details == nil {
				e.Details = make(Details)
			}
			maps.Copy(e.Details, v)
		case string:
			if v != "" {
				messages = append(messages, v)
			}
		case error:
			e.Err = v
		default:
			panic(fmt.Sprintf("errs.E: unsupported argument %T", arg))
		}
	}
	e.Msg = strings.Join(messages, ": ")

	return e
}

func kindMessage(kind Kind) string {
	switch kind {
	case Other:
		return "other"
	case NotFound:
		return "not found"
	case Permission:
		return "permission denied"
	case TooLarge:
		return "too large"
	case Internal:
		return "internal error"
	default:
		return string(kind)
	}
}

func fields(root error) iter.Seq[Error] {
	return func(yield func(Error) bool) {
		for err := root; err != nil; err = errors.Unwrap(err) {
			switch e := err.(type) {
			case *Error:
				if e != nil && !yield(*e) {
					return
				}
			case *api.Error:
				if e != nil && !yield(Error{Kind: e.Kind, Code: e.Code, Details: e.Details}) {
					return
				}
			}

			if joined, ok := err.(interface{ Unwrap() []error }); ok {
				for _, child := range joined.Unwrap() {
					for e := range fields(child) {
						if !yield(e) {
							return
						}
					}
				}

				return
			}
		}
	}
}

func KindOf(err error) Kind {
	for e := range fields(err) {
		if e.Kind != Other {
			return e.Kind
		}
	}

	return Other
}

func CodeOf(err error) Code {
	for e := range fields(err) {
		if e.Code != "" {
			return e.Code
		}
	}

	return ""
}

func DetailsOf(err error) map[string]any {
	var out map[string]any

	for e := range fields(err) {
		for k, v := range e.Details {
			if out == nil {
				out = make(map[string]any)
			}

			if _, exists := out[k]; !exists {
				out[k] = v
			}
		}
	}

	return out
}

func IsKind(err error, kind Kind) bool { return err != nil && KindOf(err) == kind }
