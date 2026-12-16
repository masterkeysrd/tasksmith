package daemon_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/version"
	"github.com/masterkeysrd/tasksmith/test/e2e/driver"
)

func TestVersionCommandWithRunningDaemon(t *testing.T) {
	d := driver.New(t, testEnv)
	if _, err := d.Daemon().Serve(t); err != nil {
		t.Fatal(err)
	}

	res, err := d.Daemon().Run(t, "version")
	if err != nil {
		t.Fatalf("version error: %v", err)
	}

	if !strings.Contains(res.Stdout, "TaskSmith "+version.Get()) {
		t.Errorf("version output = %q, want client line with %q", res.Stdout, version.Get())
	}

	if !strings.Contains(res.Stdout, version.Get()+" (pid=") {
		t.Errorf("version output = %q, want daemon version %q with pid", res.Stdout, version.Get())
	}
}

func TestDaemonStatusReportsVersion(t *testing.T) {
	d := driver.New(t, testEnv)
	if _, err := d.Daemon().Serve(t); err != nil {
		t.Fatal(err)
	}

	res, err := d.Daemon().Run(t, "daemon", "status")
	if err != nil {
		t.Fatalf("daemon status error: %v", err)
	}

	if !strings.Contains(res.Stdout, "version="+version.Get()) {
		t.Errorf("daemon status output = %q, want 'version=%s'", res.Stdout, version.Get())
	}
}

func TestConnectOrStartSkew(t *testing.T) {
	for _, tc := range []struct {
		name       string
		workspaces []string
		active     bool
	}{
		{name: "empty"},
		{
			name:       "idle",
			workspaces: []string{"/a", "/b"},
		},
		{
			name:       "active second workspace",
			workspaces: []string{"/a", "/b"},
			active:     true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := driver.New(t, testEnv)
			d.Env().ApplyToProcess(t)
			socket := d.Env().SocketPath()
			t.Setenv(childSocket, socket)

			ln, err := sys.ListenIPC(t.Context(), socket)
			if err != nil {
				t.Fatal(err)
			}
			seen := make(chan string, 4)
			srv := &http.Server{}

			srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/v1/health":
					_ = json.NewEncoder(w).Encode(api.HealthResponse{Version: "old", Workspaces: tc.workspaces})
				case "/v1/sessions":
					ws := req.Header.Get(api.HeaderCWD)
					seen <- ws

					status := api.StatusIdle
					if tc.active && ws == "/b" {
						status = api.StatusExecuting
					}
					_ = json.NewEncoder(w).Encode([]api.Session{{Status: status}})
				case "/v1/shutdown":
					go func() { _ = srv.Shutdown(context.Background()) }()
				default:
					http.NotFound(w, req)
				}
			})

			go func() { _ = srv.Serve(ln) }()

			defer func() {
				_ = srv.Close()
				_ = sys.CleanupIPC(socket)
			}()

			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()

			c, notices, err := client.ConnectOrStart(ctx, socket, "-test.run=^TestDaemonLockHandoff$")
			if err != nil {
				t.Fatal(err)
			}

			h, err := c.Health(ctx)
			if err != nil {
				t.Fatal(err)
			}

			if !tc.active {
				if err := client.StopDaemon(ctx, c); err != nil {
					t.Fatal(err)
				}
			}

			if (h.Version == "old") != tc.active || len(notices) != 1 ||
				strings.Contains(notices[0], "restarting") == tc.active {
				t.Fatalf("health=%+v notices=%v", h, notices)
			}
			close(seen)

			var checked []string
			for ws := range seen {
				checked = append(checked, ws)
			}

			if !slices.Equal(checked, tc.workspaces) {
				t.Fatalf("checked %v; want %v", checked, tc.workspaces)
			}
		})
	}
}

func TestRestartDaemonStopsHealthyDaemon(t *testing.T) {
	d := driver.New(t, testEnv)

	proc, err := d.Daemon().Serve(t)
	if err != nil {
		t.Fatal(err)
	}

	c, err := d.Daemon().Client(t)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	if err := client.StopDaemon(context.Background(), c); err != nil {
		t.Fatalf("client.StopDaemon: %v", err)
	}

	if client.IsDaemonHealthy(context.Background(), c) {
		t.Error("daemon still healthy after client.StopDaemon")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	if err := proc.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}
