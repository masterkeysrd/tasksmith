package ios

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
)

type cmdRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
	RunWithEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error)
	RunWithStdin(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error)
}

type execRunner struct{}

func (r execRunner) Run(ctx context.Context, name string, args ...string) (result []byte, err error) {
	if len(args) != 6 ||
		args[3] != "screenshot" ||
		args[5] != "-" {
		return r.RunWithEnv(ctx, nil, name, args...)
	}

	dir, err := os.MkdirTemp("", "tasksmith-screenshot-*")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir

	data, err := output(cmd)
	if err != nil || len(data) != 0 {
		return data, err
	}

	return os.ReadFile(filepath.Join(dir, "-"))
}

func (execRunner) RunWithEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(cmd.Environ(), env...)

	return output(cmd)
}

func (execRunner) RunWithStdin(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = bytes.NewReader(stdin)

	return output(cmd)
}

func output(cmd *exec.Cmd) ([]byte, error) {
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(cmd.Path), err)
	}

	return data, nil
}

type simctl struct {
	runner cmdRunner
	scale  func(context.Context, string) float64
	stat   func(string) (os.FileInfo, error)
}

func (*simctl) Platform() string { return "ios" }

func (d *simctl) run(ctx context.Context, args ...string) ([]byte, error) {
	data, err := d.runner.Run(ctx, "xcrun", append([]string{"simctl"}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("simctl %s: %w", args[0], err)
	}

	return data, nil
}

func (d *simctl) command(ctx context.Context, args ...string) error {
	_, err := d.run(ctx, args...)
	return err
}

func (d *simctl) ListSimulators(ctx context.Context) ([]driver.Simulator, error) {
	data, err := d.run(ctx, "list", "devices", "available", "-j")
	if err != nil {
		var exit *exec.ExitError
		if errors.Is(err, exec.ErrNotFound) ||
			(errors.As(err, &exit) && bytes.Contains(exit.Stderr, []byte(`unable to find utility "simctl"`))) {
			return nil, nil
		}

		return nil, err
	}

	var list struct {
		Devices map[string][]struct {
			UDID, Name, State string
			IsAvailable       *bool
			AvailabilityError string
		}
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("decode simulator list: %w", err)
	}
	var sims []driver.Simulator

	for _, runtime := range slices.Sorted(maps.Keys(list.Devices)) {
		version, ok := strings.CutPrefix(runtime, "com.apple.CoreSimulator.SimRuntime.iOS-")
		if !ok || version == "" {
			continue
		}

		for _, device := range list.Devices[runtime] {
			state := strings.ToLower(device.State)
			if device.UDID == "" ||
				device.AvailabilityError != "" ||
				(device.IsAvailable != nil &&
					!*device.IsAvailable) ||
				(state != "booted" && state != "shutdown") {
				continue
			}
			sims = append(sims, driver.Simulator{
				ID:       device.UDID,
				Name:     device.Name,
				Platform: d.Platform(),
				OS:       "iOS " + strings.ReplaceAll(version, "-", "."),
				State:    state,
			})
		}
	}

	return sims, nil
}

func (d *simctl) Boot(ctx context.Context, id string, headless bool) (driver.Simulator, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	sims, err := d.ListSimulators(ctx)
	if err != nil {
		return driver.Simulator{}, err
	}

	for _, sim := range sims {
		if sim.ID != id {
			continue
		}

		if sim.State == "booted" {
			if !headless {
				d.openGUI(ctx, id)
			}
			sim.Reused = true

			return sim, nil
		}

		if err := d.command(ctx, "boot", id); err != nil {
			return driver.Simulator{}, err
		}

		if err := d.command(ctx, "bootstatus", id, "-b"); err != nil {
			cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()

			return driver.Simulator{}, errors.Join(err, d.Shutdown(cleanup, id))
		}

		if !headless {
			d.openGUI(ctx, id)
		}
		sim.State = "booted"

		return sim, nil
	}

	return driver.Simulator{}, errors.New("unknown iOS Simulator")
}

func (d *simctl) openGUI(ctx context.Context, id string) {
	if app, isSim := d.guiApp(ctx); app != "" {
		if isSim {
			_, _ = d.runner.Run(ctx, "open", "-a", app, "--args", "-CurrentDeviceUDID", id)

			return
		}

		_, _ = d.runner.Run(ctx, "open", "-a", app)

		return
	}

	if _, err := d.runner.Run(ctx, "open", "-a", "Simulator", "--args", "-CurrentDeviceUDID", id); err != nil {
		_, _ = d.runner.Run(ctx, "open", "-a", "DeviceHub")
	}
}

func (d *simctl) guiApp(ctx context.Context) (string, bool) {
	if d.stat == nil {
		return "", false
	}

	dev := os.Getenv("DEVELOPER_DIR")
	if dev == "" {
		data, err := d.runner.Run(ctx, "xcode-select", "-p")
		if err != nil {
			return "", false
		}
		dev = strings.TrimSpace(string(data))
	}

	if !path.IsAbs(dev) {
		return "", false
	}

	dev = path.Clean(dev)
	if path.Ext(dev) == ".app" {
		dev = path.Join(dev, "Contents", "Developer")
	}

	simApp := path.Join(dev, "Applications", "Simulator.app")
	if _, err := d.stat(simApp); err == nil {
		return simApp, true
	}

	hubApp := path.Join(path.Dir(dev), "Applications", "DeviceHub.app")
	if _, err := d.stat(hubApp); err == nil {
		return hubApp, false
	}

	return "", false
}

func (d *simctl) Shutdown(ctx context.Context, id string) error {
	return d.command(ctx, "shutdown", id)
}

func (d *simctl) ListApps(ctx context.Context, id string) ([]driver.AppInfo, error) {
	data, err := d.run(ctx, "listapps", id)
	if err != nil {
		return nil, err
	}

	if !json.Valid(data) {
		data, err = d.runner.RunWithStdin(ctx, data, "plutil", "-convert", "json", "-o", "-", "-")
		if err != nil {
			return nil, fmt.Errorf("convert app plist: %w", err)
		}
	}

	var entries map[string]struct{ CFBundleIdentifier, CFBundleDisplayName, CFBundleName string }
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("decode app list: %w", err)
	}

	apps := make([]driver.AppInfo, 0, len(entries))
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		entry := entries[key]
		bundle := cmp.Or(entry.CFBundleIdentifier, key)
		apps = append(
			apps,
			driver.AppInfo{ID: bundle, Name: cmp.Or(entry.CFBundleDisplayName, entry.CFBundleName, bundle)},
		)
	}

	return apps, nil
}

