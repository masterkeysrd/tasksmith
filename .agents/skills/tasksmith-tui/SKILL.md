---
apiVersion: warp/v1alpha1
kind: Skill
metadata:
  name: tasksmith-tui
  description: House patterns for building TaskSmith's terminal UI on the trail/kitex/kites stack - components, theming, state stores, interactive slash-command views, and component tests.
  displayName: TaskSmith Terminal UI
spec:
  useWhen: Writing or reviewing code under internal/ui/, internal/tui/, internal/cli/components/, internal/cli/command/, or internal/cli/store/ that renders terminal UI, adds a component, wires an interactive /command view, or tests a rendered component.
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

Three layers sit under `github.com/masterkeysrd/kite`. Use the one that matches the job:

| Layer | Package | Owns | Reach for it when |
| --- | --- | --- | --- |
| App runtime | `kite/extras/trail` | Inline lifecycle (`Run`, `New`), `UseApp`, `UseInput`, `UseFocus`, `UseFocusManager`, `UseStdout`, `Static` scrollback, `Spacer`, `Newline` | Handling keys, focus, scrollback, exiting |
| Reactive primitives | `kite/extras/kitex` | `Node`, `FC`/`FCC`/`NoProps`, hooks (`UseState`, `UseRef`, `UseEffect`, `UseAsyncEffect`, `UseMemo`, `UseCallback`, `UseInterval`, `UseTimeout`, `UseViewportSize`, `UseProgressBar`, `UseProgramResume`), elements (`Box`, `Span`, `Text`, `Textf`, `Button`, `Input`, `TextArea`, `Table`) | Declaring components, rendering elements, local state and effects |
| External state | `kite/extras/kites` | `Store[T]` + selector subscriptions | App-wide state outside one component |

## The layer rules

