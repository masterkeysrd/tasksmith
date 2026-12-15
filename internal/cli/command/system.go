package command

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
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
	Picker         components.PickerProps
	Models         []api.Model
	CurrentModelID string
	EffortOverride string
	QuotaErrors    map[string]api.QuotaError
	QuotaLoadError string
}

// ModelPicker renders an interactive model picker querying daemon models via wind.
var ModelPicker = kx.FC("ModelPicker", func(props SlotProps) kx.Node {
	slotID := props.SlotID
	st := controller.Use()
	c := st.Client()
	currentModel := state.UseSession(state.SessionState.ActiveModelID)
	effortOverride := state.UseSession(func(s state.SessionState) string {
		cfg := s.Config
		if s.Session != nil {
			cfg = s.Session.Config
		}

		if cfg.Thinking == nil || cfg.Thinking.Type != "effort" {
			return ""
		}

		return cfg.Thinking.Effort
	})
	result := queries.UseModels()
	aliases := queries.UseAliasAssignments()
	hasQuota := hasQuotaBilledModel(result.Data)
	quotaSnap := queries.UseQuotaSnapshots(hasQuota)
	sessionQuota := state.UseQuota()
	showEditor, setShowEditor := kx.UseState(false)
	pendingEffort, setPendingEffort := kx.UseState("")
	editorTarget := kx.UseRef(api.Model{})

	modelOptions := modelPickerOptions(result.Data, currentModel)
	opts := append(modelAliasOptions(aliases.Data, result.Data), modelOptions...)
	quotaErrors := collectModelPickerQuotaErrors(quotaSnap.Data, result.Data, currentModel, sessionQuota)

	var quotaLoadErr string
	if hasQuota && quotaSnap.IsError && len(quotaErrors) == 0 {
		quotaLoadErr = queryErrorMessage(quotaSnap.Error)
	}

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
		case len(modelOptions) == 0:
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendNotice("No chat-capable models available.")
		}
	},
		st,
		c == nil,
		result.IsLoading,
		result.IsFetching,
		result.IsError,
		result.Error,
		len(result.Data),
		len(modelOptions),
	)

	if c == nil {
		return nil
	}

	if result.IsLoading {
		return LoadingHint.Props("Loading models...")
	}

	if result.IsError || len(result.Data) == 0 || len(modelOptions) == 0 {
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
		if opt.Value == "" {
			return
		}

		st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))

		if opt.Value == currentModel && pendingEffort() != "" && pendingEffort() != effortOverride {
			st.SetThinking(
				api.ThinkingSetting{Type: "effort", Effort: pendingEffort()},
				"/effort "+pendingEffort(),
				"Effort set to "+pendingEffort(),
			)

			return
		}

		st.SetModel(opt.Value)
	})
	picker.Filterable = true
	picker.GroupLabel = modelPickerGroupLabel(result.Data)
	picker.Bindings = append(slices.Clone(components.DefaultPickerBindings),
		uicomponents.KeyBinding{Key: "f2", Label: "Edit aliases"},
		uicomponents.KeyBinding{Key: "←/→", Label: "Effort"},
		uicomponents.KeyBinding{Key: "✓", Label: "current"},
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
		"left": func(opt uicomponents.Option) {
			model, ok := modelByID(result.Data, opt.Value)
			if !ok || opt.Value != currentModel {
				return
			}

			levels := modelEffortLevels(model)
			override := cmp.Or(pendingEffort(), effortOverride)
			selected := modelEffortSelected(model, override, true)

			setPendingEffort(nextModelEffort(levels, selected, -1))
		},
		"right": func(opt uicomponents.Option) {
			model, ok := modelByID(result.Data, opt.Value)
			if !ok || opt.Value != currentModel {
				return
			}

			levels := modelEffortLevels(model)
			override := cmp.Or(pendingEffort(), effortOverride)
			selected := modelEffortSelected(model, override, true)

			setPendingEffort(nextModelEffort(levels, selected, 1))
		},
	}
	picker.OnCancel = func() {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
		st.AppendCommandOutput("/model", "Exited /model command")
	}

	return ModelPickerView.Props(ModelPickerViewProps{
		Picker:         picker,
		Models:         result.Data,
		CurrentModelID: currentModel,
		EffortOverride: cmp.Or(pendingEffort(), effortOverride),
		QuotaErrors:    quotaErrors,
		QuotaLoadError: quotaLoadErr,
	})
})

