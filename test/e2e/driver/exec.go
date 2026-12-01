package driver

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
)

type Exec struct {
	driver *Driver
	stdin  string
}

func (d *Driver) Exec() Exec { return Exec{driver: d} }

func (e Exec) WithStdin(text string) Exec { e.stdin = text; return e }

func (e Exec) Run(t testing.TB, args ...string) (CmdResult, error) {
	t.Helper()

	prefix := []string{"exec", "--socket", e.driver.env.socket}
	if len(args) > 0 && args[0] == "-p" {
		prefix[0] = "-p"
		args = args[1:]
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := e.driver.daemon.command(ctx, append(prefix, args...))
	cmd.Stdin = strings.NewReader(e.stdin)

	return capture(e.driver, cmd)
}

type ExecProc struct {
	proc   *stdioProc
	frames *api.ExecFrameReader
}

func (e Exec) StartJSONL(t testing.TB, extraArgs ...string) (*ExecProc, error) {
	t.Helper()
	args := []string{"exec", "--socket", e.driver.env.socket, "--input-format", "jsonl", "--output-format", "jsonl"}

	proc, err := e.driver.startProcess(t, append(args, extraArgs...))
	if err != nil {
		return nil, err
	}

	return &ExecProc{proc: proc, frames: api.NewExecFrameReader(proc.stdout)}, nil
}

func (p *ExecProc) SendFrame(v any) error { return api.WriteNDJSON(p.proc.stdin, v) }

func (p *ExecProc) SendPrompt(text string) error {
	return p.SendFrame(api.ExecInputFrame{Type: api.ExecInputSend, Content: text})
}

func (p *ExecProc) SendPermission(id string, kind api.DecisionKind) error {
	return p.SendFrame(api.ExecInputFrame{
		Type:       api.ExecInputPermission,
		Permission: &api.PermissionDecision{RequestID: id, Kind: kind},
	})
}

func (p *ExecProc) SendQuestion(id string, answers map[string][]string) error {
	q := &api.QuestionResponse{RequestID: id}
	for _, key := range slices.Sorted(maps.Keys(answers)) {
		q.Answers = append(q.Answers, api.QuestionAnswer{Question: key, Selected: answers[key]})
	}

	return p.SendFrame(api.ExecInputFrame{Type: api.ExecInputQuestion, Question: q})
}

func (p *ExecProc) SendCancel() error {
	return p.SendFrame(api.ExecInputFrame{Type: api.ExecInputCancel})
}

func (p *ExecProc) NextFrame(t testing.TB) (api.ExecOutputFrame, error) {
	t.Helper()
	return p.frames.NextOutputFrame()
}

func (p *ExecProc) wait(t testing.TB, kind string) (api.ExecOutputFrame, error) {
	t.Helper()
	for {
		f, err := p.NextFrame(t)
		if err != nil || f.Type == kind {
			return f, err
		}

		if f.Result != nil {
			return f, errors.New("unexpected terminal result: " + f.Result.Status)
		}
	}
}

func (p *ExecProc) WaitPermission(t testing.TB) (api.PermissionRequest, error) {
	t.Helper()

	f, err := p.wait(t, string(api.EventPermissionRequested))
	if err != nil {
		return api.PermissionRequest{}, err
	}

	ev, ok := f.Event.Payload.(api.PermissionRequestedEvent)
	if !ok || len(ev.Permissions) == 0 {
		return api.PermissionRequest{}, errors.New("empty permission request")
	}

	return ev.Permissions[0], nil
}

func (p *ExecProc) WaitCompleted(t testing.TB) error {
	t.Helper()
	_, err := p.wait(t, string(api.EventCompleted))

	return err
}

func (p *ExecProc) WaitResult(t testing.TB) (api.ExecResult, error) {
	t.Helper()

	f, err := p.wait(t, api.ExecResultType)
	if err != nil {
		return api.ExecResult{}, err
	}

	return *f.Result, nil
}

func (p *ExecProc) CloseAndWait(t testing.TB) (int, error) { t.Helper(); return p.proc.closeAndWait() }