func (d *simctl) LaunchApp(ctx context.Context, id, app string, opts driver.LaunchOptions) error {
	var env []string

	for _, key := range slices.Sorted(maps.Keys(opts.Env)) {
		if key == "" || strings.ContainsAny(key, "=\x00") {
			return errors.New("invalid launch environment name")
		}
		env = append(env, "SIMCTL_CHILD_"+key+"="+opts.Env[key])
	}

	if opts.Relaunch {
		if err := d.stop(ctx, id, app); err != nil {
			return err
		}
	}
	args := append([]string{"simctl", "launch", id, app}, opts.Args...)
	_, err := d.runner.RunWithEnv(ctx, env, "xcrun", args...)

	return err
}

func (d *simctl) TerminateApp(ctx context.Context, id, app string) error {
	return d.command(ctx, "terminate", id, app)
}

func (d *simctl) stop(ctx context.Context, id, app string) error {
	err := d.TerminateApp(ctx, id, app)

	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		msg := strings.ToLower(string(exit.Stderr))
		if strings.Contains(msg, "not running") ||
			strings.Contains(msg, "found nothing to terminate") ||
			strings.Contains(msg, "no such process") {
			return nil
		}
	}

	return err
}

var uuid = regexp.MustCompile(`(?i)^[\da-f]{8}-(?:[\da-f]{4}-){3}[\da-f]{12}$`)

