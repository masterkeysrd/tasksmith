package driver

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/client"
)

type Daemon struct {
	driver *Driver
	binary string
}

type CmdResult struct {
	Args           []string
	ExitCode       int
	Stdout, Stderr string
}

type DaemonProc struct {
	done chan struct{}
	err  error
}

func (p *DaemonProc) Wait(ctx context.Context) error {
	select {
	case <-p.done:
		return p.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Daemon) LockPath() string { return client.LockPathForSocket(d.driver.env.socket) }
func (d *Daemon) Client(t testing.TB) (*client.Client, error) {
	t.Helper()
	e := d.driver.env

	return client.New(e.socket, client.WithCWD(e.ws.Dir()))
}

func (d *Daemon) command(ctx context.Context, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, d.binary, args...)
	cmd.Dir = d.driver.env.ws.Dir()

	cmd.Env = cmd.Environ()
	for k, v := range d.driver.env.dirs {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

	return cmd
}

func (d *Daemon) Run(t testing.TB, args ...string) (CmdResult, error) {
	t.Helper()

	if !slices.ContainsFunc(args, func(s string) bool { return s == "--socket" || strings.HasPrefix(s, "--socket=") }) {
		args = append(slices.Clone(args), "--socket", d.driver.env.socket)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := d.command(ctx, args)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := CmdResult{
		Args:     args,
		Stdout:   out.String(),
		Stderr:   stderr.String(),
		ExitCode: cmd.ProcessState.ExitCode(),
	}
	d.driver.history.add(res)

	return res, err
}

func (d *Daemon) Serve(t testing.TB, extraArgs ...string) (*DaemonProc, error) {
	t.Helper()

	c, err := d.Client(t)
	if err != nil {
		return nil, err
	}
	args := append([]string{"daemon", "serve", "--socket", d.driver.env.socket, "--lock", d.LockPath()}, extraArgs...)
	cmd := d.command(context.Background(), args)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out

	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &DaemonProc{done: make(chan struct{})}

	pid := cmd.Process.Pid
	go func() {
		p.err = cmd.Wait()
		d.driver.history.add(CmdResult{
			Args:     args,
			ExitCode: cmd.ProcessState.ExitCode(),
			Stdout:   out.String(),
			Stderr:   stderr.String(),
		})
		close(p.done)
	}()
	t.Cleanup(func() {
		if err := syscall.Kill(-pid, syscall.SIGTERM); err == nil {
			select {
			case <-p.done:
			case <-time.After(3 * time.Second):
			}
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		<-p.done
	})
	spawned := &client.SpawnedDaemon{PID: pid, Done: p.done}

	h, err := client.WaitForSocketHealthy(t.Context(), d.driver.env.socket, spawned, client.SpawnWaitTimeout, c.Health)
	if err != nil {
		return nil, err
	}

	if h.PID != pid {
		return nil, fmt.Errorf("socket owned by pid %d, not %d", h.PID, pid)
	}

	return p, nil
}

func (d *Daemon) GetRaw(t testing.TB, path string) (*http.Response, []byte, error) {
	t.Helper()

	hc := &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", d.driver.env.socket)
		}},
		Timeout: 5 * time.Second,
	}
	defer hc.CloseIdleConnections()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://unix"+path, nil)
	if err != nil {
		return nil, nil, err
	}

	resp, err := hc.Do(req)
	if err != nil {
		return nil, nil, err
	}
	body, err := io.ReadAll(resp.Body)

	closeErr := resp.Body.Close()
	if err != nil {
		return resp, body, err
	}

	return resp, body, closeErr
}
