# Shared components

Reuse before authoring. Every component below is already themed, truncated, and tested; a new
one that duplicates any of that is a regression in consistency. If an existing component is close
but missing something, **add an optional field to its props** — do not fork it.

Two packages:

- `internal/ui/components` — generic, presentation-only, no daemon knowledge.
- `internal/cli/components` — TaskSmith-specific; reads `internal/cli/state` and `api` types.

Put new generic widgets in `ui/components`; anything that knows about sessions, tools,
transcripts, or the daemon belongs in `cli/components`.

## `internal/ui/components`

| Component | Kind | Props that matter |
| --- | --- | --- |
| `Alert` | `kx.FCC` | `Tone`, `Icon`, `Title`, `Message`, `Inline`, `MarginBottom`, optional variadic `children` (thick `┃` left-bordered callout with optional hanging-indent icon gutter) |
| `Panel` | `kx.FCC` | `Title`, `Subtitle`, `Header`, `Notice`, `Error`, `Bindings`, variadic `children` |
| `KVList` | `kx.FC` | `Indent`, `Items []KVItem` (`Label`, `Value`, `ValueNode`, `Tone`, `OmitEmpty`) |
| `Badge` | `kx.FC` | `Icon`, `Label`, `Tone` (`ToneMuted`, `ToneAccent`, `ToneSuccess`, `ToneWarning`, `ToneError`, `ToneInfo`) |
| `Tabs` | `kx.FC` | `Tabs []Tab`, `DefaultActive` or controlled `Active`/`OnChange`, `FooterActions`; only the selected `Content` mounts |
| `TabBar` | `kx.FC` | Pure visual strip: `Tabs []TabItem`, `Active int`, `Numbered`, `Meta` or `MetaNode` |
| `OptionList` | `kx.FC` | `Options []Option`, `Selected int`, `MaxVisible`, `Columns []Column`, `EmptyText`, `Styles *OptionListStyles`, `GroupLabel func(Option) string` |
| `ActionMenu` | `kx.FC` | `Items []ActionMenuItem` (`ID`, `Label`, `Shortcut`, `Badge`, `BadgeStyle`), `InitialIndex`, `Selected *int`, `Numbered`, `Indent`, `Disabled`, `UnselectedStyle`, `OnChange`, `OnSelect` |
| `InlineInput` | `kx.FC` | `Label`, `Value`, `Placeholder`, `Helper`, `Error`, `Width`, `Disabled`, `OnChange`, `OnSubmit func(string)`, `OnCancel` (plus `InlineInputBindings()`) |
| `SettingList` | `kx.FC` | `HeaderLabel`, `HeaderEffective`, `HeaderOverride`, `Items []SettingItem`, `EmptyText`, `Width`, `LabelWidth`, `EffectiveWidth`, `ResetHint`, `ExtraActions`, `OnSwitchScope`, `OnClearError`, `Standalone` |
| `EditableList` | `kx.FC` | `Header`, `Items []string`, `EmptyText`, `InheritedHeader`, `Inherited []string`, `MaxVisible`, `Width`, `AddLabel`, `EditLabel`, `Placeholder`, `Helper`, `Validate`, `ValidateEdit`, `OnAdd`, `OnEdit`, `OnDelete`, `OnReset`, `ExtraActions`, `OnSwitchScope`, `Standalone` |
| `SectionedKV` | `kx.FC` | `Sections []KVSection` (`Title`, `Rows []SectionRow` with `Key`/`Value`/`Tone`/`Suffix` or `Text` or `Spans`), `MinLabelWidth`, `MaxHeight`, `Width`, `EmptyText`, `Bindings`, `Standalone` |
| `ScrollViewer` | `kx.FCC` | `Header []kx.Node`, `HeaderMarginBottom`, `Meta []kx.Node`, `Markdown`, `EmptyText`, `InitialScroll`, `OnScroll`, `MaxHeight`, `OuterStyle`, `ViewportStyle`, `Disabled`, `FollowTail`, `ExtraDeps`, `Actions []ScrollViewerAction`, `Bindings`, `OnClose`, variadic `children` |
| `Autocomplete` | `kx.FC` | `State AutocompleteState`, `Views map[string]AutocompleteView`, `Bindings []KeyBinding` |
| `OAuthPrompt` | `kx.FC` | `Title`, `AuthURL`, `Status`, `BrowserOnly`, `EscLabel`, `OnCopy`, `OnSubmit`, `OnClose`; handles clipboard and callback input without owning the flow |
| `KeyboardHint` | `kx.FC` | `Bindings []KeyBinding`; renders `nil` when empty |
| `Markdown` | `kx.FC` | `Source`, `Style`, `PlainCodeBlocks`, `OnAttachmentClick func(refType, rawValue string)`, `IsDirectory func(path string) bool` |
| `CodeBlock` | `kx.FC` | `Code`, `Lang`, `Style`, `HideHeader`, `ShowLineNumbers`, `StartLine`, `Compact`, `Wrap`, `GutterMinWidth` |
| `Button` | `kx.FCC` | `Key`, `Variant`, `Color`, `Disabled`, `Active`, `OnClick`, `Style`, `HoverStyle`, `ActiveStyle`, `StartIcon`, `EndIcon`, variadic `children` (uses declarative `style.Hover`/`Focus`/`Disabled` + `OnPress`) |

