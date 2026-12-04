# Interactive `/command` views

An interactive slash command does **not** own a terminal or call `trail.Run`. The app runs one
`trail.Run` for its whole lifetime (`internal/cli/cli.go`); a command instead enqueues a view into
the registry controller's **slot** queue and the running app renders it above the composer. This is what
keeps the transcript intact and lets several prompts stack.

```
handler → slot store update (SlotState.Enqueue)
             → <Slot/> dispatch (internal/cli/components/slot.go)
                → child component rendered with active.ID
                   → user acts → slot store update (SlotState.Remove)
```

## 1. Register the command

```go
func (r *Registry) registerSkillCommands() {
	r.Register(Command{
		Name:        "skills",
		Usage:       "/skills",
		Description: "List, inspect, and reload workspace skills",
		Handler:     r.handleSkills,
	})
}

func (r *Registry) handleSkills(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("/skills does not accept arguments (did you mean to invoke /%s?)",
			strings.TrimPrefix(args[0], "/"))
	}

	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: SkillsBrowser,
	}))

	return nil
}
```

Reject unexpected arguments in the handler with a message that suggests the likely intent.
Return an `error` rather than printing; the caller renders it. Use the domain stores directly on `r.ctrl`.

## 2. Pick the slot kind

| Kind | `Data` accepted | Composer hidden | Use for |
| --- | --- | --- | --- |
| `SlotKindPicker` | `PickerProps`, `SlotComponent`, `func(slotID string) kitex.Node`, `kitex.Node` | yes | listings, browsers, inspectors |
| `SlotKindPermission` | `PermissionPromptProps` or `api.PermissionRequest` | yes | tool approval |
| `SlotKindQuestion` | `QuestionPromptProps` or `api.QuestionRequest` | yes | structured user questions |
| `SlotKindPlanReview` | `PlanReviewPromptProps` or `api.PlanReviewRequest` | yes | plan approval |
| `SlotKindAutocomplete` | autocomplete state | no | inline completion |

`Picker` **auto-removes the slot** on select and cancel by wrapping `OnSelect`/`OnCancel`, so a
plain picker never touches the slot queue. A custom view is responsible for its own dismissal via
a slot removal action.

`SlotState.Enqueue` assigns `slot-<n>` when `ID` is empty. Pass an explicit `ID` to make the
entry idempotent: enqueueing the same `ID` **replaces** that queue entry instead of stacking a
duplicate, which is what you want for a view that can be re-rendered by a background update.

## 3. The view component

```go
// SkillsBrowser renders an interactive skills list and markdown inspector inside <Slot/>.
func SkillsBrowser(slotID string) kitex.Node {
	return skillsBrowserFC.Props(slotID)
}

var skillsBrowserFC = kitex.FC("SkillsBrowser", func(slotID string) kitex.Node {
	st := controller.Use()
	closeSlot := state.SlotCtx.Action(kites.Bind((*state.SlotState).Remove, slotID))
	skills := state.UseWorkspace(state.WorkspaceState.SelectSkills)
	scrollPos, setScrollPos := kitex.UseState(0)

	kitex.UseAsyncEffect(func(ctx context.Context) {
		if skills != nil {
			return
		}

		c := st.Client()
		if c == nil {
			return
		}

		sks, err := c.ListSkills(ctx)
		if err == nil && ctx.Err() == nil {
			st.Workspace.Update(kites.Bind((*state.WorkspaceState).SetSkills, sks))
		}
	}, st, skills == nil)

	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"esc", "escape"}, Label: "Close", OnPress: closeSlot},
		{
			Keys: []string{"up", "k"}, Label: "Scroll up",
			OnPress: func() {
				setScrollPos.Update(func(pos int) int { return max(0, pos-1) })
			},
		},
	}, true)

	return uicomponents.KeyboardHint(uicomponents.KeyboardHintProps{Bindings: bindings})
})
```

Rules that matter here:

- **Read daemon data through the active controller, never a fresh client.** `state.UseWorkspace(selector)` subscribes the view, so a background refresh
  re-renders it. `st.Client()` is for issuing calls.
- **Fetch in an effect or `wind` query, never the render body.** Render must stay pure.
- **Use `UseKeyMap` for view shortcuts** and feed its return value to `KeyboardHint`. Group
  aliases under `Keys`; `Hint` overrides their display. Use `Disabled` for unavailable actions
  and an inactive map when the child owns all input.
- **Escape closes the root view** with a slot removal action; in a nested inspector it pops the
  route (`nav.Pop()`).
- Leave a paper trail: `st.AppendCommandOutput("/skills", "Exited /skills command")` on close,
  so the scrollback records what happened.