func (d *simctl) ClearAppData(ctx context.Context, id, app string) (result error) {
	data, err := d.run(ctx, "get_app_container", id, app, "data")
	if err != nil {
		return err
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	parent := filepath.Join(
		home,
		"Library",
		"Developer",
		"CoreSimulator",
		"Devices",
		id,
		"data",
		"Containers",
		"Data",
		"Application",
	)

	path := filepath.Clean(strings.TrimSpace(string(data)))
	if !uuid.MatchString(id) ||
		filepath.Dir(path) != parent ||
		!uuid.MatchString(filepath.Base(path)) {
		return errors.New("refusing non-simulator data container")
	}

	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}

	if real != path {
		return errors.New("refusing redirected simulator container")
	}

	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer func(r *os.Root) { result = errors.Join(result, r.Close()) }(root)

	if err := d.stop(ctx, id, app); err != nil {
		return err
	}

	for _, dir := range []string{"Documents", "Library/Caches", "Library/Preferences", "tmp"} {
		if err := clearDirectory(root, dir); err != nil {
			return fmt.Errorf("clear %s: %w", dir, err)
		}
	}

	return nil
}

func clearDirectory(root *os.Root, dir string) (result error) {
	for component := range strings.SplitSeq(dir, "/") {
		info, err := root.Lstat(component)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}

		if err != nil {
			return err
		}

		if !info.IsDir() {
			return errors.New("expected a real directory")
		}

		root, err = root.OpenRoot(component)
		if err != nil {
			return err
		}
		defer func(r *os.Root) { result = errors.Join(result, r.Close()) }(root)
	}

	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}

	for _, entry := range entries {
		if err := root.RemoveAll(entry.Name()); err != nil {
			return err
		}
	}

	return nil
}

func (d *simctl) InstallApp(ctx context.Context, id, path string) error {
	return d.command(ctx, "install", id, path)
}

func (d *simctl) UninstallApp(ctx context.Context, id, app string) error {
	return d.command(ctx, "uninstall", id, app)
}

func (d *simctl) OpenURL(ctx context.Context, id, url string) error {
	return d.command(ctx, "openurl", id, url)
}

func screenSize(w, h int, scale float64) driver.ScreenSize {
	return driver.ScreenSize{
		Width:       float64(w) / scale,
		Height:      float64(h) / scale,
		PixelWidth:  w,
		PixelHeight: h,
		Scale:       scale,
	}
}

func (d *simctl) Screenshot(ctx context.Context, id string) ([]byte, driver.ScreenSize, error) {
	data, err := d.run(ctx, "io", id, "screenshot", "--type=png", "-")
	if err != nil {
		return nil, driver.ScreenSize{}, err
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, driver.ScreenSize{}, err
	}

	scale := d.scale(ctx, id)
	if scale == 0 {
		scale = 2
		if width := min(cfg.Width, cfg.Height); width >= 1080 && width < 1500 {
			scale = 3
		}
	}

	return data, screenSize(cfg.Width, cfg.Height, scale), nil
}

func (d *simctl) clipboard(ctx context.Context, id, text string) error {
	_, err := d.runner.RunWithStdin(ctx, []byte(text), "xcrun", "simctl", "pbcopy", id)
	return err
}

var serviceName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

func (d *simctl) SetDeviceState(ctx context.Context, id string, p driver.DeviceStatePatch) (string, error) {
	if p.Orientation != "" {
		return "", errors.New("rotate the iOS Simulator using Simulator.app")
	}
	var applied []string

	if p.Appearance != "" {
		if err := d.command(ctx, "ui", id, "appearance", p.Appearance); err != nil {
			return "", err
		}
		applied = append(applied, p.Appearance)
	}

	if loc := p.Location; loc != nil {
		args := []string{"location", id, "clear"}
		if !loc.Clear {
			args = []string{"location", id, "set", fmt.Sprintf("%g,%g", loc.Lat, loc.Lon)}
		}

		if err := d.command(ctx, args...); err != nil {
			return "", err
		}
		applied = append(applied, "location")
	}

	if perm := p.Permission; perm != nil {
		service := perm.Name
		if service == "location" {
			service = "location-always"
		}

		if !serviceName.MatchString(service) ||
			perm.AppID == "" ||
			strings.HasPrefix(perm.AppID, "-") {
			return "", errors.New("invalid privacy service or bundle ID")
		}

		if err := d.command(ctx, "privacy", id, perm.State, service, perm.AppID); err != nil {
			return "", err
		}
		applied = append(applied, perm.State+" "+perm.Name)
	}

	if p.Clipboard != nil {
		if err := d.clipboard(ctx, id, *p.Clipboard); err != nil {
			return "", err
		}
		applied = append(applied, "clipboard")
	}

	return "applied " + strings.Join(applied, ", "), nil
}
