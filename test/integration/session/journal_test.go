package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"

	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
)

func TestFileTrackerCompactJournalAndBlobs(t *testing.T) {
	ctx := context.Background()
	_, ws, _, _, mgr := setupTestEnv(t, nil)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "File Tracker Session"})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	jr := sess.Journal

	sb, err := sandbox.New(sandbox.Config{
		WorkDir: ws.RootDir(),
		Mode:    sandbox.ModeLocal,
	})
	if err != nil {
		t.Fatalf("sandbox.New: %v", err)
	}
	t.Cleanup(func() {
		_ = sb.Close()
	})

	stdTools, err := std.New(std.Config{
		Sandbox: sb,
		Tracker: jr,
		Logger:  log.Default(),
	})
	if err != nil {
		t.Fatalf("std.New: %v", err)
	}

	// Create initial baseline file on disk
	initialContent := "line1\nline2\nline3\n"

	if err := sb.FS().MkdirAll(ctx, "pkg", 0o755); err != nil {
		t.Fatalf("MkdirAll pkg: %v", err)
	}

	if err := sb.FS().WriteFile(ctx, "pkg/app.go", []byte(initialContent), 0o644); err != nil {
		t.Fatalf("WriteFile initial: %v", err)
	}

	// 1. View file -> calls RecordRead in memory ONLY (must NOT create blobs on disk)
	viewRes, err := stdTools.View(ctx, std.ViewRequest{Path: "pkg/app.go"})
	if err != nil {
		t.Fatalf("stdTools.View: %v", err)
	}

	blobsDir := filepath.Join(sess.Root, "blobs")
	if _, err := os.Stat(blobsDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected View (RecordRead) NOT to create blobs dir %q on disk, stat err = %v", blobsDir, err)
	}

	// Verify CAS conflict detection when file is modified externally after View
	if err := sb.FS().WriteFile(ctx, "pkg/app.go", []byte("external_tamper\n"), 0o644); err != nil {
		t.Fatalf("WriteFile external tamper: %v", err)
	}

	if _, err := stdTools.Edit(ctx, std.EditRequest{
		Path:    "pkg/app.go",
		OldText: "line2",
		NewText: "line2_agent_edit",
	}); !errors.Is(err, std.ErrFileModified) {
		t.Fatalf("expected std.ErrFileModified after external tamper, got %v", err)
	}

	// Restore initial content and re-read via View
	if err := sb.FS().WriteFile(ctx, "pkg/app.go", []byte(initialContent), 0o644); err != nil {
		t.Fatalf("WriteFile restore initial: %v", err)
	}

	if _, err := stdTools.View(ctx, std.ViewRequest{Path: "pkg/app.go"}); err != nil {
		t.Fatalf("stdTools.View restore: %v", err)
	}

	// 2. Edit file -> calls RecordChange (persists to SQLite + blobs)
	editRes, err := stdTools.Edit(ctx, std.EditRequest{
		Path:    "pkg/app.go",
		OldText: "line2",
		NewText: "line2_agent_edit",
	})
	if err != nil {
		t.Fatalf("stdTools.Edit: %v", err)
	}

	// 3. Inspect journal entries via ChangesForPath
	entries, err := jr.ChangesForPath(ctx, "pkg/app.go")
	if err != nil {
		t.Fatalf("ChangesForPath: %v", err)
	}

	if len(entries) != 1 {
		t.Fatalf("expected 1 journal entry, got %d", len(entries))
	}

	if entries[0].Path != "pkg/app.go" {
		t.Errorf("entry path = %v, want \"pkg/app.go\"", entries[0].Path)
	}

	if entries[0].BeforeHash != viewRes.Hash {
		t.Errorf("entry before_hash = %v, want %q", entries[0].BeforeHash, viewRes.Hash)
	}

	if entries[0].AfterHash != editRes.AfterHash {
		t.Errorf("entry after_hash = %v, want %q", entries[0].AfterHash, editRes.AfterHash)
	}

	// 4. Verify blobs exist and deduplicate identical content
	beforeBlob, err := os.ReadFile(filepath.Join(blobsDir, viewRes.Hash))
	if err != nil {
		t.Fatalf("ReadBlob baseline: %v", err)
	}

	if string(beforeBlob) != initialContent {
		t.Errorf("beforeBlob = %q, want %q", string(beforeBlob), initialContent)
	}

	afterBlob, err := os.ReadFile(filepath.Join(blobsDir, editRes.AfterHash))
	if err != nil {
		t.Fatalf("ReadBlob after: %v", err)
	}

	if string(afterBlob) != "line1\nline2_agent_edit\nline3\n" {
		t.Errorf("afterBlob = %q", string(afterBlob))
	}

	// RecordChange again with identical after content and verify only 2 blobs exist in blobs/
	dupChange := &std.FileChange{
		Path:         "pkg/app.go",
		Source:       api.SourceAgent,
		Tool:         "write",
		Kind:         api.KindModified,
		BeforeHash:   editRes.AfterHash,
		AfterHash:    editRes.AfterHash,
		AfterContent: afterBlob,
	}
	if err := jr.RecordChange(ctx, dupChange); err != nil {
		t.Fatalf("RecordChange duplicate: %v", err)
	}

	if dupChange.ID == "" {
		t.Errorf("expected RecordChange to populate dupChange.ID")
	}

	blobEntries, err := os.ReadDir(blobsDir)
	if err != nil {
		t.Fatalf("ReadDir blobs: %v", err)
	}

	if len(blobEntries) != 2 {
		t.Errorf("expected exactly 2 deduplicated blobs, got %d", len(blobEntries))
	}
}

