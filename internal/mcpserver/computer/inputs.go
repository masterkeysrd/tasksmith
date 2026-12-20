package computer

import "github.com/google/jsonschema-go/jsonschema"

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

type statusInput struct{}

func statusSchema() *jsonschema.Schema {
	schema := inputSchema[statusInput]()
	schema.Properties = make(map[string]*jsonschema.Schema)

	return schema
}

type listWindowsInput struct {
	App string `json:"app,omitempty" jsonschema:"Optional case-insensitive app name or bundle ID filter."`
}

type readWindowInput struct {
	WindowID uint32 `json:"window_id,omitempty" jsonschema:"Target window ID; defaults to frontmost window."`
	Filter   string `json:"filter,omitempty" jsonschema:"Node filter: interactive (default) or all."`
	Depth    int    `json:"depth,omitempty" jsonschema:"Maximum tree depth (default 10)."`
}

func readWindowSchema() *jsonschema.Schema {
	schema := inputSchema[readWindowInput]()
	schema.Properties["filter"].Enum = []any{"interactive", "all"}
	numberRange(schema.Properties["depth"], 1, 64)

	return schema
}

type screenshotInput struct {
	DisplayID string `json:"display_id,omitempty" jsonschema:"Display ID; defaults to configured or primary."`
	WindowID  uint32 `json:"window_id,omitempty" jsonschema:"Optional window ID to capture instead of a display."`
	Format    string `json:"format,omitempty" jsonschema:"Output image format: png (default) or jpeg."`
}

func screenshotSchema() *jsonschema.Schema {
	schema := inputSchema[screenshotInput]()
	schema.Properties["format"].Enum = []any{"png", "jpeg"}

	return schema
}

type zoomInput struct {
	Region    [4]int `json:"region" jsonschema:"Crop region [x0, y0, x1, y1] in screenshot image-space pixels."`
	DisplayID string `json:"display_id,omitempty" jsonschema:"Display ID; defaults to configured or primary."`
}

type focusWindowInput struct {
	WindowID uint32 `json:"window_id,omitempty" jsonschema:"Target window ID."`
	App      string `json:"app,omitempty" jsonschema:"Target app name or bundle ID when window_id is omitted."`
}

type clickInput struct {
	Ref       string   `json:"ref,omitempty" jsonschema:"Accessibility ref (e.g. e3) from read_window."`
	X         *float64 `json:"x,omitempty" jsonschema:"X coordinate in screenshot image-space pixels."`
	Y         *float64 `json:"y,omitempty" jsonschema:"Y coordinate in screenshot image-space pixels."`
	Button    string   `json:"button,omitempty" jsonschema:"Mouse button: left (default), right, or middle."`
	Clicks    int      `json:"clicks,omitempty" jsonschema:"Click count: 1 (default), 2, or 3."`
	Modifiers []string `json:"modifiers,omitempty" jsonschema:"Optional modifiers: shift, ctrl, alt, cmd."`
}

func clickSchema() *jsonschema.Schema {
	schema := inputSchema[clickInput]()
	schema.Properties["button"].Enum = []any{"left", "right", "middle"}
	numberRange(schema.Properties["clicks"], 1, 3)

	return schema
}

type moveInput struct {
	Ref string   `json:"ref,omitempty" jsonschema:"Accessibility ref (e.g. e3) from read_window."`
	X   *float64 `json:"x,omitempty" jsonschema:"X coordinate in screenshot image-space pixels."`
	Y   *float64 `json:"y,omitempty" jsonschema:"Y coordinate in screenshot image-space pixels."`
}

type dragInput struct {
	FromRef   string   `json:"from_ref,omitempty" jsonschema:"Starting accessibility ref from read_window."`
	FromX     *float64 `json:"from_x,omitempty" jsonschema:"Starting X in screenshot image-space pixels."`
	FromY     *float64 `json:"from_y,omitempty" jsonschema:"Starting Y in screenshot image-space pixels."`
	ToRef     string   `json:"to_ref,omitempty" jsonschema:"Ending accessibility ref from read_window."`
	ToX       *float64 `json:"to_x,omitempty" jsonschema:"Ending X in screenshot image-space pixels."`
	ToY       *float64 `json:"to_y,omitempty" jsonschema:"Ending Y in screenshot image-space pixels."`
	Modifiers []string `json:"modifiers,omitempty" jsonschema:"Optional modifiers: shift, ctrl, alt, cmd."`
}

type typeInput struct {
	Text string `json:"text" jsonschema:"Text to type into the focused control."`
	Ref  string `json:"ref,omitempty" jsonschema:"Optional accessibility ref to click and focus before typing."`
}

type keyInput struct {
	Key    string `json:"key" jsonschema:"Key or chord (e.g. enter, cmd+a, ctrl+shift+left)."`
	Repeat int    `json:"repeat,omitempty" jsonschema:"Repeat count 1..100 (default 1)."`
	HoldMS int    `json:"hold_ms,omitempty" jsonschema:"Optional hold duration 0..30000 ms."`
}

func keySchema() *jsonschema.Schema {
	schema := inputSchema[keyInput]()
	numberRange(schema.Properties["repeat"], 1, 100)
	numberRange(schema.Properties["hold_ms"], 0, 30000)

	return schema
}

type scrollInput struct {
	Direction string   `json:"direction" jsonschema:"Scroll direction: up, down, left, or right."`
	Amount    int      `json:"amount,omitempty" jsonschema:"Scroll amount 1..20 lines (default 3)."`
	Ref       string   `json:"ref,omitempty" jsonschema:"Optional accessibility ref to scroll over."`
	X         *float64 `json:"x,omitempty" jsonschema:"Optional X coordinate in screenshot image-space pixels."`
	Y         *float64 `json:"y,omitempty" jsonschema:"Optional Y coordinate in screenshot image-space pixels."`
	Modifiers []string `json:"modifiers,omitempty" jsonschema:"Optional modifiers: shift, ctrl, alt, cmd."`
}

func scrollSchema() *jsonschema.Schema {
	schema := inputSchema[scrollInput]()
	schema.Properties["direction"].Enum = []any{"up", "down", "left", "right"}
	numberRange(schema.Properties["amount"], 1, 20)

	return schema
}

type waitInput struct {
	DurationMS int `json:"duration_ms" jsonschema:"Duration to wait in milliseconds (1..30000)."`
}

func waitSchema() *jsonschema.Schema {
	schema := inputSchema[waitInput]()
	numberRange(schema.Properties["duration_ms"], 1, 30000)

	return schema
}
