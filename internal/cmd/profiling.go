package cmd

import (
	"context"
	"fmt"
	"net/http"
	"net/http/pprof"
	"os"
	"path/filepath"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/sys"
)

// startClientProfiler serves Go net/http/pprof endpoints for this process on a
// private IPC endpoint beside the daemon socket (or a dedicated Named Pipe on
// Windows), so a long-running terminal UI can be profiled without opening a TCP
// port. The returned stop function shuts the server down and cleans up the IPC
// endpoint.
func startClientProfiler(daemonSocket string) (string, func(), error) {
	var path string
	if sys.IsWindowsPipePath(daemonSocket) {
		path = fmt.Sprintf(`\\.\pipe\client-%d.pprof.sock`, os.Getpid())
	} else {
		path = filepath.Join(filepath.Dir(daemonSocket), fmt.Sprintf("client-%d.pprof.sock", os.Getpid()))
	}

	ln, err := sys.ListenIPC(context.Background(), path)
	if err != nil {
		return "", nil, fmt.Errorf("listen on profiling socket: %w", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		_ = srv.Serve(ln)
	}()

	stop := func() {
		_ = srv.Close()
		_ = sys.CleanupIPC(path)
	}

	return path, stop, nil
}

// clientProfilerNotice tells the user where the profiling socket lives and how
// to capture a heap profile from it.
func clientProfilerNotice(path string) string {
	return fmt.Sprintf(
		"Profiling enabled on %s. Capture a heap profile with: "+
			"curl --unix-socket %s http://localhost/debug/pprof/heap -o heap.pprof",
		path,
		path,
	)
}