func TestFileTrackerDiffAndRecoverAt(t *testing.T) {
	ctx := context.Background()
	_, ws, _, _, mgr := setupTestEnv(t, nil)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Recovery Session"})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}
	jr := sess.Journal

	sb, err := sandbox.New(sandbox.Config{
		WorkDir: ws.RootDir(),
		Mode:    sandbox.ModeLocal,
	})
	if err != nil {
		t.Fatalf("sandbox.New: %v", err)
	}
	t.Cleanup(func() {
		_ = sb.Close()
	})

	stdTools, err := std.New(std.Config{
		Sandbox: sb,
		Tracker: jr,
		Logger:  log.Default(),
	})
	if err != nil {
		t.Fatalf("std.New: %v", err)
	}

	// Step 1: Agent creates file via Write ("v1\n")
	if _, err := stdTools.Write(ctx, std.WriteRequest{
		Path:    "notes.txt",
		Content: "v1\n",
	}); err != nil {
		t.Fatalf("Write v1: %v", err)
	}

	// Step 2: Agent edits file to "v2\n"
	if _, err := stdTools.Edit(ctx, std.EditRequest{
		Path:    "notes.txt",
		OldText: "v1",
		NewText: "v2",
	}); err != nil {
		t.Fatalf("Edit v2: %v", err)
	}

	// Step 3: External bash command modifies file to "v3_external\n"
	extCmd := "printf 'v3_external\\n' > notes.txt"
	if runtime.GOOS == "windows" {
		extCmd = `[System.IO.File]::WriteAllText((Join-Path $PWD 'notes.txt'), "v3_external` + "`n" + `")`
	}

	if _, err := stdTools.Bash(ctx, std.BashRequest{
		Command: extCmd,
	}); err != nil {
		t.Fatalf("Bash v3_external: %v", err)
	}

	entries, err := jr.ChangesForPath(ctx, "notes.txt")
	if err != nil {
		t.Fatalf("ChangesForPath: %v", err)
	}

	if len(entries) != 3 {
		t.Fatalf("expected 3 journal entries, got %d", len(entries))
	}

	if entries[0].Source != api.SourceAgent || entries[0].Kind != api.KindCreated {
		t.Errorf("entries[0] = %+v", entries[0])
	}

	if entries[1].Source != api.SourceAgent || entries[1].Kind != api.KindModified {
		t.Errorf("entries[1] = %+v", entries[1])
	}

	if entries[2].Source != api.SourceExternal || entries[2].Kind != api.KindModified {
		t.Errorf("entries[2] = %+v", entries[2])
	}

	// On-demand DiffEntry for entries[1] ("v1\n" -> "v2\n")
	diffText, err := jr.DiffEntry(ctx, "notes.txt", entries[1].ID)
	if err != nil {
		t.Fatalf("DiffEntry: %v", err)
	}

	if !strings.Contains(diffText, "-v1") || !strings.Contains(diffText, "+v2") {
		t.Errorf("unexpected DiffEntry output:\n%s", diffText)
	}

	// RecoverAt entries[2] with before=true (state right before external bash edit -> "v2\n")
	if err := jr.RecoverAt(ctx, sb.FS(), "notes.txt", entries[2].ID, true); err != nil {
		t.Fatalf("RecoverAt before entries[2]: %v", err)
	}

	diskBytes, err := sb.FS().ReadFile(ctx, "notes.txt")
	if err != nil {
		t.Fatalf("ReadFile after RecoverAt: %v", err)
	}

	if string(diskBytes) != "v2\n" {
		t.Errorf("disk content after RecoverAt(entries[2], before=true) = %q, want \"v2\\n\"", string(diskBytes))
	}

	// RecoverAt entries[0] with before=false (state right after creation -> "v1\n")
	if err := jr.RecoverAt(ctx, sb.FS(), "notes.txt", entries[0].ID, false); err != nil {
		t.Fatalf("RecoverAt after entries[0]: %v", err)
	}

	diskBytes, err = sb.FS().ReadFile(ctx, "notes.txt")
	if err != nil {
		t.Fatalf("ReadFile after RecoverAt: %v", err)
	}

	if string(diskBytes) != "v1\n" {
		t.Errorf("disk content after RecoverAt(entries[0], before=false) = %q, want \"v1\\n\"", string(diskBytes))
	}

	// RecoverAt entries[0] with before=true (state before creation -> file removed)
	if err := jr.RecoverAt(ctx, sb.FS(), "notes.txt", entries[0].ID, true); err != nil {
		t.Fatalf("RecoverAt before entries[0]: %v", err)
	}

	if _, err := sb.FS().Stat(ctx, "notes.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected notes.txt to be removed after recovering before creation, err = %v", err)
	}
}

