package browser

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/imgutils"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (b *browser) ensureConnected(ctx context.Context) error {
	if b.chrome != nil {
		select {
		case <-b.chrome.done:
			for id := range b.pages {
				b.forget(id)
			}

			b.active = ""
			_ = b.chrome.Close()
			b.chrome = nil
		default:
		}
	}

	if b.chrome == nil {
		connection, err := connect(ctx, b.options)
		if err != nil {
			return err
		}

		settings := params{"discover": true}
		if err := connection.call(ctx, "", "Target.setDiscoverTargets", settings, nil); err != nil {
			return errors.Join(err, connection.Close())
		}

		b.chrome = connection
	}

	for id, page := range b.pages {
		if page.detached.Load() {
			b.forget(id)
		}
	}

	return nil
}

func (b *browser) pageForTab(ctx context.Context, tabID string) (*page, target, error) {
	if err := b.ensureConnected(ctx); err != nil {
		return nil, target{}, err
	}

	tab, err := b.state(ctx, tabID)
	if err != nil {
		return nil, target{}, err
	}

	page, err := b.attach(ctx, tab)

	return page, tab, err
}

func textResult(text string, err error) (*mcp.CallToolResult, error) {
	if err != nil {
		return nil, err
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: text},
		},
	}, nil
}

func (p *page) actionResult(ctx context.Context, text string, err error) (*mcp.CallToolResult, error) {
	if err != nil {
		return nil, err
	}

	current, err := p.owner.state(ctx, p.id)
	if err != nil {
		return nil, err
	}

	return textResult(text+"\n"+current.footer(), nil)
}

func (b *browser) handleNavigate(ctx context.Context, input navigateInput) (*mcp.CallToolResult, error) {
	if input.URL != "" ||
		input.Action == "" ||
		input.Action == "goto" {
		if _, err := validateURL(input.URL); err != nil {
			return nil, err
		}
	}

	ctx, cancel := context.WithTimeout(ctx, time.Duration(cmp.Or(input.Timeout, 30000))*time.Millisecond)
	defer cancel()

	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	text, err := page.navigate(ctx, input)

	return page.actionResult(ctx, text, err)
}

func (b *browser) handleListTabs(ctx context.Context, _ listTabsInput) (*mcp.CallToolResult, error) {
	if err := b.ensureConnected(ctx); err != nil {
		return nil, err
	}

	return textResult(b.tabs(ctx, tabInput{}))
}

func (b *browser) handleTab(ctx context.Context, input tabInput) (*mcp.CallToolResult, error) {
	if input.URL != "" {
		if _, err := validateURL(input.URL); err != nil {
			return nil, err
		}
	}

	if err := b.ensureConnected(ctx); err != nil {
		return nil, err
	}

	return textResult(b.tabs(ctx, input))
}

func (b *browser) handleReadPage(ctx context.Context, input readPageInput) (*mcp.CallToolResult, error) {
	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	return textResult(page.tree(ctx, input.Filter, input.Ref, "", cmp.Or(input.Depth, 15)))
}

func (b *browser) handleGetPageText(ctx context.Context, input getPageTextInput) (*mcp.CallToolResult, error) {
	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	return textResult(page.pageText(ctx))
}

func (b *browser) handleFind(ctx context.Context, input findInput) (*mcp.CallToolResult, error) {
	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(input.Query) == "" {
		return nil, errors.New("query must not be blank")
	}

	return textResult(page.tree(ctx, "visible", "", input.Query, 1<<30))
}

func imageResult(image imgutils.Processed, url string) *mcp.CallToolResult {
	metadata := fmt.Sprintf(
		"%dx%d native=%dx%d scale=%g %s",
		image.Width,
		image.Height,
		image.NativeWidth,
		image.NativeHeight,
		image.Scale,
		url,
	)

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: metadata},
			&mcp.ImageContent{Data: image.Data, MIMEType: image.MIMEType},
		},
	}
}

