package api

import (
	"bytes"
	"encoding/json"
)

// PatchValue distinguishes an omitted JSON field (Set == false), an explicit
// JSON null that resets/deletes the key (Set == true, Value == nil), and a
// concrete replacement value (Set == true, Value != nil).
type PatchValue[T any] struct {
	Set   bool
	Value *T
}

// PatchSet constructs a PatchValue that sets a concrete value.
func PatchSet[T any](v T) PatchValue[T] {
	return PatchValue[T]{
		Set:   true,
		Value: &v,
	}
}

// PatchReset constructs a PatchValue that clears/resets the target key so the
// scope inherits from lower-precedence settings or built-in defaults.
func PatchReset[T any]() PatchValue[T] {
	return PatchValue[T]{
		Set:   true,
		Value: nil,
	}
}

// IsZero reports whether the field was omitted from a patch payload.
func (p PatchValue[T]) IsZero() bool {
	return !p.Set
}

// MarshalJSON encodes an explicit reset as JSON null and an explicit value as T.
func (p PatchValue[T]) MarshalJSON() ([]byte, error) {
	if !p.Set || p.Value == nil {
		return []byte("null"), nil
	}

	return json.Marshal(*p.Value)
}

// UnmarshalJSON marks Set true and records either nil (for JSON null) or the
// decoded value of T.
func (p *PatchValue[T]) UnmarshalJSON(data []byte) error {
	p.Set = true

	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		p.Value = nil
		return nil
	}

	var v T
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}

	p.Value = &v

	return nil
}
