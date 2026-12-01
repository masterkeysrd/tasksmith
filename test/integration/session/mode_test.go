package session_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
)

func TestModePermissionAutoPreservesOutsideAndDeletePrompts(t *testing.T) {
	outsideTarget := filepath.Join(t.TempDir(), "outside.txt")

	sess, provider := newModePermissionTest(t,
		&message.ToolCall{
			ID:   "outside-write",
			Name: "write",
			Args: map[string]any{"path": outsideTarget, "content": "x"},
		},
		&message.ToolCall{
			ID:   "delete-file",
			Name: "bash",
			Args: map[string]any{"command": "rm -f victim.txt"},
		},
	)
	if err := os.WriteFile(filepath.Join(sess.WorkDir, "victim.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	modePermissionSend(t, sess)

	pending := sess.Clone().PendingPermissions
	if len(pending) != 2 {
		t.Fatalf("initial pending permissions = %+v, want 2 prompts (outside + delete)", pending)
	}

	modePermissionUpdate(t, sess, api.ModeAuto)
	modePermissionWait(t, sess)

	if calls := provider.decisionCalls.Load(); calls != 0 {
		t.Fatalf("mode update triggered %d decision model calls", calls)
	}

	if sess.Status != api.StatusWaitingPermission || !reflect.DeepEqual(sess.PendingPermissions, pending) ||
		len(provider.recordedTurns()) != 1 {
		t.Fatalf(
			"after widening to auto: status=%s pending=%+v turns=%d; want original outside+delete prompts preserved",
			sess.Status,
			sess.PendingPermissions,
			len(provider.recordedTurns()),
		)
	}
	modePermissionAssertDecisions(t, t.Context(), sess, nil)

	if _, err := os.Stat(outsideTarget); !os.IsNotExist(err) {
		t.Fatalf("outside file must not be written: %v", err)
	}

	if _, err := os.Stat(filepath.Join(sess.WorkDir, "victim.txt")); err != nil {
		t.Fatalf("victim.txt must remain intact: %v", err)
	}
}
