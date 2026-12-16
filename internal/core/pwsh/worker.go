package pwsh

import (
	"bufio"
	"bytes"
	"compress/flate"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/masterkeysrd/tasksmith/internal/core/buffer"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
)

const (
	defaultStartTimeout = 15 * time.Second
	defaultParseTimeout = 3 * time.Second
	defaultMaxScript    = 256 * 1024
	defaultMaxResponse  = 2 * 1024 * 1024
)

var (
	// ErrWorkerClosed is returned when Parse is called on a closed worker.
	ErrWorkerClosed = errors.New("pwsh: ast worker is closed")

	// ErrUnavailable is returned when no PowerShell binary can be located.
	ErrUnavailable = errors.New("pwsh: executable not found")
)

// WorkerConfig configures a persistent out-of-process PowerShell AST worker.
type WorkerConfig struct {
	BinaryPath   string
	StartTimeout time.Duration
	ParseTimeout time.Duration
	MaxScript    int
	MaxResponse  int
	Args         []string
}

const maxWorkerStderrBytes = 64 * 1024

type workerProc struct {
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	stdoutFile *os.File
	stdout     *bufio.Reader
	stderr     *buffer.SyncRing
	done       chan struct{}
	exitErr    error
}

type workerRequest struct {
	Script string `json:"script"`
}

type workerReadyBanner struct {
	Ready bool `json:"ready"`
}

// Worker maintains a single long-lived PowerShell child process that parses
// scripts via [System.Management.Automation.Language.Parser]::ParseInput over
// line-delimited JSON. It starts lazily on the first Parse call.
type Worker struct {
	binaryPath   string
	args         []string
	startTimeout time.Duration
	parseTimeout time.Duration
	maxScript    int
	maxResponse  int

	mu     sync.Mutex
	closed bool
	proc   *workerProc
}

var _ Parser = (*Worker)(nil)

// NewWorker constructs a lazy persistent PowerShell AST worker.
// No child process is spawned until the first Parse call.
func NewWorker(cfg WorkerConfig) *Worker {
	startTimeout := cfg.StartTimeout
	if startTimeout <= 0 {
		startTimeout = defaultStartTimeout
	}

	parseTimeout := cfg.ParseTimeout
	if parseTimeout <= 0 {
		parseTimeout = defaultParseTimeout
	}

	maxScript := cfg.MaxScript
	if maxScript <= 0 {
		maxScript = defaultMaxScript
	}

	maxResponse := cfg.MaxResponse
	if maxResponse <= 0 {
		maxResponse = defaultMaxResponse
	}

	return &Worker{
		binaryPath:   strings.TrimSpace(cfg.BinaryPath),
		args:         append([]string(nil), cfg.Args...),
		startTimeout: startTimeout,
		parseTimeout: parseTimeout,
		maxScript:    maxScript,
		maxResponse:  maxResponse,
	}
}

var (
	sharedWorkersMu sync.Mutex
	sharedWorkers   = make(map[string]*Worker)
)

// WorkerForBinary returns the daemon-shared [Worker] for binaryPath (probing
// pwsh then powershell when empty), creating it lazily without spawning a
// child process until the first Parse call.
func WorkerForBinary(binaryPath string) *Worker {
	key := normalizeWorkerKey(binaryPath)

	sharedWorkersMu.Lock()
	defer sharedWorkersMu.Unlock()

	if w, ok := sharedWorkers[key]; ok {
		return w
	}

	w := NewWorker(WorkerConfig{
		BinaryPath: strings.TrimSpace(binaryPath),
	})
	sharedWorkers[key] = w

	return w
}

// DefaultParser returns the default daemon-shared PowerShell [Parser].
func DefaultParser() Parser {
	return WorkerForBinary("")
}

// CloseWorkers shuts down all daemon-shared PowerShell AST workers and clears
// the shared registry. Call this during Daemon.Close().
func CloseWorkers() error {
	sharedWorkersMu.Lock()
	workers := make([]*Worker, 0, len(sharedWorkers))

	for _, w := range sharedWorkers {
		workers = append(workers, w)
	}

	sharedWorkers = make(map[string]*Worker)
	sharedWorkersMu.Unlock()

	var errs []error

	for _, w := range workers {
		if err := w.Close(); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func normalizeWorkerKey(binaryPath string) string {
	trimmed := strings.TrimSpace(binaryPath)
	if trimmed == "" {
		return ""
	}

	if runtime.GOOS == "windows" {
		return strings.ToLower(filepath.Clean(trimmed))
	}

	return filepath.Clean(trimmed)
}

// Parse sends script to the persistent PowerShell worker and returns its AST
// summary. If the worker exits unexpectedly before responding, Parse restarts
// it at most once.
func (w *Worker) Parse(ctx context.Context, script string) (*Script, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if len(script) > w.maxScript {
		return nil, fmt.Errorf(
			"pwsh: script size %d exceeds limit %d",
			len(script),
			w.maxScript,
		)
	}

	payload, err := json.Marshal(workerRequest{Script: script})
	if err != nil {
		return nil, fmt.Errorf("pwsh: encode parse request: %w", err)
	}

	payload = append(payload, '\n')

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil, ErrWorkerClosed
	}

	var lastErr error

	for attempt := range 2 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		proc, err := w.ensureStartedLocked(ctx)
		if err != nil {
			return nil, err
		}

		parsed, retryable, err := w.roundTripLocked(ctx, proc, payload)
		if err == nil {
			return parsed, nil
		}

		lastErr = err

		log.Warn("pwsh: ast worker request failed",
			log.Int("attempt", attempt+1),
			log.String("error", err.Error()),
		)

		w.stopProcLocked()

		if !retryable || ctx.Err() != nil {
			break
		}
	}

	return nil, lastErr
}

