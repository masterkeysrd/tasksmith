package format

import (
	"path/filepath"
	"testing"
)

func TestShortenHomePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	for name, tt := range map[string]struct {
		input string
		want  string
	}{
		"home": {input: home, want: "~"},
		"child": {
			input: filepath.Join(home, "Projects", "tasksmith"),
			want:  filepath.Join("~", "Projects", "tasksmith"),
		},
		"other":    {input: "/other/path", want: "/other/path"},
		"longer":   {input: home + "2", want: home + "2"},
		"embedded": {input: "prefix " + home, want: "prefix " + home},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ShortenHomePath(tt.input); got != tt.want {
				t.Fatalf("ShortenHomePath(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestShortenHomeInText(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	input := "git -C " + home + "/Projects/tasksmith && echo " + home

	want := "git -C ~/Projects/tasksmith && echo ~"
	if got := ShortenHomeInText(input); got != want {
		t.Fatalf("ShortenHomeInText() = %q, want %q", got, want)
	}

	if got := ShortenHomeInText(home + "2"); got != home+"2" {
		t.Fatalf("ShortenHomeInText() changed a longer path, got %q", got)
	}
}
