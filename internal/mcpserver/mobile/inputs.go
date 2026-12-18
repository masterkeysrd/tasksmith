package mobile

import (
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
)

func inputSchema[T any]() *jsonschema.Schema {
	schema, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}

	for _, property := range schema.Properties {
		if len(property.Types) == 2 && property.Types[0] == "null" {
			property.Type = property.Types[1]
			property.Types = nil
		}
	}

	return schema
}

func numberRange(field *jsonschema.Schema, minimum, maximum float64) {
	field.Minimum = &minimum
	field.Maximum = &maximum
}

type listSimulatorsInput struct{}

func listSimulatorsSchema() *jsonschema.Schema {
	schema := inputSchema[listSimulatorsInput]()
	schema.Properties = make(map[string]*jsonschema.Schema)

	return schema
}

type simulatorInput struct {
	Action   string `json:"action" jsonschema:"Simulator lifecycle operation."`
	DeviceID string `json:"device_id,omitempty" jsonschema:"Simulator ID or emulator serial."`
	Name     string `json:"name,omitempty" jsonschema:"Simulator or AVD name."`
	Platform string `json:"platform,omitempty" jsonschema:"Restrict to this platform."`
}

func simulatorSchema() *jsonschema.Schema {
	schema := inputSchema[simulatorInput]()
	schema.Properties["action"].Enum = []any{"boot", "shutdown", "select"}
	schema.Properties["platform"].Enum = []any{"android", "ios"}

	return schema
}

type appInput struct {
	DeviceID string            `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	Action   string            `json:"action" jsonschema:"Application operation."`
	AppID    string            `json:"app_id,omitempty" jsonschema:"Bundle or package ID."`
	Relaunch bool              `json:"relaunch,omitempty" jsonschema:"Terminate before launching."`
	Args     []string          `json:"args,omitempty" jsonschema:"Launch arguments."`
	Env      map[string]string `json:"env,omitempty" jsonschema:"Launch environment."`
}

func appSchema() *jsonschema.Schema {
	schema := inputSchema[appInput]()
	schema.Properties["action"].Enum = []any{"list", "foreground", "launch", "terminate", "clear_data"}

	return schema
}

type installAppInput struct {
	DeviceID string `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	Action   string `json:"action" jsonschema:"Installation operation."`
	Path     string `json:"path,omitempty" jsonschema:"Local app file or bundle to install."`
	AppID    string `json:"app_id,omitempty" jsonschema:"Bundle or package ID to uninstall."`
}

func installAppSchema() *jsonschema.Schema {
	schema := inputSchema[installAppInput]()
	schema.Properties["action"].Enum = []any{"install", "uninstall"}

	return schema
}

type openURLInput struct {
	DeviceID string `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	URL      string `json:"url" jsonschema:"Web URL or application deep link."`
}

type readScreenInput struct {
	DeviceID string `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	Filter   string `json:"filter,omitempty" jsonschema:"Which accessibility tree elements to include."`
	Depth    int    `json:"depth,omitempty" jsonschema:"Maximum tree depth; defaults to 15."`
	Ref      string `json:"ref,omitempty" jsonschema:"Element ref at which to start the tree."`
}

func readScreenSchema() *jsonschema.Schema {
	schema := inputSchema[readScreenInput]()
	schema.Properties["filter"].Enum = []any{"interactive", "visible", "all"}
	schema.Properties["depth"].Minimum = new(1.0)

	return schema
}

type findInput struct {
	DeviceID string `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	Query    string `json:"query" jsonschema:"Search terms to match against accessible elements."`
}

type screenshotInput struct {
	DeviceID string `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	Ref      string `json:"ref,omitempty" jsonschema:"Capture only the referenced element."`
	Format   string `json:"format,omitempty" jsonschema:"Image encoding; defaults to png."`
}

func screenshotSchema() *jsonschema.Schema {
	schema := inputSchema[screenshotInput]()
	schema.Properties["format"].Enum = []any{"png", "jpeg"}

	return schema
}

type zoomInput struct {
	DeviceID string `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	Region   [4]int `json:"region" jsonschema:"Crop bounds [x0, y0, x1, y1] in screenshot pixels."`
}

func zoomSchema() *jsonschema.Schema {
	schema := inputSchema[zoomInput]()
	schema.Properties["region"].Items.Minimum = new(0.0)

	return schema
}

type tapInput struct {
	DeviceID string   `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	Ref      string   `json:"ref,omitempty" jsonschema:"Element to tap instead of using coordinates."`
	X        *float64 `json:"x,omitempty" jsonschema:"Horizontal coordinate in logical units."`
	Y        *float64 `json:"y,omitempty" jsonschema:"Vertical coordinate in logical units."`
	Hold     int      `json:"hold_ms,omitempty" jsonschema:"Long press duration in milliseconds."`
	Clicks   int      `json:"clicks,omitempty" jsonschema:"Number of consecutive clicks; defaults to one."`
}

