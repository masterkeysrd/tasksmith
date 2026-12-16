package std

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/hash"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/ripgrep"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
	"github.com/masterkeysrd/tasksmith/internal/daemon/media"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
)

func TestIndexRefreshEventsAndSubsequenceScoring(t *testing.T) {
	idx := &FileIndex{byPath: map[string]api.WorkspaceFile{"known": {Path: "known"}}}
	for _, tc := range []struct {
		event   sandbox.WatchEvent
		refresh bool
	}{
		{sandbox.WatchEvent{Path: "known", Op: sandbox.WatchChmod}, false},
		{sandbox.WatchEvent{Path: "known", Op: sandbox.WatchWrite}, false},
		{sandbox.WatchEvent{Path: "new", Op: sandbox.WatchWrite}, true},
		{sandbox.WatchEvent{Path: "known", Op: sandbox.WatchWrite | sandbox.WatchRename}, true},
	} {
		if got := idx.needsRefresh(tc.event); got != tc.refresh {
			t.Errorf("needsRefresh(%v) = %t", tc.event, got)
		}
	}

	for _, path := range []string{"Long/path-toSome_file.go", "läñg/path-toSome_file.go"} {
		normal := strings.ToLower(path)
		for _, query := range []string{"ptsf", "pä", "no-match"} {
			got, ok := matchSubsequence(path, normal, query)

			want, found := scoreSubsequence([]rune(path), []rune(normal), []rune(query))
			if got != want || ok != found {
				t.Fatalf("score(%q, %q) = (%d,%t); want (%d,%t)", path, query, got, ok, want, found)
			}
		}
	}
	path := strings.Repeat("long/", 40)

	if allocs := testing.AllocsPerRun(100, func() { matchSubsequence(path, path, "lll") }); allocs != 0 {
		t.Fatalf("ASCII scoring allocated %v times", allocs)
	}
}

func newTestStd(t *testing.T, allowLoopback bool) (*Std, *MemoryTracker, string) {
	t.Helper()
	workDir := t.TempDir()

	sb, err := sandbox.New(sandbox.Config{
		Mode:    sandbox.ModeLocal,
		WorkDir: workDir,
		Network: sandbox.NetworkPolicy{
			AllowLoopback: allowLoopback,
		},
		DefaultTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("sandbox.New failed: %v", err)
	}
	t.Cleanup(func() {
		_ = sb.Close()
	})

	tracker := NewMemoryTracker()
	logger := log.New(io.Discard, log.LevelDebug)

	s, err := New(Config{
		Sandbox: sb,
		Tracker: tracker,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("std.New failed: %v", err)
	}

	return s, tracker, workDir
}

func TestConfigValidate(t *testing.T) {
	s, tracker, _ := newTestStd(t, false)
	logger := log.New(io.Discard, log.LevelInfo)

	var nilCfg *Config
	if err := nilCfg.Validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for nil *Config, got %v", err)
	}

	tests := []struct {
		name string
		cfg  Config
	}{
		{
			name: "missing sandbox",
			cfg:  Config{Tracker: tracker, Logger: logger},
		},
		{
			name: "missing tracker",
			cfg:  Config{Sandbox: s.Sandbox(), Logger: logger},
		},
		{
			name: "missing logger",
			cfg:  Config{Sandbox: s.Sandbox(), Tracker: tracker},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(tc.cfg)
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("expected ErrInvalidConfig, got %v", err)
			}
		})
	}

	if s.Sandbox() == nil {
		t.Fatal("expected non-nil Sandbox()")
	}

	if s.Tracker() != tracker {
		t.Fatal("expected Tracker() to match injected tracker")
	}
}

func TestMemoryTrackerConcurrencyAndCloning(t *testing.T) {
	tracker := NewMemoryTracker()
	ctx := context.Background()

	if err := tracker.RecordRead(ctx, "./dir/read_only.txt", "hash-read"); err != nil {
		t.Fatalf("RecordRead: %v", err)
	}

	if h, ok := tracker.LastHash("dir/read_only.txt"); !ok || h != "hash-read" {
		t.Fatalf("expected LastHash 'hash-read', got %q (ok=%v)", h, ok)
	}

	if _, ok := tracker.LastContent("dir/read_only.txt"); ok {
		t.Fatal("expected LastContent to be false for file that was only read")
	}

	if len(tracker.TrackedPaths()) != 0 {
		t.Fatalf("expected TrackedPaths to be empty before RecordChange, got %v", tracker.TrackedPaths())
	}

	orig := []byte("hello")

	seedChange := FileChange{
		Path:         "./dir/file.txt",
		Source:       api.SourceAgent,
		Tool:         "write",
		Kind:         api.KindCreated,
		AfterHash:    "hash1",
		AfterContent: orig,
	}
	if err := tracker.RecordChange(ctx, &seedChange); err != nil {
		t.Fatalf("RecordChange: %v", err)
	}

	if seedChange.ID == "" {
		t.Fatal("expected RecordChange to populate seedChange.ID")
	}
	orig[0] = 'X'

	gotContent, ok := tracker.LastContent("dir/file.txt")
	if !ok || string(gotContent) != "hello" {
		t.Fatalf("expected defensive copy 'hello', got %q (ok=%v)", string(gotContent), ok)
	}
	gotContent[0] = 'Z'

	gotAgain, _ := tracker.LastContent("dir/file.txt")
	if string(gotAgain) != "hello" {
		t.Fatalf("expected internal state to remain 'hello', got %q", string(gotAgain))
	}

	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			ch := FileChange{
				Path:          "dir/file.txt",
				Source:        api.SourceAgent,
				Tool:          "write",
				Kind:          api.KindModified,
				BeforeHash:    "h1",
				AfterHash:     "h2",
				BeforeContent: []byte("a"),
				AfterContent:  []byte("b"),
			}
			_ = tracker.RecordChange(ctx, &ch)
			_, _ = tracker.LastHash("dir/file.txt")
			_, _ = tracker.LastContent("dir/file.txt")
			_ = tracker.TrackedPaths()
			_ = tracker.Changes()
			_ = tracker.ChangesForPath("dir/file.txt")
		})
	}
	wg.Wait()

	if len(tracker.Changes()) != 17 {
		t.Fatalf("expected 17 changes, got %d", len(tracker.Changes()))
	}

	if len(tracker.ChangesForPath("dir/file.txt")) != 17 {
		t.Fatalf("expected 17 changes for dir/file.txt, got %d", len(tracker.ChangesForPath("dir/file.txt")))
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()

	if err := tracker.RecordRead(cancelCtx, "a.txt", "h"); err == nil {
		t.Fatal("expected error for canceled context in RecordRead")
	}

	if err := tracker.RecordChange(cancelCtx, &FileChange{Path: "a.txt"}); err == nil {
		t.Fatal("expected error for canceled context in RecordChange")
	}

	if err := tracker.RecordChange(ctx, nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for nil change, got %v", err)
	}
}

