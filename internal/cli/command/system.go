package command

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/masterkeysrd/kite/extras/kites"
	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func (r *Registry) registerSystemCommands() {
	r.Register(Command{
		Name:        "help",
		Aliases:     []string{"h", "?"},
		Usage:       "/help",
		Description: "Show available slash commands",
		Handler:     r.handleHelp,
	})
	r.Register(Command{
		Name:        "mode",
		Usage:       "/mode [default|accept_edits|plan|ask|auto]",
		Description: "Read or update the session permission mode",
		Handler:     r.handleMode,
		Complete:    completeModes,
	})
	r.Register(Command{
		Name:        "plan",
		Usage:       "/plan [prompt]",
		Description: "Switch to plan mode, optionally submitting a planning prompt",
		Handler:     r.handlePlan,
	})
	r.Register(Command{
		Name:        "model",
		Usage:       "/model [--force] [model_id]",
		Description: "Select or switch the active model",
		Handler:     r.handleModel,
		Complete:    r.completeModels,

		CompletePriority: 1,
		CompleteGreedy:   true,
		CompleteMatch:    autocomplete.MatchContains,
	})
	r.Register(Command{
		Name:        "agent",
		Usage:       "/agent [agent_name]",
		Description: "Select or switch the active agent",
		Handler:     r.handleAgent,
		Complete:    r.completeAgents,
	})
	r.Register(Command{
		Name:        "effort",
		Usage:       "/effort [level|default]",
		Description: "Set reasoning effort for the model",
		Handler:     r.handleEffort,
		Complete:    r.completeEffort,
	})
	r.Register(Command{
		Name:        "budget",
		Usage:       "/budget [tokens|default]",
		Description: "Set the thinking token budget",
		Handler:     r.handleBudget,
	})
	r.Register(Command{
		Name:        "thinking",
		Usage:       "/thinking [on|off|adaptive|default]",
		Description: "Choose the thinking strategy for supported models",
		Handler:     r.handleThinking,
		Complete:    r.completeThinking,
	})
	r.Register(Command{
		Name:        "theme",
		Usage:       "/theme [theme_name]",
		Description: "Select or switch the REPL color theme",
		Handler:     r.handleTheme,
		Complete:    completeThemes,
	})
	r.Register(Command{
		Name:        "exit",
		Aliases:     []string{"quit", "q"},
		Usage:       "/exit",
		Description: "Exit the REPL",
		Handler: func(_ []string) error {
			r.ctrl.App.Update((*state.AppState).RequestExit)
			return nil
		},
	})
}

func (r *Registry) handleHelp(_ []string) error {
	cmds := r.List()

	opts := make([]uicomponents.Option, len(cmds))
	for i, cmd := range cmds {
		usage := cmd.Usage
		if len(cmd.Aliases) > 0 {
			aliases := make([]string, len(cmd.Aliases))
			for j, a := range cmd.Aliases {
				aliases[j] = "/" + a
			}
			usage = fmt.Sprintf("%s (%s)", usage, strings.Join(aliases, ", "))
		}
		opts[i] = uicomponents.Option{
			Value:       "/" + cmd.Name,
			Label:       usage,
			Description: cmd.Description,
		}
	}
	picker := components.NewPicker("Available commands:", opts, func(opt uicomponents.Option) {
		_ = r.Execute(opt.Value)
	})
	picker.Filterable = true
	picker.OnCancel = func() {
		r.ctrl.AppendCommandOutput("/help", "Exited /help command")
	}
	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: picker,
	}))

	return nil
}

