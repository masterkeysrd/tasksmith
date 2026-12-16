//go:build windows

package fsutils

import "testing"

func TestNormalizeWindowsMSYSPath(t *testing.T) {
	msysCases := []struct {
		in   string
		want string
	}{
		{"/c", `C:\`},
		{"/c/", `C:\`},
		{"/c/Users/Alice/repo", `C:\Users\Alice\repo`},
		{"/d/work/main.go", `D:\work\main.go`},
		{"/etc/hosts", "/etc/hosts"},
		{"/tmp/file.txt", "/tmp/file.txt"},
		{"/usr/bin/env", "/usr/bin/env"},
		{"/dev/null", "/dev/null"},
		{"/1/foo", "/1/foo"},
		{`C:\Users\Alice`, `C:\Users\Alice`},
	}

	for _, tc := range msysCases {
		if got := NormalizeWindowsMSYSPath(tc.in); got != tc.want {
			t.Errorf("NormalizeWindowsMSYSPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizePathWindows(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"/dev/null", "/dev/null"},
		{"/c", `C:\`},
		{"/c/Users/Alice/repo/", `C:\Users\Alice\repo`},
		{`d:/build/../out`, `D:\out`},
		{`c:`, `C:\`},
		{`//server/share/dir/`, `\\server\share\dir`},
	}

	for _, tc := range tests {
		if got := NormalizePath(tc.in); got != tc.want {
			t.Errorf("NormalizePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestExpandAndCleanPathWindows(t *testing.T) {
	winHome := `c:\users\alice`
	winBase := `C:\Users\Alice\repo`

	tests := []struct {
		target string
		base   string
		home   string
		want   string
	}{
		{"/dev/null", winBase, winHome, "/dev/null"},
		{"~", winBase, winHome, `C:\users\alice`},
		{`~\docs`, winBase, winHome, `C:\users\alice\docs`},
		{"~/docs", winBase, winHome, `C:\users\alice\docs`},
		{"/d/work/main.go", winBase, winHome, `D:\work\main.go`},
		{"sub/file.txt", winBase, winHome, `C:\Users\Alice\repo\sub\file.txt`},
		{"", winBase, winHome, winBase},
	}

	for _, tc := range tests {
		got := ExpandAndCleanPath(tc.target, tc.base, tc.home)
		if got != tc.want {
			t.Errorf(
				"ExpandAndCleanPath(%q, %q, %q) = %q, want %q",
				tc.target,
				tc.base,
				tc.home,
				got,
				tc.want,
			)
		}
	}
}

func TestIsInsideDirWindows(t *testing.T) {
	tests := []struct {
		target string
		dir    string
		want   bool
	}{
		{`c:\users\alice\repo`, `C:\Users\Alice`, true},
		{`/c/Users/Alice/repo`, `C:\Users\Alice`, true},
		{`C:\Users\Alice`, `C:\Users\Alice`, true},
		{`C:\Users\Alice2`, `C:\Users\Alice`, false},
		{`D:\Users\Alice`, `C:\`, false},
		{`C:\Windows\System32`, `C:\`, true},
		{"", `C:\Users\Alice`, false},
	}

	for _, tc := range tests {
		if got := IsInsideDir(tc.target, tc.dir); got != tc.want {
			t.Errorf("IsInsideDir(%q, %q) = %t, want %t", tc.target, tc.dir, got, tc.want)
		}
	}
}

func TestRelPathAndEqualityWindows(t *testing.T) {
	rel, ok := RelPath(`C:\Users\Alice`, `/c/users/alice/repo/main.go`)
	if !ok || rel != `repo\main.go` {
		t.Errorf("RelPath windows = (%q, %t), want (repo\\main.go, true)", rel, ok)
	}

	if rel, ok := RelPath(`C:\Users\Alice`, `D:\Other`); ok || rel != "" {
		t.Errorf("RelPath cross-drive = (%q, %t), want (\"\", false)", rel, ok)
	}

	if !PathsEqual(`C:\Repo\WORKSPACE.MD`, `/c/repo/workspace.md`) {
		t.Error("expected PathsEqual to compare case-insensitively on Windows")
	}

	if !NameEqual("WORKSPACE.MD", "workspace.md") {
		t.Error("expected NameEqual to compare case-insensitively on Windows")
	}
}
