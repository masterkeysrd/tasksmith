package driver

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"testing"
	"time"
)

type stdioProc struct {
	stdin      io.WriteCloser
	stdout     *io.PipeReader
	done       chan struct{}
	code       int
	transcript string
	err        error
}

func (d *Driver) startProcess(t testing.TB, args []string) (*stdioProc, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	cmd := d.daemon.command(ctx, args)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	reader, writer := io.Pipe()
	var out, stderr bytes.Buffer
	cmd.Stdout = io.MultiWriter(&out, writer)

	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		cancel()
		_ = stdin.Close()
		_ = reader.Close()
		_ = writer.Close()

		return nil, err
	}

	p := &stdioProc{
		stdin:  stdin,
		stdout: reader,
		done:   make(chan struct{}),
	}
	go func() {
		p.err = cmd.Wait()
		p.code = cmd.ProcessState.ExitCode()
		p.transcript = out.String()
		d.history.add(CmdResult{
			Args:     args,
			ExitCode: p.code,
			Stdout:   out.String(),
			Stderr:   stderr.String(),
		})
		_ = writer.CloseWithError(p.err)
		close(p.done)
	}()
	t.Cleanup(func() {
		cancel()
		_ = reader.Close()
		_ = stdin.Close()
		<-p.done
	})

	return p, nil
}

func (p *stdioProc) closeAndWait() (int, error) {
	_ = p.stdin.Close()
	_, _ = io.Copy(io.Discard, p.stdout)
	<-p.done

	return p.code, p.err
}

func capture(d *Driver, cmd *exec.Cmd) (CmdResult, error) {
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := CmdResult{
		Args:     cmd.Args[1:],
		ExitCode: cmd.ProcessState.ExitCode(),
		Stdout:   out.String(),
		Stderr:   stderr.String(),
	}
	d.history.add(res)

	return res, err
}
