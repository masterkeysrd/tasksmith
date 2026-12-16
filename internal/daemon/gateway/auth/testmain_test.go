package auth_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
)

func TestMain(m *testing.M) {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "vendorcli" {
		os.Exit(0)
	}

	os.Exit(testutils.RunWithXDG(m, "tasksmith"))
}
