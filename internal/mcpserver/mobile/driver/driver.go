package driver

import (
	"context"
	"time"
)

type Driver interface {
	Platform() string
	ListSimulators(context.Context) ([]Simulator, error)
	Boot(context.Context, string, bool) (Simulator, error)
	Shutdown(context.Context, string) error
	ListApps(context.Context, string) ([]AppInfo, error)
	ForegroundApp(context.Context, string) (string, error)
	LaunchApp(context.Context, string, string, LaunchOptions) error
	TerminateApp(context.Context, string, string) error
	ClearAppData(context.Context, string, string) error
	InstallApp(context.Context, string, string) error
	UninstallApp(context.Context, string, string) error
	OpenURL(context.Context, string, string) error
	ReadTree(context.Context, string) (*Node, ScreenSize, error)
	Screenshot(context.Context, string) ([]byte, ScreenSize, error)
	Tap(ctx context.Context, id string, x, y float64, clicks, holdMS int) error
	Swipe(ctx context.Context, id string, x1, y1, x2, y2 float64, durationMS int) error
	Type(ctx context.Context, id, text string, clearField, submit bool) error
	Key(context.Context, string, string) error
	SetDeviceState(context.Context, string, DeviceStatePatch) (string, error)
	ReadDiagnostics(ctx context.Context, id, source, appID string, limit int) ([]DiagnosticEntry, error)
}

type Simulator struct {
	ID       string `json:"device_id"`
	Platform string `json:"platform"`
	Name     string `json:"name"`
	OS       string `json:"os"`
	State    string `json:"state"`
	Reused   bool   `json:"-"`
}

type AppInfo struct {
	ID   string `json:"app_id"`
	Name string `json:"name"`
}

type Rect struct {
	X, Y, Width, Height float64
}

type ScreenSize struct {
	Width, Height           float64
	PixelWidth, PixelHeight int
	Scale                   float64
}

type Node struct {
	Role, Label, Value, Identifier, Hint             string
	Frame                                            Rect
	Enabled, Focused, Interactive, Password, Visible bool
	Children                                         []*Node
}

type LaunchOptions struct {
	Relaunch bool
	Args     []string
	Env      map[string]string
}

type DeviceStatePatch struct {
	Orientation string           `json:"orientation,omitempty" jsonschema:"Screen orientation."`
	Appearance  string           `json:"appearance,omitempty" jsonschema:"System color scheme."`
	Location    *LocationPatch   `json:"location,omitempty" jsonschema:"Simulated GPS fix."`
	Permission  *PermissionPatch `json:"permission,omitempty" jsonschema:"Change an app permission."`
	Clipboard   *string          `json:"clipboard,omitempty" jsonschema:"Replace clipboard contents."`
}

type LocationPatch struct {
	Lat   float64 `json:"lat" jsonschema:"Latitude in degrees."`
	Lon   float64 `json:"lon" jsonschema:"Longitude in degrees."`
	Clear bool    `json:"clear,omitempty" jsonschema:"Clear the simulated location."`
}

type PermissionPatch struct {
	AppID string `json:"app_id" jsonschema:"Bundle or package ID."`
	Name  string `json:"name" jsonschema:"Permission name, such as camera."`
	State string `json:"state" jsonschema:"Permission operation."`
}

type DiagnosticEntry struct {
	Level, Text string
}

func ShutdownOwned(ctx context.Context, driver Driver, owned Simulator) error {
	sims, err := driver.ListSimulators(ctx)
	if err != nil {
		return err
	}

	for _, sim := range sims {
		if sim.ID == owned.ID &&
			sim.Name == owned.Name &&
			sim.State == "booted" {
			return driver.Shutdown(ctx, sim.ID)
		}
	}

	return nil
}

func Matches(sim Simulator, target string) bool {
	return target == "" ||
		target == sim.ID ||
		target == sim.Name ||
		(sim.Platform == "android" && target == "avd:"+sim.Name)
}

func Pause(ctx context.Context, duration time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(duration):
		return nil
	}
}