For multi-field editors, use `kite/form.Use[T]` (`Ref: f.Ref`, `Mode: form.ValidateOnBlur`, `HandleSubmitAsync` + `f.State().IsSubmitting`) and bind it to `term.Form`. Name each `term.Input` and each `term.Radio` in its group; the form collects the checked radio. Associate field headings with `term.Label(term.LabelProps{For: id}, ...)` + matching `ID`, use `term.InputProps{Password: true}` for masked secret fields, and use `uicomponents.Button` with `ButtonProps{Type: "submit"}` instead of a separate save shortcut.

Compose a top-bordered status panel without padding labels or duplicating shortcuts:

```go
return uicomponents.Panel.Props(uicomponents.PanelProps{Title: "Daemon", Bindings: bindings},
	uicomponents.KVList.Props(uicomponents.KVListProps{Indent: 2, Items: []uicomponents.KVItem{
		{Label: "Status", ValueNode: uicomponents.Badge.Props(uicomponents.BadgeProps{
			Icon: "●", Label: "Running", Tone: uicomponents.ToneSuccess,
		})},
		{Label: "Version", Value: version, OmitEmpty: true},
	}}),
)
```

`PanelProps.Header` replaces `Title` and `Subtitle`; `Notice` and `Error` follow the body.
`KVList` measures visible labels in cells. `ValueNode` takes precedence over toned `Value`.

Hooks and navigation helpers in `internal/ui/components`:

| Helper | Signature / Purpose |
| --- | --- |
| `UseKeyMap` | `UseKeyMap([]KeyAction, isActive) []KeyBinding` — handles shortcuts and supplies `KeyboardHint`; inactive maps return nil |
| `UseTabChrome` | Bind the mounted tab’s `Actions` and publish `Notice`, `Error`, and `Meta`. `LockKeys` suspends shortcuts, including navigation and `FooterActions`; use `OverrideBindings` for an inline input’s hints. |
| `TabKeyActions` | Generates `tab`/`shift+tab` and digit shortcuts; `Tabs` handles these and optional `ArrowKeys` automatically. |
| `UseCursor` | `UseCursor(count, initial int) Cursor` — bounded list cursor (`Index`, `Set`, `Move`, `HandleKey` for `up`/`k`/`ctrl+p`, `down`/`j`/`ctrl+n`) |
| `StepCursor` / `ClampCursor` | Stateless cursor bounds and key-step helpers for state structs (e.g. multi-step forms) |
| `UseScroll` | `UseScroll(ScrollOptions) ScrollState` — vertical scroll state, `ScrollTo` layout sync, `FollowTail`, `PageOnly`, `ExtraDeps`, and `HandleKey` |

Supporting types:

```go
type Column struct {
	Width int             // 0 = flexible / remaining space, >0 = fixed width in cells
	Align style.TextAlign // style.TextAlignLeft (default), Center, Right
	Style style.Style     // optional override for unselected rows
}

type Option struct {
	Value       string
	Label       string
	Description string
	Cells       []string     // one entry per Column
	CellNodes   []kx.Node // per-cell node override; nil entry falls back to Cells[i]
	Current     bool         // marks the active item (" • current")
	Icon        kx.Node   // status glyph in the cursor gutter, costs no column
}

type KeyBinding struct {
	Key   string // "↑/↓", "enter", "esc"
	Label string // "Select"
}
```

Notes that save time:

- `Option.Icon` and `OptionListProps.GroupLabel` exist so a listing can show status and grouping
  **without spending a column**. Prefer them over adding narrow columns. `CellNodes` lets one
  cell carry styled nodes (badge, colored value) while the rest stay plain strings.
- `MaxVisible` enables sliding-window pagination; `DefaultPickerMaxVisible` is 8 and
  `DefaultAutocompleteMaxVisible` is 5.
- `GroupLabel` renders a muted heading whenever the value changes between adjacent options, so
  **sort by group first** or headings repeat.
- With no options, `OptionList` renders **nothing** unless `EmptyText` is set — so pass
  `EmptyText` (e.g. `"  No matching options."`) instead of guarding at the call site.
