package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Workspace owns a temporary fixture tree for the lifetime of a test.
type Workspace struct {
	t   testing.TB
	dir string
}

func NewWorkspace(t testing.TB) *Workspace {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	return &Workspace{t: t, dir: dir}
}
func (w *Workspace) Dir() string { return w.dir }

// WithFile writes a workspace-relative fixture, creating missing parent directories.
func (w *Workspace) WithFile(rel, content string) *Workspace {
	w.t.Helper()

	if !filepath.IsLocal(rel) {
		w.t.Fatalf("invalid fixture path: %q", rel)
	}

	path := filepath.Join(w.dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		w.t.Fatal(err)
	}

	return w
}

func (w *Workspace) WithManifest(content string) *Workspace {
	return w.WithFile("WORKSPACE.md", content)
}

func (w *Workspace) WithRule(name, content string) *Workspace {
	return w.WithFile(".agents/rules/"+name+".rule.md", content)
}

func (w *Workspace) WithSkill(name, content string) *Workspace {
	return w.WithFile(".agents/skills/"+name+"/SKILL.md", content)
}

func (w *Workspace) WithTool(name, content string) *Workspace {
	return w.WithFile(".agents/tools/"+name+".tool.md", content)
}

func (w *Workspace) WithMCP(name, content string) *Workspace {
	return w.WithFile(".agents/mcps/"+name+".mcp.yaml", content)
}

func (w *Workspace) WithProvider(name, content string) *Workspace {
	return w.WithFile(".agents/providers/"+name+".provider.yaml", content)
}

// WithGitInit initializes a repository without creating commits or configuring an identity.
func (w *Workspace) WithGitInit() *Workspace {
	w.t.Helper()

	cmd := exec.CommandContext(w.t.Context(), "git", "init", "--quiet", w.dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		w.t.Fatalf("git init: %v: %s", err, out)
	}

	return w
}

func (w *Workspace) ReadFile(t testing.TB, rel string) string {
	t.Helper()

	if !filepath.IsLocal(rel) {
		t.Fatalf("invalid fixture path: %q", rel)
	}

	b, err := os.ReadFile(filepath.Join(w.dir, rel))
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}
