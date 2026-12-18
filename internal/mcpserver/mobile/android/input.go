package android

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
)

func pixel(s driver.ScreenSize, v float64) string {
	return strconv.Itoa(int(math.Round(v * s.Scale)))
}

func (a *android) Tap(ctx context.Context, id string, x, y float64, clicks, holdMS int) error {
	size, err := a.screen(ctx, id)
	if err != nil {
		return err
	}

	for range clicks {
		if holdMS > 0 {
			err = a.Swipe(ctx, id, x, y, x, y, holdMS)
		} else {
			err = a.command(ctx, id, "shell", "input", "tap", pixel(size, x), pixel(size, y))
		}

		if err != nil {
			return err
		}
	}

	return nil
}

func (a *android) Swipe(ctx context.Context, id string, x1, y1, x2, y2 float64, durationMS int) error {
	size, err := a.screen(ctx, id)
	if err != nil {
		return err
	}

	return a.command(ctx, id, "shell", "input", "swipe",
		pixel(size, x1), pixel(size, y1), pixel(size, x2), pixel(size, y2), strconv.Itoa(durationMS))
}

func (a *android) Type(ctx context.Context, id, text string, clearField, submit bool) error {
	if clearField {
		if err := a.command(ctx, id, "shell", "input", "keycombination", "113", "29"); err != nil {
			return err
		}

		if err := a.Key(ctx, id, "backspace"); err != nil {
			return err
		}
	}
	for text != "" {
		chunk := text
		if i := strings.Index(text, "%s"); i >= 0 {
			chunk = text[:i+1]
		}
		text = text[len(chunk):]

		escaped := shellQuote(strings.ReplaceAll(chunk, " ", "%s"))
		if err := a.command(ctx, id, "shell", "input", "text", escaped); err != nil {
			return err
		}
	}

	if submit {
		return a.Key(ctx, id, "enter")
	}

	return nil
}

var keyCodes = map[string]string{
	"home":        "3",
	"back":        "4",
	"enter":       "66",
	"backspace":   "67",
	"tab":         "61",
	"escape":      "111",
	"lock":        "26",
	"volume_up":   "24",
	"volume_down": "25",
}

func (a *android) Key(ctx context.Context, id, key string) error {
	code, ok := keyCodes[key]
	if !ok {
		return fmt.Errorf("unsupported Android key %q", key)
	}

	return a.command(ctx, id, "shell", "input", "keyevent", code)
}

var permissions = map[string]string{
	"camera":        "CAMERA",
	"location":      "ACCESS_FINE_LOCATION",
	"notifications": "POST_NOTIFICATIONS",
	"photos":        "READ_MEDIA_IMAGES",
	"contacts":      "READ_CONTACTS",
	"microphone":    "RECORD_AUDIO",
}

func (a *android) SetDeviceState(ctx context.Context, id string, p driver.DeviceStatePatch) (string, error) {
	if p.Location != nil && p.Location.Clear {
		return "", errors.New("cannot clear a geo fix on Android")
	}

	if perm := p.Permission; perm != nil {
		if permissions[perm.Name] == "" || !packagePattern.MatchString(perm.AppID) {
			return "", errors.New("invalid permission or app")
		}

		if perm.State != "grant" && perm.State != "revoke" {
			return "", errors.New("only grant and revoke are supported on Android")
		}
	}
	var applied []string

	if p.Orientation != "" {
		if err := a.command(ctx, id, "shell", "settings", "put", "system", "accelerometer_rotation", "0"); err != nil {
			return "", err
		}

		rotation := "0"
		if p.Orientation == "landscape" {
			rotation = "1"
		}

		if err := a.command(ctx, id, "shell", "settings", "put", "system", "user_rotation", rotation); err != nil {
			return "", err
		}
		applied = append(applied, p.Orientation)
	}

	if p.Appearance != "" {
		night := "no"
		if p.Appearance == "dark" {
			night = "yes"
		}

		if err := a.command(ctx, id, "shell", "cmd", "uimode", "night", night); err != nil {
			return "", err
		}
		applied = append(applied, p.Appearance)
	}

	if loc := p.Location; loc != nil {
		if err := a.command(ctx, id, "emu", "geo", "fix", fmt.Sprint(loc.Lon), fmt.Sprint(loc.Lat)); err != nil {
			return "", err
		}
		applied = append(applied, "location")
	}

	if perm := p.Permission; perm != nil {
		name := "android.permission." + permissions[perm.Name]
		if err := a.command(ctx, id, "shell", "pm", perm.State, perm.AppID, name); err != nil {
			return "", err
		}
		applied = append(applied, perm.State+" "+perm.Name)
	}

	if p.Clipboard != nil {
		if err := a.command(ctx, id, "shell", "cmd", "clipboard", "set", shellQuote(*p.Clipboard)); err != nil {
			return "", fmt.Errorf("clipboard unavailable on Android: %w", err)
		}
		applied = append(applied, "clipboard")
	}

	return "applied " + strings.Join(applied, ", "), nil
}
