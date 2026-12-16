package pwsh

import (
	"bufio"
	"bytes"
	"context"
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
	defaultStartTimeout = 5 * time.Second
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
	if len(args) == 0 {
		args = []string{
			"-NoLogo",
			"-NoProfile",
			"-NonInteractive",
			"-EncodedCommand",
			encodeUTF16LE(workerScript),
		}
	}

	cmd := exec.Command(bin, args...)
	cmd.Env = append(
		os.Environ(),
		"POWERSHELL_TELEMETRY_OPTOUT=1",
		"POWERSHELL_UPDATECHECK=Off",
	)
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

	type writeResult struct {
		err error
	}

	writeCh := make(chan writeResult, 1)

	go func() {
		_, err := proc.stdin.Write(payload)
		writeCh <- writeResult{err: err}
	}()

	select {
	case res := <-writeCh:
		if res.err != nil {
			return nil, true, fmt.Errorf("pwsh: write worker request: %w", res.err)
		}
	case <-reqCtx.Done():
		return nil, false, fmt.Errorf("pwsh: worker write timed out: %w", reqCtx.Err())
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

const workerScript = `
$ErrorActionPreference = 'Stop'
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[Console]::InputEncoding = $utf8NoBom
[Console]::OutputEncoding = $utf8NoBom

$tPipeChain = 'System.Management.Automation.Language.PipelineChainAst' -as [type]
$tCmd = [System.Management.Automation.Language.CommandAst]
$tCmdExpr = [System.Management.Automation.Language.CommandExpressionAst]
$tPipe = [System.Management.Automation.Language.PipelineAst]
$tParam = [System.Management.Automation.Language.CommandParameterAst]
$tArrLit = [System.Management.Automation.Language.ArrayLiteralAst]
$tStrConst = [System.Management.Automation.Language.StringConstantExpressionAst]
$tExpStr = [System.Management.Automation.Language.ExpandableStringExpressionAst]
$tConst = [System.Management.Automation.Language.ConstantExpressionAst]
$tVar = [System.Management.Automation.Language.VariableExpressionAst]
$tScriptBlk = [System.Management.Automation.Language.ScriptBlockExpressionAst]
$tFileRedir = [System.Management.Automation.Language.FileRedirectionAst]
$tMergeRedir = [System.Management.Automation.Language.MergingRedirectionAst]
$tInvokeMem = [System.Management.Automation.Language.InvokeMemberExpressionAst]
$tMember = [System.Management.Automation.Language.MemberExpressionAst]
$tAssign = [System.Management.Automation.Language.AssignmentStatementAst]
$tSubExpr = [System.Management.Automation.Language.SubExpressionAst]
$tIf = [System.Management.Automation.Language.IfStatementAst]
$tFor = [System.Management.Automation.Language.ForStatementAst]
$tForEach = [System.Management.Automation.Language.ForEachStatementAst]
$tWhile = [System.Management.Automation.Language.WhileStatementAst]
$tDoWhile = [System.Management.Automation.Language.DoWhileStatementAst]
$tDoUntil = [System.Management.Automation.Language.DoUntilStatementAst]
$tSwitch = [System.Management.Automation.Language.SwitchStatementAst]
$tTry = [System.Management.Automation.Language.TryStatementAst]
$tTrap = [System.Management.Automation.Language.TrapStatementAst]
$tFunc = [System.Management.Automation.Language.FunctionDefinitionAst]
$tData = [System.Management.Automation.Language.DataStatementAst]
$tkAmp = [System.Management.Automation.Language.TokenKind]::Ampersand
$tkDot = [System.Management.Automation.Language.TokenKind]::Dot

function Convert-Redir($r) {
	if ($r -is $tFileRedir) {
		$loc = $r.Location
		$isDyn = $true
		$lit = ''
		if ($loc -is $tStrConst) {
			$isDyn = $false
			$lit = $loc.Value
		} elseif (($loc -is $tExpStr) -and ($loc.NestedExpressions.Count -eq 0)) {
			$isDyn = $false
			$lit = $loc.Value
		} elseif (($loc -is $tVar) -and ($loc.VariablePath.UserPath -ieq 'null')) {
			$isDyn = $false
			$lit = '$null'
		}
		return @{
			stream = [string]$r.FromStream
			target = $loc.Extent.Text
			target_literal = $lit
			append = [bool]$r.Append
			is_dynamic = $isDyn
		}
	}
	if ($r -is $tMergeRedir) {
		return @{
			stream = [string]$r.FromStream
			to_stream = [string]$r.ToStream
		}
	}
	return $null
}

function Add-Elem($list, $el) {
	if ($el -is $tParam) {
		$pText = $el.Extent.Text
		if ($null -ne $el.Argument) {
			$pText = '-' + $el.ParameterName
		}
		[void]$list.Add(@{
			text = $pText
			value = ('-' + $el.ParameterName)
			is_literal = $true
			is_parameter = $true
		})
		if ($null -ne $el.Argument) {
			Add-Elem $list $el.Argument
		}
		return
	}
	if ($el -is $tArrLit) {
		foreach ($item in $el.Elements) {
			Add-Elem $list $item
		}
		return
	}
	if ($el -is $tStrConst) {
		[void]$list.Add(@{
			text = $el.Extent.Text
			value = $el.Value
			is_literal = $true
		})
		return
	}
	if ($el -is $tExpStr) {
		if ($el.NestedExpressions.Count -eq 0) {
			[void]$list.Add(@{
				text = $el.Extent.Text
				value = $el.Value
				is_literal = $true
			})
			return
		}
		[void]$list.Add(@{
			text = $el.Extent.Text
			is_dynamic = $true
		})
		return
	}
	if ($el -is $tConst) {
		[void]$list.Add(@{
			text = $el.Extent.Text
			value = [string]$el.Value
			is_literal = $true
		})
		return
	}
	if ($el -is $tVar) {
		[void]$list.Add(@{
			text = $el.Extent.Text
			is_variable = $true
			is_splat = [bool]$el.Splatted
			is_dynamic = $true
		})
		return
	}
	[void]$list.Add(@{
		text = $el.Extent.Text
		is_dynamic = $true
	})
}

function Get-NextOp($node) {
	$pipe = $node.Parent
	if (-not ($pipe -is $tPipe)) {
		return ''
	}
	$elems = $pipe.PipelineElements
	for ($i = 0; $i -lt ($elems.Count - 1); $i++) {
		if ([object]::ReferenceEquals($elems[$i], $node)) {
			return '|'
		}
	}
	if ($null -ne $tPipeChain) {
		$curr = $pipe
		while ($curr.Parent -is $tPipeChain) {
			$chain = $curr.Parent
			if ([object]::ReferenceEquals($chain.LhsPipelineChain, $curr)) {
				if ([string]$chain.Operator -eq 'AndAnd') {
					return '&&'
				}
				return '||'
			}
			$curr = $chain
		}
	}
	return ''
}

[Console]::Out.WriteLine('{"ready":true}')
[Console]::Out.Flush()

while ($null -ne ($line = [Console]::In.ReadLine())) {
	if ($line.Length -eq 0) {
		continue
	}
	try {
		$req = ConvertFrom-Json -InputObject $line
		$src = [string]$req.script
		$tokens = $null
		$errors = $null
		$ast = [System.Management.Automation.Language.Parser]::ParseInput($src, [ref]$tokens, [ref]$errors)

		$errCount = 0
		if ($null -ne $errors) {
			$errCount = $errors.Count
		}

		$hasDotNet = $false
		$hasDynCall = $false
		$hasSBExec = $false
		$hasAssign = $false
		$hasEnvWrite = $false
		$hasSubExpr = $false
		$hasCtrlFlow = $false

		if ($null -ne $ast) {
			$allAst = $ast.FindAll({ param($n) $true }, $true)
			foreach ($n in $allAst) {
				if ($n -is $tInvokeMem) {
					$hasDotNet = $true
				} elseif (($n -is $tMember) -and $n.Static) {
					$hasDotNet = $true
				} elseif ($n -is $tAssign) {
					$hasAssign = $true
					$lhsVars = $n.Left.FindAll({ param($v) $v -is $tVar }, $true)
					foreach ($v in $lhsVars) {
						if ($v.VariablePath.DriveName -ieq 'Env') {
							$hasEnvWrite = $true
						}
					}
				} elseif ($n -is $tSubExpr) {
					$hasSubExpr = $true
				} elseif (($n -is $tIf) -or ($n -is $tFor) -or ($n -is $tForEach) -or
					($n -is $tWhile) -or ($n -is $tDoWhile) -or ($n -is $tDoUntil) -or
					($n -is $tSwitch) -or ($n -is $tTry) -or ($n -is $tTrap) -or
					($n -is $tFunc) -or ($n -is $tData)) {
					$hasCtrlFlow = $true
				}
			}

			$cmds = New-Object System.Collections.Generic.List[object]
			$cmdNodes = $ast.FindAll({
				param($n)
				($n -is $tCmd) -or (($n -is $tCmdExpr) -and ($n.Redirections.Count -gt 0))
			}, $true)

			foreach ($cn in $cmdNodes) {
				$redirs = New-Object System.Collections.Generic.List[object]
				foreach ($r in $cn.Redirections) {
					$cr = Convert-Redir $r
					if ($null -ne $cr) {
						[void]$redirs.Add($cr)
					}
				}
				$nextOp = Get-NextOp $cn

				if ($cn -is $tCmdExpr) {
					$cObj = @{
						raw = $cn.Extent.Text
						next_operator = $nextOp
						redirections = $redirs
					}
					[void]$cmds.Add($cObj)
					continue
				}

				$op = ''
				if ($cn.InvocationOperator -eq $tkAmp) {
					$op = '&'
				} elseif ($cn.InvocationOperator -eq $tkDot) {
					$op = '.'
				}

				$elems = New-Object System.Collections.Generic.List[object]
				foreach ($el in $cn.CommandElements) {
					Add-Elem $elems $el
				}

				$cmdName = ''
				$hasDynName = $false
				if ($cn.CommandElements.Count -gt 0) {
					$el0 = $cn.CommandElements[0]
					if ($el0 -is $tStrConst) {
						$cmdName = $el0.Value
					} elseif (($el0 -is $tExpStr) -and ($el0.NestedExpressions.Count -eq 0)) {
						$cmdName = $el0.Value
					} elseif ($el0 -is $tScriptBlk) {
						$hasDynName = $true
						if (($op -eq '&') -or ($op -eq '.')) {
							$hasSBExec = $true
						} else {
							$hasDynCall = $true
						}
					} else {
						$hasDynName = $true
						$hasDynCall = $true
					}
				}

				$hasSplat = $false
				foreach ($e in $elems) {
					if ($e.is_splat) {
						$hasSplat = $true
						break
					}
				}

				$cObj = @{
					raw = $cn.Extent.Text
					name = $cmdName
					operator = $op
					next_operator = $nextOp
					elements = $elems
					redirections = $redirs
					has_dynamic_name = $hasDynName
					has_splatting = $hasSplat
				}
				[void]$cmds.Add($cObj)
			}

			$res = @{
				parse_errors = $errCount
				commands = $cmds
				has_dotnet_call = $hasDotNet
				has_dynamic_call = $hasDynCall
				has_script_block_exec = $hasSBExec
				has_assignment = $hasAssign
				has_env_write = $hasEnvWrite
				has_sub_expression = $hasSubExpr
				has_control_flow = $hasCtrlFlow
			}
		} else {
			$res = @{
				parse_errors = [Math]::Max(1, $errCount)
			}
		}

		$outJson = ConvertTo-Json -InputObject $res -Compress -Depth 8
		[Console]::Out.WriteLine($outJson)
		[Console]::Out.Flush()
	} catch {
		$errObj = @{
			parse_errors = 1
			error = $_.Exception.Message
		}
		[Console]::Out.WriteLine((ConvertTo-Json -InputObject $errObj -Compress))
		[Console]::Out.Flush()
	}
}
`