var ModelPickerView = kx.FC("ModelPickerView", func(props ModelPickerViewProps) kx.Node {
	width := int(term.UseViewportSize().Width)
	picker := props.Picker
	picker.Options = modelPickerOptionsWithQuotaErrors(
		modelPickerOptionsForWidth(picker.Options, width),
		props.Models,
		props.QuotaErrors,
	)
	common := styles.UseCommon()

	for i := range picker.Options {
		if picker.Options[i].Current {
			picker.Options[i].CurrentMark = term.Span.Style(common.Success, kx.Text(" "+modelCurrentMark))
		}
	}

	picker.FooterNode = func(opt uicomponents.Option) kx.Node {
		model, _ := modelByID(props.Models, opt.Value)

		return ModelPickerFooter.Props(ModelPickerFooterProps{
			Model:          model,
			Override:       props.EffortOverride,
			Current:        opt.Value == props.CurrentModelID,
			Width:          width,
			QuotaErrors:    props.QuotaErrors,
			QuotaLoadError: props.QuotaLoadError,
		})
	}
	picker.Columns = modelPickerColumns(picker.Options)
	picker.Columns[0].Style = style.S().Foreground(style.TerminalDefault)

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

	opts := make([]uicomponents.Option, 0, len(chat))
	for _, m := range chat {
		label := cmp.Or(m.Label, m.Name, m.ID)
		current := m.ID == currentID

		opts = append(opts, uicomponents.Option{
			Value:       m.ID,
			Label:       label,
			Description: strings.Join(modelAliasRefs(m.Aliases), " "),
			Search:      m.Provider,
			Cells: []string{
				label,
				format.CompactSingleLine(strings.TrimSpace(m.Description), modelDescriptionMax),
				modelContextCell(m),
				strings.Join(modelAliasRefs(m.Aliases), ", "),
				modelBillingCell(m),
			},
			Current:           current,
			HideCurrentSuffix: true,
		})
	}

	return opts
}

// modelContextCell renders the context window of a /model row, e.g. "400k".
func modelContextCell(m api.Model) string {
	if m.ContextLimit <= 0 {
		return ""
	}

	return format.Tokens(m.ContextLimit)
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
// listed: name, description, context, aliases and pricing. OptionList renders a
// fixed-width column as width minus its two-cell right padding (a right-aligned
// last column carries none), and column 0 also holds the two-cell cursor
// prefix. The name column always reserves room for the current-model mark so
// columns stay aligned. The description is the sole flexible column, so it is
// what gives way on narrow terminals.
func modelPickerColumns(opts []uicomponents.Option) []uicomponents.Column {
	const (
		cellPadding  = 2
		cursorGutter = 2
		maxName      = 30
		maxAliases   = 24
	)

	var name, ctx, aliases, billing int

	for _, opt := range opts {
		name = max(name, utf8.RuneCountInString(opt.Label))

		if len(opt.Cells) < modelPickerCellCount {
			continue
		}

		ctx = max(ctx, utf8.RuneCountInString(opt.Cells[2]))
		aliases = max(aliases, utf8.RuneCountInString(opt.Cells[3]))
		billing = max(billing, utf8.RuneCountInString(opt.Cells[4]))
	}

	nameWidth := min(name+utf8.RuneCountInString(" "+modelCurrentMark), maxName) + cursorGutter + cellPadding

	return []uicomponents.Column{
		{Width: nameWidth, Align: style.TextAlignLeft, Clip: true},
		{Width: 0, Align: style.TextAlignLeft, Clip: true},
		{Width: ctx + cellPadding, Align: style.TextAlignLeft},
		{Width: min(aliases, maxAliases) + cellPadding, Align: style.TextAlignLeft, Clip: true},
		{Width: max(billing, 1), Align: style.TextAlignRight},
	}
}

// modelPickerGroupLabel names the provider group a /model row belongs under.
func modelPickerGroupLabel(models []api.Model) func(opt uicomponents.Option) string {
	byID := make(map[string]api.Model, len(models))
	for _, m := range models {
		byID[m.ID] = m
	}

	return func(opt uicomponents.Option) string {
		if isModelAliasOption(opt) {
			return "Aliases  F2 edit"
		}

		m, ok := byID[opt.Value]
		if !ok {
			return ""
		}

		return m.Provider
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
