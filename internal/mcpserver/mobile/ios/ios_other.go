//go:build !darwin

package ios

import (
	"context"
	"errors"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
)

type iosStub struct{}

func New() driver.Driver { return iosStub{} }

func (iosStub) Platform() string { return "ios" }

func (iosStub) ListSimulators(context.Context) ([]driver.Simulator, error) { return nil, nil }

var errIOS = errors.New("iOS Simulator requires macOS")

func (iosStub) Boot(context.Context, string, bool) (driver.Simulator, error) {
	return driver.Simulator{}, errIOS
}

func (iosStub) Shutdown(context.Context, string) error { return errIOS }

func (iosStub) ListApps(context.Context, string) ([]driver.AppInfo, error) { return nil, errIOS }

func (iosStub) ForegroundApp(context.Context, string) (string, error) { return "", errIOS }

func (iosStub) LaunchApp(context.Context, string, string, driver.LaunchOptions) error { return errIOS }

func (iosStub) TerminateApp(context.Context, string, string) error { return errIOS }

func (iosStub) ClearAppData(context.Context, string, string) error { return errIOS }

func (iosStub) InstallApp(context.Context, string, string) error { return errIOS }

func (iosStub) UninstallApp(context.Context, string, string) error { return errIOS }

func (iosStub) OpenURL(context.Context, string, string) error { return errIOS }

func (iosStub) ReadTree(context.Context, string) (*driver.Node, driver.ScreenSize, error) {
	return nil, driver.ScreenSize{}, errIOS
}

func (iosStub) Screenshot(context.Context, string) ([]byte, driver.ScreenSize, error) {
	return nil, driver.ScreenSize{}, errIOS
}

func (iosStub) Tap(context.Context, string, float64, float64, int, int) error { return errIOS }

func (iosStub) Swipe(context.Context, string, float64, float64, float64, float64, int) error {
	return errIOS
}

func (iosStub) Type(context.Context, string, string, bool, bool) error { return errIOS }

func (iosStub) Key(context.Context, string, string) error { return errIOS }

func (iosStub) SetDeviceState(context.Context, string, driver.DeviceStatePatch) (string, error) {
	return "", errIOS
}

func (iosStub) ReadDiagnostics(context.Context, string, string, string, int) ([]driver.DiagnosticEntry, error) {
	return nil, errIOS
}
