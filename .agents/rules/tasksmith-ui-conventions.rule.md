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
      - "internal/cli/store/**"
    useWhen: Writing or reviewing terminal UI code, components, or interactive command views
---

# TaskSmith UI Conventions

For examples, load the `tasksmith-tui` skill.

1. **Use `kitex.FC`/`kitex.FCC` returning `kitex.Node`.** Zero-prop renders take `kitex.NoProps`;
   expose `func Name(props NameProps) kitex.Node` delegating to `.Props(props)` (forward variadic children for FCC).
   State, effects, elements and viewport hooks belong to `kitex`. Use `trail` for `Run`, `UseApp`,
   `UseInput`, `UseFocus`, `Static`, `Spacer` and `Newline`. Never import `kite/internal/**`.
2. **Never call `kitex.Render` outside `_test.go`.** Mount the app once with `trail.Run`.
   In a component, get `st := store.Use()` and call `st.EnqueueSlot` from a handler instead of starting a runtime.
3. **Colors come from `theme.UseTheme()`**; verify scheme fields rather than inventing roles or inlining hex.
   Style `:hover`, `:focus` and `:disabled` via `style.Style` methods `Hover`, `Focus` and `Disabled`;
   use `When` for a conditional style. Do not mirror interaction state with `UseState`.
4. **Reuse before authoring.** Extend an existing component with an optional prop rather than forking it.
   Use `internal/ui/format` for numbers/durations/tokens and `internal/core/strutils` for truncation.
5. **Effect deps are variadic (`deps ...any`).** `kitex.UseEffect(fn)` runs on mount; `kitex.UseEffect(fn, a, b)`
   also reruns when either value changes. Never pass a dependency slice as one argument. Use
   `kitex.UseEffectEveryRender` only for every render; prefer `kitex.UseAsyncEffect` for cancellable work.
6. **Test every new or changed component** with `internal/tui/testutils` (`Render`/`NewEnv`, or `NewApp`
   for the live runtime). Assert on rendered text or key-driven effects. Do not redefine the helper.
7. **Colocate component styles.** Use `styles.Use(new<Component>Styles)` with `styles.NewCommon(s)`
   for `s *theme.Scheme`, or `styles.UseCommon()` for shared primitives. Format chained setters vertically.
   Tiny one- or two-style helpers need not define a stylesheet.
8. **Declare shortcuts once.** Pass `uicomponents.UseKeyMap` bindings to `KeyboardHint`; disable actions or
   deactivate the map when a child owns input. Give every picker `Keys` entry a `KeyBinding`. Keep
   [keybindings](../../docs/reference/cli/keybindings.md) and [slash commands](../../docs/reference/cli/slash-commands.md) in sync.
9. Use `uicomponents.Panel` for view chrome, `KVList` for aligned metadata, `Badge` for toned status text,
   and `TabBar` with `TabKeyActions` for tabs. Pass plain labels, not padded strings.
10. Use `flight.Stack` for list/detail navigation. Routes are comparable, ID-only values;
    resolve records from current data and call `flight.UseNavigation()` in a routed child.
11. Prefer `kitex.If`, `kitex.Map` and `kitex.Fragment` over appending to `[]kitex.Node` inside a `kitex.Box`.
    Use `kitex.Box.Style(s, ...)`, `kitex.Span.Style(s, ...)` and `kitex.Textf(...)` for simple content.
    Use typed callbacks such as `OnValueChange`, `OnPress` and `OnKeyDown func(*event.KeyEvent)`.
