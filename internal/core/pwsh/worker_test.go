package pwsh_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/pwsh"
)

func TestPowerShellHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_PWSH_HELPER_PROCESS") != "1" {
		return
	}

	mode := os.Getenv("PWSH_HELPER_MODE")
	countFile := os.Getenv("PWSH_HELPER_COUNT_FILE")

	if mode == "hang-startup" {
		time.Sleep(5 * time.Second)
		os.Exit(0)
	}

	if mode == "bad-banner" {
		_, _ = fmt.Fprintln(os.Stdout, `{"ready":false}`)
		os.Exit(0)
	}

	_, _ = fmt.Fprintln(os.Stdout, `{"ready":true}`)

	scanner := bufio.NewScanner(os.Stdin)
	reqNum := 0

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		reqNum++

		if mode == "crash-once" && countFile != "" {
			data, _ := os.ReadFile(countFile)
			if len(data) == 0 {
				_ = os.WriteFile(countFile, []byte("1"), 0o600)
				os.Exit(2)
			}
		}

		if mode == "crash-always" {
			os.Exit(2)
		}

		if mode == "hang-parse" {
			time.Sleep(5 * time.Second)
			os.Exit(0)
		}

		if mode == "oversized" {
			_, _ = fmt.Fprintln(os.Stdout, strings.Repeat("a", 4096))
			continue
		}

		var req struct {
			Script string `json:"script"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_, _ = fmt.Fprintln(os.Stdout, `{"parse_errors":1}`)
			continue
		}

		resp := pwsh.Script{
			Commands: []pwsh.Command{{
				Raw:  req.Script,
				Name: "Get-Content",
				Elements: []pwsh.Element{
					{Text: "Get-Content", Value: "Get-Content", IsLiteral: true},
					{Text: fmt.Sprintf("pid-%d-req-%d", os.Getpid(), reqNum), Value: "README.md", IsLiteral: true},
				},
			}},
		}

		out, _ := json.Marshal(resp)
		_, _ = fmt.Fprintln(os.Stdout, string(out))
	}

	os.Exit(0)
}

func helperWorkerConfig(t *testing.T, mode, countFile string) pwsh.WorkerConfig {
	t.Helper()

	t.Setenv("GO_WANT_PWSH_HELPER_PROCESS", "1")
	t.Setenv("PWSH_HELPER_MODE", mode)
	t.Setenv("PWSH_HELPER_COUNT_FILE", countFile)

	return pwsh.WorkerConfig{
		BinaryPath:   os.Args[0],
		Args:         []string{"-test.run=^TestPowerShellHelperProcess$"},
		StartTimeout: 2 * time.Second,
		ParseTimeout: 300 * time.Millisecond,
		MaxScript:    1024,
		MaxResponse:  1024,
	}
}

func TestWorkerPersistentReuseAndClose(t *testing.T) {
	w := pwsh.NewWorker(helperWorkerConfig(t, "ok", ""))
	defer func() { _ = w.Close() }()

	first, err := w.Parse(t.Context(), "Get-Content a")
	if err != nil {
		t.Fatalf("first Parse: %v", err)
	}

	second, err := w.Parse(t.Context(), "Get-Content b")
	if err != nil {
		t.Fatalf("second Parse: %v", err)
	}

	if len(first.Commands) != 1 || len(second.Commands) != 1 {
		t.Fatalf("unexpected commands: first=%+v second=%+v", first, second)
	}

	pidFirst := strings.TrimSuffix(first.Commands[0].Elements[1].Text, "-req-1")
	pidSecond := strings.TrimSuffix(second.Commands[0].Elements[1].Text, "-req-2")

	if pidFirst == "" || pidFirst != pidSecond {
		t.Fatalf("expected persistent worker reuse across calls, got %q then %q",
			first.Commands[0].Elements[1].Text, second.Commands[0].Elements[1].Text)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if _, err := w.Parse(t.Context(), "Get-Content c"); err == nil {
		t.Fatal("expected Parse on closed worker to fail")
	}
}

func TestWorkerCrashRecoveryAndFailClosed(t *testing.T) {
	countFile := filepath.Join(t.TempDir(), "crashed")

	w := pwsh.NewWorker(helperWorkerConfig(t, "crash-once", countFile))
	defer func() { _ = w.Close() }()

	res, err := w.Parse(t.Context(), "Get-Content README.md")
	if err != nil {
		t.Fatalf("expected single crash to recover via retry, got err: %v", err)
	}

	if len(res.Commands) != 1 || res.Commands[0].Name != "Get-Content" {
		t.Fatalf("unexpected recovered AST: %+v", res)
	}

	wAlways := pwsh.NewWorker(helperWorkerConfig(t, "crash-always", ""))
	defer func() { _ = wAlways.Close() }()

	if _, err := wAlways.Parse(t.Context(), "Get-Content README.md"); err == nil {
		t.Fatal("expected repeated crash to fail closed")
	}

	wTimeout := pwsh.NewWorker(helperWorkerConfig(t, "hang-parse", ""))
	defer func() { _ = wTimeout.Close() }()

	if _, err := wTimeout.Parse(t.Context(), "Get-Content README.md"); err == nil {
		t.Fatal("expected parse timeout to fail closed")
	}

	wStartTimeout := pwsh.NewWorker(pwsh.WorkerConfig{
		BinaryPath:   os.Args[0],
		Args:         []string{"-test.run=^TestPowerShellHelperProcess$"},
		StartTimeout: 150 * time.Millisecond,
		ParseTimeout: 300 * time.Millisecond,
	})

	t.Setenv("GO_WANT_PWSH_HELPER_PROCESS", "1")
	t.Setenv("PWSH_HELPER_MODE", "hang-startup")

	defer func() { _ = wStartTimeout.Close() }()

	if _, err := wStartTimeout.Parse(t.Context(), "Get-Content README.md"); err == nil {
		t.Fatal("expected startup timeout to fail closed")
	}

	wBadBanner := pwsh.NewWorker(helperWorkerConfig(t, "bad-banner", ""))
	defer func() { _ = wBadBanner.Close() }()

	if _, err := wBadBanner.Parse(t.Context(), "Get-Content README.md"); err == nil {
		t.Fatal("expected invalid startup banner to fail closed")
	}

	wOversized := pwsh.NewWorker(helperWorkerConfig(t, "oversized", ""))
	defer func() { _ = wOversized.Close() }()

	if _, err := wOversized.Parse(t.Context(), "Get-Content README.md"); err == nil {
		t.Fatal("expected oversized response to fail closed")
	}

	if _, err := w.Parse(t.Context(), strings.Repeat("x", 2048)); err == nil {
		t.Fatal("expected oversized script to fail closed")
	}

	missing := pwsh.NewWorker(pwsh.WorkerConfig{
		BinaryPath: filepath.Join(t.TempDir(), "does-not-exist-pwsh"),
	})
	defer func() { _ = missing.Close() }()

	if _, err := missing.Parse(context.Background(), "Get-Content README.md"); err == nil {
		t.Fatal("expected missing binary to fail closed")
	}
}

func TestWorkerRealIntegration(t *testing.T) {
	var bin string

	for _, candidate := range []string{"pwsh", "powershell"} {
		if found, err := exec.LookPath(candidate); err == nil {
			bin = found
			break
		}
	}

	if bin == "" {
		t.Skip("pwsh/powershell not installed; skipping real PowerShell AST worker integration test")
	}

	worker := pwsh.NewWorker(pwsh.WorkerConfig{
		BinaryPath: bin,
	})
	defer func() { _ = worker.Close() }()

	res, err := worker.Parse(t.Context(), `Get-Content -Path 'README.md'`)
	if err != nil {
		t.Fatalf("Parse(Get-Content): %v", err)
	}

	if res.ParseErrors != 0 || len(res.Commands) != 1 || res.Commands[0].Name != "Get-Content" {
		t.Fatalf("unexpected AST for Get-Content: %+v", res)
	}

	nullRedir, err := worker.Parse(t.Context(), `Write-Output 'ok' > $null`)
	if err != nil || len(nullRedir.Commands) != 1 || len(nullRedir.Commands[0].Redirections) != 1 ||
		nullRedir.Commands[0].Redirections[0].TargetLiteral != "$null" {
		t.Fatalf("unexpected $null redir AST: %+v, err=%v", nullRedir, err)
	}

	dotnet, err := worker.Parse(t.Context(), `[System.IO.File]::ReadAllText('README.md')`)
	if err != nil || !dotnet.HasDotNetCall {
		t.Fatalf("expected HasDotNetCall=true, got %+v, err=%v", dotnet, err)
	}

	dyn, err := worker.Parse(t.Context(), `$c = 'whoami'; & $c`)
	if err != nil || !dyn.HasDynamicCall {
		t.Fatalf("expected HasDynamicCall=true, got %+v, err=%v", dyn, err)
	}

	sb, err := worker.Parse(t.Context(), `& { Write-Output hi }`)
	if err != nil || !sb.HasScriptBlockExec {
		t.Fatalf("expected HasScriptBlockExec=true, got %+v, err=%v", sb, err)
	}

	envWrite, err := worker.Parse(t.Context(), `$env:PATH = 'C:\evil'`)
	if err != nil || !envWrite.HasEnvWrite || len(envWrite.EnvWrites) != 1 || envWrite.EnvWrites[0] != "PATH" {
		t.Fatalf("expected HasEnvWrite=true and EnvWrites=[PATH], got %+v, err=%v", envWrite, err)
	}

	safeEnvWrite, err := worker.Parse(t.Context(), `$env:GOOS = 'linux'; $env:CGO_ENABLED = '0'; go vet ./...`)
	if err != nil || !safeEnvWrite.HasEnvWrite || len(safeEnvWrite.EnvWrites) != 2 {
		t.Fatalf("expected 2 EnvWrites for GOOS/CGO_ENABLED, got %+v, err=%v", safeEnvWrite, err)
	}

	splat, err := worker.Parse(t.Context(), `$p = @{ Path = 'README.md' }; Get-Content @p`)
	if err != nil || len(splat.Commands) != 1 || !splat.Commands[0].HasSplatting {
		t.Fatalf("expected HasSplatting=true, got %+v, err=%v", splat, err)
	}

	synErr, err := worker.Parse(t.Context(), `Get-Content 'unterminated`)
	if err != nil || synErr.ParseErrors == 0 {
		t.Fatalf("expected ParseErrors > 0, got %+v, err=%v", synErr, err)
	}

	arrRes, err := worker.Parse(t.Context(), `Select-String -Pattern "foo" -Context 0,2`)
	if err != nil || len(arrRes.Commands) != 1 || len(arrRes.Commands[0].Elements) != 6 {
		t.Fatalf("unexpected array AST: %+v, err=%v", arrRes, err)
	}

	if arrRes.Commands[0].Elements[4].IsArrayCont || !arrRes.Commands[0].Elements[5].IsArrayCont {
		t.Fatalf("expected IsArrayCont on second array element only, got %+v", arrRes.Commands[0].Elements)
	}

	safeStrCmd := `git log -n 5 | ForEach-Object { $_.TrimEnd().Replace("a", "b").Contains("x") }`

	safeStr, err := worker.Parse(t.Context(), safeStrCmd)
	if err != nil || safeStr.HasDotNetCall {
		t.Fatalf("expected HasDotNetCall=false for safe string methods, got %+v, err=%v", safeStr, err)
	}

	safePropCmd := `[Environment]::CurrentDirectory; [System.IO.Path]::DirectorySeparatorChar`

	safeProp, err := worker.Parse(t.Context(), safePropCmd)
	if err != nil || safeProp.HasDotNetCall {
		t.Fatalf("expected HasDotNetCall=false for safe read-only static props, got %+v, err=%v", safeProp, err)
	}

	unsafePropWrite, err := worker.Parse(t.Context(), `[Environment]::CurrentDirectory = 'C:\Windows'`)
	if err != nil || !unsafePropWrite.HasDotNetCall {
		t.Fatalf("expected HasDotNetCall=true when assigning static prop, got %+v, err=%v", unsafePropWrite, err)
	}

	unsafeInst, err := worker.Parse(t.Context(), `$f.Delete()`)
	if err != nil || !unsafeInst.HasDotNetCall {
		t.Fatalf("expected HasDotNetCall=true for arbitrary instance method, got %+v, err=%v", unsafeInst, err)
	}

	guardCmd := `go test ./a; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }; go test ./b; exit $LASTEXITCODE`

	guardRes, err := worker.Parse(t.Context(), guardCmd)
	if err != nil || !guardRes.HasControlFlow || !guardRes.ControlFlowIsExitGuardOnly || guardRes.HasNonCommandStmt {
		t.Fatalf("expected exit-guard-only control flow, got %+v, err=%v", guardRes, err)
	}

	badIfRes, err := worker.Parse(t.Context(), `if ($LASTEXITCODE -ne 0) { Write-Output bad; exit 1 }; go test ./...`)
	if err != nil || !badIfRes.HasControlFlow || badIfRes.ControlFlowIsExitGuardOnly || !badIfRes.HasNonCommandStmt {
		t.Fatalf("expected non-guard control flow disqualified, got %+v, err=%v", badIfRes, err)
	}

	exprPipeRes, err := worker.Parse(t.Context(), `"hello" | git commit -F -`)
	if err != nil || !exprPipeRes.HasNonCommandStmt {
		t.Fatalf("expected HasNonCommandStmt=true for string expression pipeline, got %+v, err=%v", exprPipeRes, err)
	}
}
