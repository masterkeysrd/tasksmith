//go:build darwin

package ios

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
)

const (
	down      = 1
	up        = 2
	asyncSend = "sendWithMessage:freeWhenDone:completionQueue:completion:"
)

type input struct {
	device
	client objc.ID
}

func withInput(ctx context.Context, id string, fn func(input) error) error {
	return withDevice(ctx, id, func(dev device) error {
		cls := class("SimulatorKit.SimDeviceLegacyHIDClient")
		if cls == 0 {
			cls = class("SimDeviceLegacyClient")
		}

		client := send(send(cls, "alloc"), "initWithDevice:error:", dev.obj, uintptr(0))
		if client == 0 {
			return errors.New("cannot create simulator HID client")
		}
		defer send(client, "release")

		return fn(input{dev, client})
	})
}

func (h input) dispatch(msg unsafe.Pointer) error {
	if msg == nil {
		return errors.New("cannot allocate HID message")
	}

	if responds(h.client, "sendWithMessage:") {
		defer h.free(msg)
		send(h.client, "sendWithMessage:", msg)

		return nil
	}

	if !responds(h.client, asyncSend) {
		h.free(msg)
		return errors.New("SimulatorKit HID send unavailable")
	}
	done := make(chan bool, 1)

	block := objc.NewBlock(func(_ objc.Block, err objc.ID) { done <- err == 0 })
	defer block.Release()
	send(h.client, asyncSend, msg, true, h.queue, block)

	select {
	case ok := <-done:
		if !ok {
			return errors.New("SimulatorKit rejected HID event")
		}

		return nil
	case <-time.After(5 * time.Second):
		return errors.New("SimulatorKit HID send timed out")
	}
}

func (h input) touch(x, y float64, direction uint32) error {
	pt := pair{ratio(x, h.size.Width), ratio(y, h.size.Height)}

	src := h.mouse(&pt, nil, 0x32, direction, pair{1, 1}, 0)
	if src == nil {
		return errors.New("SimulatorKit touch unavailable")
	}

	msg := h.calloc(1, 0x140)
	if msg != nil {
		touchMessage(unsafe.Slice((*byte)(msg), 0x140), unsafe.Slice((*byte)(src), 0xa0), pt.X, pt.Y, h.now())
	}
	h.free(src)

	return h.dispatch(msg)
}

func (*simulator) Tap(ctx context.Context, id string, x, y float64, clicks, hold int) error {
	return withInput(ctx, id, func(h input) error {
		for i := range clicks {
			if i > 0 {
				if err := driver.Pause(ctx, 60*time.Millisecond); err != nil {
					return err
				}
			}

			if err := h.touch(x, y, down); err != nil {
				return err
			}

			err := driver.Pause(ctx, time.Duration(max(hold, 30))*time.Millisecond)
			if err = errors.Join(err, h.touch(x, y, up)); err != nil {
				return err
			}
		}

		return nil
	})
}

func (*simulator) Swipe(ctx context.Context, id string, x1, y1, x2, y2 float64, duration int) error {
	return withInput(ctx, id, func(h input) (err error) {
		x, y := x1, y1
		if err = h.touch(x, y, down); err != nil {
			return err
		}
		defer func() { err = errors.Join(err, h.touch(x, y, up)) }()
		start := time.Now()
		steps := max(1, duration/16)
		for i := 1; i <= steps; i++ {
			target := start.Add(time.Duration(duration) * time.Millisecond * time.Duration(i) / time.Duration(steps))
			if err = driver.Pause(ctx, time.Until(target)); err != nil {
				return err
			}
			t := float64(i) / float64(steps)
			x = x1 + (x2-x1)*t

			y = y1 + (y2-y1)*t
			if i < steps {
				if err = h.touch(x, y, down); err != nil {
					return err
				}
			}
		}

		return nil
	})
}

func (h input) press(code, modifier uint32) (err error) {
	if modifier != 0 {
		if err = h.dispatch(h.keyboard(modifier, down)); err != nil {
			return err
		}
		defer func() { err = errors.Join(err, h.dispatch(h.keyboard(modifier, up))) }()
	}

	if err = h.dispatch(h.keyboard(code, down)); err != nil {
		return err
	}

	return h.dispatch(h.keyboard(code, up))
}

func (*simulator) Key(ctx context.Context, id, key string) error {
	switch key {
	case "back":
		return errors.New("back hardware key is Android-only; use swipe or tap the navigation back button on iOS")
	case "shake":
		return withDevice(ctx, id, func(dev device) error {
			if send(
				dev.obj,
				"postDarwinNotification:error:",
				nsString("com.apple.UIKit.SimulatorShake"),
				uintptr(0),
			) == 0 {
				return errors.New("cannot post SimulatorShake")
			}

			return nil
		})
	}

	return withInput(ctx, id, func(h input) error {
		codes := map[string]uint32{"enter": 0x28, "backspace": 0x2a, "tab": 0x2b, "escape": 0x29}
		if code := codes[key]; code != 0 {
			return h.press(code, 0)
		}

		for _, dir := range []uint32{down, up} {
			var msg unsafe.Pointer

			switch key {
			case "home":
				msg = h.button(0, dir, 0x33)
			case "lock":
				msg = h.button(1, dir, 0x33)
			case "volume_up":
				msg = h.hid(0x32, 0x0c, 0xe9, dir)
			case "volume_down":
				msg = h.hid(0x32, 0x0c, 0xea, dir)
			default:
				return fmt.Errorf("unsupported iOS key %q", key)
			}

			if err := h.dispatch(msg); err != nil {
				return err
			}
		}

		return nil
	})
}

func (d *simulator) Type(ctx context.Context, id, text string, clearField, submit bool) error {
	return withInput(ctx, id, func(h input) error {
		paste := strings.IndexFunc(text, func(r rune) bool {
			code, _ := asciiKey(r)
			return code == 0
		}) >= 0
		if paste {
			if err := d.clipboard(ctx, id, text); err != nil {
				return err
			}
		}

		if clearField {
			if err := h.press(0x04, 0xe3); err != nil {
				return err
			}

			if err := h.press(0x2a, 0); err != nil {
				return err
			}
		}

		if paste {
			if err := h.press(0x19, 0xe3); err != nil {
				return err
			}
		} else {
			for _, r := range text {
				if err := ctx.Err(); err != nil {
					return err
				}
				code, shift := asciiKey(r)

				var modifier uint32
				if shift {
					modifier = 0xe1
				}

				if err := h.press(code, modifier); err != nil {
					return err
				}
			}
		}

		if submit {
			return h.press(0x28, 0)
		}

		return nil
	})
}
