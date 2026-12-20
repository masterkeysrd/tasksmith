package mobile_test

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fake struct {
	driver.Driver
	sims     []driver.Simulator
	shutdown []string
	headless bool
	tree     *driver.Node
}

func (*fake) Platform() string { return "android" }

func (f *fake) ListSimulators(context.Context) ([]driver.Simulator, error) { return f.sims, nil }

func (f *fake) Boot(_ context.Context, id string, headless bool) (driver.Simulator, error) {
	f.headless = headless
	for i := range f.sims {
		if f.sims[i].ID == id {
			if f.sims[i].State == "booted" {
				sim := f.sims[i]
				sim.Reused = true

				return sim, nil
			}

			f.sims[i].ID = "emulator-5556"
			f.sims[i].State = "booted"

			return f.sims[i], nil
		}
	}

	return driver.Simulator{}, context.Canceled
}

func (f *fake) Shutdown(_ context.Context, id string) error {
	f.shutdown = append(f.shutdown, id)

	return nil
}

func (*fake) ForegroundApp(context.Context, string) (string, error) { return "app.test", nil }

func (f *fake) ReadTree(context.Context, string) (*driver.Node, driver.ScreenSize, error) {
	if f.tree != nil {
		return f.tree, screen(), nil
	}

	root := &driver.Node{
		Role:    "group",
		Visible: true,
		Children: []*driver.Node{
			{
				Role:        "password",
				Label:       "PIN",
				Value:       "hidden",
				Password:    true,
				Interactive: true,
				Enabled:     true,
				Visible:     true,
				Frame: driver.Rect{
					X:      4,
					Y:      2,
					Width:  20,
					Height: 10,
				},
			},
		},
	}
	for range 25 {
		root.Children = append(root.Children, &driver.Node{
			Role:        "button",
			Label:       "Save",
			Visible:     true,
			Interactive: true,
		})
	}
	root.Children = append(root.Children, &driver.Node{Label: strings.Repeat("x", 51000)})

	return root, screen(), nil
}

func screen() driver.ScreenSize {
	return driver.ScreenSize{
		Width:       40,
		Height:      20,
		PixelWidth:  80,
		PixelHeight: 40,
		Scale:       2,
	}
}

func (*fake) Screenshot(context.Context, string) ([]byte, driver.ScreenSize, error) {
	var buf bytes.Buffer
	err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 80, 40)))

	return buf.Bytes(), screen(), err
}

func (*fake) Tap(context.Context, string, float64, float64, int, int) error { return nil }

func (*fake) Type(context.Context, string, string, bool, bool) error { return nil }

func (*fake) OpenURL(context.Context, string, string) error { return nil }

func (*fake) SetDeviceState(context.Context, string, driver.DeviceStatePatch) (string, error) {
	return "applied", nil
}

func (*fake) ReadDiagnostics(context.Context, string, string, string, int) ([]driver.DiagnosticEntry, error) {
	return []driver.DiagnosticEntry{
		{Level: "warn", Text: "Authorization: hidden"},
		{Level: "info", Text: "https://example.test/path?private=yes"},
	}, nil
}

type object map[string]any

type fixture struct {
	t      *testing.T
	client *mcp.ClientSession
}

func start(t *testing.T, f *fake, flags ...string) fixture {
	t.Helper()
	f.sims = []driver.Simulator{
		{
			ID:       "emulator-5554",
			Name:     "Running",
			Platform: "android",
			State:    "booted",
		},
		{
			ID:       "avd:Pixel",
			Name:     "Pixel",
			Platform: "android",
			State:    "shutdown",
		},
	}
	a, b := mcp.NewInMemoryTransports()
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	go func() { done <- mobile.RunWithDrivers(ctx, flags, a, f) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)

	connect, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()

	session, err := client.Connect(connect, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}

		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	})

	return fixture{t, session}
}

