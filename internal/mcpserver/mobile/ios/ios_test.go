package ios_test

import (
	"context"
	"errors"
	"runtime"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/ios"
)

func TestPlatform(t *testing.T) {
	d := ios.New()
	if d.Platform() != "ios" {
		t.Fatal(d.Platform())
	}

	if runtime.GOOS == "darwin" {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		if _, _, err := d.ReadTree(ctx, "test"); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}

		if err := d.Key(t.Context(), "test", "back"); err == nil {
			t.Fatal("accepted Android-only key")
		}

		return
	}

	sims, err := d.ListSimulators(t.Context())
	if err != nil || sims != nil {
		t.Fatal(sims, err)
	}

	if _, err := d.Boot(t.Context(), "test", true); err == nil || err.Error() != "iOS Simulator requires macOS" {
		t.Fatal(err)
	}
}