func (r *Registry) handleMode(args []string) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		activeMode := r.ctrl.Session.Get().Config.Mode
		if r.ctrl.Session.Get().Session != nil {
			activeMode = r.ctrl.Session.Get().Session.Config.Mode
		}

		if activeMode == "" {
			activeMode = api.ModeDefault
		}

		picker := components.NewPicker(
			"Select permission mode:",
			modeOptionsWithActive(activeMode),
			func(opt uicomponents.Option) {
				r.ctrl.SetMode(api.PermissionMode(opt.Value))

				if r.ctrl.Session.Get().Session == nil {
					r.ctrl.AppendCommandOutput("/mode "+opt.Value, fmt.Sprintf("Switched to %s mode.", opt.Value))
				}
			},
		)
		picker.OnCancel = func() {
			r.ctrl.AppendCommandOutput("/mode", "Exited /mode command")
		}
		r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
			Kind: state.SlotKindPicker,
			Data: picker,
		}))

		return nil
	}

	nextMode := api.PermissionMode(strings.TrimSpace(args[0]))
	if !isValidPermissionMode(nextMode) {
		return fmt.Errorf("invalid permission mode %q (valid: default, accept_edits, plan, ask, auto)", nextMode)
	}
	r.ctrl.SetMode(nextMode)

	if r.ctrl.Session.Get().Session == nil {
		r.ctrl.AppendCommandOutput("/mode "+string(nextMode), fmt.Sprintf("Switched to %s mode.", nextMode))
	}

	return nil
}

func (r *Registry) handlePlan(args []string) error {
	prompt := strings.TrimSpace(strings.Join(args, " "))
	if prompt == "" {
		r.ctrl.SetMode(api.ModePlan)

		if r.ctrl.Session.Get().Session == nil {
			r.ctrl.AppendCommandOutput("/plan", "Switched to plan mode.")
		}

		return nil
	}
	r.ctrl.SetModeAndSend(api.ModePlan, prompt)

	return nil
}

func (r *Registry) handleModel(args []string) error {
	var force bool
	var modelID string

	for _, a := range args {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}

		if a == "--force" || a == "-f" {
			force = true
			continue
		}

		if modelID == "" {
			modelID = a
		}
	}

	if modelID != "" {
		if force {
			r.ctrl.ForceSetModel(modelID)
		} else {
			r.ctrl.SetModel(modelID)
		}

		return nil
	}

	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: slotView(ModelPicker),
	}))

	return nil
}

func (r *Registry) handleAgent(args []string) error {
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		agentName := strings.TrimSpace(args[0])

		if agents := r.ctrl.Workspace.Get().Agents; agents != nil {
			for _, a := range agents {
				if a.Name == agentName {
					if !a.CanHumanTrigger() {
						return fmt.Errorf(
							"agent %q cannot be triggered by human (triggers: %s)",
							a.Name,
							strings.Join(a.Triggers, ", "),
						)
					}

					break
				}
			}
		}
		r.ctrl.SetAgent(agentName)

		return nil
	}

	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: slotView(AgentPicker),
	}))

	return nil
}

func (r *Registry) handleEffort(args []string) error {
	model, err := currentThinkingModel(r.ctrl)
	if err != nil {
		return err
	}

	capability, err := model.requireCapability("effort")
	if err != nil {
		return err
	}

	if len(args) > 1 {
		return fmt.Errorf("usage: /effort [level|default]")
	}

	if len(args) == 1 {
		value := strings.ToLower(args[0])
		if value == "default" {
			r.ctrl.SetThinking(api.ThinkingSetting{Type: "default"}, "/effort default", "Thinking reset to default")
			return nil
		}

		values := make([]string, 0, len(capability.Values))
		for _, option := range capability.Values {
			values = append(values, option.Value)
		}

		if !slices.Contains(values, value) {
			return fmt.Errorf("unsupported effort %q (available: %s)", value, strings.Join(values, ", "))
		}
		r.ctrl.SetThinking(
			api.ThinkingSetting{Type: "effort", Effort: value},
			"/effort "+value,
			"Thinking effort set to "+value,
		)

		return nil
	}

	opts := make([]uicomponents.Option, 0, len(capability.Values)+1)
	for _, value := range capability.Values {
		opts = append(
			opts,
			uicomponents.Option{
				Value:       value.Value,
				Label:       value.Value,
				Description: value.Description,
				Current:     strings.EqualFold(value.Value, r.ctrl.Session.Get().Thinking),
			},
		)
	}
	opts = append(opts, uicomponents.Option{Value: "default", Label: "default"})
	picker := components.NewPicker("Select thinking effort:", opts, func(opt uicomponents.Option) {
		if err := r.handleEffort([]string{opt.Value}); err != nil {
			r.ctrl.AppendError("Error", err.Error())
		}
	})
	picker.OnCancel = func() { r.ctrl.AppendCommandOutput("/effort", "Exited /effort command") }
	r.ctrl.Slot.Update(
		kites.Bind((*state.SlotState).Enqueue, state.SlotItem{Kind: state.SlotKindPicker, Data: picker}),
	)

	return nil
}

