package command

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/masterkeysrd/kite/flight"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
)

func (r *Registry) registerProviderCommands() {
	r.Register(Command{
		Name:        "providers",
		Aliases:     []string{"provider"},
		Usage:       "/providers",
		Description: "Browse, toggle, and manage configured model providers",
		Handler:     r.handleProviders,
	})
}

func (r *Registry) handleProviders(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf(
			"/providers does not accept arguments (run /providers to browse and manage configured providers)",
		)
	}
	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: func(slotID string) kx.Node {
			return ProvidersBrowser.Props(ProvidersBrowserProps{SlotID: slotID})
		},
	}))

	return nil
}

type ProvidersBrowserProps struct {
	SlotID string
}

var ProvidersBrowser = kx.FC("ProvidersBrowser", func(props ProvidersBrowserProps) kx.Node {
	common := styles.UseCommon()

	return flight.Stack(flight.StackProps{
		InitialRoute: providerRoute{pane: providersPaneBrowser},
		RenderRoute: func(route flight.Route) kx.Node {
			return ui.Box.Style(common.Column, ProvidersScreen.Props(ProvidersScreenProps{
				SlotID: props.SlotID, Route: route.(providerRoute),
			}))
		},
	})
})

type ProvidersScreenProps struct {
	SlotID string
	Route  providerRoute
}

