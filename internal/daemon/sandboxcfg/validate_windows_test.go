//go:build windows

package sandboxcfg

import (
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
)

func TestResolveUserPathWindowsBackslashAndDriveNormalization(t *testing.T) {
	gotHome, err := resolveUserPath(
		api.ScopeGlobal,
		`~\Secrets\keys`,
		"",
		`c:\fake-users\alice`,
	)
	if err != nil {
		t.Fatalf("resolveUserPath(~\\Secrets): %v", err)
	}

	if gotHome != `C:\fake-users\alice\Secrets\keys` {
		t.Fatalf("resolveUserPath(~\\Secrets) = %q, want C:\\fake-users\\alice\\Secrets\\keys", gotHome)
	}

	gotDrive, err := resolveUserPath(
		api.ScopeGlobal,
		`d:/build/out`,
		"",
		`C:\Users\Alice`,
	)
	if err != nil {
		t.Fatalf("resolveUserPath(d:/build/out): %v", err)
	}

	if gotDrive != `D:\build\out` {
		t.Fatalf("resolveUserPath(d:/build/out) = %q, want D:\\build\\out", gotDrive)
	}

	if _, err := resolveUserPath(
		api.ScopeGlobal,
		`~other\dir`,
		"",
		`C:\Users\Alice`,
	); err == nil {
		t.Fatal("expected ~other\\dir to be rejected")
	}
}
