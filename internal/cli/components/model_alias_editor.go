package components

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type ModelAliasEditorStyles struct {
	styles.Common
	ChecklistRow, Gutter, Name, State, Warning, Input style.Style
}

func NewModelAliasEditorStyles(s *theme.Scheme) ModelAliasEditorStyles {
	c := styles.NewCommon(s)

	return ModelAliasEditorStyles{
		Common: c,
		Input:  style.S().Flex(1),
		ChecklistRow: c.Row.Width(style.Pct(100)).
			Overflow(style.OverflowHidden),
		Gutter: c.Muted.WhiteSpace(style.WhiteSpacePre).
			Flex(0, 0),
		Name: c.Primary.WhiteSpace(style.WhiteSpacePre).
			Flex(1, 1).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden),
		Warning: c.Warning.Flex(0, 0).
			WhiteSpace(style.WhiteSpacePre).
			Overflow(style.OverflowHidden),
		State: c.Muted.Flex(0, 0).
			WhiteSpace(style.WhiteSpacePre).
			Overflow(style.OverflowHidden),
	}
}

// ModelAliasEditorProps describes the target model whose aliases are edited.
// The card is presentational: the parent command loads assignments and
// performs the save, so /model and /providers share one editor and one daemon
// endpoint.
type ModelAliasEditorProps struct {
	Provider string
	// ModelID is the raw manifest model id (not the qualified "provider/model" form).
	ModelID string
	// ModelName is the display name shown in the header.
	ModelName string
	// ManifestPath is the home-shortened owning *.provider.yaml path.
	ManifestPath string
	// Scope is the owning provider's scope badge ("User" or "Workspace").
	Scope string
	// DefaultModel is the manifest's spec.defaultModels.completion value.
	DefaultModel string
	// Assignments is the live workspace-wide alias report. Loading renders the
	// muted placeholder while the parent fetches it.
	Assignments []api.AliasAssignment
	Loading     bool
	Saving      bool
	// ErrorMessage renders inline when the parent's load or save failed.
	ErrorMessage string
	OnSave       func(req api.AssignModelAliasesRequest)
	OnCancel     func()
}