- `CellNodes` only wins for a column if the index is in range and non-nil, and for column 0 a
  non-nil `Icon` takes precedence over `CellNodes[0]`.
- `Markdown` renders `@file:` / `@sym:` / `@skill:` pills; they become static badges unless
  `OnAttachmentClick` is set.
- Reach for `ActionMenu` for embedded numbered/shortcut menus with aligned badges (instead of
  looping rows + `UseInput` manually), and `ScrollViewer` (passing custom body nodes as variadic
  children since it is `kx.FCC`) for scrollable Markdown/inspector views. For custom composite
  scroll panes that also host prompts or menus, use `UseScroll` (`PageOnly: true` or `FollowTail: true`)
  and `UseCursor`.

## `internal/cli/components`

Composed screen regions, mostly driven by domain selectors (`state.UseSession`, `state.UseStream`, etc.):

- **Chat surface**: `Message`, `MessageText`, `MessageThought`, `MessageTool`, `Transcript`,
  `ActiveStream`, `Spinner`, `Header`, `Logo`, `ContextUsage`, `DaemonAlert`,
  `SubagentAlert`, `StatusLine`, `DefaultStatusLine`, `TerminalStatus` (headless OSC 2 / 9;4 /
  7501 / 7577 reporter). Compaction is not its own component — it surfaces as a transcript
  timeline event and as `Spinner`'s `StatusCompacting` state.
- **Input & overlays**: `Composer` (`Disabled`, `OnSubmit`, `OnCycleMode`, `OnCancel`,
  `Autocomplete`, `CompletionViews`), `Picker`, `Slot`, `Queue`, `Tasks`, `Warnings`,
  `OnboardingWizard`.
- **Prompts & editors**: `PermissionPrompt`, `QuestionPrompt`, `PlanReviewPrompt`,
  `TrustPrompt`, `ModelSwitchPrompt`, `ProviderReauthPrompt`, `PermissionConfigEditor`,
  `SandboxConfigEditor`, `SettingsConfigEditor`, `ScopedEditorShell`, `ModelAliasEditor`.
- **Per-tool widgets**: `ViewToolWidget`, `LsToolWidget`, `GlobToolWidget`, `GrepToolWidget`,
  `WriteToolWidget`, `EditToolWidget`, `RemoveToolWidget`, `BashToolWidget`, `WebFetchToolWidget`,
  `DownloadToolWidget`, `TasksToolWidget`, `TodosToolWidget`, `InvokeAgentToolWidget`,
  `ManageAgentsToolWidget`, `QuestionToolWidget`, `EnterPlanToolWidget`, `ExitPlanToolWidget`,
  `LoadSkillToolWidget`, `LoadRuleToolWidget`, `ToolSearchToolWidget`, `ToolDefaultWidget` —
  all PascalCase `kx.FC` components taking `MessageToolProps` (invoked directly via `.Props(...)`
  from `MessageTool` without intermediate `<Tool>Renderer` wrappers) and composing `ToolWidgetFrame`
  (`kx.FCC`).
- **Diff**: `DiffView`.

Adding a tool widget means adding the PascalCase `kx.FC` taking `MessageToolProps` and wiring it
into `MessageTool`'s switch — `ToolDefaultWidget` exists so an unmapped tool still renders sanely.

## `Picker` — the interactive-list default

Almost every `/command` browser is a `Picker`, built through `NewPicker` so defaults are shared:

```go
pickerProps := components.NewPicker(title, opts, func(opt uicomponents.Option) {
	// OnSelect
})
pickerProps.Columns = []uicomponents.Column{
	{Width: 30, Align: style.TextAlignLeft},
	{Width: 10, Align: style.TextAlignLeft},
	{Width: 8, Align: style.TextAlignRight},
	{Width: 0, Align: style.TextAlignLeft}, // flexible
}
pickerProps.Bindings = []uicomponents.KeyBinding{
	{Key: "↑/↓", Label: "Select"},
	{Key: "r", Label: "Reload workspace"},
	{Key: "esc", Label: "Close"},
}
pickerProps.Keys = map[string]func(uicomponents.Option){
	"r": func(_ uicomponents.Option) { /* reload */ },
}
pickerProps.GroupLabel = func(opt uicomponents.Option) string { return scopeOf(opt) }
```

`PickerProps` also accepts `Subtitle`, `Header`, `MaxVisible`, `Filterable`, `OnOpen`,
`OnCancel`, `ConfirmActions map[string]ConfirmAction`, and `InputActions map[string]InputAction`
(a key that opens an inline text prompt with `Prompt`, `InitialValue`, `OnSubmit`).

