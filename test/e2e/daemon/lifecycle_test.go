package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/version"
	"github.com/masterkeysrd/tasksmith/test/e2e/driver"
)

func TestDaemonStatusStartAndStopCommands(t *testing.T) {
	d := driver.New(t, testEnv)
	check := func(cmd string, wants ...string) {
		t.Helper()

		res, err := d.Daemon().Run(t, "daemon", cmd)
		if err != nil {
			t.Fatal(err)
		}

		for _, want := range wants {
			if !strings.Contains(res.Stdout, want) {
				t.Errorf("daemon %s = %q; want %q", cmd, res.Stdout, want)
			}
		}
	}

	// 1. A fresh socket reports no daemon.
	check("status", "Daemon is not running")

	// 2. Start against the managed daemon, then open one workspace.
	if _, err := d.Daemon().Serve(t); err != nil {
		t.Fatal(err)
	}
	check("start", "Daemon running", d.Env().SocketPath())

	c, err := d.Daemon().Client(t)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.GetWorkspace(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("status", "Daemon running", "workspaces=1")

	// 3. Stop through the CLI.
	check("stop", "Daemon stopped.")
}

func TestDaemonServeCommandLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		status int
	}{
		{name: "default", status: http.StatusNotFound},
		{
			name:   "pprof",
			args:   []string{"--pprof"},
			status: http.StatusOK,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := driver.New(t, testEnv)

			p, err := d.Daemon().Serve(t, tc.args...)
			if err != nil {
				t.Fatal(err)
			}

			resp, body, err := d.Daemon().GetRaw(t, "/debug/pprof/goroutineleak?debug=1")
			if err != nil {
				t.Fatal(err)
			}

			if resp.StatusCode != tc.status {
				t.Errorf("profile status = %d; want %d", resp.StatusCode, tc.status)
			}

			if tc.status == http.StatusOK && !bytes.Contains(body, []byte("goroutineleak profile:")) {
				t.Errorf("missing profile header: %q", body)
			}

			if _, err := d.Daemon().Run(t, "daemon", "stop"); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()

			if err := p.Wait(ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func serveLifecycleTestDaemon(t *testing.T, socket, build string) <-chan struct{} {
	t.Helper()

	ln, err := sys.ListenIPC(t.Context(), socket)
	if err != nil {
		t.Fatal(err)
	}

	srv := &http.Server{}
	done := make(chan struct{})
	var shutdownOnce sync.Once

	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/shutdown" {
			w.WriteHeader(http.StatusOK)
			shutdownOnce.Do(func() {
				go func() {
					_ = srv.Shutdown(t.Context())
					close(done)
				}()
			})

			return
		}

		_ = json.NewEncoder(w).Encode(api.HealthResponse{Version: build})
	})

	go func() { _ = srv.Serve(ln) }()

	t.Cleanup(func() {
		_ = srv.Close()
		_ = sys.CleanupIPC(socket)
	})

	return done
}

func TestDaemonLockHandoff(t *testing.T) {
	if socket := os.Getenv(childSocket); socket != "" {
		lock, err := sys.AcquireLock(client.LockPathForSocket(socket))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sys.ReleaseLock(lock) }()

		done := serveLifecycleTestDaemon(t, socket, version.Get())

		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("replacement was not stopped")
		}

		return
	}

	for _, skew := range []bool{false, true} {
		t.Run(fmt.Sprintf("skew=%t", skew), func(t *testing.T) {
			d := driver.New(t, testEnv)
			d.Env().ApplyToProcess(t)
			socket := d.Env().SocketPath()
			t.Setenv(childSocket, socket)

			lock, err := sys.AcquireLock(client.LockPathForSocket(socket))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = lock.Close() })

			var got, want []string

			if skew {
				serveLifecycleTestDaemon(t, socket, "old")
				want = append(want, "Daemon version old differs from "+version.Get()+" — restarting daemon...")
			}

			waiting := fmt.Sprintf("Waiting for previous daemon (pid %d) to finish shutting down...", os.Getpid())

			want = append(want, waiting, "Starting Brain Daemon...")
			if !skew {
				want = append(want, "Previous daemon still shutting down — waiting and retrying...", waiting,
					"Retrying Brain Daemon start...")
			}

			c, _, err := client.ConnectOrStartWithOptions(t.Context(), socket, client.ConnectOptions{
				SpawnArgs: []string{"-test.run=^TestDaemonLockHandoff$"},
				OnStatus: func(msg string) {
					got = append(got, msg)
					if msg == waiting {
						held := lock
						time.AfterFunc(25*time.Millisecond, func() { _ = sys.ReleaseLock(held) })
					}

					if !skew && msg == "Starting Brain Daemon..." {
						lock, err = sys.AcquireLock(client.LockPathForSocket(socket))
						if err != nil {
							t.Fatal(err)
						}
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			if err := client.StopDaemon(t.Context(), c); err != nil {
				t.Fatal(err)
			}

			if !slices.Equal(got, want) {
				t.Fatalf("status = %q; want %q", got, want)
			}
		})
	}
}

func TestConnectOrStartFailsWhenSpawnedDaemonDies(t *testing.T) {
	d := driver.New(t, testEnv)
	d.Env().ApplyToProcess(t)
	socket := d.Env().SocketPath()
	t.Setenv(childSocket, socket)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	_, _, err := client.ConnectOrStart(ctx, socket, "-test.run=^TestNoSuchSpawnTarget$")
	if err == nil || !strings.Contains(err.Error(), "exited before becoming healthy") {
		t.Fatalf("expected early-exit failure; got %v", err)
	}
}
