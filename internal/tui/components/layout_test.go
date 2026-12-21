package components_test

import (
	"testing"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestPickerMaxVisible(t *testing.T) {
	tests := []struct {
		name       string
		height     int
		fullscreen bool
		want       int
	}{
		{name: "inline unknown height", height: 0, fullscreen: false, want: components.DefaultPickerMaxVisible},
		{name: "inline tall terminal", height: 60, fullscreen: false, want: components.DefaultPickerMaxVisible},
		{name: "fullscreen unknown height", height: 0, fullscreen: true, want: components.DefaultPickerMaxVisible},
		{name: "fullscreen 24 rows", height: 24, fullscreen: true, want: 8},
		{name: "fullscreen 30 rows", height: 30, fullscreen: true, want: 10},
		{name: "fullscreen 40 rows", height: 40, fullscreen: true, want: 15},
		{name: "fullscreen 60 rows capped", height: 60, fullscreen: true, want: 16},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := components.PickerMaxVisible(tc.height, tc.fullscreen); got != tc.want {
				t.Fatalf("PickerMaxVisible(%d, %v) = %d, want %d", tc.height, tc.fullscreen, got, tc.want)
			}
		})
	}
}

func TestInspectorMaxHeight(t *testing.T) {
	tests := []struct {
		name       string
		height     int
		fullscreen bool
		fallback   int
		inlineMax  int
		want       int
	}{
		{name: "inline unknown", height: 0, fullscreen: false, fallback: 18, inlineMax: 28, want: 18},
		{name: "inline short", height: 12, fullscreen: false, fallback: 18, inlineMax: 28, want: 6},
		{name: "inline tall capped", height: 60, fullscreen: false, fallback: 18, inlineMax: 28, want: 28},
		{name: "fullscreen unknown", height: 0, fullscreen: true, fallback: 18, inlineMax: 28, want: 18},
		{name: "fullscreen 24 rows", height: 24, fullscreen: true, fallback: 18, inlineMax: 28, want: 16},
		{name: "fullscreen 40 rows", height: 40, fullscreen: true, fallback: 18, inlineMax: 28, want: 28},
		{name: "fullscreen 50 rows", height: 50, fullscreen: true, fallback: 18, inlineMax: 28, want: 35},
		{name: "fullscreen 60 rows", height: 60, fullscreen: true, fallback: 18, inlineMax: 28, want: 42},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := components.InspectorMaxHeight(tc.height, tc.fullscreen, tc.fallback, tc.inlineMax)
			if got != tc.want {
				t.Fatalf(
					"InspectorMaxHeight(%d, %v, %d, %d) = %d, want %d",
					tc.height, tc.fullscreen, tc.fallback, tc.inlineMax, got, tc.want,
				)
			}
		})
	}
}

func TestFullscreenContext(t *testing.T) {
	probe := kx.FC("FullscreenProbe", func(_ kx.NoProps) kx.Node {
		if components.UseFullscreen() {
			return kx.Text("fullscreen")
		}

		return kx.Text("inline")
	})

	if got := testutils.Render(t, probe(), 20, 4); got != "inline" {
		t.Fatalf("default UseFullscreen() rendered %q, want inline", got)
	}

	if got := testutils.Render(t, components.FullscreenCtx.Provider(true, probe()), 20, 4); got != "fullscreen" {
		t.Fatalf("provided UseFullscreen() rendered %q, want fullscreen", got)
	}
}
