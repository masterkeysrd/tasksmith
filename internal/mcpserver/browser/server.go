package browser

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func Spec() mcpserver.ServerSpec {
	return mcpserver.ServerSpec{
		Name:        "browser",
		Description: "Control Chrome, Chromium, Brave or Edge over CDP",
		Run:         Run,
		Flags: []mcpserver.FlagSpec{
			{
				Name:        "headless",
				Description: "Launch Chrome in headless mode",
			},
			{
				Name:        "enable-diagnostics",
				Description: "Enable read_diagnostics for sanitized console and network logs",
			},
			{
				Name:        "enable-eval",
				Description: "Enable eval to run JavaScript in page context",
				Destructive: true,
			},
			{
				Name:        "enable-uploads",
				Description: "Enable upload_file to attach local files to file inputs",
				Destructive: true,
			},
		},
	}
}

func Run(ctx context.Context, args []string, transport mcp.Transport) error {
	var cfg options
	flags := flag.NewFlagSet("tasksmith mcp serve browser", flag.ContinueOnError)
	flags.BoolVar(&cfg.headless, "headless", false, "launch Chrome in headless mode")
	flags.StringVar(&cfg.endpoint, "cdp-url", "", "attach to an existing HTTP or WebSocket CDP endpoint")
	flags.StringVar(&cfg.profile, "user-data-dir", "", "Chrome profile directory (default ephemeral)")
	flags.StringVar(&cfg.path, "chrome-path", "", "Chromium-family executable")
	viewport := flags.String("viewport", "1280x800", "initial CSS viewport WxH")
	flags.IntVar(&cfg.maxWidth, "max-image-width", 1280, "maximum screenshot width")
	flags.BoolVar(&cfg.diagnostics, "enable-diagnostics", false, "enable read_diagnostics")
	flags.BoolVar(&cfg.eval, "enable-eval", false, "enable page JavaScript evaluation")
	flags.BoolVar(&cfg.uploads, "enable-uploads", false, "enable local file uploads")

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}

		return err
	}

	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	widthText, heightText, _ := strings.Cut(*viewport, "x")
	width, widthErr := strconv.Atoi(widthText)
	height, heightErr := strconv.Atoi(heightText)

	if widthErr != nil ||
		heightErr != nil ||
		width <= 0 ||
		height <= 0 ||
		cfg.maxWidth <= 0 {
		return errors.New("expected positive WxH and max-image-width")
	}

	cfg.width = width
	cfg.height = height

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	b := &browser{options: cfg, pages: make(map[string]*page)}
	server := mcp.NewServer(&mcp.Implementation{Name: "browser", Version: "1.0.0"}, nil)
	b.register(ctx, server)
	err := server.Run(ctx, transport)
	stop()
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.chrome != nil {
		err = errors.Join(err, b.Close())
	}

	return err
}

func registerTool[Input any](
	lifetime context.Context,
	server *mcp.Server,
	b *browser,
	tool *mcp.Tool,
	handle func(context.Context, Input) (*mcp.CallToolResult, error),
) {
	tool.Description = tool.Annotations.Title

	mcp.AddTool(server, tool, func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		input Input,
	) (*mcp.CallToolResult, any, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()

		stop := context.AfterFunc(lifetime, cancel)
		defer stop()

		b.mu.Lock()
		defer b.mu.Unlock()

		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}

		result, err := handle(ctx, input)

		return result, nil, err
	})
}

func (b *browser) register(lifetime context.Context, server *mcp.Server) {
	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "navigate",
		InputSchema: navigateSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Navigate and wait for page readiness",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(true),
		},
	}, b.handleNavigate)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "list_tabs",
		InputSchema: listTabsSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "List page tabs",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, b.handleListTabs)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "tab",
		InputSchema: tabSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Create, switch or close a tab",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, b.handleTab)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "read_page",
		InputSchema: readPageSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Read the accessibility tree and refresh element refs",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, b.handleReadPage)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "get_page_text",
		InputSchema: inputSchema[getPageTextInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Read visible main content",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, b.handleGetPageText)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "find",
		InputSchema: inputSchema[findInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Find up to 20 elements and refresh refs",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, b.handleFind)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "screenshot",
		InputSchema: screenshotSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Capture a viewport, full page or element screenshot",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, b.handleScreenshot)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "zoom",
		InputSchema: zoomSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Crop full resolution using screenshot pixels [x0,y0,x1,y1]",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, b.handleZoom)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "click",
		InputSchema: clickSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Click an element ref or CSS coordinates",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, b.handleClick)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "hover",
		InputSchema: inputSchema[hoverInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Hover over an element or coordinates",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, b.handleHover)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "drag",
		InputSchema: inputSchema[dragInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Drag between refs or CSS coordinates",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, b.handleDrag)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "type",
		InputSchema: inputSchema[typeInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Type into a ref or the focused field",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, b.handleType)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "form_input",
		InputSchema: formSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Set a form control value",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(true),
		},
	}, b.handleFormInput)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "key",
		InputSchema: keySchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Press a key or chord",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, b.handleKey)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "scroll",
		InputSchema: scrollSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Scroll or reveal a ref",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(false),
		},
	}, b.handleScroll)

	registerTool(lifetime, server, b, &mcp.Tool{
		Name:        "wait",
		InputSchema: waitSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Wait for text, disappearance or a duration",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, b.handleWait)

	if b.diagnostics {
		registerTool(lifetime, server, b, &mcp.Tool{
			Name:        "read_diagnostics",
			InputSchema: readDiagnosticsSchema(),
			Annotations: &mcp.ToolAnnotations{
				Title:           "Read recent sanitized console or network events",
				ReadOnlyHint:    true,
				DestructiveHint: new(false),
				IdempotentHint:  true,
				OpenWorldHint:   new(false),
			},
		}, b.handleReadDiagnostics)
	}

	if b.eval {
		registerTool(lifetime, server, b, &mcp.Tool{
			Name:        "eval",
			InputSchema: evalSchema(),
			Annotations: &mcp.ToolAnnotations{
				Title:           "Evaluate JavaScript in the page",
				ReadOnlyHint:    false,
				DestructiveHint: new(true),
				IdempotentHint:  false,
				OpenWorldHint:   new(true),
			},
		}, b.handleEval)
	}

	if b.uploads {
		registerTool(lifetime, server, b, &mcp.Tool{
			Name:        "upload_file",
			InputSchema: uploadFileSchema(),
			Annotations: &mcp.ToolAnnotations{
				Title:           "Attach local files to a file input",
				ReadOnlyHint:    false,
				DestructiveHint: new(true),
				IdempotentHint:  false,
				OpenWorldHint:   new(true),
			},
		}, b.handleUploadFile)
	}
}
