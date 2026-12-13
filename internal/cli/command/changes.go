package command

import (
	"context"
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/flight"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func (r *Registry) registerChangesCommands() {
	r.Register(Command{
		Name:        "changes",
		Usage:       "/changes",
		Description: "List and inspect tracked file changes",
		Handler:     r.handleChanges,
	})
	r.Register(Command{
		Name:        "revert",
		Usage:       "/revert [path] [entry_id]",
		Description: "Revert tracked changes for a file or the entire session",
		Handler:     r.handleRevert,
	})
}

func (r *Registry) handleChanges(_ []string) error {
	sess := r.ctrl.Session.Get().Session
	if sess == nil || sess.ID == "" {
		r.ctrl.AppendCommandOutput("/changes", "No active session.")
		return nil
	}

	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: slotView(ChangesBrowser),
	}))

	return nil
}

func (r *Registry) handleRevert(args []string) error {
	sess := r.ctrl.Session.Get().Session
	if sess == nil || sess.ID == "" {
		r.ctrl.AppendCommandOutput("/revert", "No active session.")
		return nil
	}

	c := r.ctrl.Client()
	if c == nil {
		r.ctrl.AppendNotice("Client unavailable.")
		return nil
	}

	var path, entryID string
	if len(args) > 0 {
		path = strings.TrimSpace(args[0])
	}

	if len(args) > 1 {
		entryID = strings.TrimSpace(args[1])
	}

	go func() {
		err := c.Revert(context.Background(), sess.ID, api.RevertRequest{
			Path:    path,
			EntryID: entryID,
		})
		if err != nil {
			r.ctrl.AppendError("Revert Error", err.Error())
			return
		}

		cmdName := "/revert"
		if path != "" {
			cmdName += " " + path
		}

		if entryID != "" {
			cmdName += " " + entryID
		}
		r.ctrl.AppendCommandOutput(cmdName, "Changes reverted.")
	}()

	return nil
}

type ChangesListStyles struct {
	Stats, Added, Removed, Separator style.Style
}

func NewChangesListStyles(s *theme.Scheme) ChangesListStyles {
	common := styles.NewCommon(s)

	return ChangesListStyles{
		Stats:     style.S().WhiteSpace(style.WhiteSpacePre),
		Added:     style.S().Foreground(s.Color.Diff.AddedText),
		Removed:   style.S().Foreground(s.Color.Diff.RemovedText),
		Separator: common.Secondary,
	}
}

// ChangesBrowser renders an interactive changes list and inline diff viewer inside <Slot />.
var ChangesBrowser = kx.FC("ChangesBrowser", func(props SlotProps) kx.Node {
	slotID := props.SlotID
	st := controller.Use()
	sessID := state.UseSession(state.SessionState.SessionID)
	c := st.Client()
	changesQuery := queries.UseChanges(sessID)
	revert := queries.UseRevertChange(sessID, func(err error) {
		if err != nil {
			st.AppendError("Revert Error", err.Error())
		}
	})

	kx.UseEffect(func() {
		switch {
		case sessID == "":
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendCommandOutput("/changes", "No active session.")

			return
		case c == nil:
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendNotice("Client unavailable.")
		case changesQuery.IsLoading || changesQuery.IsFetching:
			return
		case changesQuery.Error != nil:
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendError("Error", changesQuery.Error.Error())
		}
	}, st, slotID, sessID, c, changesQuery.IsLoading, changesQuery.IsFetching, changesQuery.Error)

	return ChangesStack.Props(ChangesListProps{
		SlotID:    slotID,
		SessionID: sessID,
		Changes:   aggregateFileChanges(changesQuery.Data),
		Loading:   changesQuery.IsLoading || changesQuery.IsFetching,
		Revert:    revert.Mutate,
	})
})

type ChangesListProps struct {
	SlotID, SessionID string
	Changes           []api.FileChange
	Loading           bool
	Revert            func(string)
}

var ChangesStack = kx.FC("ChangesStack", func(props ChangesListProps) kx.Node {
	return flight.Stack(flight.StackProps{
		InitialRoute: changesListRoute{},
		RenderRoute: func(route flight.Route) kx.Node {
			if detail, ok := route.(changeDiffRoute); ok {
				for _, ch := range props.Changes {
					if ch.Path == detail.Path {
						return ChangeDiffViewer.Props(
							ChangeDiffViewerProps{SessionID: props.SessionID, Path: ch.Path, Kind: ch.Kind},
						)
					}
				}

				return MissingChange()
			}

			return term.Box(term.BoxProps{}, kx.IfElse(props.Loading,
				LoadingHint.Props("Loading changes..."),
				ChangesList.Props(props),
			))
		},
	})
})

