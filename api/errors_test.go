package api

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestErrorFormatting(t *testing.T) {
	for _, tc := range []struct {
		e    *Error
		want string
	}{
		{nil, ""},
		{&Error{Message: "failed"}, "api: failed"},
		{&Error{Code: "custom", Message: "failed"}, "api: custom: failed"},
		{&Error{Kind: ErrKindConflict, Message: "failed"}, "api: conflict: failed"},
		{&Error{Kind: ErrKindConflict, Code: "conflict", Message: "failed"}, "api: conflict: failed"},
		{&Error{Kind: ErrKindConflict, Code: "custom", Message: "failed"}, "api: custom (conflict): failed"},
	} {
		if got := tc.e.Error(); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestCapabilityMismatchDetails(t *testing.T) {
	e := Error{
		Kind: ErrKindConflict, Code: ErrCodeCapabilityMismatch, Message: "missing image",
		Details: map[string]any{"model": "text", "missing_modalities": []string{"image"}},
	}

	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}

	var decoded Error
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}

	for _, v := range []*Error{&e, &decoded} {
		model, missing, ok := v.CapabilityMismatch()
		if !ok || model != "text" || !slices.Equal(missing, []string{"image"}) ||
			v.DetailString("missing_modalities") != "" || v.DetailStrings("model") != nil {
			t.Fatalf("unexpected details: %+v", v.Details)
		}
	}

	for _, v := range []*Error{nil, {}} {
		if _, _, ok := v.CapabilityMismatch(); ok {
			t.Fatal("unexpected mismatch")
		}
	}
}
