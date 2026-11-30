# State and controllers

`internal/cli/state/` owns the App, Workspace, Session, Slot, Stream, Transcript, and StatusLine domains. Each domain has its own `kites.NewContext` and constructor. Mount just the needed context in state-only tests, for example `state.SlotCtx.Provider(state.NewSlot(), view)`. The controller provides its six stores; the app independently provides `state.StatusLineCtx`.

```go
skills := state.UseWorkspace(state.WorkspaceState.SelectSkills)
closeSlot := state.SlotCtx.Action(kites.Bind((*state.SlotState).Remove, slotID))
```

Use value-receiver selectors for reactive reads. Capture actions during render and invoke them in handlers. Outside render, use the domain store's `Get`, `Update`, or `Reset`. Use pointer-receiver mutators with `Update`; use `Reset` only to restore the initial value. Keep nil for unfetched slices and non-nil empty slices for fetched-empty data.

Reserve controller methods for operations spanning domains: appending a transcript item may capture a header from App, Workspace, and Session. Keep single-domain helpers on the domain instead.

`internal/cli/controller/` owns the daemon connection, SSE watchers, navigation, conversation accumulator, and staged media. Capture `ctrl := controller.Use()` during render when a handler needs imperative work. Slash handlers use their registry's controller. The owner of `controller.New()` calls `Close()` when the REPL or test ends.
