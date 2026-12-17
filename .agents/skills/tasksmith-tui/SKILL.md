---
apiVersion: warp/v1alpha1
kind: Skill
metadata:
  name: tasksmith-tui
  description: House patterns for building TaskSmith's terminal UI on the trail/kitex/kites stack - components, theming, state stores, interactive slash-command views, and component tests.
  displayName: TaskSmith Terminal UI
spec:
  useWhen: Writing or reviewing code under internal/ui/, internal/tui/, internal/cli/components/, internal/cli/command/, internal/cli/state/, or internal/cli/controller/ that renders terminal UI, adds a component, wires an interactive /command view, or tests a rendered component.
  keywords:
    - ui
    - tui
    - kitex
    - trail
    - kites
    - component
    - picker
    - slot
    - theme
    - terminal
    - view
    - render
  argumentHint: component or view to build
---

# TaskSmith Terminal UI

TaskSmith's UI is a **reactive, inline** terminal app. It does not use a fullscreen
alternate-screen buffer and it does not use Bubble Tea. Rendering is a component tree that
re-renders from state, closer to Ink/React than to a widget toolkit.

Four core packages sit under `github.com/masterkeysrd/kite`. Use the one that matches the job:

| Layer | Package | Owns | Reach for it when |
| --- | --- | --- | --- |
| App runtime | `kite/trail` | Inline lifecycle (`Run`, `New`), `UseApp`, `UseInput`, `UseFocus`, `UseFocusManager`, `UseStdout`, `Static` scrollback, `Spacer`, `Newline` | Handling keys, focus, scrollback, exiting |
| Reactive primitives | `kite/kitex` | `Node`, `FC`/`FCC`/`NoProps`, `Text`/`Textf`, `Fragment`/`If`/`Map`, `ErrorBoundary`, hooks (`UseState`, `UseRef`, `UseEffect`, `UseAsyncEffect`, `UseMemo`, `UseCallback`, `UseInterval`, `UseTimeout`) | Declaring components, control flow, local state and effects |
| Terminal UI & host | `kite/term/ui` (+ `kite/term`, `kite/term/style`) | Elements (`Box`, `Span`, `Button`, `Input`, `Label`, `TextArea`, `Table`/`TR`/`TD`, `Form`), terminal hooks (`UseViewportSize`, `UseTitle`, `UseProgressBar`, `UseProgramResume`, `UseBell`, `UseWindowFocus`, `UseDocument`, `UseTerminal`), `CreateRoot`; host/protocol types in `kite/term` (`Engine`, `Terminal`, `Clipboard`, `ProgramStatus`, `ProgressBarState`); `style.Style` (`style.Cells`, `style.Pct`) | Rendering terminal elements, styling, viewport/terminal integration |
| External state | `kite/kites` | `Store[T]` + selector subscriptions | App-wide state outside one component |

## The layer rules

- **Import `kite/kitex` as `kx` and declare `kx.FC` / `kx.FCC` directly without wrapper functions.**
  - Components, `<Name>Props` (and fields), and `<Name>Styles` (and fields) are all **PascalCase**.
  - Zero-prop components take `kx.NoProps` (`var Foo = kx.FC("Foo", func(_ kx.NoProps) kx.Node { ... })`) and are invoked as `Foo()`.
  - Props-taking components are declared directly as `var Foo = kx.FC("Foo", func(props FooProps) kx.Node { ... })` (or `kx.FCC` for containers) and invoked via `Foo.Props(FooProps{...})` (`Foo.Props(FooProps{...}, children...)` for `kx.FCC`). Do not write thin `func Foo(props FooProps) kx.Node { return fooFC.Props(props) }` wrappers.
  - Keep `style` (`kite/term/style`) unaliased (do not alias to `st`).
  - `kx.FCC` passes variadic `children ...kx.Node` directly as the second parameter — do not put `Children` in props structs on new components.
- **State and effect hooks come from `kitex`.** `UseState`, `UseStateFunc`
  (lazy mount-only initializer for maps/slices/derived structs/clocks), `UseRef`,
  `UseMemo`, `UseCallback`, `UseEffect`, `UseEffectCleanup`, `UseEffectEveryRender`,
  `UseAsyncEffect`, `UseLayoutEffect`, `UseLayoutEffectCleanup`, `UseInterval`, `UseTimeout`.
  Wrap crash-isolated subtrees (such as the active `<Slot />` view) in `kx.ErrorBoundary`.
- **Inline runtime, input, focus, and scrollback come from `trail`.** `trail.Run`, `trail.New`,
  `trail.UseApp`, `trail.UseInput`, `trail.UseFocus`, `trail.UseFocusManager`, `trail.UseStdout`,
  `trail.Static`, `trail.Spacer`, `trail.Newline`.