// ModelAliasEditor renders the inline alias checklist card shared by /model
// and /providers. Space toggles a row, n adds a custom alias, Enter saves the
// staged set to the owning manifest, Esc cancels.
var ModelAliasEditor = kx.FC("ModelAliasEditor", func(props ModelAliasEditorProps) kx.Node {
	sheet := styles.Use(NewModelAliasEditorStyles)
	warnIcon := icon.UseGlyph(icon.WarningGlyph)
	staged, setStaged := kx.UseStateFunc(func() aliasEditorStaged {
		return aliasEditorStaged{toggles: map[string]bool{}}
	})
	cursor, setCursor := kx.UseState(0)
	inputRef := kx.UseRef[dom.Element](nil)

	trail.UseFocus(inputRef, trail.FocusOptions{AutoFocus: true, IsActive: staged().inputOpen})

	byAlias := make(map[string]api.AliasAssignment, len(props.Assignments))
	for _, a := range props.Assignments {
		byAlias[a.Alias] = a
	}
	defaultHere := strings.TrimSpace(props.DefaultModel) != "" && props.DefaultModel == props.ModelID

	// ownerHere reports whether this model declares the alias, including when
	// a manual YAML collision made it one of several owners.
	ownerHere := func(a api.AliasAssignment) bool {
		if a.Provider == props.Provider && a.Model == props.ModelID {
			return true
		}

		return slices.Contains(a.Duplicates, props.Provider+"/"+props.ModelID)
	}
	// duplicateText names the colliding owners other than this model.
	duplicateText := func(a api.AliasAssignment) string {
		if !a.Duplicate {
			return ""
		}
		target := props.Provider + "/" + props.ModelID

		var others []string
		if primary := a.Provider + "/" + a.Model; a.Provider != "" && primary != target {
			others = append(others, primary)
		}

		for _, d := range a.Duplicates {
			if d != target {
				others = append(others, d)
			}
		}

		if len(others) == 0 {
			return ""
		}

		return warnIcon + " duplicate on " + strings.Join(others, ", ")
	}

	// buildRows composes the checklist from live assignments plus staged
	// toggles: a row's checkbox reflects the staged decision once touched,
	// otherwise live ownership.
	buildRows := func(st aliasEditorStaged) []aliasEditorRow {
		rows := make([]aliasEditorRow, 0, len(StandardModelAliases)+4)
		for _, std := range StandardModelAliases {
			row := aliasEditorRow{alias: std.Name, role: std.Role}

			a, assigned := byAlias[std.Name]
			if std.Name == "default" {
				owned := defaultHere

				checked := owned
				if touched, ok := st.toggles["default"]; ok {
					checked = touched
				}
				row.checked = checked

				hasDefaultOwner := strings.TrimSpace(a.Provider) != ""
				switch {
				case a.WorkspaceDefault:
					row.state = warnIcon + " WORKSPACE.md overrides @default"
					row.warn = true
				case owned && hasDefaultOwner && (a.Provider != props.Provider || a.Model != props.ModelID):
					row.state = warnIcon + " " + a.Provider + "/" + a.Model + " wins @default — saving moves it here"
					row.warn = true
				case owned:
					row.state = "assigned to this model"
				case !hasDefaultOwner:
					row.state = "unassigned"
				case checked:
					row.state = "moves from " + a.Provider + "/" + a.Model
				default:
					row.state = "currently " + a.Provider + "/" + a.Model
				}
				// The WORKSPACE.md override outranks manifest collisions:
				// saving cannot move the alias, so keep the override warning.
				if dup := duplicateText(a); dup != "" && !a.WorkspaceDefault {
					if checked {
						dup += " — saving assigns only here"
					}
					row.state = dup
					row.warn = true
				}
				rows = append(rows, row)

				continue
			}
			owned := assigned && ownerHere(a)

			checked := owned
			if touched, ok := st.toggles[std.Name]; ok {
				checked = touched
			}

			row.checked = checked
			switch {
			case a.WorkspaceDefault:
				row.state = warnIcon + " WORKSPACE.md overrides @" + std.Name
				row.warn = true
			case owned && !a.Duplicate:
				row.state = "assigned to this model"
			case !assigned:
				row.state = "unassigned"
			case checked:
				row.state = "moves from " + a.Provider + "/" + a.Model
			default:
				row.state = "currently " + a.Provider + "/" + a.Model
			}

			if dup := duplicateText(a); dup != "" && !a.WorkspaceDefault {
				if checked {
					dup += " — saving assigns only here"
				}
				row.state = dup
				row.warn = true
			}
			rows = append(rows, row)
		}

		seen := map[string]bool{}
		for _, a := range props.Assignments {
			if IsStandardModelAlias(a.Alias) || !ownerHere(a) || seen[a.Alias] {
				continue
			}
			seen[a.Alias] = true

			checked := true
			if touched, ok := st.toggles[a.Alias]; ok {
				checked = touched
			}

			row := aliasEditorRow{alias: a.Alias, checked: checked, state: "assigned to this model"}
			if a.WorkspaceDefault {
				row.state = warnIcon + " WORKSPACE.md overrides @" + a.Alias
				row.warn = true
			} else if dup := duplicateText(a); dup != "" {
				if checked {
					dup += " — saving assigns only here"
				}
				row.state = dup
				row.warn = true
			}
			rows = append(rows, row)
		}

		for _, name := range st.added {
			if seen[name] {
				continue
			}
			seen[name] = true
			checked, touched := st.toggles[name]

			row := aliasEditorRow{alias: name, checked: !touched || checked, state: "new alias"}
			if a, ok := byAlias[name]; ok && a.Provider != "" {
				// A typed alias owned elsewhere stages as a move; unchecking it
				// leaves it with the current owner.
				switch {
				case a.WorkspaceDefault:
					row.state = warnIcon + " WORKSPACE.md overrides @" + name
					row.warn = true
				case row.checked:
					row.state = "moves from " + a.Provider + "/" + a.Model
				default:
					row.state = "currently " + a.Provider + "/" + a.Model
				}

				if dup := duplicateText(a); dup != "" && !a.WorkspaceDefault {
					if row.checked {
						dup += " — saving assigns only here"
					}
					row.state = dup
					row.warn = true
				}
			}
			rows = append(rows, row)
		}

		return rows
	}

	rows := buildRows(staged())
	cur := min(cursor(), max(0, len(rows)-1))

	toggle := func(idx int) {
		if idx < 0 || idx >= len(rows) || props.Saving {
			return
		}
		row := rows[idx]
		next := aliasEditorStaged{
			toggles:   map[string]bool{},
			added:     slices.Clone(staged().added),
			inputOpen: false,
		}
		maps.Copy(next.toggles, staged().toggles)
		next.toggles[row.alias] = !row.checked
		setStaged(next)
	}

	submit := func() {
		if props.Saving || props.OnSave == nil {
			return
		}
		var aliases []string
		defaultWanted := false

		for _, row := range buildRows(staged()) {
			if !row.checked {
				continue
			}

			if row.alias == "default" {
				defaultWanted = true
				continue
			}
			aliases = append(aliases, row.alias)
		}
		// An explicitly unchecked custom alias that was never assigned cannot
		// appear, so an empty list here either clears the model or leaves only
		// @default; send the exact set so removals persist.
		props.OnSave(api.AssignModelAliasesRequest{
			Provider:    props.Provider,
			Model:       props.ModelID,
			Aliases:     aliases,
			DefaultHere: defaultWanted,
		})
	}

	addAlias := func() {
		next := staged()
		name := strings.TrimPrefix(strings.TrimSpace(next.inputVal), "@")
		next.inputOpen = false
		next.inputVal = ""
		next.notice = ""

		next.toggles = maps.Clone(next.toggles)
		switch {
		case !customAliasPattern.MatchString(name):
			next.notice = "Custom aliases must be lowercase letters, digits, '-' or '_'."
		case slices.Contains(next.added, name) || ownerHere(byAlias[name]):
			next.toggles[name] = true
		case IsStandardModelAlias(name):
			next.notice = "@" + name + " is a standard alias — toggle it above instead."
		default:
			next.added = append(slices.Clone(next.added), name)
			next.toggles[name] = true
		}
		setStaged(next)
	}

	actions := []uicomponents.KeyAction{
		{
			Keys:    []string{"up", "ctrl+p", "k"},
			Hint:    "↑/↓",
			Label:   "Select",
			OnPress: func() { setCursor(max(0, cur-1)) },
		},
		{Keys: []string{"down", "ctrl+n", "j"}, OnPress: func() { setCursor(min(len(rows)-1, cur+1)) }},
		{Keys: []string{"space"}, Label: "Toggle", Disabled: props.Saving, OnPress: func() { toggle(cur) }},
		{Keys: []string{"n"}, Label: "Add custom alias…", Disabled: props.Saving || props.Loading, OnPress: func() {
			next := staged()
			next.inputOpen = true
			next.notice = ""
			setStaged(next)
		}},
		{Keys: []string{"enter"}, Label: "Save", Disabled: props.Saving, OnPress: submit},
		{Keys: []string{"esc", "escape"}, Label: "Cancel", OnPress: props.OnCancel},
	}
	if staged().inputOpen {
		actions = []uicomponents.KeyAction{
			{Keys: []string{"enter"}, Label: "Add", OnPress: addAlias},
			{Keys: []string{"esc", "escape"}, Label: "Cancel", OnPress: func() {
				next := staged()
				next.inputOpen = false
				next.inputVal = ""
				setStaged(next)
			}},
		}
	}
	bindings := uicomponents.UseKeyMap(actions, true)

	tone := uicomponents.ToneSuccess
	if strings.EqualFold(props.Scope, "Workspace") {
		tone = uicomponents.ToneAccent
	}

	return uicomponents.Panel.Props(uicomponents.PanelProps{
		Header: term.Box.Style(
			sheet.Row.Gap(0, 1),
			term.Span.Style(
				sheet.Title,
				kx.Text("Model aliases · "+props.Provider+"/"+props.ModelName),
			),
			uicomponents.Badge.Props(uicomponents.BadgeProps{Label: "[" + props.Scope + "]", Tone: tone}),
		),
		Error:    props.ErrorMessage,
		Notice:   staged().notice,
		Bindings: bindings,
	},
		uicomponents.KVList.Props(uicomponents.KVListProps{Items: []uicomponents.KVItem{
			{Label: "Manifest", Value: props.ManifestPath, Tone: uicomponents.ToneMuted, OmitEmpty: true},
		}}),
		kx.If(props.Loading, func() kx.Node {
			return term.Span.Style(sheet.Muted, kx.Text("Loading alias assignments…"))
		}),
		kx.If(!props.Loading, func() kx.Node {
			return kx.Fragment(
				AliasChecklistSection.Props(AliasChecklistSectionProps{
					Title:  "Standard aliases",
					Rows:   rows[:len(StandardModelAliases)],
					Cursor: cur,
				}),
				AliasChecklistSection.Props(AliasChecklistSectionProps{
					Title:  "Custom aliases",
					Rows:   rows[len(StandardModelAliases):],
					Cursor: cur - len(StandardModelAliases),
				}),
				kx.If(staged().inputOpen, func() kx.Node {
					return term.Box.Style(
						sheet.Row,
						term.Span.Style(
							sheet.Title.WhiteSpace(style.WhiteSpacePre),
							kx.Text("  @"),
						),
						term.Input(term.InputProps{
							Ref:   inputRef,
							Value: staged().inputVal,
							Style: sheet.Input,
							OnValueChange: func(val string) {
								next := staged()
								next.inputVal = val
								setStaged(next)
							},
						}),
					)
				}),
			)
		}),
		kx.If(props.Saving, func() kx.Node {
			return term.Span.Style(sheet.Muted, kx.Text("Saving…"))
		}),
	)
})

