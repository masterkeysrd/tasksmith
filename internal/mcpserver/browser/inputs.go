package browser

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

func integerRange(field *jsonschema.Schema, minimum, maximum float64) {
	field.Minimum = &minimum
	field.Maximum = &maximum
}

type navigateInput struct {
	TabID     string `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	URL       string `json:"url,omitempty" jsonschema:"Destination for goto; defaults to HTTPS without a scheme."`
	Action    string `json:"action,omitempty" jsonschema:"Navigation operation; defaults to goto."`
	WaitUntil string `json:"wait_until,omitempty" jsonschema:"Page readiness event; defaults to load."`
	Timeout   int    `json:"timeout_ms,omitempty" jsonschema:"Navigation timeout in milliseconds; defaults to 30000."`
}

func navigateSchema() *jsonschema.Schema {
	schema := inputSchema[navigateInput]()
	schema.Properties["action"].Enum = []any{"goto", "back", "forward", "reload"}
	schema.Properties["wait_until"].Enum = []any{"load", "domcontentloaded", "networkidle"}
	integerRange(schema.Properties["timeout_ms"], 1, 30000)

	return schema
}

type listTabsInput struct{}

func listTabsSchema() *jsonschema.Schema {
	schema := inputSchema[listTabsInput]()
	schema.Properties = make(map[string]*jsonschema.Schema)

	return schema
}

type tabInput struct {
	Action string `json:"action" jsonschema:"Operation to perform on a tab."`
	TabID  string `json:"tab_id,omitempty" jsonschema:"Tab to switch to or close; required for switch."`
	URL    string `json:"url,omitempty" jsonschema:"Initial URL for a new tab; defaults to about:blank."`
}

func tabSchema() *jsonschema.Schema {
	schema := inputSchema[tabInput]()
	schema.Properties["action"].Enum = []any{"new", "switch", "close"}

	return schema
}

type readPageInput struct {
	TabID  string `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Filter string `json:"filter,omitempty" jsonschema:"Which accessibility tree elements to include."`
	Depth  int    `json:"depth,omitempty" jsonschema:"Maximum tree depth; defaults to 15."`
	Ref    string `json:"ref,omitempty" jsonschema:"Element ref at which to start the tree."`
}

func readPageSchema() *jsonschema.Schema {
	schema := inputSchema[readPageInput]()
	schema.Properties["filter"].Enum = []any{"interactive", "visible", "all"}
	schema.Properties["depth"].Minimum = new(1.0)

	return schema
}

type getPageTextInput struct {
	TabID string `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
}

type findInput struct {
	TabID string `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Query string `json:"query" jsonschema:"Search terms to match against accessible elements."`
}

type screenshotInput struct {
	TabID  string `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Ref    string `json:"ref,omitempty" jsonschema:"Capture only the referenced element."`
	Format string `json:"format,omitempty" jsonschema:"Image encoding; defaults to png."`
	Full   bool   `json:"full_page,omitempty" jsonschema:"Capture the entire page instead of the viewport."`
}

func screenshotSchema() *jsonschema.Schema {
	schema := inputSchema[screenshotInput]()
	schema.Properties["format"].Enum = []any{"png", "jpeg"}

	return schema
}

type zoomInput struct {
	TabID  string `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Region [4]int `json:"region" jsonschema:"Crop bounds [x0, y0, x1, y1] in screenshot pixels."`
}

func zoomSchema() *jsonschema.Schema {
	schema := inputSchema[zoomInput]()
	schema.Properties["region"].Items.Minimum = new(0.0)

	return schema
}

type clickInput struct {
	TabID     string   `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Ref       string   `json:"ref,omitempty" jsonschema:"Element to click instead of using coordinates."`
	X         *float64 `json:"x,omitempty" jsonschema:"Horizontal coordinate in CSS pixels."`
	Y         *float64 `json:"y,omitempty" jsonschema:"Vertical coordinate in CSS pixels."`
	Button    string   `json:"button,omitempty" jsonschema:"Mouse button; defaults to left."`
	Clicks    int      `json:"clicks,omitempty" jsonschema:"Number of consecutive clicks; defaults to one."`
	Modifiers []string `json:"modifiers,omitempty" jsonschema:"Modifier keys held while clicking."`
}

func clickSchema() *jsonschema.Schema {
	schema := inputSchema[clickInput]()
	schema.Properties["button"].Enum = []any{"left", "right", "middle"}
	integerRange(schema.Properties["clicks"], 1, 3)

	return schema
}

type hoverInput struct {
	TabID string   `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Ref   string   `json:"ref,omitempty" jsonschema:"Element to hover over instead of using coordinates."`
	X     *float64 `json:"x,omitempty" jsonschema:"Horizontal coordinate in CSS pixels."`
	Y     *float64 `json:"y,omitempty" jsonschema:"Vertical coordinate in CSS pixels."`
}

