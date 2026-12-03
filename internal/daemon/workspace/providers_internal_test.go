package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
)

// initWorkspaceTier drops a minimal WORKSPACE.md so the loader treats the
// temporary directory as a configured workspace and walks .agents/.
func initWorkspaceTier(t *testing.T, root string) {
	t.Helper()

	body := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: test-ws\n---\n"
	if err := os.WriteFile(filepath.Join(root, "WORKSPACE.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAssignModelAliasesRestoresSourceOnWriteFailure(t *testing.T) {
	root := t.TempDir()
	initWorkspaceTier(t, root)

	dir := filepath.Join(root, ".agents", "providers")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"prova", "provb"} {
		body := "apiVersion: warp/v1alpha1\nkind: ModelProvider\nmetadata:\n  name: " + name +
			"\nspec:\n  type: openai\n  models:\n    - id: model\n      name: model\n      aliases: [fast]\n"

		path := filepath.Join(dir, name+".provider.yaml")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	w, err := Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}

	pathB := filepath.Join(dir, "provb.provider.yaml")

	original, err := os.ReadFile(pathB)
	if err != nil {
		t.Fatal(err)
	}
	fail := errors.New("destination write failed")

	err = w.assignModelAliases(
		"prova",
		"model",
		[]string{"fast"},
		false,
		func(path string, data []byte, mode os.FileMode) error {
			if filepath.Base(path) == "prova.provider.yaml" {
				return fail
			}

			return fsutils.WriteFileAtomic(path, data, mode)
		},
	)
	if !errors.Is(err, fail) {
		t.Fatalf("expected destination failure, got %v", err)
	}

	restored, err := os.ReadFile(pathB)
	if err != nil || !bytes.Equal(original, restored) {
		t.Fatalf("source manifest not restored: %q, %v", restored, err)
	}
}