func TestMemoryTrackerScopePropagation(t *testing.T) {
	tracker := NewMemoryTracker()
	ctx := scope.With(context.Background(), scope.Scope{
		TurnID:     "turn-01",
		MessageID:  "msg-02",
		ToolCallID: "tc-03",
		ToolName:   "write",
	})

	// Agent change with empty scope fields should inherit from context
	ch := FileChange{
		Path:      "test.txt",
		Source:    api.SourceAgent,
		Kind:      api.KindCreated,
		AfterHash: "hash-01",
	}
	if err := tracker.RecordChange(ctx, &ch); err != nil {
		t.Fatalf("RecordChange: %v", err)
	}

	if ch.TurnID != "turn-01" {
		t.Errorf("ch.TurnID = %q, want turn-01", ch.TurnID)
	}

	if ch.MessageID != "msg-02" {
		t.Errorf("ch.MessageID = %q, want msg-02", ch.MessageID)
	}

	if ch.ToolCallID != "tc-03" {
		t.Errorf("ch.ToolCallID = %q, want tc-03", ch.ToolCallID)
	}

	if ch.Tool != "write" {
		t.Errorf("ch.Tool = %q, want write", ch.Tool)
	}

	// External change should NOT inherit from scope
	extCh := FileChange{
		Path:      "test.txt",
		Source:    api.SourceExternal,
		Kind:      api.KindModified,
		AfterHash: "hash-02",
	}
	if err := tracker.RecordChange(ctx, &extCh); err != nil {
		t.Fatalf("RecordChange ext: %v", err)
	}

	if extCh.TurnID != "" || extCh.MessageID != "" || extCh.ToolCallID != "" || extCh.Tool != "" {
		t.Errorf("expected empty scope fields for SourceExternal, got %+v", extCh)
	}
}