func (r *Registry) handleTheme(args []string) error {
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		themeName := strings.TrimSpace(args[0])
		if err := theme.Set(themeName); err != nil {
			return err
		}
		r.ctrl.AppendCommandOutput("/theme "+themeName, fmt.Sprintf("Theme set to %s.", themeName))

		return nil
	}

	themes := theme.List()
	current := theme.GetName()

	opts := make([]uicomponents.Option, len(themes))
	for i, name := range themes {
		opts[i] = uicomponents.Option{
			Value:   name,
			Label:   name,
			Current: name == current,
		}
	}

	picker := components.NewPicker("Select theme:", opts, func(opt uicomponents.Option) {
		if err := theme.Set(opt.Value); err == nil {
			r.ctrl.AppendCommandOutput("/theme "+opt.Value, fmt.Sprintf("Theme set to %s.", opt.Value))
		}
	})
	picker.Filterable = true
	picker.OnCancel = func() {
		r.ctrl.AppendCommandOutput("/theme", "Exited /theme command")
	}
	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: picker,
	}))

	return nil
}

type ModelPickerViewProps struct {
	Picker  components.PickerProps
	Aliases []api.AliasAssignment
}

// ModelPicker renders an interactive model picker querying daemon models via wind.
var ModelPicker = kx.FC("ModelPicker", func(props SlotProps) kx.Node {
	slotID := props.SlotID
	st := controller.Use()
	c := st.Client()
	currentModel := state.UseSession(state.SessionState.ActiveModelID)
	result := queries.UseModels()
	aliases := queries.UseAliasAssignments()
	showEditor, setShowEditor := kx.UseState(false)
	editorTarget := kx.UseRef(api.Model{})

	opts := modelPickerOptions(result.Data, currentModel)

	kx.UseEffect(func() {
		if c == nil {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendNotice("Client unavailable.")

			return
		}

		if result.IsLoading || result.IsFetching {
			return
		}

		switch {
		case result.IsError:
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendError("Error", result.Error.Error())
		case len(result.Data) == 0:
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendNotice("No models available.")
		case len(opts) == 0:
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendNotice("No chat-capable models available.")
		}
	}, st, c == nil, result.IsLoading, result.IsFetching, result.IsError, result.Error, len(result.Data), len(opts))

	if c == nil {
		return nil
	}

	if result.IsLoading {
		return LoadingHint.Props("Loading models...")
	}

	if result.IsError || len(result.Data) == 0 || len(opts) == 0 {
		return nil
	}

	if showEditor() && editorTarget.Current.Provider != "" {
		return ModelAliasEditorSlot.Props(ModelAliasEditorSlotProps{
			ProviderName: editorTarget.Current.Provider,
			ModelID:      modelIDPart(editorTarget.Current.ID),
			ModelName:    firstNonEmpty(editorTarget.Current.Label, editorTarget.Current.Name),
			OnDone: func(message string, err error) {
				setShowEditor(false)

				if err != nil {
					st.AppendError("Alias editor", err.Error())
					return
				}
				st.AppendCommandOutput("/model", message)
				refreshProviderWorkspaceContext(st, context.Background())
			},
			OnCancel: func() { setShowEditor(false) },
		})
	}

	picker := components.NewPicker("Select model:", opts, func(opt uicomponents.Option) {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
		st.SetModel(opt.Value)
	})
	picker.Filterable = true
	picker.GroupLabel = modelPickerGroupLabel(result.Data)
	picker.Footer = modelPickerFooter(result.Data)
	picker.Bindings = append(slices.Clone(components.DefaultPickerBindings),
		uicomponents.KeyBinding{Key: "f2", Label: "Edit aliases"},
	)
	picker.Keys = map[string]func(uicomponents.Option){
		// F2 matches /sessions' rename chord: function keys reach the picker
		// even while the filter input owns printable characters, and Enter
		// stays a strictly ephemeral session model switch.
		"f2": func(opt uicomponents.Option) {
			editorTarget.Current = api.Model{}

			for _, m := range result.Data {
				if m.ID == opt.Value {
					editorTarget.Current = m
					break
				}
			}

			if editorTarget.Current.Provider != "" {
				setShowEditor(true)
			}
		},
	}
	picker.OnCancel = func() {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
		st.AppendCommandOutput("/model", "Exited /model command")
	}

	return ModelPickerView.Props(ModelPickerViewProps{Picker: picker, Aliases: aliases.Data})
})

