package sandbox_test

import (
	"os"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
)

func TestMain(m *testing.M) {
	maybeRunE2ESbxHelper()
	os.Exit(testutils.RunWithXDG(m, "tasksmith"))
}
