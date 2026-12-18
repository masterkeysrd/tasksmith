package mobile

import (
	"cmp"
	"context"
	"fmt"
	"math"

	"github.com/masterkeysrd/tasksmith/internal/core/imgutils"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type screenshot struct {
	generation uint64
	size       driver.ScreenSize
	scale      float64
	clip       *driver.Rect
}

func clipImage(data []byte, size driver.ScreenSize, clip *driver.Rect) ([]byte, error) {
	if clip == nil {
		return data, nil
	}

	region := [4]int{
		max(0, int(math.Floor(clip.X*size.Scale))),
		max(0, int(math.Floor(clip.Y*size.Scale))),
		min(size.PixelWidth, int(math.Ceil((clip.X+clip.Width)*size.Scale))),
		min(size.PixelHeight, int(math.Ceil((clip.Y+clip.Height)*size.Scale))),
	}
	image, err := imgutils.CropRegion(data, "png", region, 1, 0)

	return image.Data, err
}

func (d *device) imageResult(image imgutils.Processed, size driver.ScreenSize) *mcp.CallToolResult {
	metadata := fmt.Sprintf("%dx%d logical=%gx%g native=%dx%d scale=%g [%s %s]",
		image.Width, image.Height,
		size.Width, size.Height,
		image.NativeWidth, image.NativeHeight,
		image.Scale, d.Platform, d.Name,
	)

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: metadata},
			&mcp.ImageContent{Data: image.Data, MIMEType: image.MIMEType},
		},
	}
}

func (m *mobile) handleScreenshot(ctx context.Context, in screenshotInput) (*mcp.CallToolResult, error) {
	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}

	var clip *driver.Rect

	if in.Ref != "" {
		r, err := d.resolve(ctx, in.Ref)
		if err != nil {
			return nil, err
		}
		clip = &r.node.Frame
	}

	data, size, err := d.driver.Screenshot(ctx, d.ID)
	if err != nil {
		return nil, err
	}

	data, err = clipImage(data, size, clip)
	if err != nil {
		return nil, err
	}

	image, err := imgutils.Downscale(data, cmp.Or(in.Format, "png"), m.maxWidth)
	if err != nil {
		return nil, err
	}
	d.shot = screenshot{
		generation: d.generation,
		size:       size,
		scale:      image.Scale,
		clip:       clip,
	}

	return d.imageResult(image, size), nil
}

func (m *mobile) handleZoom(ctx context.Context, in zoomInput) (*mcp.CallToolResult, error) {
	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}

	data, size, err := d.driver.Screenshot(ctx, d.ID)
	if err != nil {
		return nil, err
	}

	scale := 1.0
	if d.shot.generation == d.generation && d.shot.size == size {
		scale = d.shot.scale

		data, err = clipImage(data, size, d.shot.clip)
		if err != nil {
			return nil, err
		}
	}

	image, err := imgutils.CropRegion(data, "png", in.Region, scale, 0)
	if err != nil {
		return nil, err
	}

	return d.imageResult(image, size), nil
}
