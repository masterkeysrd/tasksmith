package computer

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type options struct {
	display  string
	maxWidth int
	lockPath string
}

// Spec describes the built-in desktop control MCP server.
func Spec() mcpserver.ServerSpec {
	return mcpserver.ServerSpec{
		Name:        "computer",
		Description: "Observe and control the host desktop via OS accessibility, screenshots, and guarded input",
		Run:         Run,
	}
}

// Run starts the built-in computer MCP server over transport using osdrive.
func Run(ctx context.Context, args []string, transport mcp.Transport) error {
	return RunWithDriver(ctx, args, transport, newOSDriveDriver(), defaultHostLockPath())
}

// RunWithDriver starts the computer MCP server with a supplied Driver and lock path.
func RunWithDriver(
	ctx context.Context,
	args []string,
	transport mcp.Transport,
	drv Driver,
	lockPath string,
) error {
	var cfg options
	flags := flag.NewFlagSet("tasksmith mcp serve computer", flag.ContinueOnError)
	flags.StringVar(&cfg.display, "display", "", "target display ID (default primary)")
	flags.IntVar(&cfg.maxWidth, "max-width", 1280, "maximum screenshot width")

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}

		return err
	}

	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	if cfg.maxWidth <= 0 {
		return errors.New("max-width must be positive")
	}

	cfg.lockPath = lockPath

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	c := &computer{
		options: cfg,
		driver:  drv,
		refs:    make(map[string]refEntry),
	}

	server := mcp.NewServer(&mcp.Implementation{Name: "computer", Version: "1.0.0"}, nil)
	c.register(ctx, server)

	err := server.Run(ctx, transport)
	stop()

	c.mu.Lock()
	defer c.mu.Unlock()

	if lockErr := releaseHostLock(c.hostLock); lockErr != nil {
		err = errors.Join(err, lockErr)
	}
	c.hostLock = nil

	return err
}

type computer struct {
	options
	mu       sync.Mutex
	driver   Driver
	hostLock *os.File
	shot     shotState
	refs     map[string]refEntry
	nextRef  uint64
}

func registerTool[Input any](
	lifetime context.Context,
	server *mcp.Server,
	c *computer,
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

		c.mu.Lock()
		defer c.mu.Unlock()

		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}

		result, err := handle(ctx, input)

		return result, nil, err
	})
}

func (c *computer) register(lifetime context.Context, server *mcp.Server) {
	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "status",
		InputSchema: statusSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Report OS, displays, permission readiness, and host lock state",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, c.handleStatus)

	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "list_windows",
		InputSchema: inputSchema[listWindowsInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "List visible desktop windows",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, c.handleListWindows)

	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "read_window",
		InputSchema: readWindowSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Read the OS accessibility tree of a window with [eN] refs",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, c.handleReadWindow)

	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "screenshot",
		InputSchema: screenshotSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Capture a display or window screenshot",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, c.handleScreenshot)

	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "zoom",
		InputSchema: inputSchema[zoomInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Crop a native-resolution region from the active screenshot",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, c.handleZoom)

	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "focus_window",
		InputSchema: inputSchema[focusWindowInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Focus and raise a desktop window",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, c.handleFocusWindow)

	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "click",
		InputSchema: clickSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Click a ref or screenshot coordinate",
			ReadOnlyHint:    false,
			DestructiveHint: new(true),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, c.handleClick)

	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "move",
		InputSchema: inputSchema[moveInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Move the pointer to a ref or screenshot coordinate",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, c.handleMove)

	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "drag",
		InputSchema: inputSchema[dragInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Drag between two refs or screenshot coordinates",
			ReadOnlyHint:    false,
			DestructiveHint: new(true),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, c.handleDrag)

	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "type",
		InputSchema: inputSchema[typeInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Type text into the focused control",
			ReadOnlyHint:    false,
			DestructiveHint: new(true),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, c.handleType)

	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "key",
		InputSchema: keySchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Press a key or keyboard shortcut",
			ReadOnlyHint:    false,
			DestructiveHint: new(true),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, c.handleKey)

	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "scroll",
		InputSchema: scrollSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Scroll at a ref, coordinate, or active window center",
			ReadOnlyHint:    false,
			DestructiveHint: new(true),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, c.handleScroll)

	registerTool(lifetime, server, c, &mcp.Tool{
		Name:        "wait",
		InputSchema: waitSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Wait for a fixed duration in milliseconds",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, c.handleWait)
}