type AliasChecklistSectionProps struct {
	Title  string
	Rows   []aliasEditorRow
	Cursor int
}

var AliasChecklistSection = kx.FC("AliasChecklistSection", func(props AliasChecklistSectionProps) kx.Node {
	s := styles.Use(NewModelAliasEditorStyles)

	return term.Box.Style(s.Column.MarginTop(1),
		term.Span.Style(s.Subtitle, kx.Text(props.Title)),
		kx.Map(props.Rows, func(row aliasEditorRow, i int) kx.Node {
			mark := "[ ]"
			if row.checked {
				mark = "[x]"
			}

			label := mark + " @" + row.alias
			if row.role != "" {
				label += " · " + row.role
			}

			gutter := "  "
			if i == props.Cursor {
				gutter = "▸ "
			}

			state := s.State
			if row.warn {
				state = s.Warning
			}

			return term.Box.Style(s.ChecklistRow,
				term.Span.Style(s.Gutter, kx.Text(gutter)),
				term.Span.Style(s.Name.Bold(i == props.Cursor), kx.Text(label)),
				term.Span.Style(s.Gutter, kx.Text("  ")),
				term.Span.Style(state, kx.Text(row.state)),
			)
		}),
		kx.If(len(props.Rows) == 0, func() kx.Node {
			return term.Span.Style(s.Muted, kx.Text("  none"))
		}),
	)
})