var ProvidersScreen = kx.FC("ProvidersScreen", func(props ProvidersScreenProps) kx.Node {
	st := controller.Use()
	nav := flight.UseNavigation()
	c := st.Client()
	cache := queries.UseCache()

	setEnabled := queries.UseSetProviderEnabled()
	saveModels := queries.UseUpdateProviderModels()
	refetchProviders := queries.UseRefetchProviders()
	providersQuery := queries.UseProviders()
	notice, setNotice := kx.UseState("")
	busy, setBusy := kx.UseState("")

	clientReady := c != nil
	kx.UseEffect(func() {
		if c == nil {
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID))
			st.AppendNotice("Client unavailable.")
		}
	}, st, clientReady)
	kx.UseEffect(func() {
		if providersQuery.Error != nil {
			setNotice("Failed to load providers: " + providersQuery.Error.Error())
		}
	}, providersQuery.Error)

	toggleEnabled := func(p api.WorkspaceProvider) {
		if !p.Writable && !p.Overridable {
			setNotice("Provider " + p.Name + " is not writable from this workspace.")
			return
		}

		if busy() != "" || c == nil {
			return
		}
		setBusy("enable:" + p.Name)
		setEnabled(queries.ProviderToggle{Name: p.Name, Enabled: !p.Enabled}, func(err error) {
			defer setBusy("")

			if err != nil {
				setNotice("Failed to update " + p.Name + ": " + err.Error())
				return
			}

			state := "enabled"
			if p.Enabled {
				state = "disabled"
			}
			setNotice("Provider " + p.Name + " " + state + ".")
		})
	}

	route := props.Route
	leftRoute := kx.UseMemo(func() *atomic.Bool { return new(atomic.Bool) }, route)
	kx.UseLayoutEffectCleanup(func() func() { return func() { leftRoute.Store(true) } }, route)
	popAfterSave := func() {
		if !leftRoute.Load() && nav.CanPop() {
			nav.Pop()
		}
	}
	providers := providersQuery.Data
	live := providerByName(providers, route.provider)
	back := func() { setNotice(""); nav.Pop() }
	open := func(pane providersPane, provider string) {
		setNotice("")
		nav.Push(providerRoute{pane: pane, provider: provider})
	}
	missing := route.provider != "" &&
		!slices.ContainsFunc(providers, func(p api.WorkspaceProvider) bool { return p.Name == route.provider })
	kx.UseEffect(func() {
		if missing {
			nav.Pop()
		}
	}, route, missing)

	if missing {
		return nil
	}
	updateModels := func(remove []string, add []api.ProviderModelRequest, defaultModel, message string) {
		if busy() != "" || c == nil {
			return
		}
		setBusy("models:" + live.Name)
		req := api.UpdateProviderModelsRequest{DefaultModel: defaultModel, DefaultSet: defaultModel != ""}

		for _, m := range live.Models {
			if !slices.Contains(remove, m.ID) {
				req.Models = append(req.Models, api.ProviderModelRequest(m))
			}
		}
		req.Models = append(req.Models, add...)

		saveModels(queries.ProviderModels{Name: live.Name, Request: req}, func(err error) {
			defer setBusy("")

			if err != nil {
				prefix := "Failed to update models: "
				if route.pane == providersPaneCatalog {
					prefix = "Failed to add models: "
				}
				setNotice(prefix + err.Error())

				return
			}
			setNotice(message)

			if route.pane == providersPaneCatalog {
				popAfterSave()
			}
		})
	}

	switch route.pane {
	case providersPaneModels:
		return ProvidersModelsPane.Props(ProvidersModelsPaneProps{
			Provider:  live,
			Busy:      busy(),
			Notice:    notice(),
			OnBack:    back,
			OnCatalog: func() { open(providersPaneCatalog, live.Name) },
			OnSave: func(remove []string, add []api.ProviderModelRequest, defaultModel string) {
				updateModels(remove, add, defaultModel, "Models updated for "+live.Name+".")
			},
			OnAliases: func(m api.ProviderModelInfo) {
				nav.Push(providerRoute{pane: providersPaneAlias, provider: live.Name, model: m.ID})
			},
		})
	case providersPaneCatalog:
		return ProvidersCatalogPane.Props(ProvidersCatalogPaneProps{
			Client: c, Provider: live, OnBack: nav.Pop,
			OnAdd: func(entries []api.ProviderModelRequest, message string) {
				updateModels(nil, entries, "", message)
			},
		})
	case providersPaneAdd:
		return ProvidersAddPane.Props(ProvidersAddPaneProps{
			Busy:     busy() != "",
			Client:   c,
			Existing: providers,
			OnBack:   back,
			OnCreated: func(created api.WorkspaceProvider, verdict string) {
				queries.SetProvidersData(cache, c, upsertWorkspaceProvider(providers, created))
				refetchProviders()
				st.AppendSkippedPresetAliasNotices(created.SkippedPresetAliases)
				setNotice(
					"Added provider " + created.Name + " (" + providerStatusLabel(created.Status) + ")" + verdict + ".",
				)

				if created.AuthType == "oauth2" && !created.HasKey {
					nav.Replace(providerRoute{pane: providersPaneAuth, provider: created.Name})
					return
				}

				nav.Replace(providerRoute{pane: providersPaneModels, provider: created.Name})
			},
		})
	case providersPaneAlias:
		name := route.model
		for _, m := range live.Models {
			if m.ID == route.model {
				name = firstNonEmpty(m.Label, m.Name, m.ID)
				break
			}
		}

		return ModelAliasEditorSlot.Props(ModelAliasEditorSlotProps{
			ProviderName: live.Name,
			ModelID:      route.model,
			ModelName:    name,
			OnDone: func(message string, err error) {
				refetchProviders()

				if err != nil {
					setNotice(err.Error())
					return
				}
				// Land back on the models pane so the save confirmation is
				// visible instead of hidden behind the editor.
				setNotice(message)
				popAfterSave()
			},
			OnCancel: nav.Pop,
		})
	case providersPaneAuth:
		return ProviderAuthView.Props(ProviderAuthViewProps{
			SlotID:   props.SlotID,
			Provider: route.provider,
			OnSettled: func(_ bool, message string) {
				refetchProviders()
				setNotice(message)
				popAfterSave()
			},
			OnCancel: func(inFlight bool) {
				if inFlight {
					setNotice("Left sign-in screen; browser flow continues in background.")
				}
				nav.Pop()
			},
		})
	}

	if c == nil {
		return nil
	}

	if providersQuery.IsLoading {
		return LoadingHint.Props("Loading providers…")
	}

	closeBrowser := func() {
		st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID))
		st.AppendCommandOutput("/providers", "Exited /providers command")
	}

	addProvider := func() { open(providersPaneAdd, "") }
	if len(providers) == 0 {
		return EmptyProviderList.Props(EmptyProviderListProps{Notice: notice(), Add: addProvider, Close: closeBrowser})
	}

	listed := providerGroupOrders(providers)
	headings := make(map[string]string, len(providerScopeOrder))
	options := make([]uicomponents.Option, len(listed))
	statusWidth := len("Disabled (shadow)") + 2
	countWidth := len("10 models")

	for i, p := range listed {
		scope := providerScopeName(p)
		if _, seen := headings[scope]; !seen {
			headings[scope] = providerScopeHeading(p)
		}
		status, count := providerRowStatus(p), providerModelCount(p.Models)
		statusWidth = max(statusWidth, len(status)+2)
		countWidth = max(countWidth, len(count))
		options[i] = uicomponents.Option{
			Value: p.Name,
			Label: p.Name,
			Cells: []string{p.Name, status, count},
			Icon: ProviderStatusBadge.Props(ProviderStatusBadgeProps{
				Status: p.Status,
			}),
		}
	}

	enterModels := func(name string) {
		open(providersPaneModels, name)
	}

	pickerProps := components.NewPicker("Manage model providers", options, func(opt uicomponents.Option) {
		enterModels(opt.Value)
	})
	pickerProps.Subtitle = strings.TrimSpace(notice())
	pickerProps.Columns = []uicomponents.Column{
		{Width: 0, Align: style.TextAlignLeft},
		{Width: statusWidth, Align: style.TextAlignLeft},
		{Width: countWidth, Align: style.TextAlignRight},
	}
	pickerProps.Footer = func(opt uicomponents.Option) string {
		p := providerByName(listed, opt.Value)
		fields := slices.DeleteFunc(
			[]string{p.Type, p.Account, p.Endpoint},
			func(field string) bool { return field == "" },
		)

		return strings.Join(fields, " · ")
	}
	pickerProps.GroupLabel = func(opt uicomponents.Option) string {
		for _, p := range listed {
			if p.Name == opt.Value {
				return headings[providerScopeName(p)]
			}
		}

		return ""
	}
	// The browser stays unfiltered so printable keys reach the actions below,
	// mirroring the /mcp browser's first screen.
	pickerProps.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "enter", Label: "Manage models"},
		{Key: "space / e", Label: "Enable/Disable"},
		{Key: "l", Label: "Sign in"},
		{Key: "m", Label: "Manage models"},
		{Key: "a / n", Label: "Add provider"},
		{Key: "esc", Label: "Close"},
	}
	pickerProps.Keys = map[string]func(uicomponents.Option){
		"space": func(opt uicomponents.Option) { toggleEnabled(providerByName(listed, opt.Value)) },
		"e":     func(opt uicomponents.Option) { toggleEnabled(providerByName(listed, opt.Value)) },
		"l": func(opt uicomponents.Option) {
			p := providerByName(listed, opt.Value)
			if !strings.EqualFold(p.AuthType, "oauth2") {
				setNotice("Provider " + p.Name + " does not use OAuth sign-in.")
				return
			}
			open(providersPaneAuth, p.Name)
		},
		"m": func(opt uicomponents.Option) { enterModels(opt.Value) },
		"a": func(_ uicomponents.Option) { addProvider() },
		"n": func(_ uicomponents.Option) { addProvider() },
	}
	pickerProps.OnCancel = closeBrowser

	return components.Picker.Props(pickerProps)
})

