package errs

import (
	"errors"
	"fmt"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
)

func TestE(t *testing.T) {
	cause := errors.New("cause")

	err := E(
		Invalid,
		Conflict,
		Other,
		Code("one"),
		Code("two"),
		Code(""),
		"outer",
		"",
		"inner",
		errors.New("old"),
		cause,
		nil,
	)
	if err.Error() != "outer: inner: cause" ||
		errors.Unwrap(err) != cause ||
		KindOf(err) != Conflict ||
		CodeOf(err) != "two" {
		t.Fatalf("unexpected error: %#v", err)
	}

	for _, tc := range []struct {
		err  error
		want string
	}{
		{E(nil), "other"},
		{E("message"), "message"},
		{E(cause), "cause"},
		{E(Invalid), "invalid"},
		{E(NotFound), "not found"},
		{E(Conflict), "conflict"},
		{E(Permission), "permission denied"},
		{E(Unauthorized), "unauthorized"},
		{E(TooLarge), "too large"},
		{E(Internal), "internal error"},
	} {
		if got := tc.err.Error(); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestInvalidConstructor(t *testing.T) {
	for _, args := range [][]any{nil, {42}} {
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic")
				}
			}()
			t.Fatalf("unexpected return: %v", E(args...))
		})
	}
}

func TestClassification(t *testing.T) {
	sentinel := E(NotFound, Code("missing"), "missing item")

	wrapped := fmt.Errorf("lookup: %w", E("item", fmt.Errorf("db: %w", sentinel)))
	if !errors.Is(wrapped, sentinel) || !IsKind(wrapped, NotFound) || CodeOf(wrapped) != "missing" {
		t.Fatalf("lost classification or identity: %v", wrapped)
	}

	if err := E(Conflict, wrapped); KindOf(err) != Conflict || CodeOf(err) != "missing" {
		t.Fatalf("unexpected kind override: %#v", err)
	}

	if err := E(Code("custom"), wrapped); KindOf(err) != NotFound || CodeOf(err) != "custom" {
		t.Fatalf("unexpected code override: %#v", err)
	}

	joined := errors.Join(E("context"), E(Conflict), wrapped)
	if KindOf(joined) != Conflict || CodeOf(joined) != "missing" {
		t.Fatalf("unexpected joined error classification: %v", joined)
	}

	if IsKind(nil, Other) || KindOf(nil) != Other || CodeOf(nil) != "" || !IsKind(errors.New("plain"), Other) {
		t.Fatal("unexpected classification of unclassified errors")
	}

	var typedNil *Error
	if typedNil.Error() != "" ||
		typedNil.Unwrap() != nil ||
		KindOf(typedNil) != Other ||
		CodeOf(typedNil) != "" ||
		!IsKind(typedNil, Other) {
		t.Fatal("unexpected handling of typed-nil *Error")
	}
}

func TestDetailsAndWireClassification(t *testing.T) {
	attrs := Details{"key": "original"}
	wire := &api.Error{
		Kind:    Unavailable,
		Code:    api.ErrCodeMCPUnavailable,
		Details: map[string]any{"key": "wire", "wire": true},
	}
	var typedNil *api.Error
	err := E(attrs, Details{"key": "outer"}, errors.Join(typedNil, fmt.Errorf("runtime: %w", wire)))
	attrs["new"] = true

	got := DetailsOf(err)
	if !IsKind(err, Unavailable) || CodeOf(err) != wire.Code || len(got) != 2 || got["key"] != "outer" ||
		got["wire"] != true {
		t.Fatalf("unexpected %v: %v", err, got)
	}
	got["key"] = "changed"

	if DetailsOf(err)["key"] != "outer" || DetailsOf(typedNil) != nil || KindOf(typedNil) != Other ||
		CodeOf(typedNil) != "" {
		t.Fatal("unsafe detail or typed nil handling")
	}
}