- **Elements, terminal hooks, and `CreateRoot` come from `ui` (`kite/term/ui`), while text nodes come from `kitex`.**
  `ui.Box`, `ui.Span`, `ui.Button`, `ui.Input` (with native `Password`/`Mask`),
  `ui.Label` (`For` + control `ID`), `ui.TextArea`, `ui.Table`/`TR`/`TD`, `ui.Form`, plus
  `kx.Text`, `kx.Textf`. Prefer `ui.Box.Style(s, children...)` and
  `ui.Span.Style(s, children...)` when only `Style` is set. Use typed capture-phase and
  selection props (`OnKeyDownCapture`, `OnPasteCapture`, `OnSelectionChange`) instead of
  imperative `AddEventListener` effects. Reserve `term` (`kite/term`) for engine, host, and
  protocol types (`term.Engine`, `term.Terminal`, `term.Clipboard`, `term.ProgramStatus`,
  `term.ProgressBarState`).
- **Props must be immutable.** Kite auto-memoizes complex components and short-circuits
  pointer/slice/map equality by identity — replace pointers/slices instead of mutating them in
  place.
- **Never call `ui.CreateRoot` in application code.** The app mounts once via `trail.Run`
  (`internal/cli/cli.go`). The only allowed call site is `internal/tui/testutils` (or
  `kite/term/ui/uitest` in tests); everything else renders through it.
- **Never import `kite/internal/**`.** It is not a public API.

Use `Panel` for view chrome, `KVList` for aligned metadata, and `Badge` for status text
(see [components](references/components.md)). For list/detail views, use `flight.Stack`
with comparable ID-only routes (see [views](references/views.md)).

## House component shape

Organize every component file in **`Styles → Props → Components`** order (with pure helpers at the
bottom; in `internal/cli/command/`, command registration and handlers sit above Styles):

```go
// SpinnerStyles holds themed styles for Spinner.
type SpinnerStyles struct {
	Accent style.Style
}

func NewSpinnerStyles(s *theme.Scheme) SpinnerStyles {
	common := styles.NewCommon(s)

	return SpinnerStyles{
		Accent: common.Accent,
	}
}

// SpinnerProps defines the properties for the animated thinking spinner.
type SpinnerProps struct {
	Text   string
	Status api.SessionStatus
}

// Spinner renders an animated braille spinner.
var Spinner = kx.FC("Spinner", func(props SpinnerProps) kx.Node {
	sheet := styles.Use(NewSpinnerStyles)
	frame, setFrame := kx.UseState(0)

	kx.UseInterval(func() {
		setFrame.Update(func(i int) int {
			return (i + 1) % len(SpinnerFrames)
		})
	}, 80*time.Millisecond)

	return ui.Span.Style(
		sheet.Accent,
		kx.Textf("%s %s", SpinnerFrames[frame()], props.Text),
	)
})
```

Conventions encoded above, all of them load-bearing:

1. Declare components directly as PascalCase `var Name = kx.FC("Name", ...)` (or `kx.FCC` for
   containers) with no thin wrapper function; invoke via `Name.Props(NameProps{...})` (or `Name()`
   for `kx.NoProps`). Props structs (`<Name>Props`), Styles structs (`<Name>Styles`), stylesheet
   constructors (`New<Name>Styles`), and all their fields are **PascalCase**.
2. Use `styles.UseCommon()` for shared primitives, or `sheet := styles.Use(New<Name>Styles)` for a
   colocated stylesheet built from `styles.NewCommon(s)` inside `func New<Name>Styles(s *theme.Scheme) <Name>Styles`.
   The hook tracks the scheme itself, not its name, so same-name color edits refresh styles.
   **Colors and borders come from the scheme, never literals.** Grep for a scheme field before
   inventing one.
3. State is read through the **getter at render time** (`frame()`), never through a value
   captured before the render. Use `setFrame(v)` for replacement and `setFrame.Update(func(T) T)`
   for atomic read-modify-write transitions (especially from timers or async callbacks).
4. `style.S()` builds a style; chain `.Foreground(...)`, `.Padding(...)`,
   `.FlexDirection(style.FlexRow)`, `.WhiteSpace(style.WhiteSpacePre)`, `.When(cond, other)`,
   and declarative interactive pseudo-states `.Hover(...)`, `.Focus(...)`, `.Disabled(...)`.

### Custom view shortcuts

Declare keys and their hints together. Call the hook even when a child owns input:

```go
bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
	{Keys: []string{"esc", "escape"}, Label: "Close", OnPress: props.OnClose},
}, !childActive)
return uicomponents.KeyboardHint(uicomponents.KeyboardHintProps{Bindings: bindings})
```

### Hook rules

- Hooks run **unconditionally**, in the **same order**, every render. No hook inside `if`, a
  loop, or a closure that may be skipped. Put the condition *inside* the hook body instead.
