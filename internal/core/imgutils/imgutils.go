package imgutils

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math"

	"golang.org/x/image/draw"
)

type Format string

const (
	PNG  Format = "png"
	JPEG Format = "jpeg"
)

type Processed struct {
	Data         []byte
	MIMEType     string
	Width        int
	Height       int
	NativeWidth  int
	NativeHeight int
	Scale        float64
}

func decodeImage(data []byte) (image.Image, error) {
	src, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}

	if Format(format) != PNG && Format(format) != JPEG {
		return nil, fmt.Errorf("unsupported image format %q", format)
	}

	return src, nil
}

func Downscale(data []byte, format string, maxWidth int) (Processed, error) {
	src, err := decodeImage(data)
	if err != nil {
		return Processed{}, err
	}

	return process(src, src.Bounds(), Format(format), maxWidth)
}

func CropRegion(data []byte, format string, region [4]int, coordScale float64, maxWidth int) (Processed, error) {
	if coordScale == 0 {
		coordScale = 1
	}

	if coordScale < 0 ||
		math.IsNaN(coordScale) ||
		math.IsInf(coordScale, 0) {
		return Processed{}, fmt.Errorf("invalid coordinate scale %g", coordScale)
	}

	if region[0] >= region[2] || region[1] >= region[3] {
		return Processed{}, fmt.Errorf("empty or reversed crop region %v", region)
	}

	src, err := decodeImage(data)
	if err != nil {
		return Processed{}, err
	}

	bounds := src.Bounds()
	limits := [2]int{bounds.Dx(), bounds.Dy()}

	var native [4]int

	for i, coord := range region {
		limit := limits[i%2]
		edge := max(1, math.Round(float64(limit)*coordScale))

		if coord < 0 || float64(coord) > edge {
			return Processed{}, fmt.Errorf("crop region %v outside %v at scale %g", region, bounds, coordScale)
		}

		if float64(coord) == edge {
			native[i] = limit
		} else {
			native[i] = int(math.Round(float64(coord) / coordScale))
		}
	}

	rect := image.Rect(native[0], native[1], native[2], native[3])
	if rect.Empty() {
		return Processed{}, fmt.Errorf("crop region %v maps to an empty rectangle", region)
	}

	return process(src, rect, Format(format), maxWidth)
}

func process(src image.Image, rect image.Rectangle, format Format, maxWidth int) (Processed, error) {
	if format == "" {
		format = PNG
	}

	if format != PNG && format != JPEG {
		return Processed{}, fmt.Errorf("unsupported output format %q: expected png or jpeg", format)
	}

	width := rect.Dx()
	if maxWidth > 0 {
		width = min(width, maxWidth)
	}

	scale := float64(width) / float64(rect.Dx())
	height := max(1, int(math.Round(float64(rect.Dy())*scale)))

	if width < rect.Dx() {
		dst := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, rect, draw.Src, nil)
		src = dst
	} else if rect != src.Bounds() {
		dst := image.NewNRGBA(image.Rect(0, 0, width, height))
		draw.Draw(dst, dst.Bounds(), src, rect.Min, draw.Src)
		src = dst
	}

	var buf bytes.Buffer

	var err error
	if format == JPEG {
		err = jpeg.Encode(&buf, src, &jpeg.Options{Quality: 85})
	} else {
		err = png.Encode(&buf, src)
	}

	if err != nil {
		return Processed{}, fmt.Errorf("encode %s image: %w", format, err)
	}

	return Processed{
		Data:         buf.Bytes(),
		MIMEType:     "image/" + string(format),
		Width:        width,
		Height:       height,
		NativeWidth:  rect.Dx(),
		NativeHeight: rect.Dy(),
		Scale:        scale,
	}, nil
}
