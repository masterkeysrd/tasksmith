package computer

import (
	"context"

	"github.com/masterkeysrd/kite/x/osdrive"
)

type osdriveDriver struct{}

func newOSDriveDriver() Driver {
	return osdriveDriver{}
}

func (osdriveDriver) Check() osdrive.Permissions {
	return osdrive.Check()
}

func (osdriveDriver) Displays() ([]osdrive.Display, error) {
	return osdrive.Displays()
}

func (osdriveDriver) Windows(opts osdrive.WindowOptions) ([]osdrive.Window, error) {
	return osdrive.Windows(opts)
}

func (osdriveDriver) Frontmost() (osdrive.App, error) {
	return osdrive.Frontmost()
}

func (osdriveDriver) Focus(w osdrive.Window) error {
	return w.Focus()
}

func (osdriveDriver) ReadTree(w osdrive.Window, opts osdrive.ReadOptions) (*osdrive.Tree, error) {
	return w.Read(opts)
}

func (osdriveDriver) Capture(ctx context.Context, req CaptureRequest) (CaptureResult, error) {
	return captureViaSubprocess(ctx, req)
}

func (osdriveDriver) OpenSession(pid int) (InputSession, error) {
	return osdrive.Open(osdrive.Config{Guard: osdrive.ProcessGuard(pid)})
}
