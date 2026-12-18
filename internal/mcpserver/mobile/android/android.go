package android

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
)

type cmdRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
	Start(name string, args ...string) error
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	data, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(name), err)
	}

	return data, nil
}

func (execRunner) Start(name string, args ...string) error {
	cmd := exec.Command(name, args...)

	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()

	return nil
}

type android struct {
	runner        cmdRunner
	adb, emulator string
	screens       map[string]driver.ScreenSize
}

func sdkBinary(explicit, dir, name string) string {
	if explicit != "" {
		return explicit
	}

	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	roots := []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT")}

	home, err := os.UserHomeDir()
	if err == nil {
		switch runtime.GOOS {
		case "darwin":
			roots = append(roots, filepath.Join(home, "Library", "Android", "sdk"))
		case "windows":
			local := cmp.Or(os.Getenv("LOCALAPPDATA"), filepath.Join(home, "AppData", "Local"))
			roots = append(roots, filepath.Join(local, "Android", "Sdk"))
		default:
			roots = append(roots, filepath.Join(home, "Android", "Sdk"))
		}
	}

	for _, root := range roots {
		if root == "" {
			continue
		}

		if path, err := exec.LookPath(filepath.Join(root, dir, name)); err == nil {
			return path
		}
	}

	return ""
}

func New(adbPath, emulatorPath string) driver.Driver {
	return &android{
		runner:   execRunner{},
		adb:      sdkBinary(adbPath, "platform-tools", "adb"),
		emulator: sdkBinary(emulatorPath, "emulator", "emulator"),
		screens:  make(map[string]driver.ScreenSize),
	}
}

func (*android) Platform() string { return "android" }