- **Components are `kitex.FC` / `kitex.FCC` returning `kitex.Node`.**
  - Zero-prop components take `kitex.NoProps` (`var Foo = kitex.FC("Foo", func(_ kitex.NoProps) kitex.Node { ... })`) and are invoked as `Foo()`.
  - Exported props-taking components expose a thin wrapper function delegating to `.Props(...)` (same idiom Kite's `flight.Stack` and `wind.Provider` use) so cross-package callers stay concise (`uicomponents.Panel(props, children...)`, `components.Spinner(props)`).
  - `kitex.FCC` passes variadic `children ...kitex.Node` directly as the second parameter — do not put `Children` in props structs on new components.
- **State, effect, element, and viewport hooks come from `kitex`.** `UseState`, `UseRef`,
  `UseMemo`, `UseCallback`, `UseEffect`, `UseEffectCleanup`, `UseEffectEveryRender`,
  `UseAsyncEffect`, `UseLayoutEffect`, `UseLayoutEffectCleanup`, `UseInterval`, `UseTimeout`,
  `UseViewportSize`, `UseTitle`, `UseProgressBar`, `UseProgramResume`, `UseDocument`, `UseTerminal`.
- **Inline runtime, input, focus, and scrollback come from `trail`.** `trail.Run`, `trail.New`,
  `trail.UseApp`, `trail.UseInput`, `trail.UseFocus`, `trail.UseFocusManager`, `trail.UseStdout`,
  `trail.Static`, `trail.Spacer`, `trail.Newline`.
- **Elements come from `kitex`.** `kitex.Box`, `kitex.Span`, `kitex.Text`, `kitex.Textf`,
  `kitex.Button`, `kitex.Input`, `kitex.TextArea`, `kitex.Table`/`TR`/`TD`. Prefer
  `kitex.Box.Style(s, children...)` and `kitex.Span.Style(s, children...)` when only `Style` is set.
- **Never call `kitex.Render` in application code.** The app mounts once via `trail.Run`
  (`internal/cli/cli.go`). The only allowed call site is `internal/tui/testutils`; everything else
  renders through it.
- **Never import `kite/internal/**`.** It is not a public API.

Use `Panel` for view chrome, `KVList` for aligned metadata, and `Badge` for status text
(see [components](references/components.md)). For list/detail views, use `flight.Stack`
with comparable ID-only routes (see [views](references/views.md)).

## House component shape

```go
// SpinnerProps defines the properties for the animated thinking spinner.
type SpinnerProps struct {
	Text   string
	Status api.SessionStatus
}

// Spinner renders an animated braille spinner.
func Spinner(props SpinnerProps) kitex.Node {
	return spinnerFC.Props(props)
}

var spinnerFC = kitex.FC("Spinner", func(props SpinnerProps) kitex.Node {
	common := styles.UseCommon()
	frame, setFrame := kitex.UseState(0)

	kitex.UseInterval(func() {
		setFrame.Update(func(i int) int {
			return (i + 1) % len(SpinnerFrames)
		})
	}, 80*time.Millisecond)

	return kitex.Span.Style(
		common.Accent,
		kitex.Textf("%s %s", SpinnerFrames[frame()], props.Text),
	)
})
```

Conventions encoded above, all of them load-bearing:

1. Exported props-taking component exposes `func Name(props NameProps) kitex.Node` wrapping
   `var nameFC = kitex.FC("Name", ...)` (or `kitex.FCC` for containers); its props are a
   `<Name>Props` struct declared directly above it with doc comments. Zero-prop components export
   `var Name = kitex.FC("Name", func(_ kitex.NoProps) kitex.Node { ... })`.
2. Use `styles.UseCommon()` for shared primitives (for example `common.Accent`), or
   `sheet := styles.Use(newInspectorStyles)` for a colocated stylesheet. Build it from
   `styles.NewCommon(s)` inside `func newInspectorStyles(s *theme.Scheme) inspectorStyles`.
   The hook tracks the scheme itself, not its name, so same-name color edits refresh styles.
   A tiny helper with only one or two styles may read `theme.UseTheme()` directly.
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
  / `UseMemo` / `UseCallback` / `UseInterval` / `UseTimeout` / `UseKeyboard` take **variadic
  `deps ...any`**, compared with `reflect.DeepEqual` (length and order matter):

  | Call form | Behavior |
  | --- | --- |
  | `kitex.UseEffect(fn)` *(0 deps)* | **Runs once on mount** (safe; no `[]any{}` needed). |
  | `kitex.UseEffect(fn, a, b)` | Re-runs whenever `a` or `b` changes. **Never pass a `[]any{...}` slice literal** (that passes 1 slice arg) and **never pass a function value** as a dep (`reflect.DeepEqual` is always `false` for two non-nil funcs in Go, forcing re-runs on every render!). |
  | `kitex.UseEffectEveryRender(fn)` | Explicit every-render post-commit effect (use sparingly). |
  | `kitex.UseEffectCleanup(fn, deps...)` | Returns a cleanup function invoked before re-run and on unmount. |
  | `kitex.UseAsyncEffect(func(ctx context.Context), deps...)` | Runs cancellable async work on Kite's scheduler; `ctx` cancels automatically when deps change or on unmount. Always guard state writes with `ctx.Err() == nil`. |

- `kitex.UseRef[T](nil)` holds a mutable value (typically a `dom.Element`) without triggering a
  re-render. Reading `.Current` does not make the UI reactive.
- Terminal integration hooks (`kitex.UseTitle`, `kitex.UseProgressBar`, `kitex.UseProgramResume`,
  `kitex.UseBell`, `kitex.UseWindowFocus`) are capability-gated by Kite's engine; see
  `internal/cli/components/terminal_status.go` for OSC 2 / 9;4 / 7501 / 7577 usage.

## App-wide state (`kites` & instance-scoped `*store.Store`)

REPL state lives on an instance-scoped `*store.Store` (`internal/cli/store/store.go`), injected at
the root via `store.Provider(st, ...)` and read through `store.Use()` / selector hooks so each
`cli.Run` and parallel test tree is isolated:

```go
// Subscribe reactively to a comparable slice from the nearest store.Provider:
skillsPtr := store.UseApp(func(s store.AppState) *[]api.Skill { return s.Skills })

// Capture the active *store.Store during render for mutations in handlers/effects:
st := store.Use()
// Inside a callback or effect:
st.AppendNotice("Reloaded workspace")
st.RemoveSlot(slotID)
```

- Never call package-level `store.Set*` / `store.Append*` / `store.Get*` / `store.Client()`
  mutators or getters from production UI components or command views (those package-level helpers
  forward to `defaultStore` for legacy tests only). Always capture `st := store.Use()` (or use
  `r.store` inside a `command.Registry` handler).
- Mutations happen in `*store.Store` methods, never directly inside a component render body.
- Inside a component render, use `store.Use*` selectors for reactive reads. `st.Get*` is for
  non-reactive reads inside event handlers, effects, and daemon callbacks.

## Rendering rules

- **Text width is a real constraint.** Truncate or ellipsize anything derived from user or
  daemon data before it reaches `kitex.Text` / `kitex.Textf`. Never pad by assuming a fixed
  terminal width; read `kitex.UseViewportSize()` when layout depends on it.
- `trail.Static` writes finished rows into native scrollback **once** and never re-renders them.
  Anything in `Static` must be immutable; changing it produces duplicated output, not an update.
- Layout is flexbox: `style.FlexRow`/`FlexColumn`, `FlexGrow`, `MinWidth(style.Cells(0))`.
  `MinWidth(style.Cells(0))` is what lets a row shrink below its content.
- Use `kitex.Box.Style(s, ...)` / `kitex.Span.Style(s, ...)` when only setting `Style`, and
  `kitex.Box(kitex.BoxProps{...}, ...)` when setting `Key`, `ID`, `Ref`, or event handlers.
- Prefer `kitex.Fragment`, `kitex.If`, `kitex.Map` over building `[]kitex.Node` by hand.
  `nil` children are ignored, so a conditional branch can return `nil`.
- **`kitex.IfElse` evaluates both branches eagerly.** Use `kitex.If` with a closure (or
  `kitex.IfElseFn`) whenever the skipped branch is expensive or has side effects.
- Keys: any list rendered with `kitex.Map` into components that hold state needs stable identity,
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