func (f fixture) call(name string, args object, wantError bool) string {
	f.t.Helper()

	result, err := f.client.CallTool(f.t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		if wantError {
			return err.Error()
		}
		f.t.Fatal(err)
	}

	text := result.Content[0].(*mcp.TextContent).Text
	if result.IsError != wantError {
		f.t.Fatal(name, text)
	}

	if name == "screenshot" || name == "zoom" {
		img := result.Content[1].(*mcp.ImageContent)
		if _, _, err := image.DecodeConfig(bytes.NewReader(img.Data)); err != nil {
			f.t.Fatal(err)
		}
	}

	return text
}

func TestTools(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		var flags []string
		if enabled {
			flags = []string{"--enable-diagnostics"}
		}
		f := start(t, &fake{}, flags...)

		list, err := f.client.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}

		names := []string{
			"list_simulators", "simulator", "app", "install_app", "open_url",
			"read_screen", "find", "screenshot", "zoom", "tap", "swipe", "type", "key", "wait", "device_state",
		}
		if enabled {
			names = append(names, "read_diagnostics")
		}

		for _, tool := range list.Tools {
			idx := slices.Index(names, tool.Name)
			if idx < 0 {
				t.Fatal(tool.Name)
			}
			names = slices.Delete(names, idx, idx+1)

			a := tool.Annotations
			if a.Title == "" || *a.DestructiveHint {
				t.Fatal(tool.Name)
			}

			switch tool.Name {
			case "simulator", "device_state":
				if a.ReadOnlyHint || *a.OpenWorldHint || a.IdempotentHint != (tool.Name == "device_state") {
					t.Fatal(tool.Name)
				}
			case "app", "install_app", "open_url", "type", "key", "tap", "swipe":
				if a.ReadOnlyHint || !*a.OpenWorldHint || a.IdempotentHint {
					t.Fatal(tool.Name)
				}
			default:
				if !a.ReadOnlyHint || *a.OpenWorldHint || !a.IdempotentHint {
					t.Fatal(tool.Name)
				}
			}
		}

		if len(names) > 0 {
			t.Fatal(names)
		}
		f.call("tap", object{"clicks": 4}, true)
		f.call("swipe", object{"distance": 1.1}, true)
		f.call("read_screen", object{"depth": 0}, true)
		f.call("device_state", object{
			"permission": object{
				"app_id": "app",
				"name":   "camera",
				"state":  "invalid",
			},
		}, true)
		f.call("device_state", object{"orientation": "landscape"}, false)
	}
}

func TestScreen(t *testing.T) {
	f := start(t, &fake{}, "--max-image-width=20")

	tree := f.call("read_screen", object{}, false)
	if !strings.Contains(tree, "[e1] password") || strings.Contains(tree, "hidden") {
		t.Fatal(tree)
	}

	if got := f.call("tap", object{"ref": "e1"}, false); got != "tapped 14,7\n[android Running] app.test — booted" {
		t.Fatal(got)
	}
	f.call("tap", object{"ref": "e1", "device_id": "avd:Pixel"}, true)

	typed := f.call("type", object{"ref": "e1", "text": "hidden"}, false)
	if !strings.HasPrefix(typed, "typed [redacted]") {
		t.Fatal(typed)
	}

	shot := f.call("screenshot", object{"ref": "e1", "format": "jpeg"}, false)
	if !strings.Contains(shot, "20x10 logical=40x20 native=40x20 scale=0.5") {
		t.Fatal(shot)
	}

	zoom := f.call("zoom", object{"region": []int{1, 1, 10, 5}}, false)
	if !strings.HasPrefix(zoom, "18x8 ") {
		t.Fatal(zoom)
	}
	f.call("wait", object{"text": "Save", "text_gone": "missing"}, false)
	f.call("wait", object{"text": "missing", "timeout_ms": 5}, true)

	sub := f.call("read_screen", object{"ref": "e1"}, false)
	if strings.Contains(sub, "Save") {
		t.Fatal(sub)
	}
	f.call("tap", object{"ref": "e1"}, true)

	found := f.call("find", object{"query": "sav BUTTON"}, false)
	if strings.Count(found, "[e") != 20 {
		t.Fatal(found)
	}
	ref, _, _ := strings.Cut(strings.TrimPrefix(found, "["), "]")

	for _, url := range []string{"", "file://host/path", "javascript:test", "https://"} {
		f.call("open_url", object{"url": url}, true)
	}
	f.call("open_url", object{"url": "myapp://open"}, false)

	if got := f.call("tap", object{"ref": ref}, true); !strings.Contains(got, "stale ref") {
		t.Fatal(got)
	}

	all := f.call("read_screen", object{"filter": "all"}, false)
	if len(all) != 50000 || !strings.HasSuffix(all, "[truncated]") {
		t.Fatal(len(all))
	}
}