var ModelPickerView = kx.FC("ModelPickerView", func(props ModelPickerViewProps) kx.Node {
	width := kx.UseViewportSize().Width
	picker := props.Picker
	picker.Subtitle = modelAliasStatusLine(props.Aliases, width)
	picker.Columns = modelPickerColumns(picker.Options, width)

	return components.Picker.Props(picker)
})

// AgentPicker renders an interactive agent picker querying daemon agents via wind.
var AgentPicker = kx.FC("AgentPicker", func(props SlotProps) kx.Node {
	slotID := props.SlotID
	st := controller.Use()
	c := st.Client()

	result := queries.UseAgents()

	kx.UseEffect(func() {
		if c == nil {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendNotice("Client unavailable.")

			return
		}

		if result.IsLoading {
			return
		}

		if result.IsError {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendError("Error", result.Error.Error())
		} else if len(result.Data) == 0 {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendNotice("No agents available.")
		}
	}, st, c == nil, result.IsLoading, result.IsError, result.Error, len(result.Data))

	if c == nil {
		return nil
	}

	if result.IsLoading {
		return LoadingHint.Props("Loading agents...")
	}

	if result.IsError || len(result.Data) == 0 {
		return nil
	}

	currentAgent := st.Session.Get().Config.Agent
	if st.Session.Get().Session != nil {
		currentAgent = st.Session.Get().Session.Config.Agent
	}

	opts := make([]uicomponents.Option, len(result.Data))
	for i, a := range result.Data {
		opts[i] = uicomponents.Option{
			Value:       a.Name,
			Label:       a.Name,
			Description: agentDescription(a),
			Current:     a.Name == currentAgent,
		}
	}

	picker := components.NewPicker("Select agent:", opts, func(opt uicomponents.Option) {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))

		for _, a := range result.Data {
			if a.Name == opt.Value {
				if !a.CanHumanTrigger() {
					st.AppendError(
						"Error",
						fmt.Sprintf(
							"Agent %q cannot be triggered by human (triggers: %s)",
							a.Name,
							strings.Join(a.Triggers, ", "),
						),
					)

					return
				}

				break
			}
		}
		st.SetAgent(opt.Value)
	})
	picker.Filterable = true
	picker.OnCancel = func() {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
		st.AppendCommandOutput("/agent", "Exited /agent command")
	}

	return components.Picker.Props(picker)
})

var LoadingHint = kx.FC("LoadingHint", func(text string) kx.Node {
	state.UseHint(text)
	return nil
})

func modeOptionsWithActive(active api.PermissionMode) []uicomponents.Option {
	modes := []struct {
		mode api.PermissionMode
		desc string
	}{
		{api.ModeDefault, "Read tools run; edits, shell and network ask"},
		{api.ModeAcceptEdits, "Auto-approve workspace file edits; shell and network ask"},
		{api.ModePlan, "Investigate and draft plans without editing code; mutations ask"},
		{api.ModeAsk, "Answer questions without modifying code; mutations ask"},
		{api.ModeAuto, "Auto-approve all allowed actions without prompts"},
	}

	opts := make([]uicomponents.Option, len(modes))
	for i, m := range modes {
		opts[i] = uicomponents.Option{
			Value:       string(m.mode),
			Label:       string(m.mode),
			Description: m.desc,
			Current:     m.mode == active,
		}
	}

	return opts
}

func isValidPermissionMode(m api.PermissionMode) bool {
	switch m {
	case api.ModeDefault, api.ModeAcceptEdits, api.ModePlan, api.ModeAsk, api.ModeAuto:
		return true
	default:
		return false
	}
}