type dragInput struct {
	TabID     string   `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	FromRef   string   `json:"from_ref,omitempty" jsonschema:"Element where the drag starts."`
	FromX     *float64 `json:"from_x,omitempty" jsonschema:"Starting horizontal coordinate in CSS pixels."`
	FromY     *float64 `json:"from_y,omitempty" jsonschema:"Starting vertical coordinate in CSS pixels."`
	ToRef     string   `json:"to_ref,omitempty" jsonschema:"Element where the drag ends."`
	ToX       *float64 `json:"to_x,omitempty" jsonschema:"Ending horizontal coordinate in CSS pixels."`
	ToY       *float64 `json:"to_y,omitempty" jsonschema:"Ending vertical coordinate in CSS pixels."`
	Modifiers []string `json:"modifiers,omitempty" jsonschema:"Modifier keys held while dragging."`
}

type typeInput struct {
	TabID  string `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Text   string `json:"text" jsonschema:"Text to insert."`
	Ref    string `json:"ref,omitempty" jsonschema:"Field to focus before typing."`
	Clear  bool   `json:"clear,omitempty" jsonschema:"Clear the field before typing."`
	Submit bool   `json:"submit,omitempty" jsonschema:"Press Enter after typing."`
}

type formInput struct {
	TabID string `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Ref   string `json:"ref" jsonschema:"Form control to update."`
	Value any    `json:"value" jsonschema:"Text, checked state, number or list of selected values."`
}

func formSchema() *jsonschema.Schema {
	schema := inputSchema[formInput]()
	schema.Properties["value"].AnyOf = []*jsonschema.Schema{
		{Type: "string"},
		{Type: "boolean"},
		{Type: "number"},
		{
			Type:  "array",
			Items: &jsonschema.Schema{Type: "string"},
		},
	}

	return schema
}

type keyInput struct {
	TabID  string `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Key    string `json:"key" jsonschema:"Key name or chord such as Enter or Ctrl+a."`
	Repeat int    `json:"repeat,omitempty" jsonschema:"Number of key presses; defaults to one."`
	Hold   int    `json:"hold_ms,omitempty" jsonschema:"Milliseconds to hold each key press."`
}

func keySchema() *jsonschema.Schema {
	schema := inputSchema[keyInput]()
	integerRange(schema.Properties["repeat"], 1, 100)
	integerRange(schema.Properties["hold_ms"], 0, 30000)

	return schema
}

type scrollInput struct {
	TabID     string   `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Direction string   `json:"direction,omitempty" jsonschema:"Scroll direction; defaults to down."`
	Amount    int      `json:"amount,omitempty" jsonschema:"Number of 100-pixel steps; defaults to one."`
	Ref       string   `json:"ref,omitempty" jsonschema:"Element to scroll over or reveal."`
	X         *float64 `json:"x,omitempty" jsonschema:"Horizontal wheel position in CSS pixels."`
	Y         *float64 `json:"y,omitempty" jsonschema:"Vertical wheel position in CSS pixels."`
	IntoView  bool     `json:"into_view,omitempty" jsonschema:"Reveal the referenced element instead of scrolling."`
}

func scrollSchema() *jsonschema.Schema {
	schema := inputSchema[scrollInput]()
	schema.Properties["direction"].Enum = []any{"up", "down", "left", "right"}
	integerRange(schema.Properties["amount"], 1, 20)

	return schema
}

type waitInput struct {
	TabID    string `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Text     string `json:"text,omitempty" jsonschema:"Text that must appear on the page."`
	TextGone string `json:"text_gone,omitempty" jsonschema:"Text that must disappear from the page."`
	Duration int    `json:"duration_ms,omitempty" jsonschema:"Milliseconds to pause before checking text."`
	Timeout  int    `json:"timeout_ms,omitempty" jsonschema:"Maximum wait in milliseconds, including the pause."`
}

func waitSchema() *jsonschema.Schema {
	schema := inputSchema[waitInput]()
	integerRange(schema.Properties["duration_ms"], 0, 30000)
	integerRange(schema.Properties["timeout_ms"], 1, 30000)

	return schema
}

type readDiagnosticsInput struct {
	TabID  string `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Source string `json:"source" jsonschema:"Event log to read."`
	Level  string `json:"level,omitempty" jsonschema:"Restrict results to this log level."`
	Filter string `json:"filter,omitempty" jsonschema:"Case-insensitive text to match in events."`
	Clear  bool   `json:"clear,omitempty" jsonschema:"Clear the selected log after reading."`
	Limit  int    `json:"limit,omitempty" jsonschema:"Maximum events to return; defaults to 50."`
}

func readDiagnosticsSchema() *jsonschema.Schema {
	schema := inputSchema[readDiagnosticsInput]()
	schema.Properties["source"].Enum = []any{"console", "network"}
	integerRange(schema.Properties["limit"], 1, 100)

	return schema
}

type evalInput struct {
	TabID      string `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Expression string `json:"expression" jsonschema:"JavaScript expression to evaluate in page context."`
	Timeout    int    `json:"timeout_ms,omitempty" jsonschema:"Evaluation timeout in milliseconds; defaults to 30000."`
}

func evalSchema() *jsonschema.Schema {
	schema := inputSchema[evalInput]()
	integerRange(schema.Properties["timeout_ms"], 1, 30000)

	return schema
}

type uploadFileInput struct {
	TabID string   `json:"tab_id,omitempty" jsonschema:"Target tab ID; defaults to the active tab."`
	Ref   string   `json:"ref" jsonschema:"File input to receive the files."`
	Paths []string `json:"paths" jsonschema:"Local paths of regular files to attach."`
}

func uploadFileSchema() *jsonschema.Schema {
	schema := inputSchema[uploadFileInput]()
	schema.Properties["paths"].MinItems = new(1)

	return schema
}
