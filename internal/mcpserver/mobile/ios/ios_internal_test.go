package ios

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
)

type recorder struct {
	data  string
	fail  string
	calls []string
	env   []string
	stdin string
}

func (r *recorder) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	call := name + " " + strings.Join(args, " ")

	r.calls = append(r.calls, call)
	if call == r.fail {
		return nil, errors.New("command failed")
	}

	return []byte(r.data), ctx.Err()
}

func (r *recorder) RunWithEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	r.env = env
	return r.Run(ctx, name, args...)
}

func (r *recorder) RunWithStdin(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	r.stdin = string(stdin)

	data, err := r.Run(ctx, name, args...)
	if name == "plutil" && err == nil {
		if runtime.GOOS == "darwin" {
			return execRunner{}.RunWithStdin(ctx, stdin, name, args...)
		}

		return []byte(`{"org.demo":{"CFBundleDisplayName":"My App"}}`), nil
	}

	return data, err
}

const devices = `{"devices":{
 "com.apple.CoreSimulator.SimRuntime.iOS-26-4":[
 {"name":"Phone","udid":"A","state":"Booted","isAvailable":true},
 {"name":"Pad","udid":"B","state":"Shutdown","isAvailable":true},
 {"name":"Old","udid":"C","state":"Shutdown","isAvailable":false}],
 "com.apple.CoreSimulator.SimRuntime.watchOS-11-0":[{"udid":"D","state":"Booted","isAvailable":true}]
}}`

func TestLifecycle(t *testing.T) {
	ctx := t.Context()
	r := &recorder{data: devices}
	d := simctl{runner: r}

	sims, err := d.ListSimulators(ctx)
	if err != nil ||
		len(sims) != 2 ||
		sims[0].Platform != "ios" ||
		sims[0].OS != "iOS 26.4" ||
		sims[1].State != "shutdown" {
		t.Fatal(sims, err)
	}

	sim, err := d.Boot(ctx, "A", false)
	if err != nil ||
		!sim.Reused ||
		len(r.calls) != 3 ||
		r.calls[2] != "open -a Simulator --args -CurrentDeviceUDID A" {
		t.Fatal(sim, err, r.calls)
	}

	wire, err := json.Marshal(sim)
	if err != nil || strings.Contains(strings.ToLower(string(wire)), "reused") {
		t.Fatal(string(wire), err)
	}
	r.fail = "open -a Simulator --args -CurrentDeviceUDID B"

	sim, err = d.Boot(ctx, "B", false)
	if err != nil ||
		sim.Reused ||
		sim.State != "booted" {
		t.Fatal(sim, err)
	}

	want := []string{"xcrun simctl boot B", "xcrun simctl bootstatus B -b", r.fail, "open -a DeviceHub"}
	if !slices.Equal(r.calls[4:], want) {
		t.Fatal(r.calls)
	}

	r.fail = want[1]
	if _, err := d.Boot(ctx, "B", true); err == nil || r.calls[len(r.calls)-1] != "xcrun simctl shutdown B" {
		t.Fatal(r.calls, err)
	}

	t.Setenv("DEVELOPER_DIR", "/Applications/Xcode.app/Contents/Developer")

	hubRunner := &recorder{data: r.data}
	hub := &simctl{
		runner: hubRunner,
		stat: func(path string) (os.FileInfo, error) {
			if path == "/Applications/Xcode.app/Contents/Applications/DeviceHub.app" {
				return nil, nil
			}

			return nil, os.ErrNotExist
		},
	}

	if _, err := hub.Boot(ctx, "A", false); err != nil {
		t.Fatal(err)
	}

	wantOpen := "open -a /Applications/Xcode.app/Contents/Applications/DeviceHub.app"
	if len(hubRunner.calls) != 2 || hubRunner.calls[1] != wantOpen {
		t.Fatalf("expected DeviceHub launch, got %v", hubRunner.calls)
	}

	if _, err := d.Boot(ctx, "D", true); err == nil {
		t.Fatal("accepted watch")
	}
	r.data = "not json"

	if _, err := d.ListSimulators(ctx); err == nil {
		t.Fatal("accepted invalid JSON")
	}
}

