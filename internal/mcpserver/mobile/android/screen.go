package android

import (
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"image/png"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
)

func (a *android) screen(ctx context.Context, id string) (driver.ScreenSize, error) {
	if size, ok := a.screens[id]; ok {
		return size, nil
	}

	data, err := a.run(ctx, id, "shell", "wm", "size")
	if err != nil {
		return driver.ScreenSize{}, err
	}

	var width, height, density int
	if _, err := fmt.Sscanf(lastSetting(data), "%dx%d", &width, &height); err != nil {
		return driver.ScreenSize{}, err
	}

	data, err = a.run(ctx, id, "shell", "wm", "density")
	if err != nil {
		return driver.ScreenSize{}, err
	}

	if _, err := fmt.Sscan(lastSetting(data), &density); err != nil {
		return driver.ScreenSize{}, err
	}

	if width <= 0 ||
		height <= 0 ||
		density <= 0 {
		return driver.ScreenSize{}, errors.New("invalid Android display metrics")
	}
	scale := float64(density) / 160
	size := driver.ScreenSize{
		Width:       float64(width) / scale,
		Height:      float64(height) / scale,
		PixelWidth:  width,
		PixelHeight: height,
		Scale:       scale,
	}
	a.screens[id] = size

	return size, nil
}

func lastSetting(data []byte) string {
	return strings.TrimSpace(string(data[bytes.LastIndexByte(data, ':')+1:]))
}

func rotated(s driver.ScreenSize) driver.ScreenSize {
	s.Width, s.Height = s.Height, s.Width
	s.PixelWidth, s.PixelHeight = s.PixelHeight, s.PixelWidth

	return s
}

func (a *android) Screenshot(ctx context.Context, id string) ([]byte, driver.ScreenSize, error) {
	data, err := a.run(ctx, id, "exec-out", "screencap", "-p")
	if err != nil {
		return nil, driver.ScreenSize{}, err
	}

	size, err := a.screen(ctx, id)
	if err != nil {
		return nil, driver.ScreenSize{}, err
	}

	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, driver.ScreenSize{}, err
	}

	if cfg.Width == size.PixelHeight && cfg.Height == size.PixelWidth {
		size = rotated(size)
	}

	return data, size, nil
}

type widget struct {
	Class      string   `xml:"class,attr"`
	Text       string   `xml:"text,attr"`
	Desc       string   `xml:"content-desc,attr"`
	ID         string   `xml:"resource-id,attr"`
	Hint       string   `xml:"hint,attr"`
	Bounds     string   `xml:"bounds,attr"`
	Enabled    bool     `xml:"enabled,attr"`
	Focused    bool     `xml:"focused,attr"`
	Password   bool     `xml:"password,attr"`
	Clickable  bool     `xml:"clickable,attr"`
	Focusable  bool     `xml:"focusable,attr"`
	Checkable  bool     `xml:"checkable,attr"`
	Checked    bool     `xml:"checked,attr"`
	Scrollable bool     `xml:"scrollable,attr"`
	Visible    string   `xml:"visible-to-user,attr"`
	Children   []widget `xml:"node"`
}

var roles = map[string]string{
	"Button":               "button",
	"EditText":             "textbox",
	"TextView":             "text",
	"CheckBox":             "checkbox",
	"Switch":               "switch",
	"ToggleButton":         "switch",
	"ImageView":            "image",
	"ImageButton":          "button",
	"RecyclerView":         "list",
	"ListView":             "list",
	"ScrollView":           "scrollview",
	"HorizontalScrollView": "scrollview",
	"WebView":              "webview",
	"RadioButton":          "radio",
	"SeekBar":              "slider",
	"Spinner":              "combobox",
	"ProgressBar":          "progressbar",
}

func (w *widget) node(scale float64) (*driver.Node, error) {
	var x1, y1, x2, y2 float64
	if _, err := fmt.Sscanf(w.Bounds, "[%f,%f][%f,%f]", &x1, &y1, &x2, &y2); err != nil {
		return nil, err
	}
	class := w.Class[strings.LastIndexByte(w.Class, '.')+1:]

	n := &driver.Node{
		Role:       cmp.Or(roles[class], "group"),
		Label:      cmp.Or(w.Desc, w.Text),
		Value:      w.Text,
		Identifier: w.ID,
		Hint:       w.Hint,
		Frame: driver.Rect{
			X:      x1 / scale,
			Y:      y1 / scale,
			Width:  (x2 - x1) / scale,
			Height: (y2 - y1) / scale,
		},
		Enabled:  w.Enabled,
		Focused:  w.Focused,
		Password: w.Password,
		Interactive: w.Clickable ||
			w.Focusable ||
			w.Checkable ||
			w.Scrollable,
		Visible: w.Visible != "false" &&
			x2 > x1 &&
			y2 > y1,
	}
	if w.Checkable {
		n.Value = fmt.Sprint(w.Checked)
	}

	if w.Password {
		n.Role = "password"
		n.Label = w.Desc
		n.Value = ""
	}

	for i := range w.Children {
		child, err := w.Children[i].node(scale)
		if err != nil {
			return nil, err
		}
		n.Children = append(n.Children, child)
	}

	return n, nil
}

func (a *android) ReadTree(ctx context.Context, id string) (*driver.Node, driver.ScreenSize, error) {
	data, err := a.run(ctx, id, "exec-out", "uiautomator", "dump", "/dev/tty")
	if err != nil {
		return nil, driver.ScreenSize{}, err
	}
	start := bytes.Index(data, []byte("<hierarchy"))

	end := bytes.LastIndex(data, []byte("</hierarchy>"))
	if start < 0 || end < start {
		return nil, driver.ScreenSize{}, errors.New("missing Android UI hierarchy")
	}

	var tree struct {
		Rotation int      `xml:"rotation,attr"`
		Children []widget `xml:"node"`
	}
	if err := xml.Unmarshal(data[start:end+len("</hierarchy>")], &tree); err != nil {
		return nil, driver.ScreenSize{}, err
	}

	size, err := a.screen(ctx, id)
	if err != nil {
		return nil, driver.ScreenSize{}, err
	}

	if tree.Rotation%2 != 0 {
		size = rotated(size)
	}

	root := &driver.Node{
		Role:    "group",
		Enabled: true,
		Visible: true,
		Frame:   driver.Rect{Width: size.Width, Height: size.Height},
	}
	for i := range tree.Children {
		child, err := tree.Children[i].node(size.Scale)
		if err != nil {
			return nil, driver.ScreenSize{}, err
		}
		root.Children = append(root.Children, child)
	}

	if len(root.Children) == 1 {
		root = root.Children[0]
	}

	return root, size, nil
}