- Reuse `Picker`/`OptionList` before hand-rolling navigation; hand-rolled key handling should still
  match the bindings shown by `KeyboardHint`.
- Keep presentation in helpers. A browser typically splits into pure functions — status icon,
  color, badge, cell text — each taking `*theme.Scheme` and returning `kitex.Node`, so the
  component body stays about behavior.

## 4. Two-pane browsers

Use `flight.Stack` inside the slot. Put filters that must survive a pop above the stack.
Route structs must be comparable and ID-only: never store an API record, map, or slice in one.
Resolve details from live store data and handle records removed during a refresh.

```go
type subagentsListRoute struct{}
type subagentDetailRoute struct{ ID string }

return flight.Stack(flight.StackProps{
	InitialRoute: subagentsListRoute{},
	RenderRoute: func(route flight.Route) kitex.Node {
		if detail, ok := route.(subagentDetailRoute); ok {
			return subagentDetailView(detail.ID)
		}

		return subagentsList(listProps)
	},
})
```

Call `nav := flight.UseNavigation()` **inside the routed component**, not in `RenderRoute`.
Select with `nav.Push(subagentDetailRoute{ID: opt.Value})`; in the detail adapter pass
`OnClose: nav.Pop` to the viewer. For shared back/close handling, check `nav.CanPop()`: `nav.Pop()`
returns to the list and only closing at the root removes the slot. A directly mounted viewer can
accept another `OnClose` without depending on a navigator.

When a routed screen swaps between conditional branches (for example, an empty/loading state and a
`Filterable: true` `Picker`), wrap both branches in a stable outer `kitex.Box` so `flight.Stack`'s
focus scope stays anchored to a mounted root element.

## 5. Async, `wind` queries, and long operations

Prefer `kitex.UseAsyncEffect(func(ctx context.Context), deps...)` or `wind.Use` / `wind.UseMutation`
/ `wind.UseStream` over hand-rolled `context.WithCancel` + `go func()` blocks. Never block a render
or an input handler on a network call:

- **With `kitex.UseAsyncEffect`**: pass the effect's `ctx` to daemon calls, guard every state write
  with `ctx.Err() == nil` so unmounted or superseded fetches cannot publish stale results, and use
  `StateSetter.Update` when bumping refresh counters.
- **With `internal/cli/queries` (`wind`)**: keep daemon queries, mutations, streams, cache keys,
  and invalidation in `internal/cli/queries` (`queries.Use*`) so views stay pure UI without
  repeating `wind.Options{Enabled: wind.Some(c != nil)}` plumbing. `wind.Use` and `wind.UseMutation`
  accept plain Go `func(context.Context, K) (T, error)` functions directly, support
  `wind.Options{RefetchInterval, KeepPreviousData}` for flicker-free polling and range switches,
  `wind.MutationOptions{OnSettled}` for unified completion callbacks, and typed predicate helpers
  `wind.InvalidateQueriesOf` / `wind.CancelQueriesOf` for multi-key cache invalidation. The app root
  (`internal/cli/app.go`) owns the shared `wind.Client` and closes it on unmount via
  `kitex.UseEffectCleanup(func() func() { return queryClient.Close }, queryClient)` — child views
  must never close the shared client.
- For an operation that can take a while, set a local `isReloading` / `busy` state to render a
  `Spinner`, and clear it when the call returns. Surface failure in the view or with
  `st.AppendCommandOutput` / `st.AppendError` rather than swallowing it.

## 6. Checklist for a new interactive command

1. `Command` registered with `Name`/`Usage`/`Description` and argument validation.
2. Handler enqueues a slot on `r.ctrl.Slot`; view is a `kitex.FC` in the same `internal/cli/command/` package.
3. `PickerProps.Columns`, `Bindings`, and `Keys` set; every key has a binding.
4. `esc` dismisses via a slot removal action (or `nav.Pop()` in nested views); closing appends command output.
5. Data read via domain selectors / `wind.Use`, fetched in `kitex.UseAsyncEffect` or `wind.Use` with explicit variadic deps.
6. Colors from `theme.UseTheme()` / `styles.Use(...)`; text truncated; numbers via `internal/ui/format`.
7. Test renders the view against an isolated `controller.New()` and drives it with `env.Press` / `app.Press` — see `references/testing.md`.
8. `docs/reference/cli/keybindings.md` and `docs/reference/cli/slash-commands.md` updated with the
   command, its keys, and any flags; `docs/guides/cli.md` if the workflow is new. This is required
   by `AGENTS.md`, not optional.