func TestAppCommands(t *testing.T) {
	ctx := t.Context()
	r := &recorder{data: `{ "org.demo" = { CFBundleDisplayName = "My App"; }; }`}
	d := simctl{runner: r}

	apps, err := d.ListApps(ctx, "A")
	if err != nil ||
		len(apps) != 1 ||
		apps[0].Name != "My App" ||
		r.stdin != r.data ||
		r.calls[1] != "plutil -convert json -o - -" {
		t.Fatal(apps, r.calls, err)
	}
	r.data = `{"org.demo":{"CFBundleName":"Demo"},"org.abc":{}}`

	apps, err = d.ListApps(ctx, "A")
	if err != nil ||
		len(apps) != 2 ||
		apps[0].ID != "org.abc" ||
		apps[1].Name != "Demo" {
		t.Fatal(apps, err)
	}
	r.calls = nil
	err = d.LaunchApp(ctx, "A", "org.demo", driver.LaunchOptions{
		Relaunch: true,
		Args:     []string{"--test", "hello world"},
		Env:      map[string]string{"TOKEN": "test"},
	})

	want := []string{"xcrun simctl terminate A org.demo", "xcrun simctl launch A org.demo --test hello world"}
	if err != nil ||
		!slices.Equal(r.calls, want) ||
		!slices.Equal(r.env, []string{"SIMCTL_CHILD_TOKEN=test"}) {
		t.Fatal(err, r.calls, r.env)
	}
	r.fail = want[0]

	if err := d.LaunchApp(ctx, "A", "org.demo", driver.LaunchOptions{Relaunch: true}); err == nil {
		t.Fatal("ignored termination failure")
	}

	r.data = t.TempDir()
	if err := d.ClearAppData(ctx, "A", "org.demo"); err == nil {
		t.Fatal("accepted host directory")
	}
}

func TestState(t *testing.T) {
	r := &recorder{}
	d := simctl{runner: r}

	services := []string{"location", "camera", "notifications", "photos", "contacts", "microphone", "photos-add"}
	for _, service := range services {
		perm := driver.PermissionPatch{
			Name:  service,
			State: "grant",
			AppID: "demo",
		}
		_, err := d.SetDeviceState(t.Context(), "B", driver.DeviceStatePatch{Permission: &perm})

		if service == "location" {
			service = "location-always"
		}

		if err != nil || r.calls[len(r.calls)-1] != "xcrun simctl privacy B grant "+service+" demo" {
			t.Fatal(err, r.calls)
		}
	}
	r.calls = nil
	_, err := d.SetDeviceState(t.Context(), "B", driver.DeviceStatePatch{
		Appearance: "dark",
		Location:   &driver.LocationPatch{Lat: 1.5, Lon: -2},
		Clipboard:  new("Hello!"),
	})

	want := []string{"xcrun simctl ui B appearance dark", "xcrun simctl location B set 1.5,-2", "xcrun simctl pbcopy B"}
	if err != nil ||
		!slices.Equal(r.calls, want) ||
		r.stdin != "Hello!" {
		t.Fatal(err, r.calls, r.stdin)
	}
}

func TestScreenshot(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 90, 120))); err != nil {
		t.Fatal(err)
	}
	r := &recorder{data: buf.String()}
	d := simctl{runner: r, scale: func(context.Context, string) float64 { return 3 }}

	data, size, err := d.Screenshot(t.Context(), "A")
	if err != nil ||
		size.Width != 30 ||
		size.Height != 40 ||
		size.PixelWidth != 90 ||
		!bytes.Equal(data, buf.Bytes()) {
		t.Fatal(size, err)
	}
	r.data = "invalid"

	if _, _, err := d.Screenshot(t.Context(), "A"); err == nil {
		t.Fatal("accepted invalid image")
	}
}