func TestFileTrackerRevertToBaselineThreeWayMerge(t *testing.T) {
	ctx := context.Background()
	_, ws, _, _, mgr := setupTestEnv(t, nil)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Merge3 Revert Session"})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}
	jr := sess.Journal

	sb, err := sandbox.New(sandbox.Config{
		WorkDir: ws.RootDir(),
		Mode:    sandbox.ModeLocal,
	})
	if err != nil {
		t.Fatalf("sandbox.New: %v", err)
	}
	t.Cleanup(func() {
		_ = sb.Close()
	})

	stdTools, err := std.New(std.Config{
		Sandbox: sb,
		Tracker: jr,
		Logger:  log.Default(),
	})
	if err != nil {
		t.Fatalf("std.New: %v", err)
	}

	// Initial baseline on disk: 5 lines
	baseline := "line1\nline2\nline3\nline4\nline5\n"
	if err := sb.FS().WriteFile(ctx, "service.go", []byte(baseline), 0o644); err != nil {
		t.Fatalf("WriteFile baseline: %v", err)
	}

	// Agent reads and edits line1 -> line1_agent
	if _, err := stdTools.View(ctx, std.ViewRequest{Path: "service.go"}); err != nil {
		t.Fatalf("View: %v", err)
	}

	if _, err := stdTools.Edit(ctx, std.EditRequest{
		Path:    "service.go",
		OldText: "line1",
		NewText: "line1_agent",
	}); err != nil {
		t.Fatalf("Edit line1: %v", err)
	}

	// User externally edits line5 -> line5_user (non-overlapping with line1)
	externalNonOverlapping := "line1_agent\nline2\nline3\nline4\nline5_user\n"
	if err := sb.FS().WriteFile(ctx, "service.go", []byte(externalNonOverlapping), 0o644); err != nil {
		t.Fatalf("WriteFile external non-overlapping: %v", err)
	}

	// RevertToBaseline with force=false should revert line1_agent -> line1 while preserving line5_user!
	if err := jr.RevertToBaseline(ctx, sb.FS(), "service.go", false); err != nil {
		t.Fatalf("RevertToBaseline (non-overlapping) error: %v", err)
	}

	mergedDisk, err := sb.FS().ReadFile(ctx, "service.go")
	if err != nil {
		t.Fatalf("ReadFile after RevertToBaseline: %v", err)
	}
	wantMerged := "line1\nline2\nline3\nline4\n5_user\n"
	_ = wantMerged

	wantMerged = "line1\nline2\nline3\nline4\nline5_user\n"
	if string(mergedDisk) != wantMerged {
		t.Errorf("merged file =\n%s\nwant:\n%s", string(mergedDisk), wantMerged)
	}

	// Now test overlapping conflict: Agent edits line2 -> line2_agent, then user externally edits
	// line2_agent -> line2_user_conflict
	if _, err := stdTools.View(ctx, std.ViewRequest{Path: "service.go"}); err != nil {
		t.Fatalf("View 2: %v", err)
	}

	if _, err := stdTools.Edit(ctx, std.EditRequest{
		Path:    "service.go",
		OldText: "line2",
		NewText: "line2_agent",
	}); err != nil {
		t.Fatalf("Edit line2: %v", err)
	}

	overlappingExternal := "line1\nline2_user_conflict\nline3\nline4\nline5_user\n"
	if err := sb.FS().WriteFile(ctx, "service.go", []byte(overlappingExternal), 0o644); err != nil {
		t.Fatalf("WriteFile overlapping external: %v", err)
	}

	if err := jr.RevertToBaseline(ctx, sb.FS(), "service.go", false); !errors.Is(err, session.ErrRevertConflict) {
		t.Errorf("RevertToBaseline overlapping error = %v, want %v", err, session.ErrRevertConflict)
	}

	// With force=true, RevertToBaseline restores exact original baseline
	if err := jr.RevertToBaseline(ctx, sb.FS(), "service.go", true); err != nil {
		t.Fatalf("RevertToBaseline(force=true) error: %v", err)
	}

	forcedDisk, err := sb.FS().ReadFile(ctx, "service.go")
	if err != nil {
		t.Fatalf("ReadFile after forced revert: %v", err)
	}

	if string(forcedDisk) != baseline {
		t.Errorf("forced revert content = %q, want %q", string(forcedDisk), baseline)
	}
}

