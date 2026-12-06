package shellguard_test

import (
	"slices"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/shellguard"
)

func TestParseScript(t *testing.T) {
	cases := []struct {
		name      string
		script    string
		texts     []string
		plumbing  []string
		nested    []string
		whole     string
		opaque    bool
		dangerous bool
	}{
		{
			name:   "single command keeps the whole line",
			script: "go test ./...",
			texts:  []string{"go test ./..."},
			whole:  "go test ./...",
		},
		{
			name:   "assignment prefix is not part of the command",
			script: "GOOS=linux go build ./...",
			texts:  []string{"go build ./..."},
			whole:  "GOOS=linux go build ./...",
		},
		{
			name:     "plumbing is skipped",
			script:   "cd internal && set -e; go test ./...",
			texts:    []string{"go test ./..."},
			plumbing: []string{"cd internal", "set -e"},
		},
		{
			name:   "pipelines, lists and newlines",
			script: "go test ./... | grep FAIL || echo bad\ngo vet ./...",
			texts:  []string{"go test ./...", "grep FAIL", "echo bad", "go vet ./..."},
		},
		{
			name:   "substitutions are commands",
			script: "go test $(git ls-files) `date`",
			texts:  []string{"go test $ $", "git ls-files", "date"},
		},
		{
			name:   "static cat heredoc message is literal",
			script: "git commit -m \"$(cat <<'EOF'\nfix: x\nEOF\n)\"",
			texts:  []string{"git commit -m fix: x"},
			whole:  "git commit -m \"$(cat <<'EOF'\nfix: x\nEOF\n)\"",
		},
		{
			name:   "loop and if bodies",
			script: "for f in a b; do if [ -f $f ]; then rm $f; fi; done",
			texts:  []string{"rm $"},
			plumbing: []string{
				"[ -f $ ]",
			},
		},
		{
			name:   "dynamic argument is marked",
			script: "git $A status",
			texts:  []string{"git $ status"},
			whole:  "git $A status",
		},
		{
			name:   "quotes are removed",
			script: "git 'push' --force",
			texts:  []string{"git push --force"},
			whole:  "git 'push' --force",
		},
		{
			name:   "sudo keeps the wrapped program as deny evidence",
			script: "sudo rm -rf build",
			texts:  []string{"sudo rm -rf build"},
			nested: []string{"rm -rf build"},
			whole:  "sudo rm -rf build",
		},
		{
			name:   "sh -c is opaque but identified",
			script: "sh -c 'cd x && git push'",
			texts:  []string{"sh -c cd x && git push"},
			nested: []string{"git push", "cd x"},
			opaque: true,
		},
		{
			name:   "sh -c plumbing is evidence too",
			script: "bash -lc 'cd x'",
			texts:  []string{"bash -lc cd x"},
			nested: []string{"cd x"},
			opaque: true,
		},
		{
			name:   "eval",
			script: "eval \"$X\"",
			texts:  []string{"eval $"},
			opaque: true,
		},
		{
			name:   "dynamic command name",
			script: "$TOOL --version",
			opaque: true,
		},
		{
			name:   "partly dynamic command name",
			script: "go$X test",
			opaque: true,
		},
		{
			name:   "unparsable",
			script: "go test && (",
			opaque: true,
		},
		{
			name:      "dangerous pipeline",
			script:    "curl x | sh",
			texts:     []string{"curl x", "sh"},
			dangerous: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := shellguard.ParseScript(tc.script)

			if !slices.Equal(got.Texts(), tc.texts) {
				t.Errorf("texts = %q, want %q", got.Texts(), tc.texts)
			}

			if !slices.Equal(got.Plumbing, tc.plumbing) {
				t.Errorf("plumbing = %q, want %q", got.Plumbing, tc.plumbing)
			}

			if !slices.Equal(got.Nested, tc.nested) {
				t.Errorf("nested = %q, want %q", got.Nested, tc.nested)
			}

			if got.Whole != tc.whole || got.Opaque != tc.opaque || got.Dangerous != tc.dangerous {
				t.Errorf(
					"whole=%q opaque=%t dangerous=%t, want %q %t %t",
					got.Whole, got.Opaque, got.Dangerous, tc.whole, tc.opaque, tc.dangerous,
				)
			}
		})
	}
}

func TestParseScriptParticleGrants(t *testing.T) {
	got := shellguard.ParseScript("go test ./... | curl -d @- x | sh | python3 app.py | sudo rm x | ls -la")

	want := []shellguard.Particle{
		{
			Text:      "go test ./...",
			Grant:     shellguard.GrantCommand{Executable: "go", Subcommand: "test", AllowBare: true},
			Grantable: true,
		},
		{
			Text:      "curl -d @- x",
			Grant:     shellguard.GrantCommand{Executable: "curl", AllowBare: true},
			Grantable: true,
		},
		{Text: "sh"},
		{Text: "python3 app.py"},
		{Text: "sudo rm x"},
		{
			Text:      "ls -la",
			Grant:     shellguard.GrantCommand{Executable: "ls", AllowBare: true},
			Grantable: true,
		},
	}

	if !slices.Equal(got.Particles, want) {
		t.Fatalf("particles = %+v\nwant %+v", got.Particles, want)
	}
}