func TestHID(t *testing.T) {
	if ratio(-1, 100) != 0 ||
		ratio(12, 10) != 1 ||
		ratio(10, 40) != 0.25 {
		t.Fatal("bad touch scaling")
	}
	src := make([]byte, 0xa0)
	src[0x39] = 7
	dst := make([]byte, 0x140)
	touchMessage(dst, src, 0.25, 0.75, 42)

	le := binary.LittleEndian
	if le.Uint64(dst[0x24:]) != 42 ||
		le.Uint32(dst[0x18:]) != 0x90 ||
		dst[0xc0] != 1 ||
		dst[0xc4] != 2 ||
		dst[0xc9] != 7 {
		t.Fatal(dst)
	}

	if math.Float64frombits(le.Uint64(dst[0x3c:])) != 0.25 || math.Float64frombits(le.Uint64(dst[0xd4:])) != 0.75 {
		t.Fatal(dst)
	}
	for r := rune(32); r < 127; r++ {
		if code, _ := asciiKey(r); code == 0 {
			t.Fatalf("missing %q", r)
		}
	}

	for r, want := range map[rune]uint32{'a': 4, 'Z': 29, '!': 30, '0': 39, ' ': 44, '?': 56, '~': 53, 'é': 0} {
		code, shift := asciiKey(r)
		if code != want || shift != strings.ContainsRune("Z!?~", r) {
			t.Fatal(r, code, shift)
		}
	}
}

func TestRoles(t *testing.T) {
	if n := roleNode(15, 5); n.Role != "password" ||
		!n.Password ||
		!n.Interactive {
		t.Fatal(n)
	}

	for sub, want := range map[int]string{1: "searchbox", 2: "tab", 3: "switch", 4: "map", 6: "mapitem"} {
		if n := roleNode(2, sub); n.Role != want || n.Password {
			t.Fatal(n)
		}
	}

	roles := map[int]string{1: "application", 2: "button", 14: "text", 15: "textbox", 21: "grid", 99: "group"}
	for role, want := range roles {
		if n := roleNode(role, 0); n.Role != want {
			t.Fatal(n)
		}
	}
}

func TestDiagnostics(t *testing.T) {
	entries := logEntries([]byte("Timestamp Ty\nJan 1 Df old\nJan 2 E error\nJan 3 F fault\n"), 2)
	if len(entries) != 2 ||
		entries[0].Level != "error" ||
		entries[1].Level != "fatal" {
		t.Fatal(entries)
	}

	for _, report := range []string{
		`{"bundleID":"org.demo"}
 {
 "procPath":"/CoreSimulator/Devices/A/data/App",
 "exception":{"type":"EXC_BAD_ACCESS"}
 }`,
		"Identifier: org.demo\nPath: /CoreSimulator/Devices/A/data/App\nException Type: EXC_BAD_ACCESS\n",
	} {
		if got := crashSummary(strings.NewReader(report), "A", "org.demo"); got != "org.demo: EXC_BAD_ACCESS" {
			t.Fatal(got)
		}

		if crashSummary(strings.NewReader(report), "B", "") != "" ||
			crashSummary(strings.NewReader(report), "A", "other") != "" {
			t.Fatal("unrelated report")
		}
	}
}

func TestClearDirectory(t *testing.T) {
	dir := t.TempDir()

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()

	if err := root.MkdirAll("Library/Caches/demo", 0700); err != nil {
		t.Fatal(err)
	}

	if err := clearDirectory(root, "Library/Caches"); err != nil {
		t.Fatal(err)
	}

	if _, err := root.Stat("Library/Caches/demo"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(dir, "Documents")); err != nil {
			t.Fatal(err)
		}

		if err := clearDirectory(root, "Documents"); err == nil {
			t.Fatal("followed symlink")
		}
	}
}