type EmptyProviderListProps struct {
	Notice     string
	Add, Close func()
}

var EmptyProviderList = kx.FC("EmptyProviderList", func(props EmptyProviderListProps) kx.Node {
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"a", "n"}, Label: "Add provider", OnPress: props.Add},
		{Keys: []string{"esc", "escape"}, Label: "Close", OnPress: props.Close},
	}, true)

	return uicomponents.Panel.Props(uicomponents.PanelProps{
		Title:    "Manage model providers",
		Notice:   firstNonEmpty(props.Notice, "No providers configured. Press a to add one."),
		Bindings: bindings,
	})
})

type ProviderStatusBadgeProps struct {
	Status string
}

var ProviderStatusBadge = kx.FC("ProviderStatusBadge", func(props ProviderStatusBadgeProps) kx.Node {
	warnIcon := icon.UseGlyph(icon.WarningGlyph)
	badge := uicomponents.BadgeProps{Icon: "○", Tone: uicomponents.ToneMuted}

	switch props.Status {
	case "active":
		badge.Icon, badge.Tone = "✔", uicomponents.ToneSuccess
	case "local":
		badge.Icon, badge.Tone = "●", uicomponents.ToneAccent
	case "missing_auth", "expired_auth", "invalid_auth", "invalid_config":
		badge.Icon, badge.Tone = warnIcon, uicomponents.ToneWarning
	}

	return uicomponents.Badge.Props(badge)
})

