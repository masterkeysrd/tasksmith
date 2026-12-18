package android_test

import (
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/android"
)

func TestEmulatorOnly(t *testing.T) {
	d := android.New("adb", "emulator")
	if d.Platform() != "android" {
		t.Fatal(d.Platform())
	}

	if err := d.Shutdown(t.Context(), "usb"); err == nil || err.Error() != "expected Android emulator serial" {
		t.Fatal(err)
	}
}
