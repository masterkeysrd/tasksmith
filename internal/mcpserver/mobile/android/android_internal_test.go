package android

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
)

const serial = "emulator-5554"

type recorder struct {
	t       *testing.T
	started bool
	calls   []string
}

func (r *recorder) Start(name string, args ...string) error {
	if name != "emulator" || strings.Join(args, " ") != "-avd Pixel -no-window" {
		r.t.Fatal(name, args)
	}
	r.started = true

	return nil
}

func (r *recorder) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cmd := name + " " + strings.Join(args, " ")
	switch cmd {
	case "adb devices -l":
		devices := "List of devices attached\nphysical device usb:1\nother:5555 device\nemulator-usb device\n"
		if r.started {
			devices += serial + " device product:sdk\n"
		}

		return []byte(devices), nil
	case "emulator -list-avds":
		return []byte("Pixel\nSpare\n"), nil
	}

	cmd, ok := strings.CutPrefix(cmd, "adb -s "+serial+" ")
	if !ok {
		r.t.Fatal("unexpected device", args)
	}

	r.calls = append(r.calls, cmd)
	switch cmd {
	case "emu avd name":
		return []byte("Pixel\r\nOK\r\n"), nil
	case "shell getprop sys.boot_completed":
		return []byte("1\n"), nil
	case "shell wm size":
		return []byte("Physical size: 80x40"), nil
	case "shell wm density":
		return []byte("Physical density: 420\nOverride density: 320"), nil
	case "exec-out uiautomator dump /dev/tty":
		return []byte(`<hierarchy><node class="android.widget.Button" text="save" content-desc="Save" resource-id="ok"
 enabled="true" clickable="true" bounds="[10,4][30,24]">
 <node class="android.widget.EditText" text="hidden" password="true" bounds="[0,0][4,4]"/>
 </node></hierarchy>UI hierchary dumped to: /dev/tty`), nil
	case "exec-out screencap -p":
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 80, 40))); err != nil {
			r.t.Fatal(err)
		}

		return buf.Bytes(), nil
	case "shell pm list packages -3":
		return []byte("package:test.app\n"), nil
	case "shell dumpsys activity activities":
		return []byte("topResumedActivity=ActivityRecord{abc u0 test.app/.Main}"), nil
	case "logcat -d -t 5", "logcat -d -t 5 -b crash":
		return []byte("E/Example: failed\n"), nil
	}

	return nil, nil
}

func androidFixture(t *testing.T) (*android, *recorder) {
	t.Helper()
	r := &recorder{t: t}

	return &android{
		runner:   r,
		adb:      "adb",
		emulator: "emulator",
		screens:  make(map[string]driver.ScreenSize),
	}, r
}

func TestAndroidLifecycle(t *testing.T) {
	a, r := androidFixture(t)
	ctx := t.Context()

	sims, err := a.ListSimulators(ctx)
	if err != nil ||
		len(sims) != 2 ||
		sims[0].ID != "avd:Pixel" {
		t.Fatal(sims, err)
	}

	if err := a.Shutdown(ctx, "physical"); err == nil {
		t.Fatal("accepted physical serial")
	}

	if _, err := a.Boot(ctx, "physical", true); err == nil {
		t.Fatal("accepted unknown AVD")
	}

	sim, err := a.Boot(ctx, "avd:Pixel", true)
	if err != nil ||
		sim.ID != serial ||
		sim.State != "booted" {
		t.Fatal(sim, err)
	}

	sims, err = a.ListSimulators(ctx)
	if err != nil ||
		len(sims) != 2 ||
		sims[1].Name != "Spare" {
		t.Fatal(sims, err)
	}

	reused, err := a.Boot(ctx, "Pixel", false)
	if err != nil || !reused.Reused {
		t.Fatal(reused, err)
	}

	if err := a.Shutdown(ctx, serial); err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(r.calls, "emu kill") {
		t.Fatal(r.calls)
	}
}

