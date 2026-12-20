package computer

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/x/osdrive"
	"github.com/masterkeysrd/tasksmith/internal/core/imgutils"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
)

const (
	defaultCaptureLockName = "tasksmith-computer-capture.lock"
	captureLockTimeout     = 60 * time.Second
	captureLockPoll        = 50 * time.Millisecond
)

type captureRectJSON struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type captureOutput struct {
	Bounds captureRectJSON `json:"bounds"`
	Scale  float64         `json:"scale"`
	Width  int             `json:"width"`
	Height int             `json:"height"`
	Error  string          `json:"error,omitempty"`
	Kind   string          `json:"kind,omitempty"`
}

// RunCapture implements the hidden short-lived self-exec capture helper
// (`tasksmith mcp capture`). Running screen capture inside an exiting child
// process serialized by a lock avoids macOS's single-capturer 30s stall.
func RunCapture(args []string, stdout io.Writer) error {
	var (
		displayID uint64
		windowID  uint64
		modeName  string
		regionStr string
		outPath   string
		lockPath  string
	)

	fs := flag.NewFlagSet("tasksmith mcp capture", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Uint64Var(&displayID, "display", 0, "target display ID")
	fs.Uint64Var(&windowID, "window", 0, "target window ID")
	fs.StringVar(&modeName, "mode", "window", "capture mode: window, frame, or screen")
	fs.StringVar(&regionStr, "region", "", "optional x,y,width,height crop in points")
	fs.StringVar(&outPath, "out", "", "output PNG path")
	fs.StringVar(&lockPath, "lock", filepath.Join(os.TempDir(), defaultCaptureLockName), "lock file path")

	writeErr := func(kind string, err error) error {
		payload := captureOutput{
			Error: err.Error(),
			Kind:  kind,
		}
		_ = json.NewEncoder(stdout).Encode(payload)

		return err
	}

	if err := fs.Parse(args); err != nil {
		return writeErr("usage", err)
	}

	if outPath == "" {
		return writeErr("usage", errors.New("missing required -out path"))
	}

	if displayID != 0 && windowID != 0 {
		return writeErr("usage", errors.New("specify either -display or -window, not both"))
	}

	mode, err := parseCaptureMode(modeName)
	if err != nil {
		return writeErr("usage", err)
	}

	var region osdrive.Rect
	if regionStr != "" {
		region, err = parseRegionFlag(regionStr)
		if err != nil {
			return writeErr("usage", err)
		}
	}

	// Keep the lock held until this process exits so macOS frees the capture
	// service before another capturing process can start.
	lockFile, err := sys.AcquireLockWithRetry(context.Background(), lockPath, captureLockTimeout, captureLockPoll)
	if err != nil {
		return writeErr("timeout", fmt.Errorf("acquire capture lock: %w", err))
	}
	defer func() { _ = sys.ReleaseLock(lockFile) }()

	shot, err := captureTarget(uint32(displayID), uint32(windowID), mode, region)
	if err != nil {
		return writeErr(classifyCaptureError(err), err)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, shot.Image); err != nil {
		return writeErr("other", fmt.Errorf("encode png: %w", err))
	}

	if err := os.WriteFile(outPath, buf.Bytes(), 0o600); err != nil {
		return writeErr("other", fmt.Errorf("write png: %w", err))
	}

	bounds := shot.Image.Bounds()
	out := captureOutput{
		Bounds: captureRectJSON{
			X:      shot.Bounds.Origin.X,
			Y:      shot.Bounds.Origin.Y,
			Width:  shot.Bounds.Size.Width,
			Height: shot.Bounds.Size.Height,
		},
		Scale:  shot.Scale,
		Width:  bounds.Dx(),
		Height: bounds.Dy(),
	}

	if err := json.NewEncoder(stdout).Encode(out); err != nil {
		return err
	}

	return nil
}

func captureTarget(displayID, windowID uint32, mode osdrive.CaptureMode, region osdrive.Rect) (osdrive.Capture, error) {
	if windowID != 0 {
		win, err := osdrive.WindowByID(osdrive.WindowID(windowID))
		if err != nil {
			return osdrive.Capture{}, err
		}

		return win.Capture(osdrive.CaptureOptions{Region: region, Mode: mode})
	}

	var (
		disp osdrive.Display
		err  error
	)

	if displayID != 0 {
		disp, err = osdrive.DisplayByID(osdrive.DisplayID(displayID))
	} else {
		var list []osdrive.Display

		list, err = osdrive.Displays()
		if err == nil && len(list) == 0 {
			err = osdrive.ErrNotFound
		} else if err == nil {
			disp = list[0]
		}
	}

	if err != nil {
		return osdrive.Capture{}, err
	}

	return disp.Capture(osdrive.CaptureOptions{Region: region})
}

func parseCaptureMode(raw string) (osdrive.CaptureMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "window":
		return osdrive.WindowOnly, nil
	case "frame":
		return osdrive.WithFrame, nil
	case "screen":
		return osdrive.OnScreen, nil
	default:
		return 0, fmt.Errorf("invalid mode %q: expected window, frame, or screen", raw)
	}
}

