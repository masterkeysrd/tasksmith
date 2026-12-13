package cmd

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat profiling socket: %v", err)
	}

	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("profiling socket mode = %o, want 600", perm)
	}

	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", path)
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

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("profiling socket still present after stop: %v", err)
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