func TestViewAndExternalChangeDetection(t *testing.T) {
	s, tracker, workDir := newTestStd(t, false)
	ctx := context.Background()

	filePath := filepath.Join(workDir, "notes.txt")
	if err := os.WriteFile(filePath, []byte("line1\nline2\nline3\nline4\nline5\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// View with offset & limit
	res, err := s.View(ctx, ViewRequest{
		Path:   "notes.txt",
		Offset: 2,
		Limit:  2,
	})
	if err != nil {
		t.Fatalf("View failed: %v", err)
	}

	if res.StartLine != 2 || res.EndLine != 3 || res.TotalLines != 5 || !res.Truncated {
		t.Fatalf("unexpected line metadata: %+v", res)
	}

	if res.Content != "line2\nline3" {
		t.Fatalf("unexpected content: %q", res.Content)
	}

	if res.Numbered != "2\tline2\n3\tline3" {
		t.Fatalf("unexpected numbered output: %q", res.Numbered)
	}

	// No changes should be recorded on initial read, only read state.
	if len(tracker.Changes()) != 0 {
		t.Fatalf("expected 0 changes on initial read, got %d", len(tracker.Changes()))
	}

	firstHash, ok := tracker.LastHash("notes.txt")
	if !ok || firstHash != res.Hash {
		t.Fatalf("expected tracked hash %q, got %q", res.Hash, firstHash)
	}

	// Because notes.txt was only read (not yet changed in the session), modifying it on disk
	// and calling View updates the read hash without recording a FileChange.
	if err := os.WriteFile(filePath, []byte("line1\nline2-external\nline3\nline4\nline5\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	resAfterReadOnlyMod, err := s.View(ctx, ViewRequest{Path: "notes.txt"})
	if err != nil {
		t.Fatalf("View after read-only mod failed: %v", err)
	}

	if len(tracker.Changes()) != 0 {
		t.Fatalf(
			"expected 0 changes when re-reading file with no prior session changes, got %d",
			len(tracker.Changes()),
		)
	}

	if h, _ := tracker.LastHash("notes.txt"); h != resAfterReadOnlyMod.Hash {
		t.Fatalf("expected updated read hash %q, got %q", resAfterReadOnlyMod.Hash, h)
	}

	// Now perform an agent Edit on notes.txt so it has a prior change in the session,
	// then modify it externally on disk and call View again.
	editRes, err := s.Edit(ctx, EditRequest{
		Path:    "notes.txt",
		OldText: "line2-external",
		NewText: "line2-agent",
	})
	if err != nil {
		t.Fatalf("Edit failed: %v", err)
	}

	if err := os.WriteFile(filePath, []byte("line1\nline2-mod\nline3\nline4\nline5\nline6\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	res2, err := s.View(ctx, ViewRequest{Path: filePath})
	if err != nil {
		t.Fatalf("second View failed: %v", err)
	}

	if res2.TotalLines != 6 || res2.Truncated {
		t.Fatalf("unexpected second View result: %+v", res2)
	}

	changes := tracker.Changes()
	if len(changes) != 2 {
		t.Fatalf("expected 2 changes (1 agent edit + 1 external change), got %d", len(changes))
	}

	ch := changes[1]
	if ch.Source != api.SourceExternal || ch.Tool != "external" || ch.Kind != api.KindModified {
		t.Fatalf("unexpected external change attributes: %+v", ch)
	}

	if ch.BeforeHash != editRes.AfterHash || ch.AfterHash != res2.Hash {
		t.Fatalf("unexpected hashes in external change: %+v", ch)
	}

	if ch.Additions != 2 || ch.Deletions != 1 {
		t.Fatalf("expected +2/-1 stats, got +%d/-%d", ch.Additions, ch.Deletions)
	}

	// Empty file & offset past total lines
	emptyPath := filepath.Join(workDir, "empty.txt")
	if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
		t.Fatalf("WriteFile empty: %v", err)
	}

	emptyRes, err := s.View(ctx, ViewRequest{Path: "empty.txt"})
	if err != nil {
		t.Fatalf("View empty: %v", err)
	}

	if emptyRes.TotalLines != 0 || emptyRes.Content != "" {
		t.Fatalf("expected 0 lines for empty file, got %+v", emptyRes)
	}

	pastEndRes, err := s.View(ctx, ViewRequest{Path: "notes.txt", Offset: 100})
	if err != nil {
		t.Fatalf("View past end: %v", err)
	}

	if pastEndRes.Content != "" || pastEndRes.StartLine != 0 {
		t.Fatalf("expected empty slice past end, got %+v", pastEndRes)
	}

	// Binary file rejection
	binPath := filepath.Join(workDir, "app.bin")
	if err := os.WriteFile(binPath, []byte{'E', 'L', 'F', 0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatalf("WriteFile bin: %v", err)
	}

	if _, err := s.View(ctx, ViewRequest{Path: "app.bin"}); !errors.Is(err, ErrBinaryFile) {
		t.Fatalf("expected ErrBinaryFile, got %v", err)
	}

	// Invalid arguments
	if _, err := s.View(ctx, ViewRequest{Path: ""}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty path, got %v", err)
	}

	if _, err := s.View(ctx, ViewRequest{Path: "."}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for dot path, got %v", err)
	}
	outsideDir := t.TempDir()

	outsideFile := filepath.Join(outsideDir, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("outside content\n"), 0o644); err != nil {
		t.Fatalf("WriteFile outside: %v", err)
	}

	viewOutside, err := s.View(ctx, ViewRequest{Path: outsideFile})
	if err != nil {
		t.Fatalf("expected View on outside path to succeed, got %v", err)
	}

	if viewOutside.Content != "outside content" {
		t.Fatalf("expected 'outside content', got %q", viewOutside.Content)
	}
}

func TestListGlobAndGrep(t *testing.T) {
	s, _, workDir := newTestStd(t, false)
	ctx := context.Background()

	files := map[string]string{
		"README.md":               "# Project Title\nWelcome to TaskSmith\n",
		".hidden":                 "secret=true\n",
		".git/config":             "[core]\n",
		".bare/HEAD":              "ref: refs/heads/main\n",
		"pkg/alpha/alpha.go":      "package alpha\n\nfunc AlphaHelper() string {\n\treturn \"alpha\"\n}\n",
		"pkg/alpha/alpha_test.go": "package alpha\n\nfunc TestAlpha() {}\n",
		"pkg/beta/deep/beta.go":   "package deep\n\n// TODO: refactor beta\nfunc BetaWork() {}\n",
		"vendor/ignored.go":       "package vendor\n",
		"assets/logo.bin":         "PNG\x00\x01\x02",
	}

	for rel, content := range files {
		full := filepath.Join(workDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}

		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", rel, err)
		}
	}

	// 1. List top-level non-hidden
	listRes, err := s.List(ctx, ListRequest{})
	if err != nil {
		t.Fatalf("List top-level failed: %v", err)
	}

	var names []string
	for _, e := range listRes.Entries {
		names = append(names, e.Name)
	}

	if strings.Join(names, ",") != "README.md,assets,pkg,vendor" {
		t.Fatalf("unexpected top-level entries: %v", names)
	}

	// 2. List recursive with MaxDepth, Ignore, and Limit
	recList, err := s.List(ctx, ListRequest{
		Recursive: true,
		MaxDepth:  2,
		Ignore:    []string{"vendor", "assets"},
		Limit:     3,
	})
	if err != nil {
		t.Fatalf("List recursive failed: %v", err)
	}

	if !recList.Truncated || len(recList.Entries) != 3 {
		t.Fatalf("expected truncated list of 3 entries, got %+v", recList)
	}

	// 3. Glob with ** multi-directory wildcard (skips .git and .bare automatically)
	globRes, err := s.Glob(ctx, GlobRequest{
		Pattern: "**/*.go",
		Ignore:  []string{"vendor/**"},
	})
	if err != nil {
		t.Fatalf("Glob **/*.go failed: %v", err)
	}

	expectedGo := "pkg/alpha/alpha.go,pkg/alpha/alpha_test.go,pkg/beta/deep/beta.go"
	if strings.Join(globRes.Matches, ",") != expectedGo {
		t.Fatalf("expected glob matches %q, got %q", expectedGo, strings.Join(globRes.Matches, ","))
	}

	// Bare pattern expands to **/pattern
	bareGlob, err := s.Glob(ctx, GlobRequest{
		Pattern: "alpha.go",
	})
	if err != nil {
		t.Fatalf("bareGlob failed: %v", err)
	}

	if len(bareGlob.Matches) != 1 || bareGlob.Matches[0] != "pkg/alpha/alpha.go" {
		t.Fatalf("expected [pkg/alpha/alpha.go], got %v", bareGlob.Matches)
	}

	// Directory prefix glob matching nested files
	dirPrefixGlob, err := s.Glob(ctx, GlobRequest{
		Pattern: "**/beta*",
	})
	if err != nil {
		t.Fatalf("dirPrefixGlob failed: %v", err)
	}

	if len(dirPrefixGlob.Matches) != 1 || dirPrefixGlob.Matches[0] != "pkg/beta/deep/beta.go" {
		t.Fatalf("expected [pkg/beta/deep/beta.go], got %v", dirPrefixGlob.Matches)
	}

	// Glob scoped to subdirectory with Limit
	subGlob, err := s.Glob(ctx, GlobRequest{
		Path:    "pkg",
		Pattern: "**/*_test.go",
		Limit:   1,
	})
	if err != nil {
		t.Fatalf("subGlob failed: %v", err)
	}

	if len(subGlob.Matches) != 1 || subGlob.Matches[0] != "pkg/alpha/alpha_test.go" {
		t.Fatalf("unexpected subGlob matches: %+v", subGlob)
	}

	// Glob targeting hidden file
	hiddenGlob, err := s.Glob(ctx, GlobRequest{
		Pattern: ".hid*",
	})
	if err != nil {
		t.Fatalf("hiddenGlob failed: %v", err)
	}

	if len(hiddenGlob.Matches) != 1 || hiddenGlob.Matches[0] != ".hidden" {
		t.Fatalf("expected [.hidden], got %v", hiddenGlob.Matches)
	}

	// 4. Grep with CaseInsensitive, Include, and ContextLines
	grepRes, err := s.Grep(ctx, GrepRequest{
		Pattern:         "alphahelper|todo",
		CaseInsensitive: true,
		Include:         "*.go",
		ContextLines:    1,
	})
	if err != nil {
		t.Fatalf("Grep failed: %v", err)
	}

	if len(grepRes.Matches) != 2 {
		t.Fatalf("expected 2 grep matches, got %+v", grepRes.Matches)
	}

	if grepRes.Matches[0].Path != "pkg/alpha/alpha.go" || grepRes.Matches[0].Line != 3 {
		t.Fatalf("unexpected first grep match: %+v", grepRes.Matches[0])
	}

	if len(grepRes.Matches[0].After) != 1 || !strings.Contains(grepRes.Matches[0].After[0], "return \"alpha\"") {
		t.Fatalf("expected 1 after context line, got %+v", grepRes.Matches[0].After)
	}

	// Grep on single file
	singleGrep, err := s.Grep(ctx, GrepRequest{
		Path:    "README.md",
		Pattern: "TaskSmith",
	})
	if err != nil {
		t.Fatalf("single file Grep failed: %v", err)
	}

	if len(singleGrep.Matches) != 1 || singleGrep.Matches[0].Line != 2 {
		t.Fatalf("unexpected single file grep result: %+v", singleGrep)
	}

	// Invalid patterns
	if _, err := s.Glob(ctx, GlobRequest{Pattern: "[invalid"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for invalid glob, got %v", err)
	}

	if _, err := s.Grep(ctx, GrepRequest{Pattern: "(unclosed"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for invalid regex, got %v", err)
	}
}

func TestWriteEditRemoveCASLifecycle(t *testing.T) {
	s, tracker, workDir := newTestStd(t, false)
	ctx := context.Background()

	// 1. Write new file (does not require prior View)
	wRes, err := s.Write(ctx, WriteRequest{
		Path:    "src/hello.go",
		Content: "package main\n\nfunc main() {\n\tprintln(\"v1\")\n}\n",
	})
	if err != nil {
		t.Fatalf("Write new file failed: %v", err)
	}

	if !wRes.Created || wRes.Additions != 5 || wRes.Deletions != 0 {
		t.Fatalf("unexpected WriteResult for new file: %+v", wRes)
	}

	// 2. Create an untracked file directly on disk to test ErrFileNotRead
	untrackedDiskPath := filepath.Join(workDir, "untracked.txt")
	if err := os.WriteFile(untrackedDiskPath, []byte("initial\n"), 0o644); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}

	if _, err := s.Write(
		ctx,
		WriteRequest{Path: "untracked.txt", Content: "overwrite\n"},
	); !errors.Is(
		err,
		ErrFileNotRead,
	) {
		t.Fatalf("expected ErrFileNotRead on Write to unread file, got %v", err)
	}

	if _, err := s.Edit(
		ctx,
		EditRequest{Path: "untracked.txt", OldText: "initial", NewText: "changed"},
	); !errors.Is(
		err,
		ErrFileNotRead,
	) {
		t.Fatalf("expected ErrFileNotRead on Edit to unread file, got %v", err)
	}

	if _, err := s.Remove(ctx, RemoveRequest{Path: "untracked.txt"}); !errors.Is(err, ErrFileNotRead) {
		t.Fatalf("expected ErrFileNotRead on Remove to unread file, got %v", err)
	}

	// 3. View "untracked.txt", then modify it externally on disk to trigger ErrFileModified (CAS conflict)
	if _, err := s.View(ctx, ViewRequest{Path: "untracked.txt"}); err != nil {
		t.Fatalf("View untracked.txt: %v", err)
	}

	if err := os.WriteFile(untrackedDiskPath, []byte("concurrent external edit\n"), 0o644); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}

	if _, err := s.Write(
		ctx,
		WriteRequest{Path: "untracked.txt", Content: "agent overwrite\n"},
	); !errors.Is(
		err,
		ErrFileModified,
	) {
		t.Fatalf("expected ErrFileModified on Write after external edit, got %v", err)
	}

	if _, err := s.Edit(
		ctx,
		EditRequest{Path: "untracked.txt", OldText: "concurrent", NewText: "agent"},
	); !errors.Is(
		err,
		ErrFileModified,
	) {
		t.Fatalf("expected ErrFileModified on Edit after external edit, got %v", err)
	}

	if _, err := s.Remove(ctx, RemoveRequest{Path: "untracked.txt"}); !errors.Is(err, ErrFileModified) {
		t.Fatalf("expected ErrFileModified on Remove after external edit, got %v", err)
	}

	// 4. Edit "src/hello.go" (which was written by the agent, so its hash is tracked)
	if _, err := s.Edit(ctx, EditRequest{
		Path:    "src/hello.go",
		OldText: "nonexistent",
		NewText: "v2",
	}); !errors.Is(err, ErrTargetNotFound) {
		t.Fatalf("expected ErrTargetNotFound, got %v", err)
	}

	if _, err := s.Edit(ctx, EditRequest{
		Path:    "src/hello.go",
		OldText: "main",
		NewText: "app",
	}); !errors.Is(err, ErrAmbiguousEdit) {
		t.Fatalf("expected ErrAmbiguousEdit for multiple matches without ReplaceAll, got %v", err)
	}

	// DryRun Edit does not mutate disk or tracker
	dryEdit, err := s.Edit(ctx, EditRequest{
		Path:    "src/hello.go",
		OldText: "\"v1\"",
		NewText: "\"v2\"",
		DryRun:  true,
	})
	if err != nil {
		t.Fatalf("DryRun Edit failed: %v", err)
	}

	if !dryEdit.DryRun || dryEdit.Replacements != 1 {
		t.Fatalf("unexpected DryRun EditResult: %+v", dryEdit)
	}

	// Real Edit
	editRes, err := s.Edit(ctx, EditRequest{
		Path:    "src/hello.go",
		OldText: "\"v1\"",
		NewText: "\"v2\"",
	})
	if err != nil {
		t.Fatalf("Edit failed: %v", err)
	}

	if editRes.Replacements != 1 || editRes.Additions != 1 || editRes.Deletions != 1 {
		t.Fatalf("unexpected EditResult: %+v", editRes)
	}

	// ReplaceAll Edit
	editAllRes, err := s.Edit(ctx, EditRequest{
		Path:       "src/hello.go",
		OldText:    "main",
		NewText:    "entry",
		ReplaceAll: true,
	})
	if err != nil {
		t.Fatalf("ReplaceAll Edit failed: %v", err)
	}

	if editAllRes.Replacements != 2 {
		t.Fatalf("expected 2 replacements, got %d", editAllRes.Replacements)
	}

	// 5. Remove "src/hello.go"
	rmRes, err := s.Remove(ctx, RemoveRequest{Path: "src/hello.go"})
	if err != nil {
		t.Fatalf("Remove failed: %v", err)
	}

	if rmRes.Deletions != 5 {
		t.Fatalf("expected 5 deleted lines, got %d", rmRes.Deletions)
	}

	if _, ok := tracker.LastHash("src/hello.go"); ok {
		t.Fatal("expected LastHash to be false after file deletion")
	}

	// Verify recorded history for "src/hello.go": Created -> Modified -> Modified -> Deleted
	history := tracker.ChangesForPath("src/hello.go")
	if len(history) != 4 {
		t.Fatalf("expected 4 changes for src/hello.go, got %d", len(history))
	}
	expectedKinds := []api.ChangeKind{api.KindCreated, api.KindModified, api.KindModified, api.KindDeleted}
	expectedTools := []string{"write", "edit", "edit", "remove"}

	for i := range history {
		if history[i].Source != api.SourceAgent {
			t.Fatalf("change %d expected SourceAgent, got %s", i, history[i].Source)
		}

		if history[i].Kind != expectedKinds[i] || history[i].Tool != expectedTools[i] {
			t.Fatalf(
				"change %d expected (%s, %s), got (%s, %s)",
				i,
				expectedKinds[i],
				expectedTools[i],
				history[i].Kind,
				history[i].Tool,
			)
		}
	}
}

func TestBashAndSyncExternalChanges(t *testing.T) {
	s, tracker, _ := newTestStd(t, false)
	ctx := context.Background()

	// Create two tracked files via Write
	if _, err := s.Write(ctx, WriteRequest{Path: "tracked_mod.txt", Content: "before\n"}); err != nil {
		t.Fatalf("Write tracked_mod.txt: %v", err)
	}

	if _, err := s.Write(ctx, WriteRequest{Path: "tracked_del.txt", Content: "to be deleted\n"}); err != nil {
		t.Fatalf("Write tracked_del.txt: %v", err)
	}

	// Run a Bash command that modifies tracked_mod.txt and deletes tracked_del.txt
	resolvedShell, err := s.resolveShell()
	if err != nil {
		t.Fatalf("resolveShell: %v", err)
	}

	modCmd := "printf 'after\\nsecond line\\n' > tracked_mod.txt && rm tracked_del.txt && printf 'done\\n'"
	if resolvedShell.Flavor == shell.ShellFlavorPowerShell {
		modCmd = `[System.IO.File]::WriteAllText((Join-Path $PWD 'tracked_mod.txt'), ` +
			`"after` + "`n" + `second line` + "`n" + `"); ` +
			`Remove-Item tracked_del.txt; [Console]::Out.Write("done` + "`n" + `")`
	}

	bashRes, err := s.Bash(ctx, BashRequest{
		Command: modCmd,
	})
	if err != nil {
		t.Fatalf("Bash failed: %v", err)
	}

	if bashRes.ExitCode != 0 || bashRes.Stdout != "done\n" {
		t.Fatalf("unexpected BashResult: %+v", bashRes)
	}

	if len(bashRes.ExternalChanges) != 2 {
		t.Fatalf("expected 2 ExternalChanges from Bash, got %+v", bashRes.ExternalChanges)
	}

	var sawMod, sawDel bool

	for _, ch := range bashRes.ExternalChanges {
		if len(ch.ID) != 36 || ch.ID[14] != '7' {
			t.Fatalf("expected SyncExternalChanges to return FileChange with populated UUIDv7 ID, got %q", ch.ID)
		}

		if ch.Source != api.SourceExternal || ch.Tool != "external" {
			t.Fatalf("expected SourceExternal and tool 'external', got %+v", ch)
		}

		switch ch.Path {
		case "tracked_mod.txt":
			sawMod = ch.Kind == api.KindModified && ch.Additions == 2 && ch.Deletions == 1
		case "tracked_del.txt":
			sawDel = ch.Kind == api.KindDeleted && ch.AfterHash == "" && ch.Deletions == 1
		}
	}

	if !sawMod || !sawDel {
		t.Fatalf(
			"missing expected external changes (sawMod=%v, sawDel=%v): %+v",
			sawMod,
			sawDel,
			bashRes.ExternalChanges,
		)
	}

	// Calling SyncExternalChanges again without further disk edits should return 0 changes
	again, err := s.SyncExternalChanges(ctx)
	if err != nil {
		t.Fatalf("SyncExternalChanges: %v", err)
	}

	if len(again) != 0 {
		t.Fatalf("expected 0 changes on idempotent SyncExternalChanges, got %+v", again)
	}

	// Verify tracker state was updated by SyncExternalChanges
	if _, ok := tracker.LastHash("tracked_del.txt"); ok {
		t.Fatal("expected deleted file to have no active hash in tracker")
	}

	if _, ok := tracker.LastHash("tracked_mod.txt"); !ok {
		t.Fatal("expected modified file to have updated hash in tracker")
	}

	// Test streaming Output writer capturing combined stdout and stderr
	var streamBuf bytes.Buffer

	streamCmd := "printf 'stdout text\\n' && printf 'stderr text\\n' >&2"
	if resolvedShell.Flavor == shell.ShellFlavorPowerShell {
		streamCmd = `[Console]::Out.Write("stdout text` + "`n" + `"); [Console]::Error.Write("stderr text` + "`n" + `")`
	}

	streamRes, err := s.Bash(ctx, BashRequest{
		Command: streamCmd,
		Output:  &streamBuf,
	})
	if err != nil {
		t.Fatalf("Bash with Output failed: %v", err)
	}

	if streamRes.ExitCode != 0 {
		t.Fatalf("expected exit code 0, got %d", streamRes.ExitCode)
	}

	if !strings.Contains(streamBuf.String(), "stdout text\n") ||
		!strings.Contains(streamBuf.String(), "stderr text\n") {
		t.Fatalf("expected streamBuf to contain both stdout and stderr, got: %q", streamBuf.String())
	}
}

func TestDownloadConcurrentDestinationChange(t *testing.T) {
	for _, tc := range []struct {
		name          string
		exists, force bool
	}{
		{name: "edited", exists: true, force: false},
		{name: "created", exists: false, force: false},
		{name: "forced", exists: true, force: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, tracker, dir := newTestStd(t, true)

			name := filepath.Join(dir, "artifact")
			if tc.exists {
				if err := os.WriteFile(name, []byte("before"), 0o644); err != nil {
					t.Fatal(err)
				}

				if _, err := s.View(t.Context(), ViewRequest{Path: "artifact"}); err != nil {
					t.Fatal(err)
				}
			}

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if err := os.WriteFile(name, []byte("local"), 0o644); err != nil {
					t.Error(err)
				}
				_, _ = w.Write([]byte("remote"))
			}))
			defer srv.Close()
			_, err := s.Download(t.Context(), DownloadRequest{Path: "artifact", URL: srv.URL, Force: tc.force})
			want := "local"

			if tc.force {
				if err != nil {
					t.Fatal(err)
				}

				changes := tracker.ChangesForPath("artifact")
				if len(changes) != 1 || string(changes[0].BeforeContent) != "local" {
					t.Fatalf("incorrect history: %+v", changes)
				}
				want = "remote"
			} else if !errors.Is(err, ErrFileModified) {
				t.Fatalf("expected conflict, got %v", err)
			}

			if data, err := os.ReadFile(name); err != nil || string(data) != want {
				t.Fatalf("file=%q err=%v", data, err)
			}
		})
	}
}

func TestFetchAndDownload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Echo-Method", r.Method)
			w.Header().Set("X-Custom", r.Header.Get("X-Custom"))
			_, _ = w.Write([]byte(`{"ok":true,"msg":"hello world"}`))
		case "/artifact.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("downloaded line 1\ndownloaded line 2\n"))
		case "/error":
			http.Error(w, "not found", http.StatusNotFound)
		default:
			http.Error(w, "bad request", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	// 1. Verify sandbox network policy blocks loopback when AllowLoopback is false
	sBlocked, _, _ := newTestStd(t, false)
	if _, err := sBlocked.Fetch(
		context.Background(),
		FetchRequest{URL: srv.URL + "/json"},
	); !errors.Is(
		err,
		sandbox.ErrLoopbackBlocked,
	) {
		t.Fatalf("expected sandbox.ErrLoopbackBlocked when AllowLoopback=false, got %v", err)
	}

	// 2. With AllowLoopback=true, test Fetch and Download
	s, tracker, _ := newTestStd(t, true)
	ctx := context.Background()

	fetchRes, err := s.Fetch(ctx, FetchRequest{
		URL:     srv.URL + "/json",
		Method:  "POST",
		Headers: map[string]string{"X-Custom": "tasksmith"},
		Body:    []byte(`{"ping":1}`),
	})
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}

	if fetchRes.StatusCode != http.StatusOK || fetchRes.Headers["x-custom"] != "tasksmith" ||
		fetchRes.Headers["x-echo-method"] != "POST" {
		t.Fatalf("unexpected FetchResult: %+v", fetchRes)
	}

	if !strings.Contains(fetchRes.Text, `"ok": true`) || fetchRes.Truncated {
		t.Fatalf("unexpected FetchResult text: %+v", fetchRes)
	}

	// Fetch truncation via MaxBytes
	truncRes, err := s.Fetch(ctx, FetchRequest{
		URL:      srv.URL + "/json",
		MaxBytes: 5,
	})
	if err != nil {
		t.Fatalf("Fetch with MaxBytes failed: %v", err)
	}

	if !truncRes.Truncated || len(truncRes.Body) != 5 {
		t.Fatalf("expected truncated 5-byte response, got %+v", truncRes)
	}

	// Fetch DryRun
	dryFetch, err := s.Fetch(ctx, FetchRequest{
		URL:    srv.URL + "/json",
		DryRun: true,
	})
	if err != nil {
		t.Fatalf("Fetch DryRun failed: %v", err)
	}

	if !dryFetch.DryRun || dryFetch.StatusCode != 0 {
		t.Fatalf("unexpected dryFetch: %+v", dryFetch)
	}

	// Download DryRun
	dryDl, err := s.Download(ctx, DownloadRequest{
		URL:    srv.URL + "/artifact.txt",
		Path:   "downloads/dry_artifact.txt",
		DryRun: true,
	})
	if err != nil {
		t.Fatalf("Download DryRun failed: %v", err)
	}

	if !dryDl.DryRun || !dryDl.Created {
		t.Fatalf("unexpected dryDl: %+v", dryDl)
	}

	// Download new file
	dlRes, err := s.Download(ctx, DownloadRequest{
		URL:  srv.URL + "/artifact.txt",
		Path: "downloads/artifact.txt",
	})
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}

	if !dlRes.Created || dlRes.BytesWritten == 0 {
		t.Fatalf("unexpected DownloadResult: %+v", dlRes)
	}

	// Verify Download recorded SourceAgent + tool "download"
	dlChanges := tracker.ChangesForPath("downloads/artifact.txt")
	if len(dlChanges) != 1 || dlChanges[0].Source != api.SourceAgent || dlChanges[0].Tool != "download" ||
		dlChanges[0].Kind != api.KindCreated {
		t.Fatalf("unexpected download tracker entry: %+v", dlChanges)
	}

	// Verify downloaded file can be read via View
	viewRes, err := s.View(ctx, ViewRequest{Path: "downloads/artifact.txt"})
	if err != nil {
		t.Fatalf("View downloaded file failed: %v", err)
	}

	if viewRes.TotalLines != 2 || viewRes.Hash != dlRes.AfterHash {
		t.Fatalf("unexpected ViewResult after download: %+v", viewRes)
	}

	// Download error status and MaxBytes exceeded
	if _, err := s.Download(ctx, DownloadRequest{URL: srv.URL + "/error", Path: "downloads/err.txt"}); err == nil {
		t.Fatal("expected error for HTTP 404 on Download")
	}

	if _, err := s.Download(
		ctx,
		DownloadRequest{URL: srv.URL + "/artifact.txt", Path: "downloads/small.txt", MaxBytes: 4},
	); err == nil {
		t.Fatal("expected error when Download exceeds MaxBytes")
	}

	if _, err := s.Fetch(ctx, FetchRequest{URL: "ftp://example.com/file"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for ftp scheme, got %v", err)
	}
}