// modelPickerOptions builds the /model rows from the daemon's model listing.
// Only models that can serve chat completion are offered, since a session cannot
// converse with an embedding-only model. Rows are grouped by provider and carry
// a context/alias cell plus a billing cell (per-token prices or "quota"), so
// the cost model of each option is visible before selecting it.
func modelPickerOptions(models []api.Model, currentID string) []uicomponents.Option {
	chat := make([]api.Model, 0, len(models))
	for _, m := range models {
		if m.Capabilities.SupportsCompletion() {
			chat = append(chat, m)
		}
	}
	slices.SortStableFunc(chat, func(a, b api.Model) int {
		if c := strings.Compare(a.Provider, b.Provider); c != 0 {
			return c
		}

		return strings.Compare(cmp.Or(a.Label, a.Name, a.ID), cmp.Or(b.Label, b.Name, b.ID))
	})

	hasBilling := false

	for _, m := range chat {
		if m.ID == currentID || modelBillingCell(m) != "" {
			hasBilling = true
			break
		}
	}

	opts := make([]uicomponents.Option, 0, len(chat))
	for _, m := range chat {
		label := cmp.Or(m.Label, m.Name, m.ID)
		capacity := modelCapacityCell(m)

		cells := []string{label, capacity}
		if hasBilling {
			cells = append(cells, modelBillingCell(m))
		}
		opts = append(opts, uicomponents.Option{
			Value:       m.ID,
			Label:       label,
			Description: strings.Join(modelAliasRefs(m.Aliases), " "),
			Search:      m.Provider,
			Cells:       cells,
			Current:     m.ID == currentID,
		})
	}

	return opts
}

// modelCapacityCell renders the context window and typed aliases shown in a
// /model row, e.g. "400k ctx · @fast, @default".
func modelCapacityCell(m api.Model) string {
	var parts []string
	if m.ContextLimit > 0 {
		parts = append(parts, format.Tokens(m.ContextLimit)+" ctx")
	}

	if aliases := modelAliasRefs(m.Aliases); len(aliases) > 0 {
		parts = append(parts, strings.Join(aliases, ", "))
	}

	return strings.Join(parts, " · ")
}

// modelBillingCell renders how a model is billed: per-token input/output prices
// per million tokens, or "quota" for subscription-billed providers. An unknown
// billing model stays blank rather than implying free.
func modelBillingCell(m api.Model) string {
	if m.QuotaBilled {
		return "quota"
	}

	if m.Pricing == nil {
		return ""
	}

	return fmt.Sprintf("$%s/$%s /M", trimPrice(m.Pricing.Input), trimPrice(m.Pricing.Output))
}

