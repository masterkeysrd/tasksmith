package workspace_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func TestReadWriteMetadata(t *testing.T) {
	wsDir := t.TempDir()
	meta := workspace.Metadata{
		Schema:  1,
		Version: "v1.2.3",
	}

	if err := workspace.WriteMetadata(wsDir, meta); err != nil {
		t.Fatalf("WriteMetadata failed: %v", err)
	}

	read, err := workspace.ReadMetadata(wsDir)
	if err != nil {
		t.Fatalf("ReadMetadata failed: %v", err)
	}

	if read.Schema != 1 || read.Version != "v1.2.3" {
		t.Fatalf("read metadata mismatch: %+v", read)
	}
}

func TestReadMetadataLegacyFallback(t *testing.T) {
	wsDir := t.TempDir()

	cleanDir, err := fsutils.CleanPath(wsDir)
	if err != nil {
		t.Fatalf("CleanPath failed: %v", err)
	}

	wsDataDir, err := xdg.WorkspaceDir(cleanDir)
	if err != nil {
		t.Fatalf("WorkspaceDir failed: %v", err)
	}

	if err := os.MkdirAll(wsDataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	legacyPath := filepath.Join(wsDataDir, "setup.json")
	legacyData := map[string]string{
		"version": "1.0.5",
	}
	raw, _ := json.Marshal(legacyData)
	_ = os.WriteFile(legacyPath, raw, 0o644)

	read, err := workspace.ReadMetadata(wsDir)
	if err != nil {
		t.Fatalf("expected ReadMetadata to fall back to setup.json, got error: %v", err)
	}

	if read.Version != "v1.0.5" {
		t.Fatalf("expected version v1.0.5, got %s", read.Version)
	}
}

func TestEnsureMetadata(t *testing.T) {
	wsDir := t.TempDir()

	// Not configured yet
	_, err := workspace.EnsureMetadata(wsDir, "v1.0.0")
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for unconfigured workspace, got: %v", err)
	}

	// Create WORKSPACE.md -> now configured
	_ = os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte("name: test"), 0o644)

	meta, err := workspace.EnsureMetadata(wsDir, "v1.0.0")
	if err != nil {
		t.Fatalf("EnsureMetadata failed: %v", err)
	}

	if meta.Version != "v1.0.0" {
		t.Fatalf("expected v1.0.0, got %s", meta.Version)
	}
}

func TestRunMigrationsDowngradeAndDev(t *testing.T) {
	wsDir := t.TempDir()
	_ = workspace.WriteMetadata(wsDir, workspace.Metadata{Schema: 1, Version: "v2.0.0"})

	ctx := context.Background()
	// Downgrade: running v1.0.0 vs stored v2.0.0
	if err := workspace.RunMigrations(ctx, wsDir, "v1.0.0"); err != nil {
		t.Fatalf("expected downgrade to succeed without error, got: %v", err)
	}

	meta, _ := workspace.ReadMetadata(wsDir)
	if meta.Version != "v2.0.0" {
		t.Fatalf("expected version to remain v2.0.0, got %s", meta.Version)
	}

	for _, v := range []string{
		"v0.0.0-dev",
		"v3.0.0+dirty",
		"v3.0.1-0.20260102030405-abcdef012345",
	} {
		t.Run(v, func(t *testing.T) {
			if err := workspace.RunMigrations(ctx, wsDir, v); err != nil {
				t.Fatalf("expected dev build to skip migrations, got: %v", err)
			}

			meta, err := workspace.ReadMetadata(wsDir)
			if err != nil {
				t.Fatal(err)
			}

			if meta.Version != "v2.0.0" {
				t.Fatalf("expected version to remain v2.0.0, got %s", meta.Version)
			}
		})
	}
}

func TestRunMigrationsAscendingAndFailure(t *testing.T) {
	dir := t.TempDir()
	if err := workspace.WriteMetadata(dir, workspace.Metadata{Version: "v1.0.0"}); err != nil {
		t.Fatal(err)
	}

	var applied []string

	versions := []string{"v1.2.0", "v1.1.0", "v1.1.5"}

	var actions []workspace.MigrationAction
	for _, target := range versions {
		actions = append(actions, workspace.MigrationAction{
			TargetVersion:    target,
			TouchesCommitted: target == "v1.1.5",
			Apply: func(context.Context, string) error {
				applied = append(applied, target)
				return nil
			},
		})
	}

	if err := workspace.RunMigrations(t.Context(), dir, "v1.2.0", actions...); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(applied, []string{"v1.1.0", "v1.2.0"}) {
		t.Fatalf("unexpected applied migrations: %v", applied)
	}

	for i, action := range actions {
		if action.TargetVersion != versions[i] {
			t.Fatalf("actions[%d] changed from %s to %s", i, versions[i], action.TargetVersion)
		}
	}

	meta, err := workspace.ReadMetadata(dir)
	if err != nil {
		t.Fatal(err)
	}

	if meta.Version != "v1.2.0" {
		t.Fatalf("expected stored version v1.2.0, got %s", meta.Version)
	}

	pending, err := workspace.PendingUpgrades(dir, "v1.2.0", actions...)
	if err != nil {
		t.Fatal(err)
	}

	if len(pending) != 1 || pending[0].TargetVersion != "v1.1.5" {
		t.Fatalf("expected pending review for v1.1.5, got %+v", pending)
	}
}

func TestRunMigrationsFailureStopsAtLastApplied(t *testing.T) {
	dir := t.TempDir()
	if err := workspace.WriteMetadata(dir, workspace.Metadata{Version: "v1.0.0"}); err != nil {
		t.Fatal(err)
	}

	failErr := errors.New("boom")
	actions := []workspace.MigrationAction{
		{
			TargetVersion: "v1.0.1",
			Apply:         func(context.Context, string) error { return nil },
		},
		{
			TargetVersion: "v1.0.2",
			Apply:         func(context.Context, string) error { return failErr },
		},
		{
			TargetVersion: "v1.0.3",
			Apply: func(context.Context, string) error {
				t.Error("ran migration after failure")
				return nil
			},
		},
	}

	err := workspace.RunMigrations(t.Context(), dir, "v1.0.3", actions...)
	if !errors.Is(err, failErr) {
		t.Fatalf("expected %v, got %v", failErr, err)
	}

	meta, err := workspace.ReadMetadata(dir)
	if err != nil {
		t.Fatal(err)
	}

	if meta.Version != "v1.0.1" {
		t.Fatalf("expected stored version v1.0.1 after failure, got %s", meta.Version)
	}
}

func TestMetadataWritesDoNotShareTemporaryPath(t *testing.T) {
	dir := t.TempDir()

	path, err := workspace.MetadataPath(dir)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}

	results := make(chan error, 16)
	for range cap(results) {
		go func() { results <- workspace.WriteMetadata(dir, workspace.Metadata{Version: "v1.0.1"}) }()
	}

	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}

	got, err := workspace.ReadMetadata(dir)
	if err != nil || got.Version != "v1.0.1" {
		t.Fatalf("read back: %+v, %v", got, err)
	}
}
