package driver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/version"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

type Environment struct{ binary string }

func NewEnvironment() (*Environment, error) {
	root, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	for {
		_, err := os.Stat(filepath.Join(root, "go.mod"))
		if err == nil {
			break
		}

		if !errors.Is(err, os.ErrNotExist) || root == filepath.Dir(root) {
			return nil, fmt.Errorf("locate go.mod: %w", err)
		}
		root = filepath.Dir(root)
	}

	dir, err := os.MkdirTemp("", "tasksmith-e2e-*")
	if err != nil {
		return nil, err
	}
	binaryName := "tasksmith"

	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}

	env := &Environment{binary: filepath.Join(dir, binaryName)}
	args := []string{
		"build",
		"-o",
		env.binary,
		"-ldflags",
		"-X github.com/masterkeysrd/tasksmith/internal/version.Version=" + version.Get(),
	}

	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "-race" && setting.Value == "true" {
				args = append(args, "-race")
			}
		}
	}
	cmd := exec.Command("go", append(args, "./cmd/tasksmith")...)

	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = env.Close()
		return nil, fmt.Errorf("build tasksmith: %w: %s", err, out)
	}

	// Warm up the freshly built binary before tests start so OS first-launch
	// scanning (such as Windows Defender on CI) does not eat into per-command
	// test timeouts.
	if runtime.GOOS == "windows" {
		warmCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		warmCmd := exec.CommandContext(warmCtx, env.binary, "version")
		if out, err := warmCmd.CombinedOutput(); err != nil {
			_ = env.Close()
			return nil, fmt.Errorf("warm up tasksmith binary: %w: %s", err, out)
		}
	}

	return env, nil
}

func (e *Environment) Close() error { return os.RemoveAll(filepath.Dir(e.binary)) }

type TestEnv struct {
	socket string
	dirs   map[string]string
	ws     *testutil.Workspace
	ai     *FakeOpenAI
}

func (e *TestEnv) SocketPath() string             { return e.socket }
func (e *TestEnv) Workspace() *testutil.Workspace { return e.ws }
func (e *TestEnv) OpenAI() *FakeOpenAI            { return e.ai }

// ApplyToProcess isolates client calls that spawn the current executable and inherit its environment.
func (e *TestEnv) ApplyToProcess(t testing.TB) {
	t.Helper()

	for key, value := range e.dirs {
		t.Setenv(key, value)
	}
}

type Driver struct {
	env     *TestEnv
	daemon  *Daemon
	history diagnostics
}

type Option func(testing.TB, *TestEnv)

func New(t testing.TB, shared *Environment, opts ...Option) *Driver {
	t.Helper()
	env := &TestEnv{
		socket: testutil.ShortSocketPath(t, "d.sock"),
		ws:     testutil.NewWorkspace(t).WithManifest("# Test workspace\n"),
		dirs:   make(map[string]string),
	}

	root := t.TempDir()
	for _, key := range []string{
		"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
	} {
		dir := filepath.Join(root, key)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		env.dirs[key] = dir
	}

	env.dirs["USERPROFILE"] = env.dirs["HOME"]

	for _, opt := range opts {
		opt(t, env)
	}
	d := &Driver{env: env}
	d.daemon = &Daemon{driver: d, binary: shared.binary}
	t.Cleanup(func() {
		if t.Failed() {
			d.dump(t)
		}

		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		c, err := d.daemon.Client(t)
		if err != nil {
			return
		}

		h, err := c.Health(stopCtx)
		if err != nil {
			return
		}

		_ = client.StopDaemon(stopCtx, c)

		deadline := time.Now().Add(2 * time.Second)
		for h.PID > 0 && sys.IsPIDAlive(h.PID) && time.Now().Before(deadline) {
			time.Sleep(25 * time.Millisecond)
		}
	})

	return d
}

func (d *Driver) Env() *TestEnv   { return d.env }
func (d *Driver) Daemon() *Daemon { return d.daemon }
