package computer

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
)

const hostLockFileName = "computer-mcp.lock"

func defaultHostLockPath() string {
	if path, err := xdg.SubRuntimeDir(hostLockFileName); err == nil {
		return path
	}

	return filepath.Join(os.TempDir(), "tasksmith-"+hostLockFileName)
}

func acquireHostLock(lockPath string) (*os.File, error) {
	f, err := sys.AcquireLock(lockPath)
	if err != nil {
		hint := sys.LockRecoveryHint(lockPath)
		if hint != "" {
			return nil, fmt.Errorf("computer MCP host lock unavailable: %w (%s)", err, hint)
		}

		return nil, fmt.Errorf("computer MCP host lock unavailable: %w", err)
	}

	return f, nil
}

func releaseHostLock(f *os.File) error {
	if f == nil {
		return nil
	}

	return sys.ReleaseLock(f)
}