func tapSchema() *jsonschema.Schema {
	schema := inputSchema[tapInput]()
	numberRange(schema.Properties["hold_ms"], 0, 10000)
	numberRange(schema.Properties["clicks"], 1, 3)

	return schema
}

type swipeInput struct {
	DeviceID  string   `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	FromRef   string   `json:"from_ref,omitempty" jsonschema:"Element where the swipe starts."`
	FromX     *float64 `json:"from_x,omitempty" jsonschema:"Starting horizontal coordinate in logical units."`
	FromY     *float64 `json:"from_y,omitempty" jsonschema:"Starting vertical coordinate in logical units."`
	ToRef     string   `json:"to_ref,omitempty" jsonschema:"Element where the swipe ends."`
	ToX       *float64 `json:"to_x,omitempty" jsonschema:"Ending horizontal coordinate in logical units."`
	ToY       *float64 `json:"to_y,omitempty" jsonschema:"Ending vertical coordinate in logical units."`
	Direction string   `json:"direction,omitempty" jsonschema:"Swipe direction instead of endpoints."`
	Distance  float64  `json:"distance,omitempty" jsonschema:"Fraction of screen to traverse."`
	Duration  int      `json:"duration_ms,omitempty" jsonschema:"Swipe duration in milliseconds."`
}

func swipeSchema() *jsonschema.Schema {
	schema := inputSchema[swipeInput]()
	schema.Properties["direction"].Enum = []any{"up", "down", "left", "right"}
	numberRange(schema.Properties["duration_ms"], 50, 5000)
	numberRange(schema.Properties["distance"], 0.1, 1)

	return schema
}

type typeInput struct {
	DeviceID string `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	Text     string `json:"text" jsonschema:"Text to insert."`
	Ref      string `json:"ref,omitempty" jsonschema:"Field to focus before typing."`
	Clear    bool   `json:"clear,omitempty" jsonschema:"Clear the field before typing."`
	Submit   bool   `json:"submit,omitempty" jsonschema:"Press Enter after typing."`
}

type keyInput struct {
	DeviceID string `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	Key      string `json:"key" jsonschema:"Device key to press."`
	Repeat   int    `json:"repeat,omitempty" jsonschema:"Number of key presses."`
}

func keySchema() *jsonschema.Schema {
	schema := inputSchema[keyInput]()
	schema.Properties["key"].Enum = []any{
		"home", "back", "enter", "backspace", "tab", "escape", "lock", "volume_up", "volume_down", "shake",
	}
	numberRange(schema.Properties["repeat"], 1, 100)

	return schema
}

type deviceStateInput struct {
	DeviceID string `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	driver.DeviceStatePatch
}

func deviceStateSchema() *jsonschema.Schema {
	schema := inputSchema[deviceStateInput]()
	schema.Properties["orientation"].Enum = []any{"portrait", "landscape"}
	schema.Properties["appearance"].Enum = []any{"light", "dark"}
	schema.Properties["permission"].Properties["state"].Enum = []any{"grant", "revoke", "reset"}
	location := schema.Properties["location"].Properties
	numberRange(location["lat"], -90, 90)
	numberRange(location["lon"], -180, 180)

	return schema
}

type waitInput struct {
	DeviceID string `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	Text     string `json:"text,omitempty" jsonschema:"Text that must appear on the screen."`
	TextGone string `json:"text_gone,omitempty" jsonschema:"Text that must disappear from the screen."`
	Duration int    `json:"duration_ms,omitempty" jsonschema:"Milliseconds to pause before checking text."`
	Timeout  int    `json:"timeout_ms,omitempty" jsonschema:"Maximum wait in milliseconds, after the pause."`
}

func waitSchema() *jsonschema.Schema {
	schema := inputSchema[waitInput]()
	numberRange(schema.Properties["duration_ms"], 0, 30000)
	numberRange(schema.Properties["timeout_ms"], 1, 30000)

	return schema
}

type readDiagnosticsInput struct {
	DeviceID string `json:"device_id,omitempty" jsonschema:"Target device; defaults to active."`
	AppID    string `json:"app_id,omitempty" jsonschema:"Restrict to this application."`
	Source   string `json:"source" jsonschema:"Event log to read."`
	Level    string `json:"level,omitempty" jsonschema:"Restrict results to this log level."`
	Filter   string `json:"filter,omitempty" jsonschema:"Case-insensitive text to match in events."`
	Clear    bool   `json:"clear,omitempty" jsonschema:"Clear the selected log after reading."`
	Limit    int    `json:"limit,omitempty" jsonschema:"Maximum events to return; defaults to 50."`
}

func readDiagnosticsSchema() *jsonschema.Schema {
	schema := inputSchema[readDiagnosticsInput]()
	schema.Properties["source"].Enum = []any{"logs", "crashes"}
	numberRange(schema.Properties["limit"], 1, 100)

	return schema
}