func TestDiagnostics(t *testing.T) {
	f := start(t, &fake{}, "--enable-diagnostics")

	got := f.call("read_diagnostics", object{"source": "logs", "clear": true}, false)
	if got != "info: https://example.test/path\nwarn: [redacted]" {
		t.Fatal(got)
	}

	if got := f.call("read_diagnostics", object{"source": "logs"}, false); got != "" {
		t.Fatal(got)
	}
}

func TestAndroidOwnership(t *testing.T) {
	driver := &fake{}
	t.Cleanup(func() {
		if !driver.headless || !slices.Equal(driver.shutdown, []string{"emulator-5556"}) {
			t.Fatal(driver.headless, driver.shutdown)
		}
	})
	f := start(t, driver, "--platform=android", "--headless")
	f.call("simulator", object{"action": "boot", "name": "Running"}, false)
	f.call("simulator", object{"action": "select", "device_id": "avd:Pixel"}, false)

	got := f.call("app", object{"action": "foreground"}, false)
	if !strings.Contains(got, "[android Pixel]") {
		t.Fatal(got)
	}

	if out := f.call("list_simulators", object{}, false); !strings.Contains(out, `"active":true`) {
		t.Fatal(out)
	}
}

func TestAndroidPin(t *testing.T) {
	f := start(t, &fake{}, "--device=avd:Pixel")
	f.call("app", object{"action": "foreground", "device_id": "emulator-5554"}, true)
	f.call("app", object{"action": "foreground"}, false)
	f.call("app", object{"action": "foreground"}, false)
	f.call("simulator", object{"action": "shutdown"}, false)
}

func TestFlags(t *testing.T) {
	for _, flag := range []string{"--platform=usb", "--max-image-width=0", "extra"} {
		if err := mobile.Run(t.Context(), []string{flag}, nil); err == nil {
			t.Fatal(flag)
		}
	}
}

func TestReadScreenSkipsWrapperDepthAndReportsEmpty(t *testing.T) {
	// 20 nested non-interactive wrapper groups should not exhaust default depth=15.
	deep := &driver.Node{
		Role:        "button",
		Label:       "Sign In",
		Visible:     true,
		Interactive: true,
		Enabled:     true,
	}

	for range 20 {
		deep = &driver.Node{
			Role:     "group",
			Visible:  true,
			Children: []*driver.Node{deep},
		}
	}

	drv := &fake{tree: deep}
	f := start(t, drv)

	got := f.call("read_screen", object{"filter": "interactive"}, false)
	if !strings.Contains(got, `button "Sign In"`) {
		t.Fatalf("expected Sign In through wrapper groups, got %q", got)
	}

	// Empty filtered output returns an explicit message instead of blank content.
	drv.tree = &driver.Node{Role: "group", Visible: true}

	empty := f.call("read_screen", object{"filter": "interactive"}, false)
	if !strings.Contains(empty, "no matching elements") {
		t.Fatalf("expected empty-result message, got %q", empty)
	}
}