// Close terminates the underlying worker process if running and prevents
// future starts.
func (w *Worker) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}

	w.closed = true
	w.stopProcLocked()

	return nil
}

func (w *Worker) ensureStartedLocked(ctx context.Context) (*workerProc, error) {
	if w.proc != nil {
		select {
		case <-w.proc.done:
			log.Warn("pwsh: ast worker exited unexpectedly",
				log.String("error", fmt.Sprintf("%v", w.proc.exitErr)),
			)
			w.cleanupProcHandlesLocked()
		default:
			return w.proc, nil
		}
	}

	bin, err := w.resolveBinary()
	if err != nil {
		return nil, err
	}

	args := w.args
	useBootstrap := len(args) == 0

	if useBootstrap {
		args = []string{
			"-NoLogo",
			"-NoProfile",
			"-NonInteractive",
			"-EncodedCommand",
			encodeUTF16LE(workerBootstrap),
		}
	}

	cmd := exec.Command(bin, args...)
	cmd.Env = append(
		os.Environ(),
		"POWERSHELL_TELEMETRY_OPTOUT=1",
		"POWERSHELL_UPDATECHECK=Off",
	)

	if useBootstrap {
		payload, encErr := encodedWorkerPayload()
		if encErr != nil {
			return nil, fmt.Errorf("pwsh: encode ast worker script: %w", encErr)
		}

		cmd.Env = append(cmd.Env, workerScriptEnvVar+"="+payload)
	}
	prepareWorkerCmd(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("pwsh: worker stdin pipe: %w", err)
	}

	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("pwsh: worker stdout pipe: %w", err)
	}

	cmd.Stdout = stdoutW

	proc := &workerProc{
		cmd:        cmd,
		stdin:      stdin,
		stdoutFile: stdoutR,
		stdout:     bufio.NewReaderSize(stdoutR, 64*1024),
		stderr:     buffer.NewSyncRing(maxWorkerStderrBytes),
		done:       make(chan struct{}),
	}
	cmd.Stderr = proc.stderr

	if err := cmd.Start(); err != nil {
		_ = stdoutW.Close()
		_ = stdoutR.Close()
		_ = stdin.Close()

		return nil, fmt.Errorf("pwsh: start ast worker %q: %w", bin, err)
	}

	_ = stdoutW.Close()

	go func() {
		proc.exitErr = cmd.Wait()
		close(proc.done)
	}()

	w.proc = proc

	startCtx, cancel := withBoundedTimeout(ctx, w.startTimeout)
	defer cancel()

	line, err := w.readLineWithTimeout(startCtx, proc)
	if err != nil {
		w.stopProcLocked()
		stderrMsg := strings.TrimSpace(proc.stderr.String())

		if stderrMsg != "" {
			return nil, fmt.Errorf("pwsh: worker startup failed: %w (%s)", err, stderrMsg)
		}

		return nil, fmt.Errorf("pwsh: worker startup failed: %w", err)
	}

	var banner workerReadyBanner
	if err := json.Unmarshal(line, &banner); err != nil || !banner.Ready {
		w.stopProcLocked()
		return nil, fmt.Errorf("pwsh: invalid worker startup banner %q", string(line))
	}

	return proc, nil
}

func (w *Worker) roundTripLocked(
	ctx context.Context,
	proc *workerProc,
	payload []byte,
) (*Script, bool, error) {
	reqCtx, cancel := withBoundedTimeout(ctx, w.parseTimeout)
	defer cancel()

	if err := writeWithTimeout(reqCtx, proc, payload); err != nil {
		if reqCtx.Err() != nil {
			return nil, false, fmt.Errorf("pwsh: worker write timed out: %w", err)
		}

		return nil, true, fmt.Errorf("pwsh: write worker request: %w", err)
	}

	line, err := w.readLineWithTimeout(reqCtx, proc)
	if err != nil {
		retryable := ctx.Err() == nil && reqCtx.Err() == nil
		return nil, retryable, fmt.Errorf("pwsh: read worker response: %w", err)
	}

	var parsed Script
	if err := json.Unmarshal(line, &parsed); err != nil {
		return nil, false, fmt.Errorf("pwsh: decode worker response: %w", err)
	}

	return &parsed, false, nil
}

