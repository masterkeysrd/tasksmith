package imgutils_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/imgutils"
)

func sampleImage(t *testing.T) []byte {
	t.Helper()

	src := image.NewGray(image.Rect(0, 0, 12, 8))
	src.SetGray(4, 2, color.Gray{Y: 200})

	var buf bytes.Buffer

	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

func checkImage(t *testing.T, got imgutils.Processed, format string, size, native image.Point) image.Image {
	t.Helper()

	img, encoding, err := image.Decode(bytes.NewReader(got.Data))
	if err != nil {
		t.Fatal(err)
	}

	if encoding != format ||
		got.MIMEType != "image/"+format ||
		img.Bounds().Size() != size ||
		image.Pt(got.Width, got.Height) != size ||
		image.Pt(got.NativeWidth, got.NativeHeight) != native ||
		got.Scale != float64(size.X)/float64(native.X) {
		t.Fatalf("unexpected %s image %v with metadata %+v", encoding, img.Bounds(), got)
	}

	return img
}

func TestDownscale(t *testing.T) {
	data := sampleImage(t)
	native := image.Pt(12, 8)

	for _, limit := range []int{-1, 0, 12, 30} {
		got, err := imgutils.Downscale(data, "", limit)
		if err != nil {
			t.Fatal(err)
		}

		checkImage(t, got, "png", native, native)
	}

	got, err := imgutils.Downscale(data, "jpeg", 6)
	if err != nil {
		t.Fatal(err)
	}

	checkImage(t, got, "jpeg", image.Pt(6, 4), native)

	converted, err := imgutils.Downscale(got.Data, "png", 1)
	if err != nil {
		t.Fatal(err)
	}

	checkImage(t, converted, "png", image.Pt(1, 1), image.Pt(6, 4))
}

func TestCropRegion(t *testing.T) {
	data := sampleImage(t)
	native := image.Pt(8, 6)

	got, err := imgutils.CropRegion(data, "", [4]int{2, 1, 6, 4}, 0.5, 10)
	if err != nil {
		t.Fatal(err)
	}

	img := checkImage(t, got, "png", native, native)
	if pixel := color.GrayModel.Convert(img.At(0, 0)); pixel != (color.Gray{Y: 200}) {
		t.Fatalf("unexpected crop origin: %v", pixel)
	}

	got, err = imgutils.CropRegion(data, "jpeg", [4]int{4, 2, 12, 8}, 0, 4)
	if err != nil {
		t.Fatal(err)
	}

	checkImage(t, got, "jpeg", image.Pt(4, 3), native)
}

func TestCropRoundedEdges(t *testing.T) {
	data := sampleImage(t)

	thumb, err := imgutils.Downscale(data, "", 4)
	if err != nil {
		t.Fatal(err)
	}

	region := [4]int{0, 0, thumb.Width, thumb.Height}

	got, err := imgutils.CropRegion(data, "", region, thumb.Scale, 0)
	if err != nil {
		t.Fatal(err)
	}

	checkImage(t, got, "png", image.Pt(12, 8), image.Pt(12, 8))
}

func TestInvalidImages(t *testing.T) {
	data := sampleImage(t)

	if _, err := imgutils.Downscale(nil, "", 0); err == nil {
		t.Fatal("accepted invalid data")
	}

	if _, err := imgutils.Downscale(data, "gif", 0); err == nil {
		t.Fatal("accepted invalid format")
	}

	for _, region := range [][4]int{
		{-1, 0, 1, 1},
		{2, 0, 1, 1},
		{0, 2, 1, 2},
		{0, 0, 7, 4},
		{0, 0, 6, 5},
	} {
		if _, err := imgutils.CropRegion(data, "", region, 0.5, 0); err == nil {
			t.Errorf("accepted invalid region %v", region)
		}
	}

	for _, scale := range []float64{-1, math.NaN(), math.Inf(1)} {
		if _, err := imgutils.CropRegion(data, "", [4]int{0, 0, 1, 1}, scale, 0); err == nil {
			t.Errorf("accepted invalid scale %g", scale)
		}
	}
}
