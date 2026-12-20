package components

import "testing"

func TestLabelFromValueRule(t *testing.T) {
	label, symKind := labelFromValue("rule", "go-error-handling")
	if label != "go-error-handling" {
		t.Errorf("label = %q, want %q", label, "go-error-handling")
	}

	if symKind != "" {
		t.Errorf("symKind = %q, want empty for rule refs", symKind)
	}
}

func TestKnownPrefixesIncludesRule(t *testing.T) {
	if got := knownPrefixes["@rule:"]; got != "rule" {
		t.Errorf("knownPrefixes[@rule:] = %q, want %q", got, "rule")
	}
}