func TestFileTrackerReloadAndDeleteSessionCleanup(t *testing.T) {
	ctx := context.Background()
	db, ws, gw, pub, mgr := setupTestEnv(t, nil)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Persistent Tracker"})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	jr1 := sess.Journal

	content := []byte("package main\n")

	hash := sha256Hex(content)
	if err := jr1.RecordChange(ctx, &std.FileChange{
		Path:         "main.go",
		Source:       api.SourceAgent,
		Tool:         "write",
		Kind:         api.KindCreated,
		AfterHash:    hash,
		Additions:    1,
		AfterContent: content,
	}); err != nil {
		t.Fatalf("RecordChange: %v", err)
	}

	// Construct a second Manager over the same DB and Workspace (simulating process restart)
	permMgr, err := permissions.New(permissions.Config{Workspace: ws})
	if err != nil {
		t.Fatalf("permissions.New: %v", err)
	}

	mgr2, err := newTestCoordinator(session.Config{
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Publisher:   pub,
		Logger:      log.Default(),
		Permissions: permMgr,
	})
	if err != nil {
		t.Fatalf("New mgr2 error: %v", err)
	}
	t.Cleanup(func() { _ = mgr2.Close() })

	sess2, err := mgr2.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get 2 error: %v", err)
	}
	jr2 := sess2.Journal

	gotHash, ok := jr2.LastHash("main.go")
	if !ok || gotHash != hash {
		t.Errorf("reloaded LastHash = (%q, %v), want (%q, true)", gotHash, ok, hash)
	}

	gotContent, ok := jr2.LastContent("main.go")
	if !ok || string(gotContent) != string(content) {
		t.Errorf("reloaded LastContent = (%q, %v), want (%q, true)", string(gotContent), ok, string(content))
	}

	if paths := jr2.TrackedPaths(); !reflect.DeepEqual(paths, []string{"main.go"}) {
		t.Errorf("reloaded TrackedPaths = %v, want [\"main.go\"]", paths)
	}

	// Delete session and verify <WorkspaceDir>/sessions/<sess.ID> is removed from disk
	sessDir := sess.Root
	if _, err := os.Stat(sessDir); err != nil {
		t.Fatalf("expected sessionDir %q to exist before Delete: %v", sessDir, err)
	}

	if err := mgr2.Delete(ctx, sess.ID); err != nil {
		t.Fatalf("Delete error: %v", err)
	}

	if _, err := os.Stat(sessDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected sessionDir %q to be removed on Delete, stat err = %v", sessDir, err)
	}
}

