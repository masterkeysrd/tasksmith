package sandboxcfg

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
)

func TestResolveUserPathInternal(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	workDir := filepath.Join(t.TempDir(), "work")

	got, err := resolveUserPath(api.ScopeGlobal, "~/Secrets/keys", "", home)
	if err != nil {
		t.Fatalf("resolveUserPath(~/Secrets/keys): %v", err)
	}

	want := fsutils.ResolveDeepestExisting(filepath.Join(home, "Secrets", "keys"))
	if got != want {
		t.Fatalf("resolveUserPath(~/Secrets/keys) = %q, want %q", got, want)
	}

	gotBackslash, err := resolveUserPath(api.ScopeGlobal, `~\Secrets`, "", home)
	if err != nil {
		t.Fatalf("resolveUserPath(~\\Secrets): %v", err)
	}

	wantBackslash := fsutils.ResolveDeepestExisting(filepath.Join(home, "Secrets"))
	if gotBackslash != wantBackslash {
		t.Fatalf("resolveUserPath(~\\Secrets) = %q, want %q", gotBackslash, wantBackslash)
	}

	if _, err := resolveUserPath(api.ScopeGlobal, `~other\dir`, "", home); !errors.Is(err, ErrInvalidValue) {
		t.Fatalf("resolveUserPath(~other\\dir) error = %v, want ErrInvalidValue", err)
	}

	if _, err := resolveUserPath(api.ScopeGlobal, "~/docs", "", ""); !errors.Is(err, ErrInvalidValue) {
		t.Fatalf("resolveUserPath(~/docs with empty home) error = %v, want ErrInvalidValue", err)
	}

	if _, err := resolveUserPath(api.ScopeProject, "rel/dir", "", home); !errors.Is(err, ErrInvalidValue) {
		t.Fatalf("resolveUserPath(rel/dir with empty workDir) error = %v, want ErrInvalidValue", err)
	}

	gotProj, err := resolveUserPath(api.ScopeProject, "rel/dir", workDir, home)
	if err != nil {
		t.Fatalf("resolveUserPath(project rel/dir): %v", err)
	}

	if gotProj == "" || !filepath.IsAbs(gotProj) {
		t.Fatalf("resolveUserPath(project rel/dir) = %q, want resolved abs path", gotProj)
	}
}
