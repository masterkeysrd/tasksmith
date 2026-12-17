---
apiVersion: warp/v1alpha1
kind: Rule
metadata:
  name: tasksmith-ui-conventions
  displayName: TaskSmith UI Conventions
  description: Non-negotiable conventions for terminal UI code on the trail/kitex stack
  labels:
    category: quality
spec:
  priority: 50
  triggers:
    globs:
      - "internal/ui/**"
      - "internal/tui/**"
      - "internal/cli/components/**"
      - "internal/cli/command/**"
      - "internal/cli/state/**"
      - "internal/cli/controller/**"
    useWhen: Writing or reviewing terminal UI code, components, or interactive command views
---

# TaskSmith UI Conventions

For examples, load the `tasksmith-tui` skill.

1. **Import `kite/kitex` as `kx` and use `kx.FC`/`kx.FCC` directly without wrapper functions.**
   Declare components directly as PascalCase `var Name = kx.FC("Name", func(props NameProps) kx.Node { ... })`
   (or `kx.FCC` for containers) and call them via `Name.Props(NameProps{...})` (`Name()` for `kx.NoProps`).
   Keep `style` (`kite/term/style`) unaliased (do not alias `style` to `st`). Components, `<Name>Props` (and all
   fields), and `<Name>Styles` (and all fields) must be **PascalCase**. State, effects, `Text`/`Textf`, and
   control flow belong to `kx`; terminal elements (`Box`, `Span`, `Input`, `Button`, `Table`, …), terminal
   hooks (`UseViewportSize`, `UseTitle`, `UseTerminal`, …), and `CreateRoot` belong to `ui` (`kite/term/ui`) —
   reserve `term` (`kite/term`) for engine/host/protocol types (`Engine`, `Terminal`, `Clipboard`,
   `ProgramStatus`, …); use `trail` (`kite/trail`) for `Run`, `UseApp`, `UseInput`, `UseFocus`, `Static`,
   `Spacer` and `Newline`. Never import `kite/internal/**`.
2. **Never call `ui.CreateRoot` or `termtest`/`uitest` outside `_test.go`.** Mount the app once with `trail.Run`.
   In a component, capture `state.SlotCtx.Store()` and enqueue from a handler instead of starting a runtime.
3. **Colors come from `theme.UseTheme()`**; verify scheme fields rather than inventing roles or inlining hex.
   Style `:hover`, `:focus` and `:disabled` via `style.Style` methods `Hover`, `Focus` and `Disabled`;
   use `When` for a conditional style. Do not mirror interaction state with `UseState`.
4. **Reuse before authoring.** Extend an existing component with an optional prop rather than forking it.
   Use `internal/ui/format` for numbers/durations/tokens and `internal/core/strutils` for truncation.
5. **Effect deps are variadic (`deps ...any`).** `kitex.UseEffect(fn)` runs on mount; `kitex.UseEffect(fn, a, b)`
   also reruns when either value changes. Never pass a dependency slice as one argument or a function
   value as a dep (`reflect.DeepEqual` is always `false` for non-nil funcs). Use `kitex.UseEffectEveryRender`
   only for every render; prefer `kitex.UseAsyncEffect` for cancellable work. Do not create a dummy
   `kitex.FC` returning `nil` solely to mount/unmount a single hook — pass an active/empty guard
   directly into an unconditional hook call (for example `state.UseHint("")` or `UseKeyMap(..., isActive)`).
6. **Test every new or changed component** with `internal/tui/testutils` (`Render`/`NewEnv`, or `NewApp`
   for the live runtime). Assert on rendered text or key-driven effects. Do not redefine the helper.