func parseRegionFlag(raw string) (osdrive.Rect, error) {
	parts := strings.Split(raw, ",")
	if len(parts) != 4 {
		return osdrive.Rect{}, fmt.Errorf("invalid region %q: expected x,y,width,height", raw)
	}

	vals := make([]float64, 4)

	for i, p := range parts {
		n, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return osdrive.Rect{}, fmt.Errorf("invalid region %q: %w", raw, err)
		}

		vals[i] = n
	}

	if vals[2] <= 0 || vals[3] <= 0 {
		return osdrive.Rect{}, fmt.Errorf("invalid region %q: width and height must be positive", raw)
	}

	return osdrive.Rect{
		Origin: osdrive.Point{X: vals[0], Y: vals[1]},
		Size:   osdrive.Size{Width: vals[2], Height: vals[3]},
	}, nil
}

func classifyCaptureError(err error) string {
	switch {
	case errors.Is(err, osdrive.ErrPermission):
		return "permission"
	case errors.Is(err, osdrive.ErrNotFound):
		return "not_found"
	case errors.Is(err, osdrive.ErrTimeout):
		return "timeout"
	case errors.Is(err, osdrive.ErrUnsupported):
		return "unsupported"
	default:
		return "other"
	}
}

func captureViaSubprocess(ctx context.Context, req CaptureRequest) (CaptureResult, error) {
	exe, err := os.Executable()
	if err != nil {
		return CaptureResult{}, fmt.Errorf("resolve executable for capture helper: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "tasksmith-computer-*")
	if err != nil {
		return CaptureResult{}, fmt.Errorf("create capture temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	outPath := filepath.Join(tmpDir, "shot.png")
	args := []string{"mcp", "capture", "-out", outPath}

	if req.WindowID != 0 {
		args = append(args, "-window", strconv.FormatUint(uint64(req.WindowID), 10))
		args = append(args, "-mode", cmp.Or(req.Mode, "window"))
	} else if req.DisplayID != 0 {
		args = append(args, "-display", strconv.FormatUint(uint64(req.DisplayID), 10))
	}

	if req.Region.Size.Width > 0 && req.Region.Size.Height > 0 {
		args = append(args, "-region", fmt.Sprintf(
			"%g,%g,%g,%g",
			req.Region.Origin.X,
			req.Region.Origin.Y,
			req.Region.Size.Width,
			req.Region.Size.Height,
		))
	}

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()

	var meta captureOutput
	if stdout.Len() > 0 {
		if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &meta); err != nil {
			return CaptureResult{}, fmt.Errorf("decode capture output %q: %w", stdout.String(), err)
		}
	}

	if runErr != nil {
		if meta.Error != "" {
			return CaptureResult{}, fmt.Errorf("capture (%s): %s", meta.Kind, meta.Error)
		}

		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return CaptureResult{}, fmt.Errorf("capture helper failed: %w: %s", runErr, msg)
		}

		return CaptureResult{}, fmt.Errorf("capture helper failed: %w", runErr)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		return CaptureResult{}, fmt.Errorf("read capture output: %w", err)
	}

	processed, err := imgutils.Downscale(raw, cmp.Or(req.Format, "png"), req.MaxWidth)
	if err != nil {
		return CaptureResult{}, err
	}

	return CaptureResult{
		Data:         processed.Data,
		MIMEType:     processed.MIMEType,
		Width:        processed.Width,
		Height:       processed.Height,
		NativeWidth:  processed.NativeWidth,
		NativeHeight: processed.NativeHeight,
		Scale:        meta.Scale,
		Bounds: osdrive.Rect{
			Origin: osdrive.Point{X: meta.Bounds.X, Y: meta.Bounds.Y},
			Size:   osdrive.Size{Width: meta.Bounds.Width, Height: meta.Bounds.Height},
		},
		DisplayID: req.DisplayID,
		WindowID:  req.WindowID,
	}, nil
}