- Hooks are legal only directly inside a component render body.
- `UseEffect` / `UseEffectCleanup` / `UseAsyncEffect` / `UseLayoutEffect` / `UseLayoutEffectCleanup`
  / `UseMemo` / `UseCallback` / `UseTimeout` / `UseKeyboard` take **variadic
  `deps ...any`**, compared with `reflect.DeepEqual` (length and order matter):

  | Call form | Behavior |
  | --- | --- |
  | `kx.UseEffect(fn)` *(0 deps)* | **Runs once on mount** (safe; no `[]any{}` needed). |
  | `kx.UseEffect(fn, a, b)` | Re-runs whenever `a` or `b` changes. **Never pass a `[]any{...}` slice literal** (that passes 1 slice arg) and **never pass a function value** as a dep (`reflect.DeepEqual` is always `false` for two non-nil funcs in Go, forcing re-runs on every render!). |
  | `kx.UseEffectEveryRender(fn)` | Explicit every-render post-commit effect (use sparingly). |
  | `kx.UseEffectCleanup(fn, deps...)` | Returns a cleanup function invoked before re-run and on unmount. |
  | `kx.UseAsyncEffect(func(ctx context.Context), deps...)` | Runs cancellable async work on Kite's scheduler; `ctx` cancels automatically when deps change or on unmount. Always guard state writes with `ctx.Err() == nil`. |

- `kx.UseInterval(fn, interval)` does **not** take `deps`: each tick invokes the latest `fn` from
  the most recent render, the timer restarts only when `interval` changes, and `interval <= 0`
  pauses without starting a ticker.

- `kx.UseRef[T](nil)` holds a mutable value (typically a `dom.Element`) without triggering a
  re-render. Reading `.Current` does not make the UI reactive.
- Terminal integration hooks (`ui.UseTitle`, `ui.UseProgressBar`, `ui.UseProgramResume`,
  `ui.UseBell`, `ui.UseWindowFocus`, `ui.UseDocument`, `ui.UseTerminal`) are
  capability-gated by Kite's engine; see `internal/cli/components/terminal_status.go` for
  OSC 2 / 9;4 / 7501 / 7577 usage (protocol/state types such as `term.ProgramStatus` and
  `term.ProgressBarState` stay in `kite/term`).

## App-wide state and daemon operations

`internal/cli/state/` owns the reactive domains. Subscribe with value-receiver selectors during
render, and update the owning store from a handler or effect with a pointer-receiver mutator.
`internal/cli/controller/` owns daemon requests, SSE watchers, and conversation accumulation.
Each REPL mounts `controller.Provider(ctrl, ...)`, which provides the six controller-owned domain stores.
The app separately mounts `state.StatusLineCtx` for its local configuration.
See [state and controllers](references/state.md) for examples and ownership rules.

## Rendering rules

- **Text width is a real constraint.** Truncate or ellipsize anything derived from user or
  daemon data before it reaches `kx.Text` / `kx.Textf`. Never pad by assuming a fixed
  terminal width; read `ui.UseViewportSize()` (casting its `float32` `Width`/`Height` to `int`)
  when layout depends on it.
- `trail.Static` writes finished rows into native scrollback **once** and never re-renders them.
  Anything in `Static` must be immutable; changing it produces duplicated output, not an update.
- Layout is flexbox: `style.FlexRow`/`FlexColumn`, `FlexGrow`, `MinWidth(style.Cells(0))`,
  `Width(style.Pct(100))`. `MinWidth(style.Cells(0))` is what lets a row shrink below its content.
- Use `ui.Box.Style(s, ...)` / `ui.Span.Style(s, ...)` when only setting `Style`, and
  `ui.Box(ui.BoxProps{...}, ...)` when setting `Key`, `ID`, `Ref`, or event handlers.
- Prefer `kx.Fragment`, `kx.If`, `kx.Map` over building `[]kx.Node` by hand.
  `nil` children are ignored, so a conditional branch can return `nil`.
- **`kx.IfElse` evaluates both branches eagerly.** Use `kx.If` with a closure (or
  `kx.IfElseFn`) whenever the skipped branch is expensive or has side effects.
- Keys: any list rendered with `kx.Map` into components that hold state needs stable identity,
  otherwise state follows the index instead of the item.

## When to read a reference

| Doing this | Read |
| --- | --- |
| Picking an existing component instead of writing a new one; what `Option`/`Column`/`KeyBinding` accept; theming & typed callbacks | `references/components.md` |
| Adding or changing an interactive `/command` (picker, browser, inspector, slot lifecycle, `flight.Stack`, `wind`) | `references/views.md` |
| Writing a test that renders a component or drives keys against an isolated store | `references/testing.md` |

Reuse before authoring. `internal/ui/components` and `internal/cli/components` already cover
lists, pickers, panels, key-value lists, badges, tabs, markdown, code blocks, keyboard hints,
autocomplete, tool widgets, permission and question prompts. Extending an existing component's
props (a new optional field) is strongly preferred over a parallel component that re-implements
its styling.

## Verification

A UI change is not done until `go test -count=1 ./...` passes **and** the change has a test that
renders it. Do not regenerate or hand-edit a golden/snapshot file to make a failure disappear.
Full gate: `go-verification-gate`.

If `kite`'s API is unclear, read the code that actually compiles rather than guessing. Check `go.mod`
first: a `replace github.com/masterkeysrd/kite => <path>` line means the sibling checkout at that path
is what builds, so read it directly. Without a `replace`, the `require` pseudo-version is authoritative
and the compiled code lives at `$(go env GOMODCACHE)/github.com/masterkeysrd/kite@<version>/`.
A `replace` is a local convenience, not a pin — never treat green tests as proof the `require` version
is sound while one is in effect. Cite the package you actually read, not a remembered API.