var serialPattern = regexp.MustCompile(`^emulator-[0-9]+$`)
var packagePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)*$`)

func (a *android) run(ctx context.Context, id string, args ...string) ([]byte, error) {
	if !serialPattern.MatchString(id) {
		return nil, errors.New("expected Android emulator serial")
	}

	return a.runner.Run(ctx, a.adb, append([]string{"-s", id}, args...)...)
}

func (a *android) command(ctx context.Context, id string, args ...string) error {
	data, err := a.run(ctx, id, args...)
	if err != nil {
		return err
	}

	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.HasPrefix(line, "Error") ||
			strings.HasPrefix(line, "Failure") ||
			strings.HasPrefix(line, "KO:") {
			return fmt.Errorf("adb %s failed", args[0])
		}
	}

	return nil
}

func (a *android) running(ctx context.Context) ([]driver.Simulator, error) {
	data, err := a.runner.Run(ctx, a.adb, "devices", "-l")
	if err != nil {
		return nil, err
	}
	var sims []driver.Simulator

	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 ||
			!serialPattern.MatchString(fields[0]) ||
			fields[1] != "device" {
			continue
		}
		id := fields[0]

		out, err := a.run(ctx, id, "emu", "avd", "name")
		if err != nil {
			return nil, err
		}
		name, _, _ := strings.Cut(string(out), "\n")

		name = strings.TrimSpace(name)
		if name == "" || strings.HasPrefix(name, "KO:") {
			continue
		}
		sims = append(sims, driver.Simulator{
			ID:       id,
			Name:     name,
			Platform: a.Platform(),
			OS:       "Android",
			State:    "booted",
		})
	}

	return sims, nil
}

func (a *android) ListSimulators(ctx context.Context) ([]driver.Simulator, error) {
	if a.adb == "" {
		return nil, nil
	}

	sims, err := a.running(ctx)
	if err != nil || a.emulator == "" {
		return sims, err
	}

	data, err := a.runner.Run(ctx, a.emulator, "-list-avds")
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	for _, sim := range sims {
		seen[sim.Name] = true
	}

	for line := range strings.SplitSeq(string(data), "\n") {
		name := strings.TrimSpace(line)
		if name == "" ||
			seen[name] ||
			strings.HasPrefix(name, "-") {
			continue
		}
		seen[name] = true
		sims = append(sims, driver.Simulator{
			ID:       "avd:" + name,
			Name:     name,
			Platform: a.Platform(),
			OS:       "Android",
			State:    "shutdown",
		})
	}

	return sims, nil
}

func (a *android) Boot(ctx context.Context, id string, headless bool) (driver.Simulator, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	sims, err := a.ListSimulators(ctx)
	if err != nil {
		return driver.Simulator{}, err
	}
	var name string

	for _, sim := range sims {
		if !driver.Matches(sim, id) {
			continue
		}

		if sim.State == "booted" {
			sim.Reused = true

			return sim, nil
		}
		name = sim.Name

		break
	}

	if name == "" || id == "" {
		return driver.Simulator{}, errors.New("unknown Android AVD")
	}

	args := []string{"-avd", name}
	if headless {
		args = append(args, "-no-window")
	}

	if err := ctx.Err(); err != nil {
		return driver.Simulator{}, err
	}

	if err := a.runner.Start(a.emulator, args...); err != nil {
		return driver.Simulator{}, err
	}

	var pending string

	for {
		devices, err := a.running(ctx)
		if err == nil {
			for _, sim := range devices {
				if sim.Name != name {
					continue
				}

				pending = sim.ID

				data, err := a.run(ctx, sim.ID, "shell", "getprop", "sys.boot_completed")
				if err == nil && strings.TrimSpace(string(data)) == "1" {
					return sim, nil
				}
			}
		}

		if err := driver.Pause(ctx, time.Second); err != nil {
			if pending != "" {
				cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
				err = errors.Join(err, driver.ShutdownOwned(cleanup, a, driver.Simulator{ID: pending, Name: name}))
				stop()
			}

			return driver.Simulator{}, fmt.Errorf("boot %s: %w", name, err)
		}
	}
}

func (a *android) Shutdown(ctx context.Context, id string) error {
	delete(a.screens, id)

	return a.command(ctx, id, "emu", "kill")
}

func (a *android) ListApps(ctx context.Context, id string) ([]driver.AppInfo, error) {
	data, err := a.run(ctx, id, "shell", "pm", "list", "packages", "-3")
	if err != nil {
		return nil, err
	}
	apps := []driver.AppInfo{}

	for line := range strings.SplitSeq(string(data), "\n") {
		if pkg, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"); ok {
			apps = append(apps, driver.AppInfo{ID: pkg, Name: pkg})
		}
	}

	return apps, nil
}

var resumed = regexp.MustCompile(`(?:mResumedActivity|topResumedActivity)[^\n]*?\s([a-zA-Z0-9_.]+)/`)

func (a *android) ForegroundApp(ctx context.Context, id string) (string, error) {
	data, err := a.run(ctx, id, "shell", "dumpsys", "activity", "activities")
	if err != nil {
		return "", err
	}

	if match := resumed.FindSubmatch(data); match != nil {
		return string(match[1]), nil
	}

	return "", nil
}

func (a *android) LaunchApp(ctx context.Context, id, app string, opts driver.LaunchOptions) error {
	if !packagePattern.MatchString(app) {
		return errors.New("invalid Android package")
	}

	if len(opts.Args) > 0 || len(opts.Env) > 0 {
		return errors.New("launch args and env are unsupported on Android")
	}

	if opts.Relaunch {
		if err := a.TerminateApp(ctx, id, app); err != nil {
			return err
		}
	}

	return a.command(ctx, id, "shell", "monkey", "-p", app, "-c", "android.intent.category.LAUNCHER", "1")
}

func (a *android) TerminateApp(ctx context.Context, id, app string) error {
	if !packagePattern.MatchString(app) {
		return errors.New("invalid Android package")
	}

	return a.command(ctx, id, "shell", "am", "force-stop", app)
}

func (a *android) ClearAppData(ctx context.Context, id, app string) error {
	if !packagePattern.MatchString(app) {
		return errors.New("invalid Android package")
	}

	return a.command(ctx, id, "shell", "pm", "clear", app)
}

func (a *android) InstallApp(ctx context.Context, id, path string) error {
	if strings.HasPrefix(path, "-") || !strings.EqualFold(filepath.Ext(path), ".apk") {
		return errors.New("expected APK path")
	}

	return a.command(ctx, id, "install", "-r", path)
}

func (a *android) UninstallApp(ctx context.Context, id, app string) error {
	if !packagePattern.MatchString(app) {
		return errors.New("invalid Android package")
	}

	return a.command(ctx, id, "uninstall", app)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (a *android) OpenURL(ctx context.Context, id, raw string) error {
	return a.command(ctx, id, "shell", "am", "start", "-a", "android.intent.action.VIEW", "-d", shellQuote(raw))
}

var logLevel = regexp.MustCompile(`(?:^|\s)([VDIWEF])(?:/|\s)`)

func (a *android) ReadDiagnostics(
	ctx context.Context,
	id, source, app string,
	limit int,
) ([]driver.DiagnosticEntry, error) {
	args := []string{"logcat", "-d", "-t", strconv.Itoa(limit)}
	if source == "crashes" {
		args = append(args, "-b", "crash")
	}

	if app != "" {
		if !packagePattern.MatchString(app) {
			return nil, errors.New("invalid Android package")
		}

		if source == "logs" {
			pid, err := a.run(ctx, id, "shell", "pidof", "-s", app)
			if err != nil {
				return nil, err
			}

			number, err := strconv.Atoi(strings.TrimSpace(string(pid)))
			if err != nil {
				return nil, err
			}
			args = append(args, "--pid="+strconv.Itoa(number))
		}
	}

	data, err := a.run(ctx, id, args...)
	if err != nil {
		return nil, err
	}
	levels := map[string]string{
		"V": "verbose",
		"D": "debug",
		"I": "info",
		"W": "warn",
		"E": "error",
		"F": "fatal",
	}
	var entries []driver.DiagnosticEntry

	for line := range strings.SplitSeq(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "---------") {
			continue
		}

		if source == "crashes" && !strings.Contains(line, app) {
			continue
		}

		level := "info"
		if match := logLevel.FindStringSubmatch(line); match != nil {
			level = levels[match[1]]
		}
		entries = append(entries, driver.DiagnosticEntry{Level: level, Text: line})
	}

	return entries[max(0, len(entries)-limit):], nil
}
