package command

import (
	"fmt"
	"maps"
	"strings"
	"unicode/utf8"

	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
)

// catalogGutterWidth covers the cursor marker, status glyph, and separator
// rendered before each name.
const catalogGutterWidth = 4

// catalogColumnGap keeps each column's text from touching the next column.
const catalogColumnGap = 2

type ProvidersCatalogPaneProps struct {
	Client   *client.Client
	Provider api.WorkspaceProvider
	OnBack   func()
	// onAdd commits the picked entries as one manifest write.
	OnAdd func(entries []api.ProviderModelRequest, message string)
}

// ProvidersCatalogPane browses the provider type's model catalog (loom
// models.dev metadata, or ollama's live endpoint) and adds the checked
// entries to the manifest.
var ProvidersCatalogPane = kx.FC("ProvidersCatalogPane", func(props ProvidersCatalogPaneProps) kx.Node {
	picked, setPicked := kx.UseState[map[string]bool](nil)
	provider := props.Provider
	catalog := queries.UseProviderCatalog(props.Client, provider.Name)

	loadErr := ""
	if catalog.Error != nil {
		loadErr = catalog.Error.Error()
	}

	toggle := func(id string) {
		next := map[string]bool{}
		maps.Copy(next, picked())
		next[id] = !next[id]
		setPicked(next)
	}

	commit := func() {
		var reqs []api.ProviderModelRequest

		for _, e := range catalog.Data {
			if picked()[e.ID] && !e.Listed {
				reqs = append(reqs, api.ProviderModelRequest{
					ID: e.ID, Name: firstNonEmpty(strings.TrimSpace(e.Name), e.ID),
					Context: e.ContextLimit, Output: e.OutputLimit,
				})
			}
		}

		if len(reqs) == 0 {
			return
		}
		message := fmt.Sprintf("Added %d model(s) to %s.", len(reqs), provider.Name)
		setPicked(map[string]bool{})
		props.OnAdd(reqs, message)
	}

	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{Keys: []string{"esc", "escape"}, Label: "Back", OnPress: props.OnBack},
	}, !catalog.IsLoading && len(catalog.Data) == 0)
	if catalog.IsLoading {
		return uicomponents.Panel.Props(uicomponents.PanelProps{Title: "Loading " + provider.Type + " catalog…"})
	}

	title := "Catalog · " + provider.Name

	subtitle := provider.Type
	if loadErr != "" {
		subtitle += " · catalog unavailable: " + loadErr
	}
	pickCount := 0

	for _, e := range catalog.Data {
		if picked()[e.ID] && !e.Listed {
			pickCount++
		}
	}

	if pickCount > 0 {
		subtitle += fmt.Sprintf(" · %d selected (ctrl+s adds)", pickCount)
	}

	options := make([]uicomponents.Option, 0, len(catalog.Data))
	detailWidth := 0
	nameWidth := 0

	for _, e := range catalog.Data {
		label := strings.TrimSpace(e.Name)
		if label == "" {
			label = e.ID
		}

		var parts []string
		if e.ContextLimit > 0 {
			parts = append(parts, format.Tokens(e.ContextLimit)+" ctx")
		}

		if e.Pricing != nil && (e.Pricing.Input > 0 || e.Pricing.Output > 0) {
			parts = append(parts, fmt.Sprintf("$%s/$%s /M", trimPrice(e.Pricing.Input), trimPrice(e.Pricing.Output)))
		}

		badge := catalogBadge(e.Listed, picked()[e.ID])

		desc := format.CompactSingleLine(strings.TrimSpace(e.Description), 200)
		nameWidth = max(nameWidth, utf8.RuneCountInString(label))

		detailWidth = max(detailWidth, utf8.RuneCountInString(strings.Join(parts, " · ")))

		options = append(options, uicomponents.Option{
			Value:       e.ID,
			Label:       label,
			Description: strings.Join(parts, " · "),
			Search:      e.ID + " " + e.Description,
			Cells:       []string{label, strings.Join(parts, " · "), desc},
			Icon:        uicomponents.Badge.Props(badge),
		})
	}

	if len(options) == 0 {
		return uicomponents.Panel.Props(uicomponents.PanelProps{
			Title:    title,
			Subtitle: provider.Type,
			Error:    loadErr,
			Notice:   "(no catalog entries — press n in the model list to enter a custom id)",
			Bindings: bindings,
		})
	}

	pickerProps := components.NewPicker(title, options, func(opt uicomponents.Option) {
		for _, e := range catalog.Data {
			if e.ID == opt.Value && !e.Listed {
				toggle(e.ID)
				return
			}
		}
	})
	pickerProps.Subtitle = subtitle
	pickerProps.Filterable = true
	// The catalog holds hundreds of entries, so the filter owns every printable
	// key; committing runs on the ctrl+s chord and toggling on enter.
	pickerProps.FilterSafeKeys = true
	// The name column also holds the cursor prefix and status glyph; the
	// description column is flexible and takes the remaining width.
	pickerProps.Columns = []uicomponents.Column{
		{Width: min(nameWidth, 40) + catalogGutterWidth + catalogColumnGap, Align: style.TextAlignLeft},
		{Width: min(max(detailWidth, 1), 40) + catalogColumnGap, Align: style.TextAlignLeft},
		{Width: 0, Align: style.TextAlignLeft},
	}
	pickerProps.Footer = func(opt uicomponents.Option) string {
		for _, e := range catalog.Data {
			if e.ID == opt.Value {
				return format.CompactSingleLine(strings.TrimSpace(e.Description), 100)
			}
		}

		return ""
	}
	pickerProps.Bindings = []uicomponents.KeyBinding{
		{Key: "↑/↓", Label: "Select"},
		{Key: "type", Label: "Filter"},
		{Key: "enter", Label: "Toggle"},
		{Key: "ctrl+s", Label: "Add selected"},
		{Key: "esc", Label: "Back"},
	}
	pickerProps.Keys = map[string]func(uicomponents.Option){
		"ctrl+s": func(_ uicomponents.Option) { commit() },
	}
	pickerProps.OnCancel = props.OnBack

	return components.Picker.Props(pickerProps)
})

// catalogBadge always yields a one-cell glyph so labels stay aligned whether a
// row is declared, selected, or neither.
func catalogBadge(listed, selected bool) uicomponents.BadgeProps {
	switch {
	case listed:
		return uicomponents.BadgeProps{Icon: "✔", Tone: uicomponents.ToneSuccess}
	case selected:
		return uicomponents.BadgeProps{Icon: "☑", Tone: uicomponents.ToneSuccess}
	default:
		return uicomponents.BadgeProps{Icon: "☐", Tone: uicomponents.ToneMuted}
	}
}
