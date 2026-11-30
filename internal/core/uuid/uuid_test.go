package uuid

import (
	"sort"
	"strings"
	"testing"
	"time"
	"uuid"
)

func TestMonotonicOrdersBySequence(t *testing.T) {
	base := time.Now().UTC()
	const count = 5000 // spans the 4096-per-millisecond rollover

	ids := make([]string, count)
	for i := range ids {
		ids[i] = Monotonic(base, i)
	}

	sorted := append([]string(nil), ids...)
	sort.Strings(sorted)

	for i := range ids {
		if ids[i] != sorted[i] {
			t.Fatalf("id %d = %q, want %q (sequence order must match lexicographic order)", i, ids[i], sorted[i])
		}
	}
}

func TestMonotonicShape(t *testing.T) {
	id, err := uuid.Parse(Monotonic(time.Now().UTC(), 0))
	if err != nil {
		t.Fatalf("Monotonic did not produce a valid UUID: %v", err)
	}

	if id[6]>>4 != 7 {
		t.Errorf("version = %d, want 7", id[6]>>4)
	}

	if id[8]>>6 != 2 {
		t.Errorf("variant = %v, want RFC4122", id[8]>>6)
	}
}

func TestV7TimestampAndValidation(t *testing.T) {
	const canonical = "017f22e2-79b0-7cc3-98c4-dc0c0c07398f"
	for _, input := range []string{canonical, strings.ToUpper(canonical), "urn:uuid:" + canonical} {
		if Validate(input) != (input == canonical) {
			t.Errorf("Validate(%q) does not reflect canonical form", input)
		}

		got, err := ExtractTime(input)
		if err != nil || got != time.UnixMilli(1645557742000).UTC() {
			t.Errorf("ExtractTime(%q) = %v, %v", input, got, err)
		}
	}

	if Validate("017f22e2-79b0-7cc3-18c4-dc0c0c07398f") {
		t.Error("Validate accepted a non-RFC variant")
	}

	for _, input := range []string{"invalid", uuid.NewV4().String()} {
		if Validate(input) {
			t.Errorf("Validate(%q) = true", input)
		}

		if _, err := ExtractTime(input); err == nil {
			t.Errorf("ExtractTime(%q) accepted invalid input", input)
		}
	}
}
