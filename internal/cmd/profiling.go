package cmd

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"path/filepath"
	"time"
)

// startClientProfiler serves Go net/http/pprof endpoints for this process on a
// private Unix socket beside the daemon socket, so a long-running terminal UI
// can be profiled without opening a TCP port. The returned stop function shuts
// the server down and removes the socket file.
func startClientProfiler(daemonSocket string) (string, func(), error) {
	dir := filepath.Dir(daemonSocket)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, fmt.Errorf("create profiling socket directory: %w", err)
	}

	path := filepath.Join(dir, fmt.Sprintf("client-%d.pprof.sock", os.Getpid()))
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", nil, fmt.Errorf("remove stale profiling socket: %w", err)
	}

	ln, err := net.Listen("unix", path)
	if err != nil {
		return "", nil, fmt.Errorf("listen on profiling socket: %w", err)
	}

	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return "", nil, fmt.Errorf("restrict profiling socket: %w", err)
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
		_ = os.Remove(path)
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