var ChangesList = kx.FC("ChangesList", func(props ChangesListProps) kx.Node {
	sheet := styles.Use(NewChangesListStyles)
	st := controller.Use()
	nav := flight.UseNavigation()
	closeList := func() { st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID)) }

	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"esc", "escape"}, Label: "Close", OnPress: closeList},
	}, len(props.Changes) == 0)
	if len(props.Changes) == 0 {
		return uicomponents.Panel.Props(uicomponents.PanelProps{
			Title: "Tracked Changes", Notice: "  No tracked file changes.", Bindings: bindings,
		})
	}

	opts := make([]uicomponents.Option, len(props.Changes))
	for i, ch := range props.Changes {
		added, removed := "+"+format.Tokens(ch.Additions), "-"+format.Tokens(ch.Deletions)
		stats := term.Span.Style(sheet.Stats,
			term.Span.Style(sheet.Added, kx.Text(added)),
			term.Span.Style(sheet.Separator, kx.Text("/")),
			term.Span.Style(sheet.Removed, kx.Text(removed)),
		)
		opts[i] = uicomponents.Option{
			Value: ch.Path, Label: ch.Path,
			Cells:     []string{ch.Path, string(ch.Kind), added + "/" + removed},
			CellNodes: []kx.Node{nil, nil, stats},
		}
	}
	picker := components.NewPicker("Tracked Changes", opts, func(opt uicomponents.Option) {
		nav.Push(changeDiffRoute{Path: opt.Value})
	})
	picker.Columns = []uicomponents.Column{{}, {Width: 16}, {Width: 16, Align: style.TextAlignRight}}
	picker.Filterable = true
	picker.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "enter", Label: "View diff"},
		{Key: "r", Label: "Revert"},
		{Key: "esc", Label: "Close"},
	}
	picker.OnCancel = closeList
	picker.ConfirmActions = map[string]components.ConfirmAction{
		"r": {
			Prompt:    func(opt uicomponents.Option) string { return "Revert changes to " + opt.Label + "?" },
			OnConfirm: func(opt uicomponents.Option) { props.Revert(opt.Value) },
		},
	}

	return components.Picker.Props(picker)
})

type ChangeDiffViewerProps struct {
	SessionID string
	Path      string
	Kind      api.ChangeKind
}

var ChangeDiffViewer = kx.FC("ChangeDiffViewer", func(props ChangeDiffViewerProps) kx.Node {
	st := controller.Use()
	nav := flight.UseNavigation()
	c := st.Client()
	diff := queries.UseChangeDiff(props.SessionID, props.Path)

	panel := uicomponents.PanelProps{
		Title: fmt.Sprintf("Diff for %s (%s):", props.Path, props.Kind),
	}

	switch {
	case c == nil:
		panel.Error = "Error loading diff: client unavailable"
	case diff.Error != nil:
		panel.Error = "Error loading diff: " + diff.Error.Error()
	case diff.IsLoading:
		panel.Notice = "Loading diff..."
	default:
		return uicomponents.Panel.Props(panel,
			uicomponents.ScrollViewer.Props(uicomponents.ScrollViewerProps{
				Header:  []kx.Node{kx.Text("")},
				OnClose: nav.Pop,
				Bindings: []uicomponents.KeyBinding{
					{Key: "↑/↓ or j/k", Label: "Scroll"},
					{Key: "pgup/pgdn", Label: "Page"},
					{Key: "g/G", Label: "Top/Bottom"},
					{Key: "esc", Label: "Back"},
				},
			}, components.DiffView.Props(components.DiffProps{
				Text: diff.Data,
				Path: props.Path,
			})),
		)
	}

	return uicomponents.Panel.Props(panel)
})

var MissingChange = kx.FC("MissingChange", func(_ kx.NoProps) kx.Node {
	nav := flight.UseNavigation()
	kx.UseEffect(nav.Pop)

	return term.Box(term.BoxProps{})
})

func aggregateFileChanges(entries []api.FileChange) []api.FileChange {
	type group struct {
		first, last    api.FileChange
		added, removed int
	}
	var paths []string

	groups := make(map[string]*group)
	for _, ch := range entries {
		g := groups[ch.Path]
		if g == nil {
			paths = append(paths, ch.Path)
			g = &group{first: ch}
			groups[ch.Path] = g
		}

		g.last = ch
		if ch.Tool == "revert" {
			g.added, g.removed = 0, 0
		} else {
			g.added += ch.Additions
			g.removed += ch.Deletions
		}
	}

	var result []api.FileChange

	for _, path := range paths {
		g := groups[path]
		first, last := g.first, g.last

		currentHash := last.AfterHash
		if last.Kind == api.KindDeleted {
			currentHash = ""
		}

		if first.BeforeHash == currentHash && (first.Kind != api.KindCreated || last.Kind == api.KindDeleted) {
			continue
		}
		kind := api.KindModified

		switch {
		case last.Kind == api.KindDeleted:
			kind = api.KindDeleted
		case first.Kind == api.KindCreated || first.BeforeHash == "":
			kind = api.KindCreated
		}
		result = append(result, api.FileChange{
			ID: last.ID, Path: path, Kind: kind,
			Additions: g.added, Deletions: g.removed, Timestamp: last.Timestamp,
		})
	}

	return result
}

type changesListRoute struct{}

type changeDiffRoute struct{ Path string }
