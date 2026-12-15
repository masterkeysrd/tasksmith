package cmd

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

func TestStartClientProfilerServesHeapOnPrivateSocket(t *testing.T) {
	daemonSocket := testutil.ShortSocketPath(t, "d.sock")

	path, stop, err := startClientProfiler(daemonSocket)
	if err != nil {
		t.Fatalf("startClientProfiler() error = %v", err)
	}
	t.Cleanup(stop)

	if filepath.Dir(path) != filepath.Dir(daemonSocket) {
		t.Fatalf("profiling socket %q is not beside daemon socket %q", path, daemonSocket)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat profiling socket: %v", err)
		}

		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("profiling socket mode = %o, want 600", perm)
		}
	}

	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return sys.DialIPC(ctx, path)
			},
		},
	}
	t.Cleanup(httpClient.CloseIdleConnections)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost/debug/pprof/heap", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("GET heap profile: %v", err)
	}

	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if err != nil {
		t.Fatalf("read heap profile: %v", err)
	}

	if resp.StatusCode != http.StatusOK || len(body) == 0 {
		t.Fatalf("heap profile status = %d, bytes = %d", resp.StatusCode, len(body))
	}

	stop()

	if runtime.GOOS != "windows" {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("profiling socket still present after stop: %v", err)
		}
	}

	dialCtx, dialCancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer dialCancel()

	if conn, dialErr := sys.DialIPC(dialCtx, path); dialErr == nil {
		_ = conn.Close()
		t.Fatal("profiling IPC endpoint still reachable after stop")
	}
}

func TestClientProfilerNoticeNamesSocketAndHeapCommand(t *testing.T) {
	notice := clientProfilerNotice("/run/ts/client-1.pprof.sock")

	for _, want := range []string{
		"/run/ts/client-1.pprof.sock",
		"curl --unix-socket /run/ts/client-1.pprof.sock http://localhost/debug/pprof/heap",
	} {
		if !strings.Contains(notice, want) {
			t.Fatalf("notice %q does not contain %q", notice, want)
		}
	}
}
