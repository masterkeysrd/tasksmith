//go:build !windows

package guard

import "testing"

func TestUnixCaseSensitivePolicy(t *testing.T) {
	if IsSecretEnvFile(".ENV") {
		t.Fatal("expected uppercase .ENV not to match on case-sensitive Unix")
	}

	if IsProtectedPath(".GIT/config", "/tmp/workspace") {
		t.Error("expected .GIT/config not to match on case-sensitive Unix")
	}

	if pathsEqual("/repo/WORKSPACE.MD", "/repo/workspace.md") {
		t.Error("expected pathsEqual to compare case-sensitively on Unix")
	}
}
