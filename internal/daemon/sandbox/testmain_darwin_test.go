package sandbox

import (
	"os"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
)

func TestMain(m *testing.M) {
	maybeRunSbxTestHelper()
	os.Exit(testutils.RunWithXDG(m, "tasksmith"))
}
