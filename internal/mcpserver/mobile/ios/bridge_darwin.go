//go:build darwin

package ios

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
)

type simulator struct{ simctl }

func New() driver.Driver {
	return &simulator{simctl{runner: execRunner{}, scale: deviceScale, stat: os.Stat}}
}

type pair struct{ X, Y float64 }

type bridge struct {
	developer string
	queue     uintptr
	calloc    func(uintptr, uintptr) unsafe.Pointer
	free      func(unsafe.Pointer)
	now       func() uint64
	mouse     func(*pair, *pair, uint32, uint32, pair, uint32) unsafe.Pointer
	button    func(uint32, uint32, uint32) unsafe.Pointer
	hid       func(uint32, uint32, uint32, uint32) unsafe.Pointer
	keyboard  func(uint32, uint32) unsafe.Pointer
}

var frameworks = sync.OnceValues(loadBridge)

func loadBridge() (*bridge, error) {
	dev := os.Getenv("DEVELOPER_DIR")
	if dev == "" {
		data, err := execRunner{}.Run(context.Background(), "xcode-select", "-p")
		if err != nil {
			return nil, err
		}
		dev = strings.TrimSpace(string(data))
	}

	if filepath.Ext(dev) == ".app" {
		dev = filepath.Join(dev, "Contents", "Developer")
	}

	if !filepath.IsAbs(dev) {
		return nil, errors.New("invalid Xcode developer directory")
	}

	for _, path := range []string{
		"/System/Library/Frameworks/Foundation.framework/Foundation",
		"/Library/Developer/PrivateFrameworks/CoreSimulator.framework/CoreSimulator",
		"/System/Library/PrivateFrameworks/AccessibilityPlatformTranslation.framework/AccessibilityPlatformTranslation",
	} {
		if _, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return nil, err
		}
	}
	kit := filepath.Join(dev, "..", "SharedFrameworks", "SimulatorKit.framework", "SimulatorKit")

	handle, err := purego.Dlopen(kit, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil, err
	}

	system, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW)
	if err != nil {
		return nil, err
	}
	b := &bridge{developer: dev}

	var create func(string, uintptr) uintptr
	for name, target := range map[string]any{
		"calloc":                               &b.calloc,
		"free":                                 &b.free,
		"mach_absolute_time":                   &b.now,
		"dispatch_queue_create":                &create,
		"IndigoHIDMessageForMouseNSEvent":      &b.mouse,
		"IndigoHIDMessageForButton":            &b.button,
		"IndigoHIDMessageForHIDArbitrary":      &b.hid,
		"IndigoHIDMessageForKeyboardArbitrary": &b.keyboard,
	} {
		lib := system
		if strings.HasPrefix(name, "Indigo") {
			lib = handle
		}

		symbol, err := purego.Dlsym(lib, name)
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", name, err)
		}
		purego.RegisterFunc(target, symbol)
	}

	b.queue = create("tasksmith.mobile.ios", 0)
	if b.queue == 0 {
		return nil, errors.New("cannot create simulator dispatch queue")
	}

	return b, nil
}

func class(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

func responds(obj objc.ID, method string) bool {
	return obj != 0 && objc.Send[bool](obj, objc.RegisterName("respondsToSelector:"), objc.RegisterName(method))
}

func send(obj objc.ID, method string, args ...any) objc.ID {
	if !responds(obj, method) {
		return 0
	}

	return obj.Send(objc.RegisterName(method), args...)
}

func nsString(s string) objc.ID { return send(class("NSString"), "stringWithUTF8String:", s) }

func text(obj objc.ID) string {
	if obj == 0 || obj == send(class("NSNull"), "null") {
		return ""
	}

	str := send(obj, "description")
	if !responds(str, "UTF8String") {
		return ""
	}

	return objc.Send[string](str, objc.RegisterName("UTF8String"))
}

type device struct {
	*bridge
	obj  objc.ID
	size driver.ScreenSize
}

func withDevice(ctx context.Context, id string, fn func(device) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	runtime.LockOSThread()

	defer runtime.UnlockOSThread()

	b, err := frameworks()
	if err != nil {
		return fmt.Errorf("iOS Simulator bridge unavailable: %w", err)
	}

	pool := send(class("NSAutoreleasePool"), "new")
	if pool == 0 {
		return errors.New("cannot allocate Objective-C autorelease pool")
	}
	defer send(pool, "drain")
	service := send(
		class("SimServiceContext"),
		"sharedServiceContextForDeveloperDir:error:",
		nsString(b.developer),
		uintptr(0),
	)
	set := send(service, "defaultDeviceSetWithError:", uintptr(0))

	devices := send(set, "devices")
	if devices == 0 {
		return errors.New("CoreSimulator device set unavailable")
	}

	for i := range int(send(devices, "count")) {
		obj := send(devices, "objectAtIndex:", i)
		if !strings.EqualFold(text(send(send(obj, "UDID"), "UUIDString")), id) {
			continue
		}

		typ := send(obj, "deviceType")
		if !responds(typ, "mainScreenSize") || !responds(typ, "mainScreenScale") {
			return errors.New("missing simulator screen metrics")
		}
		pixels := objc.Send[pair](typ, objc.RegisterName("mainScreenSize"))

		scale := float64(objc.Send[float32](typ, objc.RegisterName("mainScreenScale")))
		if !(scale > 0 &&
			pixels.X > 0 &&
			pixels.Y > 0) {
			return errors.New("invalid simulator screen metrics")
		}

		return fn(device{
			bridge: b,
			obj:    obj,
			size:   screenSize(int(pixels.X), int(pixels.Y), scale),
		})
	}

	return fmt.Errorf("no CoreSimulator device %q", id)
}

func deviceScale(ctx context.Context, id string) float64 {
	var scale float64

	if err := withDevice(ctx, id, func(dev device) error {
		scale = dev.size.Scale
		return nil
	}); err != nil {
		return 0
	}

	return scale
}
