package daemon_test

import (
	"os"
	"testing"

	"github.com/masterkeysrd/tasksmith/test/integration/driver"
)

var testEnv *driver.Environment

func TestMain(m *testing.M) { testEnv = driver.NewEnvironment(); os.Exit(m.Run()) }