func upsertWorkspaceProvider(list []api.WorkspaceProvider, created api.WorkspaceProvider) []api.WorkspaceProvider {
	next := slices.Clone(list)
	for i, existing := range next {
		if existing.Name == created.Name {
			next[i] = created
			return next
		}
	}

	return append(next, created)
}

func providerStatusLabel(status string) string {
	switch status {
	case "active":
		return "Ready"
	case "local":
		return "Local"
	case "disabled":
		return "Disabled"
	case "missing_auth":
		return "Needs sign-in"
	case "expired_auth":
		return "Session expired"
	case "invalid_auth":
		return "Invalid key"
	case "invalid_config":
		return "Invalid config"
	default:
		return status
	}
}

// providerScopeName maps a provider scope to its display badge name.
func providerScopeName(p api.WorkspaceProvider) string {
	switch strings.ToLower(strings.TrimSpace(p.Scope)) {
	case "user":
		return "User"
	case "workspace":
		return "Workspace"
	case "local":
		return "Local"
	case "system":
		return "Builtin"
	default:
		return "Workspace"
	}
}

var providerScopeOrder = []string{"Workspace", "Local", "User", "Builtin"}

func providerScopeRank(p api.WorkspaceProvider) int {
	name := providerScopeName(p)
	if idx := slices.Index(providerScopeOrder, name); idx >= 0 {
		return idx
	}

	return len(providerScopeOrder)
}

// providerGroupOrders providers workspace-scope first, then by name.
func providerGroupOrders(providers []api.WorkspaceProvider) []api.WorkspaceProvider {
	ordered := slices.Clone(providers)
	slices.SortStableFunc(ordered, func(a, b api.WorkspaceProvider) int {
		if rank := providerScopeRank(a) - providerScopeRank(b); rank != 0 {
			return rank
		}

		return strings.Compare(a.Name, b.Name)
	})

	return ordered
}

func providerRowStatus(p api.WorkspaceProvider) string {
	if p.Shadowed && !p.Enabled {
		return "Disabled (shadow)"
	}

	return providerStatusLabel(p.Status)
}

func providerModelCount(models []api.ProviderModelInfo) string {
	if models == nil {
		return ""
	}

	if len(models) == 1 {
		return "1 model"
	}

	return fmt.Sprintf("%d models", len(models))
}

// providerScopeHeading names one scope group with the directory its manifests
// live in, taken from the first provider in the group.
func providerScopeHeading(p api.WorkspaceProvider) string {
	title := providerScopeName(p)

	manifest := strings.TrimSpace(p.Path)
	if manifest == "" {
		return title
	}

	dir := path.Dir(filepath.ToSlash(manifest))
	if dir == "." || dir == "/" || dir == "" {
		return title
	}

	return title + " · " + format.ShortenHomePath(filepath.FromSlash(dir))
}

func providerByName(list []api.WorkspaceProvider, name string) api.WorkspaceProvider {
	for _, p := range list {
		if p.Name == name {
			return p
		}
	}

	return api.WorkspaceProvider{Name: name}
}

type providersPane int

const (
	providersPaneBrowser providersPane = iota
	providersPaneModels
	providersPaneCatalog
	providersPaneAdd
	providersPaneAlias
	providersPaneAuth
)

type providerRoute struct {
	pane     providersPane
	provider string
	model    string
}
