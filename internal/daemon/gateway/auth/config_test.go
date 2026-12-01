package auth_test

import (
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
)

func TestConfigValidate(t *testing.T) {
	var omitted *auth.Config
	if err := omitted.Validate(); err != nil {
		t.Fatal(err)
	}

	for _, scheme := range []auth.Type{"", " Bearer ", "API-KEY", "basic", "none", "oauth2", "unrecognized"} {
		cfg := auth.Config{Type: scheme}
		if err := cfg.Validate(); (err != nil) != (scheme == "unrecognized") {
			t.Errorf("Validate(%q) = %v", scheme, err)
		}
	}
}