// StandardModelAlias is one built-in alias tier the editor always renders.
type StandardModelAlias struct {
	Name string
	Role string
}

// StandardModelAliases are the built-in tiers listed in display order.
var StandardModelAliases = []StandardModelAlias{
	{"default", "Primary session & main agent model"},
	{"fast", "Fast subagents: explore, title-generator"},
	{"balanced", "General coding & subagent tier"},
	{"smart", "Stronger reasoning, review & planning"},
	{"flagship", "Frontier reasoning ceiling"},
}

var customAliasPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// IsStandardModelAlias reports whether alias names one built-in tier.
func IsStandardModelAlias(alias string) bool {
	return slices.ContainsFunc(StandardModelAliases, func(s StandardModelAlias) bool { return s.Name == alias })
}

// aliasEditorRow is one staged checklist row.
type aliasEditorRow struct {
	alias   string // bare alias, no "@"
	role    string // standard-alias role text shown beside the name
	state   string // live assignment state text
	warn    bool   // state renders as a warning
	checked bool   // staged: alias will be owned by this model after save
}

// aliasEditorStaged holds the user's toggles before save. A present alias
// overrides the live ownership with the staged checkbox; addedNames are
// freshly typed custom aliases that have no live owner yet.
type aliasEditorStaged struct {
	toggles   map[string]bool
	added     []string
	inputOpen bool
	inputVal  string
	notice    string
}
