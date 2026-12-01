package session_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
)

func TestDelegatedCommandReportsResolvedModel(t *testing.T) {
	ctx := t.Context()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"done"}, uuid.NewString(), nil
		},
	}
	_, ws, _, pub, mgr := setupTwoModelEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	cmdDir := filepath.Join(ws.RootDir(), ".agents", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}

	command := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: delegated-model
spec:
  context: clean
  models: [fast-model]
---
Run on the fast model.`
	if err := os.WriteFile(filepath.Join(cmdDir, "delegated-model.command.md"), []byte(command), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	const parentModel = "fake/fake-default-model"
	const commandModel = "fake/fast-model"

	parent, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Parent",
		Config: api.SessionConfig{Agent: "main", Model: parentModel},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := parent.Send(ctx, api.SendRequest{Content: "/delegated-model"}); err != nil {
		t.Fatal(err)
	}

	children := parent.Children()
	if len(children) != 1 {
		t.Fatalf("got %d children, want 1", len(children))
	}

	child := children[0]
	if err := child.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	assertModel := func(stage string, snapshot api.Session) {
		t.Helper()

		if snapshot.Config.Model != commandModel || snapshot.Model == nil || snapshot.Model.ID != commandModel {
			t.Errorf(
				"%s: Config.Model = %q, Model = %+v, want %s",
				stage,
				snapshot.Config.Model,
				snapshot.Model,
				commandModel,
			)
		}
	}

	var created, generating, idle bool

	for _, rec := range pub.recordedRecords() {
		if rec.topic != api.TopicSessions {
			continue
		}
		switch ev := rec.event.(type) {
		case api.SessionCreatedEvent:
			if ev.Session.ID == child.ID {
				created = true
				assertModel("created event", ev.Session)
			}
		case api.SessionUpdatedEvent:
			if ev.Session.ID != child.ID {
				continue
			}
			assertModel(string(ev.Session.Status)+" update", ev.Session)
			generating = generating || ev.Session.Status == api.StatusGenerating
			idle = idle || (generating && ev.Session.Status == api.StatusIdle)
		}
	}

	if !created || !generating || !idle {
		t.Errorf(
			"missing lifecycle snapshots: created=%t generating=%t idle after generation=%t",
			created,
			generating,
			idle,
		)
	}
	assertModel("idle snapshot", session.ToAPISession(child))

	if got := parent.Clone().Config.Model; got != parentModel {
		t.Errorf("parent model = %q, want %s", got, parentModel)
	}

	if turns := prov.recordedTurns(); len(turns) == 0 || turns[0].model != commandModel {
		t.Errorf("first provider turn did not use %s: %+v", commandModel, turns)
	}
}