7. **Organize every component file as `Styles → Props → Components` with pure PascalCase stylesheets.**
   Use `styles.Use(New<Component>Styles)` returning `<Component>Styles` (PascalCase constructor, struct,
   and fields) built from `styles.NewCommon(s)` for `s *theme.Scheme`, or `styles.UseCommon()` for shared
   primitives. Format chained setters vertically and keep `*Styles` pure (only `style.Style` fields and
   style-lookup helpers, never `kx.Node` methods or domain logic). In multi-component files: (a) when
   subcomponents share one stylesheet, put Shared Styles at top → Primary (`Props` → `var Primary = kx.FC(...)`)
   → Subcomponents (each `Props` → `var Sub = kx.FC(...)` in top-down order) → pure helpers at bottom
   (with slash-command registration/handler above Styles in `internal/cli/command/`); (b) when peer siblings
   own independent stylesheets, keep each peer self-contained as `Styles → Props → Component`.
8. **Declare shortcuts once.** Pass `uicomponents.UseKeyMap` bindings to `KeyboardHint`; disable actions or
   deactivate the map when a child owns input. Give every picker `Keys` entry a `KeyBinding`. Keep
   [keybindings](../../docs/reference/cli/keybindings.md) and [slash commands](../../docs/reference/cli/slash-commands.md) in sync.
9. Use `uicomponents.Panel` for view chrome, `KVList` for aligned metadata, `Badge` for toned status text,
   and `uicomponents.Tabs` for interactive tabs. Each tab owns its state, queries and actions; publish
   hints, notices, errors and input locks with `UseTabChrome`. Reserve `TabBar` for visual chrome. Pass plain labels.
10. Use `flight.Stack` for list/detail navigation. Routes are comparable, ID-only values;
    resolve records from current data and call `flight.UseNavigation()` in a routed child.
11. **Write declarative node trees — avoid imperative `append(nodes, ...)` pyramids.** Use `kitex.If`,
    `kitex.Map`, `kitex.Fragment`, and small focused `kitex.FC` subcomponents instead of nested
    `if`/`else if` `var nodes []kitex.Node; nodes = append(...)` builders. Reserve slice assembly for
    genuinely dynamic computed sequences. Use `ui.Box.Style(s, ...)`, `ui.Span.Style(s, ...)`,
    `kx.Textf(...)`, and typed callbacks (`OnValueChange`, `OnPress`, `OnKeyDown func(*event.KeyEvent)`).
12. **Keep render bodies thin and shallow.** One visual responsibility per component: when a render
    body exceeds ~100–120 lines, nests `kitex.If`/`kitex.Map` more than ~3–4 levels deep, or handles
    distinct modes/steps (list, confirm, inline input, detail), extract each mode or section into a
    focused colocated `kitex.FC` and move pure data derivation, filtering, and formatting into plain
    functions outside the render closure.
13. **Follow a consistent top-to-bottom component layout:** (1) stylesheet, store, and state hooks,
    (2) derived values and named booleans (`showEmpty`, `canSubmit`), (3) effects and key/input
    handlers, and (4) a single declarative `return` tree. Never interleave hooks, data munging, and
    node construction.
14. **Group coupled UI state.** When a view coordinates 3+ interacting state fields (steps, sub-modes,
    draft buffers, inline errors), hold them in one state struct with `kitex.UseReducer` or pure
    transition helpers instead of mutating many separate `UseState` hooks inside a large input closure.
15. **Use `internal/cli/queries` (`wind`) for component-scoped daemon I/O.** Expose typed `queries.Use*`
    hooks backed by `wind.Use`, `wind.UseMutation`, and `wind.UseStream` with unexported comparable
    struct keys instead of manual `loading`/`error`/`data`/`tick` `UseState` quartets or raw `wind`/
    `promise` plumbing inside views. Reserve raw goroutines for imperative non-component slash
    handlers, long-lived OAuth callback flows, and controller-owned SSE watchers.
16. Each domain owns its `kites.NewContext`; the controller provides its six stores, and the app provides the status-line store.
    Subscribe to domain stores with value-receiver selectors. Keep daemon I/O and conversation accumulation on the controller. Pass pointer-receiver state methods
    to `Update`, using `kites.Bind` for one argument; use `Reset` only to restore the exact initial state.
