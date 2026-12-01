package exec_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/masterkeysrd/tasksmith/test/e2e/driver"
)

var testEnv *driver.Environment

func TestMain(m *testing.M) {
	env, err := driver.NewEnvironment()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	testEnv = env
	code := m.Run()

	if err := env.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}