func TestFetchFormats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(
				[]byte(
					`<html><head><title>Doc</title></head><body><p>Hello <a href="/next">next</a></p></body></html>`,
				),
			)
		case "/data.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"a":1,"b":2}`))
		case "/feed.xml":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<root><item>x</item></root>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s, _, _ := newTestStd(t, true)
	ctx := context.Background()

	tests := []struct {
		name   string
		path   string
		format string
		want   string
	}{
		{
			name:   "html default markdown",
			path:   "/page",
			format: "",
			want:   "# Doc\n\nHello [next](" + srv.URL + "/next)",
		},
		{
			name:   "html explicit markdown",
			path:   "/page",
			format: "markdown",
			want:   "# Doc\n\nHello [next](" + srv.URL + "/next)",
		},
		{
			name:   "html text",
			path:   "/page",
			format: "text",
			want:   "Doc\n\nHello next",
		},
		{
			name:   "html raw",
			path:   "/page",
			format: "html",
			want:   `<html><head><title>Doc</title></head><body><p>Hello <a href="/next">next</a></p></body></html>`,
		},
		{
			name:   "json pretty default",
			path:   "/data.json",
			format: "",
			want:   "{\n  \"a\": 1,\n  \"b\": 2\n}",
		},
		{
			name:   "json raw html format",
			path:   "/data.json",
			format: "html",
			want:   `{"a":1,"b":2}`,
		},
		{
			name:   "xml pretty default",
			path:   "/feed.xml",
			format: "",
			want:   "<root>\n  <item>x</item>\n</root>",
		},
		{
			name:   "xml raw html format",
			path:   "/feed.xml",
			format: "html",
			want:   `<root><item>x</item></root>`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := s.Fetch(ctx, FetchRequest{
				URL:    srv.URL + tt.path,
				Format: tt.format,
			})
			if err != nil {
				t.Fatalf("Fetch failed: %v", err)
			}

			if res.Text != tt.want {
				t.Errorf("Text = %q, want %q", res.Text, tt.want)
			}
		})
	}

	for _, dryRun := range []bool{true, false} {
		_, err := s.Fetch(ctx, FetchRequest{
			URL:    srv.URL + "/page",
			Format: "invalid",
			DryRun: dryRun,
		})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("DryRun=%t: expected ErrInvalidArgument for invalid format, got %v", dryRun, err)
		}
	}
}

