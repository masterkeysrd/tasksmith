//go:build linux

package sandbox

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// freeLoopbackPort probes a kernel-allocated free loopback port. The caller
// releases it before RelayServe re-binds the same number (a benign probe race
// acceptable in tests).
func freeLoopbackPort(t *testing.T) int {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback listen unavailable: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	return port
}

func TestRelayServeCancelsIdleConnection(t *testing.T) {
	sock := t.TempDir() + "/proxy.sock"

	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = ln.Close() }()
	port := freeLoopbackPort(t)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = r.Close() }()
	fd, err := syscall.Dup(int(w.Fd()))
	_ = w.Close()

	if err != nil {
		t.Fatal(err)
	}

	go func() { done <- RelayServe(ctx, sock, port, fd) }()

	deadline := time.Now().Add(5 * time.Second)
	if err := r.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}

	signal, err := io.ReadAll(r)
	if err != nil || string(signal) != "\x01" {
		t.Fatalf("relay readiness = %x, err = %v", signal, err)
	}

	child, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Close() }()

	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}

	peer, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = peer.Close() }()
	cancel()

	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("idle peer blocked relay shutdown")
	}
}

func TestRelayServeArgumentValidation(t *testing.T) {
	if err := RelayServe(context.Background(), "", 45999, -1); err == nil ||
		!strings.Contains(err.Error(), "unix socket") {
		t.Fatalf("RelayServe(empty socket) = %v, want missing-socket error", err)
	}

	if err := RelayServe(context.Background(), "/tmp/whatever.sock", 0, -1); err == nil ||
		!strings.Contains(err.Error(), "invalid relay port") {
		t.Fatalf("RelayServe(port 0) = %v, want invalid-port error", err)
	}
}

func TestBringLoopbackUpWhenAlreadyUp(t *testing.T) {
	iface, err := net.InterfaceByName("lo")
	if err != nil || iface.Flags&net.FlagUp == 0 {
		t.Skipf("loopback interface lo is not already up: iface=%v err=%v", iface, err)
	}

	if err := bringLoopbackUp(); err != nil {
		t.Fatalf("bringLoopbackUp() with lo already up returned error: %v", err)
	}
}

// TestRelayServeBridgesTCPToUnixSocket exercises the exact child-side flow:
// an HTTP client configured with the relay's loopback port as its proxy
// reaches a minimal HTTP-proxy responder through the Unix socket, which is
// the only path a closed network namespace has to the daemon proxy.
func TestRelayServeBridgesTCPToUnixSocket(t *testing.T) {
	sock := t.TempDir() + "/proxy.sock"

	proxyLn, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix socket listen unavailable: %v", err)
	}

	defer func() { _ = proxyLn.Close() }()

	// Minimal HTTP/1.1 proxy responder behind the socket: answers
	// absolute-URI GETs with a fixed body, closing the connection after.
	go func() {
		for {
			conn, aerr := proxyLn.Accept()
			if aerr != nil {
				return
			}

			go func(c net.Conn) {
				defer func() { _ = c.Close() }()

				req, perr := http.ReadRequest(bufio.NewReader(c))
				if perr != nil {
					return
				}
				body := "via-relay:" + req.URL.Host
				_, _ = fmt.Fprintf(
					c,
					"HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
					len(body),
					body,
				)
			}(conn)
		}
	}()

	port := freeLoopbackPort(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serveErr := make(chan error, 1)
	go func() { serveErr <- RelayServe(ctx, sock, port, -1) }()

	client := &http.Client{
		Transport: &http.Transport{
			Proxy: func(*http.Request) (*url.URL, error) {
				return &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)}, nil
			},
		},
		Timeout: 10 * time.Second,
	}

	deadline := time.Now().Add(10 * time.Second)
	var resp *http.Response
	for time.Now().Before(deadline) {
		resp, err = client.Get("http://example.invalid/probe")
		if err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if err != nil {
		t.Fatalf("request through relay never succeeded: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)

	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "via-relay:example.invalid" {
		t.Fatalf("relay round-trip: got %d %q", resp.StatusCode, body)
	}

	cancel()

	select {
	case serr := <-serveErr:
		if serr != nil && ctx.Err() == nil {
			t.Fatalf("RelayServe exit error: %v", serr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RelayServe did not return after context cancel")
	}
}