func writeWithTimeout(ctx context.Context, proc *workerProc, payload []byte) error {
	writeCh := make(chan error, 1)

	go func() {
		_, err := proc.stdin.Write(payload)
		writeCh <- err
	}()

	select {
	case err := <-writeCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *Worker) readLineWithTimeout(ctx context.Context, proc *workerProc) ([]byte, error) {
	type readResult struct {
		line []byte
		err  error
	}

	ch := make(chan readResult, 1)

	go func() {
		line, err := readCappedLine(proc.stdout, w.maxResponse)
		ch <- readResult{line: line, err: err}
	}()

	select {
	case res := <-ch:
		if res.err != nil {
			return nil, res.err
		}

		return res.line, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func readCappedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte

	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > maxBytes {
			return nil, fmt.Errorf("response line exceeded %d bytes", maxBytes)
		}

		buf = append(buf, chunk...)

		if err == nil {
			break
		}

		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}

		if errors.Is(err, io.EOF) && len(buf) > 0 {
			break
		}

		return nil, err
	}

	return bytes.TrimSpace(buf), nil
}

func (w *Worker) stopProcLocked() {
	proc := w.proc
	if proc == nil {
		return
	}

	if proc.stdin != nil {
		_ = proc.stdin.Close()
	}

	select {
	case <-proc.done:
	case <-time.After(150 * time.Millisecond):
		if proc.cmd != nil && proc.cmd.Process != nil {
			_ = proc.cmd.Process.Kill()
		}

		select {
		case <-proc.done:
		case <-time.After(500 * time.Millisecond):
		}
	}

	w.cleanupProcHandlesLocked()
}

func (w *Worker) cleanupProcHandlesLocked() {
	if w.proc != nil {
		if w.proc.stdin != nil {
			_ = w.proc.stdin.Close()
		}

		if w.proc.stdoutFile != nil {
			_ = w.proc.stdoutFile.Close()
		}
	}

	w.proc = nil
}

func (w *Worker) resolveBinary() (string, error) {
	if w.binaryPath != "" {
		return w.binaryPath, nil
	}

	if len(w.args) > 0 {
		return "", fmt.Errorf("%w: custom args require binary path", ErrUnavailable)
	}

	for _, candidate := range []string{"pwsh", "powershell"} {
		if found, err := exec.LookPath(candidate); err == nil {
			return found, nil
		}
	}

	return "", ErrUnavailable
}

func withBoundedTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if d <= 0 {
		return context.WithCancel(ctx)
	}

	return context.WithTimeout(ctx, d)
}

func encodeUTF16LE(script string) string {
	units := utf16.Encode([]rune(script))
	raw := make([]byte, len(units)*2)

	for i, u := range units {
		raw[i*2] = byte(u)
		raw[i*2+1] = byte(u >> 8)
	}

	return base64.StdEncoding.EncodeToString(raw)
}

const workerScriptEnvVar = "TASKSMITH_PWSH_WORKER"

var (
	encodedWorkerOnce sync.Once
	encodedWorkerData string
	encodedWorkerErr  error
)

func encodedWorkerPayload() (string, error) {
	encodedWorkerOnce.Do(func() {
		trimmed := strings.TrimPrefix(workerScript, "\xef\xbb\xbf")

		var buf bytes.Buffer

		w, err := flate.NewWriter(&buf, flate.BestCompression)
		if err != nil {
			encodedWorkerErr = err
			return
		}

		if _, err := io.WriteString(w, trimmed); err != nil {
			_ = w.Close()
			encodedWorkerErr = err

			return
		}

		if err := w.Close(); err != nil {
			encodedWorkerErr = err
			return
		}

		encodedWorkerData = base64.StdEncoding.EncodeToString(buf.Bytes())
	})

	return encodedWorkerData, encodedWorkerErr
}

//go:embed worker.ps1
var workerScript string

// workerBootstrap is passed via -EncodedCommand so the command line stays tiny
// (well under Windows' 32,767-character CreateProcess limit) regardless of how
// large worker.ps1 grows. It decodes the DEFLATE+Base64 worker.ps1 payload from
// TASKSMITH_PWSH_WORKER without touching stdin before the ready banner, avoiding
// stdin contention with PowerShell 7 on Unix.
const workerBootstrap = `$ErrorActionPreference='Stop';` +
	`$b=$env:TASKSMITH_PWSH_WORKER;` +
	`[Environment]::SetEnvironmentVariable('TASKSMITH_PWSH_WORKER',$null);` +
	`$ms=[IO.MemoryStream]::new([Convert]::FromBase64String($b));` +
	`$ds=[IO.Compression.DeflateStream]::new($ms,[IO.Compression.CompressionMode]::Decompress);` +
	`$sr=[IO.StreamReader]::new($ds,[Text.Encoding]::UTF8);` +
	`$s=$sr.ReadToEnd();` +
	`$sr.Dispose();$ds.Dispose();$ms.Dispose();` +
	`&([scriptblock]::Create($s))`
