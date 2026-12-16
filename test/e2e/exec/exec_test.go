package exec_test

import (
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/test/e2e/driver"
)

func setup(t *testing.T) *driver.Driver {
	t.Helper()

	d := driver.New(t, testEnv)
	if err := d.SetupFakeProvider(t); err != nil {
		t.Fatal(err)
	}

	return d
}

func TestOneShot(t *testing.T) {
	for _, root := range []bool{false, true} {
		for _, format := range []string{"text", "json", "jsonl"} {
			name := "exec"
			if root {
				name = "print"
			}
			t.Run(name+"/"+format, func(t *testing.T) {
				d := setup(t)
				d.Env().OpenAI().NextTurn().Reply("reply")

				args := []string{"--output-format", format, "hello"}
				if root {
					args = append([]string{"-p", "-w", d.Env().Workspace().Dir(), "--model", "test/test"}, args...)
				}

				r, err := d.Exec().Run(t, args...)
				if err != nil || r.ExitCode != 0 {
					t.Fatalf("run: %d %v", r.ExitCode, err)
				}

				switch format {
				case "text":
					if strings.TrimSpace(r.Stdout) != "reply" {
						t.Fatalf("stdout: %q", r.Stdout)
					}
				case "json":
					var v api.ExecResult
					if err := json.Unmarshal([]byte(r.Stdout), &v); err != nil {
						t.Fatal(err)
					}
					checkReply(t, v)
				case "jsonl":
					checkStream(t, r.Stdout)
				}
			})
		}
	}
}

func checkReply(t *testing.T, v api.ExecResult) {
	t.Helper()

	if v.SessionID == "" ||
		v.Status != api.ExecResultCompleted ||
		v.Text != "reply" {
		t.Fatalf("unexpected result: %+v", v)
	}
}

func checkStream(t *testing.T, out string) {
	t.Helper()
	r := api.NewExecFrameReader(strings.NewReader(out))

	f, err := r.NextOutputFrame()
	if err != nil ||
		f.Session == nil ||
		f.Session.SessionID == "" {
		t.Fatalf("session header %+v: %v", f, err)
	}
	seen := map[string]bool{}
	for {
		f, err := r.NextOutputFrame()
		if err != nil {
			t.Fatal(err)
		}

		if f.Result != nil {
			checkReply(t, *f.Result)
			break
		}
		seen[f.Type] = true
	}

	if !seen[string(api.EventChunk)] || !seen[string(api.EventCompleted)] {
		t.Fatalf("events: %v", seen)
	}

	if _, err := r.NextOutputFrame(); !errors.Is(err, io.EOF) {
		t.Fatalf("after result: %v", err)
	}
}

func TestExecPipedStdinBecomesContext(t *testing.T) {
	d := setup(t)
	d.Env().OpenAI().NextTurn().Reply("ok")

	r, err := d.Exec().WithStdin("diff --git a/x b/x").Run(t, "review this")
	if err != nil || strings.TrimSpace(r.Stdout) != "ok" {
		t.Fatalf("reply %q: %v", r.Stdout, err)
	}

	for _, body := range d.Env().OpenAI().Requests() {
		if strings.Contains(body, "diff --git a/x b/x") && strings.Contains(body, "review this") {
			return
		}
	}
	t.Fatal("model request missing prompt or stdin")
}

func scriptWrite(d *driver.Driver) {
	d.Env().OpenAI().NextTurn().CallTool("write", map[string]string{"path": "note.txt", "content": "approved"})
}

func TestBidirectionalPermission(t *testing.T) {
	d := setup(t)
	scriptWrite(d)
	d.Env().OpenAI().NextTurn().Reply("done")

	p, err := d.Exec().StartJSONL(t, "--mode", "ask")
	if err != nil {
		t.Fatal(err)
	}

	if err := p.SendPrompt("write the note"); err != nil {
		t.Fatal(err)
	}

	req, err := p.WaitPermission(t)
	if err != nil || req.ToolName != "write" {
		t.Fatalf("permission %+v: %v", req, err)
	}

	if err := p.SendPermission(req.ID, api.DecisionAllowOnce); err != nil {
		t.Fatal(err)
	}

	if err := p.WaitCompleted(t); err != nil {
		t.Fatal(err)
	}

	if err := p.SendFrame(api.ExecInputFrame{Type: api.ExecInputClose}); err != nil {
		t.Fatal(err)
	}

	result, err := p.WaitResult(t)
	if err != nil ||
		result.Status != api.ExecResultCompleted ||
		result.Text != "done" {
		t.Fatalf("result %+v: %v", result, err)
	}

	if code, err := p.CloseAndWait(t); err != nil || code != 0 {
		t.Fatalf("exit %d: %v", code, err)
	}

	if got := d.Env().Workspace().ReadFile(t, "note.txt"); got != "approved" {
		t.Fatalf("note: %q", got)
	}
}

func TestNeedsInput(t *testing.T) {
	d := setup(t)
	scriptWrite(d)

	r, err := d.Exec().Run(t, "--mode", "ask", "write a file")
	if err == nil ||
		r.ExitCode != 4 ||
		!strings.Contains(r.Stderr, "cannot answer") {
		t.Fatalf("guard: %+v %v", r, err)
	}
}

func TestBangShell(t *testing.T) {
	d := setup(t)

	okCmd := "!printf 'shell-ok'"
	jsonCmd := "!printf 'shell-json'"

	if runtime.GOOS == "windows" {
		okCmd = `![Console]::Out.Write('shell-ok')`
		jsonCmd = `![Console]::Out.Write('shell-json')`
	}

	r, err := d.Exec().Run(t, okCmd)
	if err != nil || strings.TrimSpace(r.Stdout) != "shell-ok" {
		t.Fatalf("text: %+v %v", r, err)
	}

	r, err = d.Exec().Run(t, "--output-format", "json", jsonCmd)
	if err != nil {
		t.Fatal(err)
	}

	var v api.ExecResult
	if err := json.Unmarshal([]byte(r.Stdout), &v); err != nil || v.Text != "shell-json" {
		t.Fatalf("json: %+v %v", v, err)
	}
}
