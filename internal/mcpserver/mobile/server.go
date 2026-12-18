package mobile

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/android"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/ios"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type options struct {
	headless, diagnostics bool
	platform, device      string
	maxWidth              int
	adbPath, emulatorPath string
}

func Spec() mcpserver.ServerSpec {
	return mcpserver.ServerSpec{
		Name:        "mobile",
		Description: "Control local iOS Simulators and Android Emulators",
		Run:         Run,
		Flags: []mcpserver.FlagSpec{
			{
				Name:        "headless",
				Description: "Boot Android emulators headless and avoid opening Simulator.app",
			},
			{
				Name:        "enable-diagnostics",
				Description: "Enable read_diagnostics for sanitized device logs and crash reports",
			},
		},
	}
}

func Run(ctx context.Context, args []string, transport mcp.Transport) error {
	return RunWithDrivers(ctx, args, transport)
}

func RunWithDrivers(ctx context.Context, args []string, transport mcp.Transport, drivers ...driver.Driver) error {
	var cfg options
	flags := flag.NewFlagSet("tasksmith mcp serve mobile", flag.ContinueOnError)
	flags.BoolVar(&cfg.headless, "headless", false, "boot without UI")
	flags.StringVar(&cfg.platform, "platform", "auto", "auto, ios or android")
	flags.StringVar(&cfg.device, "device", "", "pin simulator ID or name")
	flags.IntVar(&cfg.maxWidth, "max-image-width", 1280, "maximum screenshot width")
	flags.StringVar(&cfg.adbPath, "adb-path", "", "adb executable")
	flags.StringVar(&cfg.emulatorPath, "emulator-path", "", "Android emulator executable")
	flags.BoolVar(&cfg.diagnostics, "enable-diagnostics", false, "enable read_diagnostics")

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}

		return err
	}

	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	switch cfg.platform {
	case "auto", "android", "ios":
	default:
		return fmt.Errorf("invalid platform %q: expected auto, ios or android", cfg.platform)
	}

	if cfg.maxWidth <= 0 {
		return errors.New("max-image-width must be positive")
	}

	if len(drivers) == 0 {
		drivers = []driver.Driver{ios.New(), android.New(cfg.adbPath, cfg.emulatorPath)}
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	m := &mobile{
		options: cfg,
		drivers: drivers,
		devices: make(map[string]*device),
		owned:   make(map[string]*device),
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "mobile", Version: "1.0.0"}, nil)
	m.register(ctx, server)
	err := server.Run(ctx, transport)
	stop()
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, d := range m.owned {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err = errors.Join(err, driver.ShutdownOwned(cleanup, d.driver, d.Simulator))
		cancel()
	}

	return err
}

type mobile struct {
	options
	mu             sync.Mutex
	drivers        []driver.Driver
	devices, owned map[string]*device
	active         string
	nextRef        uint64
}

func registerTool[Input any](
	lifetime context.Context,
	server *mcp.Server,
	m *mobile,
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

		m.mu.Lock()
		defer m.mu.Unlock()

		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}

		result, err := handle(ctx, input)

		return result, nil, err
	})
}

func (m *mobile) register(lifetime context.Context, server *mcp.Server) {
	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "list_simulators",
		InputSchema: listSimulatorsSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "List local simulators and emulators",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, m.handleListSimulators)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "simulator",
		InputSchema: simulatorSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Boot, select or shut down a simulator",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(false),
		},
	}, m.handleSimulator)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "app",
		InputSchema: appSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "List, inspect, launch, terminate or clear apps",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, m.handleApp)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "install_app",
		InputSchema: installAppSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Install or uninstall an app",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, m.handleInstallApp)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "open_url",
		InputSchema: inputSchema[openURLInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Open a web URL or app deep link",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, m.handleOpenURL)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "read_screen",
		InputSchema: readScreenSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Read the accessibility tree and refresh element refs",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, m.handleReadScreen)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "find",
		InputSchema: inputSchema[findInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Find up to 20 elements and refresh refs",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, m.handleFind)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "screenshot",
		InputSchema: screenshotSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Capture the screen or an element",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, m.handleScreenshot)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "zoom",
		InputSchema: zoomSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Crop full resolution using screenshot pixels [x0,y0,x1,y1]",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, m.handleZoom)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "tap",
		InputSchema: tapSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Tap an element or logical coordinates",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, m.handleTap)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "swipe",
		InputSchema: swipeSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Swipe by direction or between logical targets",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, m.handleSwipe)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "type",
		InputSchema: inputSchema[typeInput](),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Type into a ref or the focused field",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, m.handleType)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "key",
		InputSchema: keySchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Press a device key",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		},
	}, m.handleKey)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "wait",
		InputSchema: waitSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Wait for text, disappearance or a duration",
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, m.handleWait)

	registerTool(lifetime, server, m, &mcp.Tool{
		Name:        "device_state",
		InputSchema: deviceStateSchema(),
		Annotations: &mcp.ToolAnnotations{
			Title:           "Update simulator settings",
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		},
	}, m.handleDeviceState)

	if m.diagnostics {
		registerTool(lifetime, server, m, &mcp.Tool{
			Name:        "read_diagnostics",
			InputSchema: readDiagnosticsSchema(),
			Annotations: &mcp.ToolAnnotations{
				Title:           "Read recent sanitized logs or crash reports",
				ReadOnlyHint:    true,
				DestructiveHint: new(false),
				IdempotentHint:  true,
				OpenWorldHint:   new(false),
			},
		}, m.handleReadDiagnostics)
	}
}
