//go:build windows

package shellguard_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/pwsh"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
	"github.com/masterkeysrd/tasksmith/internal/core/shellguard"
)

func TestWindowsMSYSNormalizationInShellguard(t *testing.T) {
	g := shellguard.New(shellguard.Config{
		WorkspaceDir: `c:\users\alice\repo`,
		HomeDir:      `c:\users\alice`,
	})

	unsafeCommands := []string{
		`cat /c/Users/Alice/.ssh/id_rsa`,
		`cat /c/Users/Alice/.SSH/id_rsa`,
		`cat ~\.ssh\id_rsa`,
		`echo pwn > /c/users/alice/repo/.GIT/config`,
		`echo SECRET=1 > c:\users\alice\repo\.ENV`,
		`cd /c/Users/Alice/.ssh && cat id_rsa`,
	}

	for _, cmd := range unsafeCommands {
		ops, err := g.Analyze(cmd)
		if err != nil {
			t.Fatalf("Analyze(%q) err = %v", cmd, err)
		}

		hasUnsafe := false

		for _, op := range ops {
			if op.Safety == api.SafetyUnsafe {
				hasUnsafe = true
			}
		}

		if !hasUnsafe {
			t.Errorf("Analyze(%q) = %+v, expected SafetyUnsafe", cmd, ops)
		}
	}

	safeOps, err := g.Analyze(`cat /c/Users/Alice/Repo/README.md`)
	if err != nil {
		t.Fatalf("Analyze(safe MSYS read): %v", err)
	}

	if len(safeOps) == 0 || safeOps[0].Safety != api.SafetySafe {
		t.Errorf("Analyze(safe MSYS read) = %+v, want SafetySafe", safeOps)
	}

	if !shellguard.TouchesProtectedPath(
		`cat /c/users/alice/repo/.GIT/hooks/pre-commit`,
		`C:\Users\Alice\Repo`,
		`C:\Users\Alice`,
	) {
		t.Error("expected TouchesProtectedPath to flag MSYS .GIT path on Windows")
	}

	gotScripts := shellguard.ExtractScriptPaths(`cd /c/ws/scripts && ./run.sh`)
	wantScripts := []string{`C:\ws\scripts\run.sh`}

	if !reflect.DeepEqual(gotScripts, wantScripts) {
		t.Fatalf("ExtractScriptPaths = %#v, want %#v", gotScripts, wantScripts)
	}

	ops, err := g.Analyze(`scripts\run.bat`)
	if err != nil {
		t.Fatalf("Analyze(scripts\\run.bat) err = %v", err)
	}

	if len(ops) == 0 || ops[0].Action != api.ActionExec {
		t.Errorf("Analyze(scripts\\run.bat) = %+v, want ActionExec", ops)
	}

	for _, tok := range []string{".ENV", ".env.local", "WORKSPACE.MD", ".GIT", ".BARE", ".AGENTS", ".BASHRC"} {
		if !shellguard.TouchesProtectedPath("cat "+tok, `C:\Users\Alice\Repo`, `C:\Users\Alice`) {
			t.Errorf("TouchesProtectedPath(%q) = false, want true", tok)
		}
	}

	if got := shellguard.ExtractScriptPaths(`python.exe scripts\gen.py`); !reflect.DeepEqual(
		got,
		[]string{`scripts\gen.py`},
	) {
		t.Errorf("ExtractScriptPaths(python.exe) = %#v, want [scripts\\gen.py]", got)
	}

	if got := shellguard.ExtractScriptPaths(`/c/ws/scripts/run.sh`); !reflect.DeepEqual(
		got,
		[]string{`C:\ws\scripts\run.sh`},
	) {
		t.Errorf("ExtractScriptPaths(MSYS script) = %#v, want [C:\\ws\\scripts\\run.sh]", got)
	}
}

type windowsFakePwshParser struct {
	scripts map[string]*pwsh.Script
}

func (f windowsFakePwshParser) Parse(_ context.Context, script string) (*pwsh.Script, error) {
	if s, ok := f.scripts[script]; ok {
		return s, nil
	}

	return &pwsh.Script{ParseErrors: 1}, nil
}

func TestWindowsPowerShellPathsAndBackslashes(t *testing.T) {
	g := shellguard.New(shellguard.Config{
		WorkspaceDir: `c:\users\alice\repo`,
		HomeDir:      `c:\users\alice`,
		ShellFlavor:  shell.ShellFlavorPowerShell,
		PowerShellParser: windowsFakePwshParser{
			scripts: map[string]*pwsh.Script{
				`Get-Content C:\Users\Alice\.ssh\id_rsa`: {
					Commands: []pwsh.Command{{
						Name: "Get-Content",
						Elements: []pwsh.Element{
							{Text: "Get-Content", Value: "Get-Content", IsLiteral: true},
							{Text: `C:\Users\Alice\.ssh\id_rsa`, Value: `C:\Users\Alice\.ssh\id_rsa`, IsLiteral: true},
						},
					}},
				},
				`Set-Location scripts; .\build.ps1`: {
					Commands: []pwsh.Command{
						{
							Name:         "Set-Location",
							NextOperator: ";",
							Elements: []pwsh.Element{
								{Text: "Set-Location", Value: "Set-Location", IsLiteral: true},
								{Text: "scripts", Value: "scripts", IsLiteral: true},
							},
						},
						{
							Name: `.\build.ps1`,
							Elements: []pwsh.Element{
								{Text: `.\build.ps1`, Value: `.\build.ps1`, IsLiteral: true},
							},
						},
					},
				},
			},
		},
	})

	ops, err := g.Analyze(`Get-Content C:\Users\Alice\.ssh\id_rsa`)
	if err != nil || len(ops) != 1 || ops[0].Safety != api.SafetyUnsafe {
		t.Fatalf("Analyze(Get-Content ssh key) = %+v, err=%v", ops, err)
	}

	got := g.ExtractScriptPaths(`Set-Location scripts; .\build.ps1`)
	if !reflect.DeepEqual(got, []string{`scripts\build.ps1`}) {
		t.Fatalf("ExtractScriptPaths(build.ps1) = %#v, want [scripts\\build.ps1]", got)
	}
}