// trimPrice renders a per-million price without trailing zeros ("3", "0.1").
func trimPrice(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// modelPickerColumns sizes the /model list columns from the rows actually
// listed, like mcpListColumns. OptionList renders a fixed-width column as
// width minus its two-cell right padding (a right-aligned last column carries
// no padding), and appends " • current" to the last cell of the highlighted
// row, so both are measured in. Column 0 is the sole flexible (Width: 0)
// column so its label ellipsizes cleanly without splitting remaining width
// with an empty or unmeasured billing column; narrow terminals shrink the
// capacity column first while keeping billing visible.
func modelPickerColumns(opts []uicomponents.Option, termWidth int) []uicomponents.Column {
	const (
		cellPadding   = 2
		currentSuffix = 10 // utf8.RuneCountInString(" • current")
		minCapacity   = 12
		maxCapacity   = 34
		minLabel      = 18
	)
	longestCap, longestBill := 0, 0

	for _, opt := range opts {
		if len(opt.Cells) > 1 {
			longestCap = max(longestCap, utf8.RuneCountInString(opt.Cells[1]))
		}

		if len(opt.Cells) > 2 {
			bill := utf8.RuneCountInString(opt.Cells[2])
			if opt.Current {
				// The suffix is appended to the cell; an empty cell becomes
				// just "current".
				if bill == 0 {
					bill = currentSuffix - 2
				} else {
					bill += currentSuffix
				}
			}
			longestBill = max(longestBill, bill)
		}
	}
	capacity := min(max(longestCap+cellPadding, minCapacity), maxCapacity)

	billing := longestBill
	if billing == 0 {
		return []uicomponents.Column{
			{Width: 0, Align: style.TextAlignLeft},
			{Width: capacity, Align: style.TextAlignLeft},
		}
	}

	if termWidth > 0 {
		if budget := termWidth - minLabel - cellPadding; capacity+billing > budget {
			capacity = max(minCapacity, budget-billing)
		}
	}

	return []uicomponents.Column{
		{Width: 0, Align: style.TextAlignLeft},
		{Width: capacity, Align: style.TextAlignLeft},
		{Width: billing, Align: style.TextAlignRight},
	}
}

// modelPickerGroupLabel names the provider group a /model row belongs under.
func modelPickerGroupLabel(models []api.Model) func(opt uicomponents.Option) string {
	byID := make(map[string]api.Model, len(models))
	for _, m := range models {
		byID[m.ID] = m
	}

	return func(opt uicomponents.Option) string {
		m, ok := byID[opt.Value]
		if !ok {
			return ""
		}

		return m.Provider
	}
}

// modelPickerFooter renders the highlighted model's description as a muted
// detail line under the list.
func modelPickerFooter(models []api.Model) func(opt uicomponents.Option) string {
	byID := make(map[string]api.Model, len(models))
	for _, m := range models {
		byID[m.ID] = m
	}

	return func(opt uicomponents.Option) string {
		m, ok := byID[opt.Value]
		if !ok {
			return ""
		}

		return format.CompactSingleLine(strings.TrimSpace(m.Description), 100)
	}
}

// modelAliasRefs renders aliases the way they are typed: with the "@" prefix the
// resolver accepts.
func modelAliasRefs(aliases []string) []string {
	refs := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		if alias = strings.TrimSpace(alias); alias != "" {
			refs = append(refs, "@"+strings.TrimPrefix(alias, "@"))
		}
	}

	return refs
}

// modelIDPart strips the "provider/" prefix from a qualified model id.
func modelIDPart(id string) string {
	if _, after, ok := strings.Cut(id, "/"); ok {
		return after
	}

	return id
}

// modelAliasStatusLine renders the compact standard-alias line under the
// /model title, e.g. "@default → anthropic/claude-x · @fast → unassigned".
// The five standard tiers are always listed — unassigned ones included — so
// the state the F2 editor will show is visible before opening it. The line is
// clamped to the terminal width.
func modelAliasStatusLine(assignments []api.AliasAssignment, width int) string {
	byAlias := make(map[string]api.AliasAssignment, len(assignments))
	for _, a := range assignments {
		byAlias[a.Alias] = a
	}
	var parts []string

	for _, std := range components.StandardModelAliases {
		a, ok := byAlias[std.Name]
		switch {
		case std.Name == "default":
			// @default has no per-model owner row unless a provider declares a
			// completion default; the report covers it when present.
			if ok && a.Provider != "" {
				parts = append(parts, "@"+std.Name+" → "+a.Provider+"/"+a.Model)
			} else {
				parts = append(parts, "@"+std.Name+" → unassigned")
			}
		case !ok || a.Provider == "":
			parts = append(parts, "@"+std.Name+" → unassigned")
		default:
			parts = append(parts, "@"+std.Name+" → "+a.Provider+"/"+a.Model)
		}
	}

	line := strings.Join(parts, "  ·  ")
	if width > 0 {
		line = format.CompactSingleLine(line, max(20, width-2))
	}

	return line
}

// triggerBadge formats the trigger badge shown alongside an agent so the picker
// and autocomplete surface which caller types may invoke it. An empty trigger
// list means the agent is unrestricted.
func triggerBadge(triggers []string) string {
	if len(triggers) == 0 {
		return "triggers: all"
	}

	return "triggers: " + strings.Join(triggers, ", ")
}

// agentDescription formats an agent's description with a trigger badge.
func agentDescription(a api.Agent) string {
	badge := triggerBadge(a.Triggers)
	if a.Description != "" {
		return fmt.Sprintf("%s [%s]", a.Description, badge)
	}

	return "[" + badge + "]"
}