func (b *browser) handleScreenshot(ctx context.Context, input screenshotInput) (*mcp.CallToolResult, error) {
	page, tab, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	format := cmp.Or(input.Format, "png")
	generation := page.document.Load()

	data, err := page.capture(ctx, input.Ref, format, input.Full)
	if err != nil {
		return nil, err
	}

	image, err := imgutils.Downscale(data, format, b.maxWidth)
	if err != nil {
		return nil, err
	}

	page.scale = image.Scale
	page.shotGeneration = generation

	return imageResult(image, tab.URL), nil
}

func (b *browser) handleZoom(ctx context.Context, input zoomInput) (*mcp.CallToolResult, error) {
	page, tab, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	settings := params{"format": "png"}
	scale := 1.0

	if page.shotGeneration == page.document.Load() && page.scale != 0 {
		scale = page.scale
		if page.clip != nil {
			settings["clip"] = page.clip
			settings["captureBeyondViewport"] = true
		}
	}

	var screenshot struct{ Data []byte }
	if err := page.call(ctx, "Page.captureScreenshot", settings, &screenshot); err != nil {
		return nil, err
	}

	image, err := imgutils.CropRegion(screenshot.Data, "png", input.Region, scale, 0)
	if err != nil {
		return nil, err
	}

	return imageResult(image, tab.URL), nil
}

func (b *browser) handleClick(ctx context.Context, input clickInput) (*mcp.CallToolResult, error) {
	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	text, err := page.click(ctx, input)

	return page.actionResult(ctx, text, err)
}

func (b *browser) handleHover(ctx context.Context, input hoverInput) (*mcp.CallToolResult, error) {
	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	text, err := page.hover(ctx, input)

	return page.actionResult(ctx, text, err)
}

func (b *browser) handleDrag(ctx context.Context, input dragInput) (*mcp.CallToolResult, error) {
	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	text, err := page.drag(ctx, input)

	return page.actionResult(ctx, text, err)
}

func (b *browser) handleType(ctx context.Context, input typeInput) (*mcp.CallToolResult, error) {
	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	text, err := page.typeText(ctx, input)

	return page.actionResult(ctx, text, err)
}

func (b *browser) handleFormInput(ctx context.Context, input formInput) (*mcp.CallToolResult, error) {
	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	text, err := page.form(ctx, input.Ref, input.Value)

	return page.actionResult(ctx, text, err)
}

func (b *browser) handleKey(ctx context.Context, input keyInput) (*mcp.CallToolResult, error) {
	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	for range cmp.Or(input.Repeat, 1) {
		if err := page.key(ctx, input.Key, input.Hold); err != nil {
			return nil, err
		}
	}

	return page.actionResult(ctx, "pressed "+input.Key, nil)
}

func (b *browser) handleScroll(ctx context.Context, input scrollInput) (*mcp.CallToolResult, error) {
	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	text, err := page.scroll(ctx, input)

	return page.actionResult(ctx, text, err)
}

func (b *browser) handleWait(ctx context.Context, input waitInput) (*mcp.CallToolResult, error) {
	if input.Timeout != 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, time.Duration(input.Timeout)*time.Millisecond)
		defer cancel()
	}

	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	return textResult(page.wait(ctx, input))
}

func (b *browser) handleReadDiagnostics(ctx context.Context, input readDiagnosticsInput) (*mcp.CallToolResult, error) {
	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	text := page.logs.read(input.Source, input.Level, input.Filter, input.Clear, cmp.Or(input.Limit, 50))

	return textResult(text, nil)
}

func (b *browser) handleEval(ctx context.Context, input evalInput) (*mcp.CallToolResult, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cmp.Or(input.Timeout, 30000))*time.Millisecond)
	defer cancel()

	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	value, err := page.evaluate(ctx, input.Expression)

	return page.actionResult(ctx, value.String(), err)
}

func (b *browser) handleUploadFile(ctx context.Context, input uploadFileInput) (*mcp.CallToolResult, error) {
	page, _, err := b.pageForTab(ctx, input.TabID)
	if err != nil {
		return nil, err
	}

	text, err := page.upload(ctx, input)

	return page.actionResult(ctx, text, err)
}