func TestEdgeCasesAndValidationBranches(t *testing.T) {
	s, _, workDir := newTestStd(t, true)
	ctx := context.Background()

	// Write Force and DryRun on existing file
	target := filepath.Join(workDir, "force_target.txt")
	if err := os.WriteFile(target, []byte("line1\nline2\n"), 0o640); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}

	dryWrite, err := s.Write(ctx, WriteRequest{
		Path:    "force_target.txt",
		Content: "line1\nline2-dry\n",
		Force:   true,
		DryRun:  true,
	})
	if err != nil || !dryWrite.DryRun || dryWrite.Created {
		t.Fatalf("unexpected dryWrite: %+v, err=%v", dryWrite, err)
	}

	forcedWrite, err := s.Write(ctx, WriteRequest{
		Path:    "force_target.txt",
		Content: "line1\nline2-forced\nline3\n",
		Force:   true,
		Mode:    0o600,
	})
	if err != nil || forcedWrite.Created {
		t.Fatalf("unexpected forcedWrite: %+v, err=%v", forcedWrite, err)
	}

	// DryRun Remove and Force Remove
	dryRm, err := s.Remove(ctx, RemoveRequest{
		Path:   "force_target.txt",
		DryRun: true,
	})
	if err != nil || !dryRm.DryRun {
		t.Fatalf("unexpected dryRm: %+v, err=%v", dryRm, err)
	}

	// Modify on disk and Force Remove
	if err := os.WriteFile(target, []byte("externally touched\n"), 0o600); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}

	if _, err := s.Remove(ctx, RemoveRequest{Path: "force_target.txt", Force: true}); err != nil {
		t.Fatalf("expected Force Remove to succeed, got %v", err)
	}

	// Argument validation errors across operations
	if _, err := s.List(ctx, ListRequest{Path: "nonexistent"}); err == nil {
		t.Fatal("expected error listing nonexistent directory")
	}

	if _, err := s.List(ctx, ListRequest{Ignore: []string{"[bad"}}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bad ignore pattern, got %v", err)
	}

	if _, err := s.Glob(ctx, GlobRequest{Pattern: ""}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty glob pattern, got %v", err)
	}

	if _, err := s.Grep(ctx, GrepRequest{Pattern: ""}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty grep pattern, got %v", err)
	}

	if _, err := s.Grep(ctx, GrepRequest{Pattern: "foo", Include: "[bad"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bad grep include, got %v", err)
	}

	if _, err := s.Write(ctx, WriteRequest{Path: "", Content: "x"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty write path, got %v", err)
	}

	if _, err := s.Write(ctx, WriteRequest{Path: ".", Content: "x"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for dot write path, got %v", err)
	}

	if _, err := s.Edit(ctx, EditRequest{Path: "", OldText: "a", NewText: "b"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty edit path, got %v", err)
	}

	if _, err := s.Edit(
		ctx,
		EditRequest{Path: "a.txt", OldText: "", NewText: "b"},
	); !errors.Is(
		err,
		ErrInvalidArgument,
	) {
		t.Fatalf("expected ErrInvalidArgument for empty OldText, got %v", err)
	}

	if _, err := s.Remove(ctx, RemoveRequest{Path: ""}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty remove path, got %v", err)
	}

	if _, err := s.Bash(ctx, BashRequest{Command: "   "}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for blank bash command, got %v", err)
	}

	if _, err := s.Fetch(ctx, FetchRequest{URL: ""}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty fetch URL, got %v", err)
	}

	if _, err := s.Fetch(ctx, FetchRequest{URL: "http://"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for hostless URL, got %v", err)
	}

	if _, err := s.Download(ctx, DownloadRequest{URL: "", Path: "a.txt"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty download URL, got %v", err)
	}

	if _, err := s.Download(
		ctx,
		DownloadRequest{URL: "https://example.com/a", Path: ""},
	); !errors.Is(
		err,
		ErrInvalidArgument,
	) {
		t.Fatalf("expected ErrInvalidArgument for empty download path, got %v", err)
	}

	// Bash with stdin, env, and timeout
	resolvedShell, err := s.resolveShell()
	if err != nil {
		t.Fatalf("resolveShell: %v", err)
	}

	stdinCmd := "cat && printf ':%s' \"$CUSTOM_VAR\""
	if resolvedShell.Flavor == shell.ShellFlavorPowerShell {
		stdinCmd = `[Console]::Out.Write([Console]::In.ReadToEnd() + ":" + $env:CUSTOM_VAR)`
	}

	bashStdinRes, err := s.Bash(ctx, BashRequest{
		Command: stdinCmd,
		Stdin:   "from-stdin",
		Env:     map[string]string{"CUSTOM_VAR": "val"},
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Bash with stdin/env failed: %v", err)
	}

	if bashStdinRes.Stdout != "from-stdin:val" {
		t.Fatalf("expected 'from-stdin:val', got %q", bashStdinRes.Stdout)
	}

	// Grep with Before/After context and Limit
	if _, err := s.Write(ctx, WriteRequest{
		Path:    "ctx.txt",
		Content: "l1\nmatch1\nl3\nmatch2\nl5\n",
	}); err != nil {
		t.Fatalf("Write ctx.txt: %v", err)
	}

	ctxGrep, err := s.Grep(ctx, GrepRequest{
		Path:         "ctx.txt",
		Pattern:      "match",
		ContextLines: 1,
		Limit:        1,
	})
	if err != nil {
		t.Fatalf("Grep ctx.txt: %v", err)
	}

	if !ctxGrep.Truncated || len(ctxGrep.Matches) != 1 || len(ctxGrep.Matches[0].Before) != 1 ||
		len(ctxGrep.Matches[0].After) != 1 {
		t.Fatalf("unexpected ctxGrep: %+v", ctxGrep)
	}
}

func TestExpectedHashCASAndUUIDv7(t *testing.T) {
	s, tracker, workDir := newTestStd(t, true)
	ctx := context.Background()

	// 1. Write a new file when ExpectedHash is non-empty -> ErrFileModified (file does not exist)
	if _, err := s.Write(ctx, WriteRequest{
		Path:         "missing.txt",
		Content:      "hello\n",
		ExpectedHash: "deadbeef",
	}); !errors.Is(err, ErrFileModified) {
		t.Fatalf("expected ErrFileModified when ExpectedHash is set for nonexistent file on Write, got %v", err)
	}

	if _, err := s.Download(ctx, DownloadRequest{
		URL:          "http://127.0.0.1:1/unused",
		Path:         "missing.txt",
		ExpectedHash: "deadbeef",
	}); !errors.Is(err, ErrFileModified) {
		t.Fatalf("expected ErrFileModified when ExpectedHash is set for nonexistent file on Download, got %v", err)
	}

	// 2. Create a file directly on disk (untracked in tracker) and mutate it using explicit ExpectedHash
	diskFile := filepath.Join(workDir, "explicit.txt")

	initialBytes := []byte("alpha\nbeta\n")
	if err := os.WriteFile(diskFile, initialBytes, 0o644); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}
	initialHash := hash.SHA256Hex(initialBytes)

	// Mismatched ExpectedHash -> ErrFileModified on Write, Edit, Remove
	if _, err := s.Write(ctx, WriteRequest{
		Path:         "explicit.txt",
		Content:      "new\n",
		ExpectedHash: "wrong-hash",
	}); !errors.Is(err, ErrFileModified) {
		t.Fatalf("expected ErrFileModified for wrong ExpectedHash on Write, got %v", err)
	}

	if _, err := s.Edit(ctx, EditRequest{
		Path:         "explicit.txt",
		OldText:      "alpha",
		NewText:      "ALPHA",
		ExpectedHash: "wrong-hash",
	}); !errors.Is(err, ErrFileModified) {
		t.Fatalf("expected ErrFileModified for wrong ExpectedHash on Edit, got %v", err)
	}

	if _, err := s.Remove(ctx, RemoveRequest{
		Path:         "explicit.txt",
		ExpectedHash: "wrong-hash",
	}); !errors.Is(err, ErrFileModified) {
		t.Fatalf("expected ErrFileModified for wrong ExpectedHash on Remove, got %v", err)
	}

	// Matching ExpectedHash succeeds even though file wasn't read via View
	editRes, err := s.Edit(ctx, EditRequest{
		Path:         "explicit.txt",
		OldText:      "alpha",
		NewText:      "ALPHA",
		ExpectedHash: initialHash,
	})
	if err != nil {
		t.Fatalf("expected Edit with matching ExpectedHash to succeed, got %v", err)
	}

	writeRes, err := s.Write(ctx, WriteRequest{
		Path:         "explicit.txt",
		Content:      "ALPHA\nbeta\ngamma\n",
		ExpectedHash: editRes.AfterHash,
	})
	if err != nil {
		t.Fatalf("expected Write with matching ExpectedHash to succeed, got %v", err)
	}

	if _, err := s.Remove(ctx, RemoveRequest{
		Path:         "explicit.txt",
		ExpectedHash: writeRes.AfterHash,
	}); err != nil {
		t.Fatalf("expected Remove with matching ExpectedHash to succeed, got %v", err)
	}

	// Verify all recorded changes have non-empty UUIDv7 IDs (version nibble '7' at index 14)
	changes := tracker.Changes()
	if len(changes) != 3 {
		t.Fatalf("expected 3 changes, got %d", len(changes))
	}

	for i, ch := range changes {
		if len(ch.ID) != 36 || ch.ID[14] != '7' {
			t.Fatalf("change %d expected UUIDv7 ID, got %q", i, ch.ID)
		}
	}
}

func TestViewGrepAndListLimitsAndDynamicGutter(t *testing.T) {
	s, _, workDir := newTestStd(t, false)
	ctx := context.Background()

	// 1. Dynamic gutter width (1..12 -> width 2)
	var twelveLines strings.Builder
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&twelveLines, "line-%d\n", i)
	}

	if err := os.WriteFile(filepath.Join(workDir, "twelve.txt"), []byte(twelveLines.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	res12, err := s.View(ctx, ViewRequest{Path: "twelve.txt"})
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(res12.Numbered, " 1\tline-1\n") || !strings.Contains(res12.Numbered, "\n12\tline-12") {
		t.Fatalf("expected 2-char dynamic gutter, got:\n%s", res12.Numbered)
	}

	// 2. Long line truncation (> MaxViewLineBytes) and byte budget cap (> MaxViewBytes)
	longLine := strings.Repeat("x", MaxViewLineBytes+500)

	var bigFile strings.Builder
	for range 30 {
		bigFile.WriteString(longLine)
		bigFile.WriteByte('\n')
	}

	if err := os.WriteFile(filepath.Join(workDir, "big.txt"), []byte(bigFile.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	resBig, err := s.View(ctx, ViewRequest{Path: "big.txt"})
	if err != nil {
		t.Fatal(err)
	}

	if !resBig.Truncated || len(resBig.Content) > MaxViewBytes ||
		!strings.Contains(resBig.Content, "[line truncated]") ||
		resBig.EndLine >= 30 {
		t.Fatalf(
			"expected byte-capped and line-truncated view result: len=%d, EndLine=%d, Truncated=%v",
			len(resBig.Content),
			resBig.EndLine,
			resBig.Truncated,
		)
	}

	// 3. Grep long line truncation (> MaxGrepLineBytes)
	grepRes, err := s.Grep(ctx, GrepRequest{Path: "big.txt", Pattern: "xxx"})
	if err != nil {
		t.Fatal(err)
	}

	if len(grepRes.Matches) == 0 || len(grepRes.Matches[0].Text) > MaxGrepLineBytes+3 ||
		!strings.HasSuffix(grepRes.Matches[0].Text, "...") {
		t.Fatalf("expected truncated grep match line, got len=%d", len(grepRes.Matches[0].Text))
	}
}

func TestTrackerMRUCap(t *testing.T) {
	for _, n := range []int{0, maxRecentPaths - 1, maxRecentPaths, maxRecentPaths + 1} {
		got := updateMRU(make([]string, n), "latest")

		want := min(n+1, maxRecentPaths)
		if len(got) != want || cap(got) != want || got[0] != "latest" {
			t.Errorf("input length %d: length %d, capacity %d", n, len(got), cap(got))
		}
	}
}

func TestStreamingViewAndFallbackSearch(t *testing.T) {
	s, tracker, dir := newTestStd(t, false)
	s.rg = nil

	text := strings.Repeat("x", 1<<20) + "needle\r\nmatch\r\nlast"

	file := filepath.Join(dir, "page.txt")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	page, err := s.View(t.Context(), ViewRequest{Path: "page.txt", Offset: 2, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}

	if page.Content != "match" || page.StartLine != 2 || page.EndLine != 2 ||
		page.TotalLines != 3 || !page.Truncated || page.Hash != hash.SHA256Hex([]byte(text)) {
		t.Fatalf("unexpected page: %+v", page)
	}

	if h, _ := tracker.LastHash("page.txt"); h != page.Hash {
		t.Fatalf("tracker hash = %s", h)
	}

	large := filepath.Join(dir, "large.txt")
	if err := os.WriteFile(large, []byte("needle\n"+strings.Repeat("a", binarySniffLen)), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Truncate(large, ripgrep.MaxFileBytes+1); err != nil {
		t.Fatal(err)
	}

	result, err := s.Grep(t.Context(), GrepRequest{
		Path:         ".",
		Include:      "*.txt",
		Pattern:      "needle|match",
		ContextLines: 1,
		Limit:        1,
	})
	if err != nil || !result.Truncated || len(result.Matches) != 1 {
		t.Fatalf("fallback: %+v, %v", result, err)
	}

	m := result.Matches[0]
	if m.Path != "page.txt" || m.Column != (1<<20)+1 || len(m.After) != 1 || m.After[0] != "match" {
		t.Fatalf("unexpected match: %+v", m)
	}

	// Fallback walk must stop immediately after collector.Truncated is set near EOF
	// instead of descending into later directories/files.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hit\nhit\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	unreadable := filepath.Join(dir, "z_blocked.txt")
	if err := os.WriteFile(unreadable, []byte("hit\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })

	eofRes, err := s.Grep(t.Context(), GrepRequest{
		Path:         ".",
		Include:      "*.txt",
		Pattern:      "hit",
		ContextLines: 2,
		Limit:        1,
	})
	if err != nil || !eofRes.Truncated || len(eofRes.Matches) != 1 {
		t.Fatalf("EOF-adjacent truncation continued walking: res=%+v err=%v", eofRes, err)
	}

	if err := os.WriteFile(file, []byte(text+"\x00"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := s.View(t.Context(), ViewRequest{Path: "page.txt", Limit: 1}); !errors.Is(err, ErrBinaryFile) {
		t.Fatalf("late binary byte: %v", err)
	}

	pdf := filepath.Join(dir, "big.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.7"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Truncate(pdf, 500<<20); err != nil {
		t.Fatal(err)
	}

	if _, err := s.View(t.Context(), ViewRequest{Path: "big.pdf"}); !errors.Is(err, media.ErrTooLarge) {
		t.Fatalf("oversize pdf: %v", err)
	}
}

func TestPreparedEditRequiresMatchingAfterHash(t *testing.T) {
	s, tracker, _ := newTestStd(t, false)

	ctx := t.Context()
	if _, err := s.Write(ctx, WriteRequest{Path: "f", Content: "before"}); err != nil {
		t.Fatal(err)
	}
	req := EditRequest{Path: "f", OldText: "before", NewText: "preview", DryRun: true}

	preview, err := s.Edit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Prepared, req.DryRun, req.NewText = preview, false, "one\ntwo"

	res, err := s.Edit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}

	changes := tracker.ChangesForPath("f")
	if res.Diff == preview.Diff || res.Additions != 2 || len(changes) != 2 || changes[1].Additions != 2 {
		t.Fatalf("stale edit stats: %+v", res)
	}
}

func TestReadMediaRejectsSizeBeforePayload(t *testing.T) {
	for _, modality := range []media.Modality{media.ModalityPDF, media.ModalityImage} {
		size := media.MaxBytesForModality(modality) + 1

		reader := iotest.ErrReader(errors.New("unexpected payload read"))
		if _, err := readMedia(reader, modality, size); !errors.Is(err, media.ErrTooLarge) {
			t.Fatalf("%s: %v", modality, err)
		}
	}
}

func TestStdBashUsesCustomShellAndPropagatesResolverError(t *testing.T) {
	ctx := t.Context()
	workDir := t.TempDir()

	sb, err := sandbox.New(sandbox.Config{WorkDir: workDir})
	if err != nil {
		t.Fatalf("sandbox.New: %v", err)
	}
	t.Cleanup(func() { _ = sb.Close() })

	hostShell, err := shell.Resolve(shell.ResolverConfig{})
	if err != nil {
		t.Fatalf("shell.Resolve: %v", err)
	}

	// 1. Custom resolver injects shell and arguments.
	stdOK, err := New(Config{
		Sandbox: sb,
		Tracker: NewMemoryTracker(),
		Logger:  log.Default(),
		Shell: func() (shell.ResolvedShell, error) {
			return hostShell, nil
		},
	})
	if err != nil {
		t.Fatalf("std.New: %v", err)
	}

	okCmd := "printf 'shell-ok'"
	if hostShell.Flavor == shell.ShellFlavorPowerShell {
		okCmd = `[Console]::Out.Write('shell-ok')`
	}

	res, err := stdOK.Bash(ctx, BashRequest{Command: okCmd})
	if err != nil || res.Stdout != "shell-ok" {
		t.Fatalf("stdOK.Bash = (%+v, %v), want shell-ok", res, err)
	}

	// 2. Resolver failure propagates cleanly instead of silently falling back.
	wantErr := errors.New("configured shell missing")

	stdFail, err := New(Config{
		Sandbox: sb,
		Tracker: NewMemoryTracker(),
		Logger:  log.Default(),
		Shell: func() (shell.ResolvedShell, error) {
			return shell.ResolvedShell{}, wantErr
		},
	})
	if err != nil {
		t.Fatalf("std.New (fail): %v", err)
	}

	if _, err := stdFail.Bash(ctx, BashRequest{Command: "echo hi"}); !errors.Is(err, wantErr) {
		t.Fatalf("stdFail.Bash error = %v, want %v", err, wantErr)
	}
}