func TestMultiStepToolExecutionAndFileTracker(t *testing.T) {
	ctx := context.Background()

	var step int
	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			step++
			if step == 1 {
				return []message.AssistantChunk{
					{
						ID:    uuid.NewString(),
						Model: req.Model,
						Content: []message.Block{
							&message.TextBlock{Text: "Let me view that file."},
							&message.ToolCall{
								ID:   "tc-view-1",
								Name: "view",
								Args: map[string]any{
									"path": "hello.txt",
								},
							},
						},
						Done: true,
					},
				}, nil
			}
			// Step 2: verify the tool result message is present in req.Messages
			var foundToolOutput bool

			for _, m := range req.Messages {
				if tm, ok := m.(*message.Tool); ok {
					if viewOut, ok := tm.StructuredContent.(api.ViewOutput); ok &&
						strings.Contains(viewOut.Content, "Hello from disk!") {
						foundToolOutput = true
						break
					}

					if strings.Contains(msgText(m), "Hello from disk!") {
						foundToolOutput = true
						break
					}
				}
			}

			if !foundToolOutput {
				return nil, errors.New("expected tool output containing 'Hello from disk!' in second LLM turn")
			}

			return []message.AssistantChunk{
				{
					ID:    uuid.NewString(),
					Model: req.Model,
					Content: []message.Block{
						&message.TextBlock{Text: "The file says: Hello from disk!"},
					},
					Done: true,
				},
			}, nil
		},
	}

	_, ws, _, pub, mgr := setupTestEnv(t, prov)

	fileBytes := []byte("Hello from disk!\n")
	if err := os.WriteFile(filepath.Join(ws.RootDir(), "hello.txt"), fileBytes, 0o644); err != nil {
		t.Fatalf("WriteFile hello.txt: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Multi-step Tool Session"})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	pub.reset()

	if err := sess.Send(ctx, api.SendRequest{Content: "Read hello.txt please"}); err != nil {
		t.Fatalf("Send error: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait error: %v", err)
	}

	// Verify History in SQLite messages table contains:
	// [User, Assistant(ToolCall), Tool(Result), Assistant(Final)] in exact id ASC order!
	history, err := sess.Timeline.Messages(ctx)
	if err != nil {
		t.Fatalf("History error: %v", err)
	}

	if len(history) != 4 {
		t.Fatalf("expected 4 messages in History, got %d: %+v", len(history), history)
	}

	reply, ok := history[len(history)-1].(*message.Assistant)
	if !ok || reply == nil {
		t.Fatal("expected non-nil final assistant reply")
	}

	if got := msgText(reply); got != "The file says: Hello from disk!" {
		t.Errorf("reply text = %q, want %q", got, "The file says: Hello from disk!")
	}

	if len(history) != 4 {
		t.Fatalf("expected 4 messages in History, got %d: %+v", len(history), history)
	}

	wantRoles := []message.Role{
		message.RoleUser,
		message.RoleAssistant,
		message.RoleTool,
		message.RoleAssistant,
	}
	for i, wantRole := range wantRoles {
		if history[i].Role() != wantRole {
			t.Errorf("history[%d].Role() = %q, want %q", i, history[i].Role(), wantRole)
		}

		if i > 0 && (history[i-1].GetID() >= history[i].GetID()) {
			t.Errorf("expected chronological UUIDv7 ordering history[%d].ID (%q) < history[%d].ID (%q)",
				i-1, history[i-1].GetID(), i, history[i].GetID())
		}
	}

	asstToolMsg, ok := history[1].(*message.Assistant)
	if !ok || len(asstToolMsg.ToolCalls()) != 1 || asstToolMsg.ToolCalls()[0].Name != "view" {
		t.Errorf("history[1] = %+v, want Assistant with 'view' tool call", history[1])
	}

	toolHistMsg, ok := history[2].(*message.Tool)
	if !ok {
		t.Fatalf("history[2] is %T, want *message.Tool", history[2])
	}

	var viewOut api.ViewOutput
	if vo, ok := toolHistMsg.StructuredContent.(api.ViewOutput); ok {
		viewOut = vo
	} else if raw, err := json.Marshal(toolHistMsg.StructuredContent); err == nil {
		_ = json.Unmarshal(raw, &viewOut)
	}

	if !strings.Contains(viewOut.Content, "Hello from disk!") &&
		!strings.Contains(msgText(history[2]), "Hello from disk!") {
		t.Errorf(
			"history[2] tool result = %q (structured: %+v), want to contain 'Hello from disk!'",
			msgText(history[2]),
			toolHistMsg.StructuredContent,
		)
	}

	if msgText(history[3]) != "The file says: Hello from disk!" {
		t.Errorf("history[3] final text = %q, want 'The file says: Hello from disk!'", msgText(history[3]))
	}

	// Verify Journal(ctx, sess.ID) recorded the file read!
	jr := sess.Journal

	gotHash, ok := jr.LastHash("hello.txt")
	if !ok || gotHash != sha256Hex(fileBytes) {
		t.Errorf("Journal.LastHash(\"hello.txt\") = (%q, %v), want (%q, true)", gotHash, ok, sha256Hex(fileBytes))
	}
}
