package xdg

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/core/sys"
)

// WorkspacesHome returns the root directory for all workspaces (<DataHome>/workspaces).
func WorkspacesHome() (string, error) {
	return SubDataDir("workspaces")
}

// WorkspaceDir returns a deterministic directory path for a given workspace key.
// The directory is located inside WorkspacesHome() and named after the 16-hex-character
// prefix (first 8 bytes) of the SHA-256 digest of key.
func WorkspaceDir(key string) (string, error) {
	hash := sha256.Sum256([]byte(key))

	workspacesDir, err := WorkspacesHome()
	if err != nil {
		return "", fmt.Errorf("failed to get workspaces home: %w", err)
	}

	return filepath.Join(workspacesDir, fmt.Sprintf("%x", hash[:8])), nil
}

// LogsDir returns the directory path for application logs (<StateHome>/logs),
// following Neovim's stdpath("log") convention under XDG_STATE_HOME.
func LogsDir() (string, error) {
	return SubStateDir("logs")
}

// LogFilePath returns the full path for a given log filename within LogsDir().
func LogFilePath(filename string) (string, error) {
	dir, err := LogsDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(dir, filename), nil
}

// SocketPath returns the full path for an ephemeral socket or lockfile (such as
// "brain.sock" or "brain.lock") inside the application's runtime directory.
func SocketPath(name string) (string, error) {
	return SubRuntimeDir(name)
}

// DefaultSocketPath returns the default XDG runtime Unix domain socket path
// ("brain.sock") the daemon serves.
func DefaultSocketPath() (string, error) {
	return SocketPath("brain.sock")
}

// DefaultLockPath returns the default XDG runtime lockfile path ("brain.lock")
// paired with [DefaultSocketPath].
func DefaultLockPath() (string, error) {
	return SocketPath("brain.lock")
}

// LockPathForSocket returns the lockfile path paired with a socket path: the
// same directory and base name with a ".lock" extension. Explicit Windows Named
// Pipe endpoints (`\\.\pipe\<name>`) are placed in [SubRuntimeDir] with a
// sanitized filename (falling back to [os.TempDir] when [SubRuntimeDir] fails).
// A non-pipe socket that does not end in ".sock" gets ".lock" appended.
func LockPathForSocket(socketPath string) string {
	trimmed := strings.TrimSpace(socketPath)
	if sys.IsWindowsPipePath(trimmed) {
		return lockPathForWindowsPipe(trimmed)
	}

	base := filepath.Clean(trimmed)
	if before, ok := strings.CutSuffix(base, ".sock"); ok {
		return before + ".lock"
	}

	return base + ".lock"
}

func lockPathForWindowsPipe(pipePath string) string {
	const prefixLen = len(`\\.\pipe\`)

	rawName := strings.TrimSpace(pipePath[prefixLen:])
	sum := sha256.Sum256([]byte(strings.ToLower(pipePath)))
	hash := fmt.Sprintf("%x", sum[:8])
	name := sanitizePipeLockName(rawName, hash)

	if lockPath, err := SubRuntimeDir(name + ".lock"); err == nil {
		return lockPath
	}

	return filepath.Join(os.TempDir(), "tasksmith-"+hash+".lock")
}

func sanitizePipeLockName(rawName, hash string) string {
	if rawName == "" || strings.Contains(rawName, "..") {
		return "pipe-" + hash
	}

	sanitized := strings.Map(func(r rune) rune {
		isAlpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := r >= '0' && r <= '9'

		if isAlpha || isDigit || r == '-' || r == '_' || r == '.' {
			return r
		}

		return '-'
	}, rawName)

	sanitized = strings.Trim(sanitized, ".-")
	if sanitized == "" || len(sanitized) > 120 {
		return "pipe-" + hash
	}

	return sanitized
}

// HistoryDir returns the directory path for persistent history files
// (<StateHome>/history), mirroring LogsDir() under XDG_STATE_HOME.
func HistoryDir() (string, error) {
	return SubStateDir("history")
}

// HistoryFilePath returns the full path for a given history filename within HistoryDir().
func HistoryFilePath(filename string) (string, error) {
	dir, err := HistoryDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(dir, filename), nil
}
