package diagnostics_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/daemon/diagnostics"
)

var (
	errAlpha = errors.New("alpha failure")
	errBeta  = errors.New("beta failure")
)

func matching(target error, diag diagnostics.Diagnostic) diagnostics.Extractor {
	return func(err error) (diagnostics.Diagnostic, bool) {
		if !errors.Is(err, target) {
			return diagnostics.Diagnostic{}, false
		}

		return diag, true
	}
}

func TestDescribeIgnoresUnrecognizedErrors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "diagnostics")
	extractor := matching(errAlpha, diagnostics.Diagnostic{Summary: "alpha"})
	rec := diagnostics.NewRecorder(dir, log.Default(), extractor)

	if msg, ok := rec.Describe(errors.New("other")); ok || msg != "" {
		t.Fatalf("expected no match, got %q (ok=%v)", msg, ok)
	}

	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no directory to be created, got %v", err)
	}
}

func TestDescribeSavesArtifactUnmodifiedWithOwnerOnlyMode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "diagnostics")
	artifact := []byte("raw \x00 payload\n" + strings.Repeat("y", 5000))
	rec := diagnostics.NewRecorder(dir, log.Default(), matching(errAlpha, diagnostics.Diagnostic{
		Kind:      "alpha/../kind",
		Summary:   "alpha summary",
		Artifact:  artifact,
		Extension: ".dump.txt",
	}))

	msg, ok := rec.Describe(errAlpha)
	if !ok {
		t.Fatal("expected a match")
	}

	files, err := filepath.Glob(filepath.Join(dir, "alpha____kind-*.dump.txt"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one sanitized artifact file, got %v (err=%v)", files, err)
	}

	saved, err := os.ReadFile(files[0])
	if err != nil || string(saved) != string(artifact) {
		t.Fatalf("saved artifact differs from the original (err=%v)", err)
	}

	info, err := os.Stat(files[0])
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("expected a 0600 file, got %v (err=%v)", info, err)
	}

	if want := "alpha summary; details saved to " + files[0]; msg != want {
		t.Fatalf("message = %q, want %q", msg, want)
	}
}

func TestDescribeDefaultsExtensionAndKind(t *testing.T) {
	dir := t.TempDir()
	rec := diagnostics.NewRecorder(dir, log.Default(), matching(errAlpha, diagnostics.Diagnostic{
		Summary:  "alpha",
		Artifact: []byte("data"),
	}))

	if _, ok := rec.Describe(errAlpha); !ok {
		t.Fatal("expected a match")
	}

	files, err := filepath.Glob(filepath.Join(dir, "unknown-*.txt"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one unknown-*.txt file, got %v (err=%v)", files, err)
	}
}

func TestDescribeWithoutArtifactReturnsSummaryOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "diagnostics")
	extractor := matching(errAlpha, diagnostics.Diagnostic{Summary: "alpha"})
	rec := diagnostics.NewRecorder(dir, log.Default(), extractor)

	msg, ok := rec.Describe(errAlpha)
	if !ok || msg != "alpha" {
		t.Fatalf("message = %q (ok=%v), want %q", msg, ok, "alpha")
	}

	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no directory to be created, got %v", err)
	}
}

func TestDescribeKeepsSummaryWhenArtifactCannotBeSaved(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	extractor := matching(errAlpha, diagnostics.Diagnostic{
		Summary:  "alpha summary",
		Artifact: []byte("data"),
	})
	rec := diagnostics.NewRecorder(filepath.Join(blocker, "diagnostics"), log.Default(), extractor)

	msg, ok := rec.Describe(errAlpha)
	if !ok || msg != "alpha summary" {
		t.Fatalf("message = %q (ok=%v), want the bare summary", msg, ok)
	}
}

func TestDescribeUsesFirstMatchingExtractor(t *testing.T) {
	rec := diagnostics.NewRecorder(
		t.TempDir(),
		log.Default(),
		matching(errBeta, diagnostics.Diagnostic{Summary: "beta"}),
		matching(errAlpha, diagnostics.Diagnostic{Summary: "alpha first"}),
		matching(errAlpha, diagnostics.Diagnostic{Summary: "alpha second"}),
	)

	if msg, ok := rec.Describe(errAlpha); !ok || msg != "alpha first" {
		t.Fatalf("message = %q (ok=%v), want %q", msg, ok, "alpha first")
	}

	if msg, ok := rec.Describe(errBeta); !ok || msg != "beta" {
		t.Fatalf("message = %q (ok=%v), want %q", msg, ok, "beta")
	}
}
