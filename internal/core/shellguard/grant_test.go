package shellguard_test

import (
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/shellguard"
)

func TestPrimaryGrantCommand(t *testing.T) {
	cases := []struct {
		name   string
		script string
		want   shellguard.GrantCommand
		ok     bool
	}{
		{
			name:   "simple subcommand",
			script: "go test ./...",
			want:   shellguard.GrantCommand{Executable: "go", Subcommand: "test", AllowBare: true},
			ok:     true,
		},
		{
			name:   "cd chain and pipeline",
			script: "cd pkg && git log --oneline | head -5",
			want:   shellguard.GrantCommand{Executable: "git", Subcommand: "log", AllowBare: true},
			ok:     true,
		},
		{
			name:   "flag first leaves no subcommand",
			script: "git -C repo status",
			want:   shellguard.GrantCommand{Executable: "git", AllowBare: true},
			ok:     true,
		},
		{
			name:   "path executable",
			script: "./scripts/check.sh --fast",
			want:   shellguard.GrantCommand{Executable: "./scripts/check.sh", AllowBare: true},
			ok:     true,
		},
		{
			name:   "dynamic first argument is not a subcommand",
			script: "git $ACTION origin",
			want:   shellguard.GrantCommand{Executable: "git", AllowBare: true},
			ok:     true,
		},
		{
			name:   "interpreter subcommand only",
			script: "node build",
			want:   shellguard.GrantCommand{Executable: "node", Subcommand: "build"},
			ok:     true,
		},
		{name: "interpreter without subcommand", script: "node app.js"},
		{name: "wrapper", script: "env FOO=1 go test ./..."},
		{name: "syntax error", script: "echo 'unterminated"},
		{name: "plumbing only", script: "set -eu\ncd /tmp"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := shellguard.PrimaryGrantCommand(tc.script)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("PrimaryGrantCommand(%q) = %+v, %t; want %+v, %t", tc.script, got, ok, tc.want, tc.ok)
			}
		})
	}
}