Declare `Bindings` for every entry of `Keys` — the hint bar is generated from `Bindings`, so a
key without a binding is invisible and undiscoverable. It must also match
`docs/reference/cli/keybindings.md` and `docs/reference/cli/slash-commands.md`.

## Theming

`theme.UseTheme()` returns a reactive `*theme.Scheme`; it subscribes the component, so a theme
switch re-renders it. Access is nested — there is no flat `scheme.Accent`:

```go
scheme := theme.UseTheme()
style.S().Foreground(scheme.Color.Text.Accent)     // emphasis
style.S().Foreground(scheme.Color.Text.Muted)      // secondary, counts, metadata
style.S().Foreground(scheme.Color.Text.Success)    // ok / connected
style.S().Foreground(scheme.Color.Text.Warning)    // warning
style.S().Foreground(scheme.Color.Text.Error)      // error
style.S().Foreground(scheme.Color.Agent.Thinking)  // agent activity
```

Groups under `scheme.Color`: `Text`, `Surface`, `Tint`, `Border`, `Icon`, `Agent`, `Mode`,
`Diff`, `Transcript`, `Meter`, `Syntax`. Grep `type .*Color struct` in `internal/ui/theme/theme.go`
before adding a color; if a genuinely new semantic role is needed, add it to the scheme and all
built-in themes rather than inlining a hex value.

- Inside a component: `styles.Use(new<Component>Styles)`, `styles.UseCommon()`, or
  `theme.UseTheme()`. Outside a render (a plain helper, a daemon callback): `theme.Get()`.
- Inside the theme package itself, `style.ParseHex` parses hex strings and `style.RGB` builds RGB
  colors (never use those in widgets to bypass `theme.UseTheme()`).
- Prefer passing `*theme.Scheme` into helper funcs over calling `theme.Get()` inside them, which
  keeps helpers pure and testable.
- `internal/ui/format` owns human-readable values — `format.Tokens`, `format.Duration`,
  `format.DurationMilis`, `format.FormatCostNano`, `format.CompactSingleLine(s, maxRunes)`.
  Never hand-roll token/duration/cost formatting.
- `internal/core/strutils` owns truncation: `TruncateBytes`, `TruncateLine(s, maxBytes, suffix)`,
  `TruncateHead`. Anything user- or daemon-sourced that can exceed a column width must go
  through one of these.
- `internal/ui/components/icon` provides file/LSP kind glyphs (`icon.LspKindIcon(kind, scheme)`).

## Style notes

- `style.S()` starts an empty style; chain setters vertically (`.Foreground()`, `.Bold()`,
  `.Padding()`, `.FlexDirection()`, `.Flex(0, 0)`, `.MinWidth(style.Cells(0))`,
  `.WhiteSpace(style.WhiteSpacePre)`).
- Use declarative pseudo-states and conditional merges on `style.Style` instead of hover/focus
  `UseState` hooks or imperative `if` style mutations:
  ```go
  s := base.
      When(props.Active, activeStyle).
      Hover(hoverStyle).
      Focus(focusStyle).
      Disabled(disabledStyle)
  ```
  Note: Kite evaluates `Hover`/`Focus`/`Disabled` pseudo-rules **on top of** the base style
  (including anything merged with `When`), so if an active style must win over hover/focus, merge
  it onto the hover/focus style too, and omit `.Hover`/`.Focus` when `props.Disabled` is true.
- Use `term.Box.Style(s, children...)` / `term.Span.Style(s, children...)` for style-only
  wrappers, and `kx.Textf("%d items", n)` instead of `kx.Text(fmt.Sprintf(...))`.
- `style.WhiteSpace(style.WhiteSpacePre)` is required for any string with meaningful leading
  spaces or alignment padding, otherwise the layout collapses it.
- `style.Cells(n)` and `style.Pct(n)` are the cell and percentage units for widths and min/max constraints.
- `Flex(0, 0)` pins a gutter or glyph so it is never shrunk; `MinWidth(style.Cells(0))` on the
  flexible sibling is what allows it to shrink below content width.

## Typed control callbacks

Kite controls expose typed callbacks — never type-assert `event.Event` on intrinsic props:

- **`term.Input` / `term.TextArea`**: use `OnValueChange func(string)` for user text edits
  (fires only on user edits, never on programmatic `Value` updates) and `OnKeyDown func(*event.KeyEvent)`.
- **`term.Checkbox`**: use `OnCheckedChange func(bool)`.
- **`term.Button`**: use `OnPress func()` for zero-arg activation (mouse click + Enter/Space) or
  `OnClick func(*event.MouseEvent)`.
- **`term.Box` / `term.Span`**: `OnClick func(*event.MouseEvent)`, `OnKeyDown func(*event.KeyEvent)`,
  `OnFocus`/`OnBlur func(*event.FocusEvent)`.