func TestAndroidScreen(t *testing.T) {
	a, r := androidFixture(t)
	ctx := t.Context()

	n, size, err := a.ReadTree(ctx, serial)
	if err != nil {
		t.Fatal(err)
	}

	if size.Width != 40 ||
		size.Height != 20 ||
		size.Scale != 2 ||
		n.Frame.X != 5 ||
		n.Frame.Width != 10 {
		t.Fatal(n, size)
	}

	if n.Label != "Save" ||
		n.Identifier != "ok" ||
		n.Role != "button" ||
		!n.Interactive {
		t.Fatal(n)
	}

	if child := n.Children[0]; !child.Password ||
		child.Value != "" ||
		child.Label != "" {
		t.Fatal(child)
	}

	data, shot, err := a.Screenshot(ctx, serial)
	if err != nil ||
		len(data) == 0 ||
		shot != size {
		t.Fatal(shot, err)
	}

	for _, err := range []error{
		a.Tap(ctx, serial, 5, 2, 2, 0),
		a.Tap(ctx, serial, 1, 2, 1, 700),
		a.Swipe(ctx, serial, 1, 2, 3, 4, 350),
		a.Type(ctx, serial, "a b'&;$", true, true),
		a.Key(ctx, serial, "home"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}

	if err := a.Key(ctx, serial, "shake"); err == nil {
		t.Fatal("accepted shake")
	}

	want := []string{
		"exec-out uiautomator dump /dev/tty",
		"shell wm size",
		"shell wm density",
		"exec-out screencap -p",
		"shell input tap 10 4",
		"shell input tap 10 4",
		"shell input swipe 2 4 2 4 700",
		"shell input swipe 2 4 6 8 350",
		"shell input keycombination 113 29",
		"shell input keyevent 67",
		`shell input text 'a%sb'\''&;$'`,
		"shell input keyevent 66",
		"shell input keyevent 3",
	}
	if !slices.Equal(want, r.calls) {
		t.Fatal(r.calls)
	}
}

func TestAndroidApps(t *testing.T) {
	a, r := androidFixture(t)
	ctx := t.Context()
	const app = "test.app"

	apps, err := a.ListApps(ctx, serial)
	if err != nil ||
		len(apps) != 1 ||
		apps[0].ID != app {
		t.Fatal(apps, err)
	}

	current, err := a.ForegroundApp(ctx, serial)
	if err != nil || current != app {
		t.Fatal(current, err)
	}

	if err := a.TerminateApp(ctx, serial, "bad;id"); err == nil {
		t.Fatal("unsafe package")
	}

	for _, err := range []error{
		a.InstallApp(ctx, serial, "test.apk"),
		a.LaunchApp(ctx, serial, app, driver.LaunchOptions{Relaunch: true}),
		a.ClearAppData(ctx, serial, app),
		a.OpenURL(ctx, serial, "myapp://open?a=b&c=d"),
		a.UninstallApp(ctx, serial, app),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}

	_, err = a.SetDeviceState(ctx, serial, driver.DeviceStatePatch{
		Orientation: "landscape",
		Appearance:  "dark",
		Location:    &driver.LocationPatch{Lat: 1, Lon: 2},
		Permission: &driver.PermissionPatch{
			AppID: app,
			Name:  "camera",
			State: "grant",
		},
		Clipboard: new("sample"),
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, cmd := range []string{
		"install -r test.apk",
		"shell am force-stop test.app",
		"shell monkey -p test.app -c android.intent.category.LAUNCHER 1",
		"shell pm clear test.app",
		"shell am start -a android.intent.action.VIEW -d 'myapp://open?a=b&c=d'",
		"uninstall test.app",
		"shell settings put system accelerometer_rotation 0",
		"shell settings put system user_rotation 1",
		"shell cmd uimode night yes",
		"emu geo fix 2 1",
		"shell pm grant test.app android.permission.CAMERA",
		"shell cmd clipboard set 'sample'",
	} {
		if !slices.Contains(r.calls, cmd) {
			t.Fatal(cmd, r.calls)
		}
	}

	for _, source := range []string{"logs", "crashes"} {
		entries, err := a.ReadDiagnostics(ctx, serial, source, "", 5)
		if err != nil ||
			len(entries) != 1 ||
			entries[0].Level != "error" {
			t.Fatal(entries, err)
		}
	}
}
