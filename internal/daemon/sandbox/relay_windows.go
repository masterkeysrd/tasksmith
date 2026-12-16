//go:build windows

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/masterkeysrd/tasksmith/internal/core/sys"
)

// SandboxRelayArg is the hidden TaskSmith subcommand run inside a Windows
// AppContainer to bridge intra-AppContainer loopback traffic to the host
// daemon's allowlist proxy over a DACL-scoped Named Pipe.
const SandboxRelayArg = "sandbox-relay"

// RelayRunWindows binds 127.0.0.1:port inside the AppContainer, bridges every
// accepted TCP connection bidirectionally to pipeName via Named Pipe, and runs
// argv[0] with argv[1:] and proxy environment variables pointed at the bound
// loopback port.
func RelayRunWindows(ctx context.Context, pipeName string, port int, argv []string) error {
	if strings.TrimSpace(pipeName) == "" {
		return errors.New("sandbox: relay requires a proxy pipe name")
	}

	if port < 0 || port > 65535 {
		return fmt.Errorf("sandbox: invalid relay port %d", port)
	}

	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return errors.New("sandbox: relay requires a target command")
	}

	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("sandbox: relay cannot listen on loopback port %d: %w", port, err)
	}

	boundPort := ln.Addr().(*net.TCPAddr).Port

	relayCtx, relayCancel := context.WithCancel(ctx)
	defer relayCancel()

	go func() {
		<-relayCtx.Done()
		_ = ln.Close()
	}()

	var wg sync.WaitGroup

	wg.Go(func() {
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				if relayCtx.Err() != nil || errors.Is(aerr, net.ErrClosed) {
					return
				}

				continue
			}

			wg.Go(func() {
				relayPipeConn(relayCtx, conn, pipeName)
			})
		}
	})

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = buildWindowsRelayEnv(os.Environ(), boundPort)

	runErr := cmd.Run()

	relayCancel()
	_ = ln.Close()
	wg.Wait()

	return runErr
}

func relayPipeConn(ctx context.Context, child net.Conn, pipeName string) {
	defer func() { _ = child.Close() }()

	upstream, err := sys.DialNamedPipe(ctx, pipeName)
	if err != nil {
		return
	}

	defer func() { _ = upstream.Close() }()

	closeBoth := func() {
		_ = child.Close()
		_ = upstream.Close()
	}

	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()

	upDone := make(chan struct{})

	go func() {
		defer close(upDone)

		_, copyErr := io.Copy(upstream, child)
		if copyErr != nil {
			closeBoth()
			return
		}

		if hw, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = hw.CloseWrite()
		}
	}()

	_, _ = io.Copy(child, upstream)
	closeBoth()
	<-upDone
}

func buildWindowsRelayEnv(base []string, port int) []string {
	proxyURL := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

	envMap := make(map[string]string, len(base)+8)
	keyOrder := make(map[string]string, len(base)+8)

	set := func(k, v string) {
		lower := strings.ToLower(k)
		if prevKey, exists := keyOrder[lower]; exists && prevKey != k {
			delete(envMap, prevKey)
		}

		keyOrder[lower] = k
		envMap[k] = v
	}

	for _, entry := range base {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			continue
		}

		set(k, v)
	}

	set("HTTP_PROXY", proxyURL)
	set("HTTPS_PROXY", proxyURL)
	set("ALL_PROXY", proxyURL)
	set("NO_PROXY", "")
	set("http_proxy", proxyURL)
	set("https_proxy", proxyURL)
	set("all_proxy", proxyURL)
	set("no_proxy", "")

	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}

	sort.Slice(keys, func(i, j int) bool {
		return strings.ToLower(keys[i]) < strings.ToLower(keys[j])
	})

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}

	return out
}
