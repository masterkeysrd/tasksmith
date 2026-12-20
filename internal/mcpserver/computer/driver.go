package computer

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"

	"github.com/masterkeysrd/kite/x/osdrive"
)

// CaptureRequest describes a screenshot capture in native desktop points.
type CaptureRequest struct {
	DisplayID uint32
	WindowID  uint32
	Mode      string
	Region    osdrive.Rect
	Format    string
	MaxWidth  int
}

// CaptureResult holds an encoded PNG/JPEG screenshot and its geometry.
type CaptureResult struct {
	Data         []byte
	MIMEType     string
	Width        int
	Height       int
	NativeWidth  int
	NativeHeight int
	Scale        float64
	Bounds       osdrive.Rect
	DisplayID    uint32
	WindowID     uint32
}

// InputSession sends guarded pointer and keyboard events to one target process.
type InputSession interface {
	Mouse(osdrive.MouseEvent) error
	Scroll(osdrive.ScrollEvent) error
	Drag(osdrive.DragOptions) error
	Key(osdrive.Key, osdrive.KeyAction) error
	Type(string, osdrive.TypeMode) error
	Close() error
}

// Driver abstracts desktop observation, capture, and guarded input.
type Driver interface {
	Check() osdrive.Permissions
	Displays() ([]osdrive.Display, error)
	Windows(osdrive.WindowOptions) ([]osdrive.Window, error)
	Frontmost() (osdrive.App, error)
	Focus(osdrive.Window) error
	ReadTree(osdrive.Window, osdrive.ReadOptions) (*osdrive.Tree, error)
	Capture(context.Context, CaptureRequest) (CaptureResult, error)
	OpenSession(pid int) (InputSession, error)
}

type shotState struct {
	displayID    uint32
	windowID     uint32
	bounds       osdrive.Rect
	width        int
	height       int
	nativeWidth  int
	nativeHeight int
	coordScale   float64
	displayScale float64
}

func (s shotState) valid() bool {
	return s.width > 0 && s.height > 0 && s.bounds.Size.Width > 0 && s.bounds.Size.Height > 0
}

// toGlobal converts screenshot image-space coordinates to native global points.
func (s shotState) toGlobal(x, y float64) (osdrive.Point, error) {
	if !s.valid() {
		return osdrive.Point{}, errors.New("no active screenshot; call screenshot first or use a ref")
	}

	if x < 0 || y < 0 || x > float64(s.width) || y > float64(s.height) {
		return osdrive.Point{}, fmt.Errorf(
			"coordinate (%g, %g) outside screenshot bounds %dx%d",
			x, y, s.width, s.height,
		)
	}

	nx := s.bounds.Origin.X + (x/float64(s.width))*s.bounds.Size.Width
	ny := s.bounds.Origin.Y + (y/float64(s.height))*s.bounds.Size.Height

	return osdrive.Point{X: nx, Y: ny}, nil
}

// toImage converts a native global rect into screenshot image-space bounds.
func (s shotState) toImage(r osdrive.Rect) [4]int {
	if !s.valid() {
		return [4]int{
			int(math.Round(r.Origin.X)),
			int(math.Round(r.Origin.Y)),
			int(math.Round(r.Origin.X + r.Size.Width)),
			int(math.Round(r.Origin.Y + r.Size.Height)),
		}
	}

	sx := float64(s.width) / s.bounds.Size.Width
	sy := float64(s.height) / s.bounds.Size.Height

	return [4]int{
		int(math.Round((r.Origin.X - s.bounds.Origin.X) * sx)),
		int(math.Round((r.Origin.Y - s.bounds.Origin.Y) * sy)),
		int(math.Round((r.Origin.X + r.Size.Width - s.bounds.Origin.X) * sx)),
		int(math.Round((r.Origin.Y + r.Size.Height - s.bounds.Origin.Y) * sy)),
	}
}

func permissionHints(p osdrive.Permissions) []string {
	var hints []string

	switch runtime.GOOS {
	case "darwin":
		if !p.Accessibility {
			hints = append(hints,
				"Grant Accessibility permission to the launching app in System Settings "+
					"> Privacy & Security > Accessibility, then restart it.",
			)
		}

		if !p.ScreenRecording {
			hints = append(hints,
				"Grant Screen Recording permission to the launching app in System Settings "+
					"> Privacy & Security > Screen Recording, then restart it.",
			)
		}

		if !p.Unlocked {
			hints = append(hints, "Unlock the macOS desktop session.")
		}
	case "windows":
		if !p.Unlocked {
			hints = append(hints, "Run inside an unlocked interactive Windows desktop session.")
		}
	case "linux":
		if !p.Accessibility || !p.ScreenRecording {
			hints = append(hints,
				"Linux requires an X11 session (Wayland is unsupported) with DISPLAY, "+
					"libX11, libXtst (XTEST), RandR 1.5, and an EWMH window manager.",
			)
		}
	default:
		hints = append(hints, fmt.Sprintf("Desktop automation is unsupported on %s.", runtime.GOOS))
	}

	return hints
}

func parseModifiers(names []string) (osdrive.Mod, error) {
	var mod osdrive.Mod

	for _, raw := range names {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "shift":
			mod |= osdrive.Shift
		case "ctrl", "control":
			mod |= osdrive.Control
		case "alt", "option":
			mod |= osdrive.Option
		case "cmd", "command", "meta", "super":
			mod |= osdrive.Command
		default:
			return 0, fmt.Errorf("unknown modifier %q: expected shift, ctrl, alt, or cmd", raw)
		}
	}

	return mod, nil
}

func parseButton(name string) (osdrive.Button, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "left":
		return osdrive.Left, nil
	case "right":
		return osdrive.Right, nil
	case "middle":
		return osdrive.Middle, nil
	default:
		return 0, fmt.Errorf("invalid button %q: expected left, right, or middle", name)
	}
}
