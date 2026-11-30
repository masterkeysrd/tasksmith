package client

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/version"
)

func serveLifecycleTestDaemon(t *testing.T, socket, build string) <-chan struct{} {
	t.Helper()

	ln, err := net.Listen("unix", socket)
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
	t.Cleanup(func() { _ = srv.Close() })

	return done
}

func TestDaemonLockHandoff(t *testing.T) {
	const env = "TASKSMITH_TEST_HANDOFF_SOCKET"
	if socket := os.Getenv(env); socket != "" {
		lock, err := sys.AcquireLock(LockPathForSocket(socket))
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
			dir, err := os.MkdirTemp("", "handoff-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })

			socket := filepath.Join(dir, "s")
			t.Setenv(env, socket)

			lock, err := sys.AcquireLock(LockPathForSocket(socket))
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

			c, _, err := ConnectOrStartWithOptions(t.Context(), socket, ConnectOptions{
				SpawnArgs: []string{"-test.run=^TestDaemonLockHandoff$"},
				OnStatus: func(msg string) {
					got = append(got, msg)
					if msg == waiting {
						held := lock
						time.AfterFunc(25*time.Millisecond, func() { _ = sys.ReleaseLock(held) })
					}

					if !skew && msg == "Starting Brain Daemon..." {
						lock, err = sys.AcquireLock(LockPathForSocket(socket))
						if err != nil {
							t.Fatal(err)
						}
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			if err := c.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}

			if !slices.Equal(got, want) {
				t.Fatalf("status = %q; want %q", got, want)
			}
		})
	}
}
