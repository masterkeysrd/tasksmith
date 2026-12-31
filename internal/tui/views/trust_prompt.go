package components

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/ui/state"

	"github.com/masterkeysrd/kite/term/ui"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type TrustPromptStyles struct {
	styles.Common
	Section style.Style
}

func NewTrustPromptStyles(s *theme.Scheme) TrustPromptStyles {
	common := styles.NewCommon(s)

	return TrustPromptStyles{
		Common:  common,
		Section: common.Column.MarginBottom(1),
	}
}

// TrustPromptProps configures the interactive TrustPrompt component.
type TrustPromptProps struct {
	Status   api.TrustStatus
	Busy     bool
	OnSelect func(decision TrustDecision)
	OnCancel func()
}

// TrustPrompt renders the interactive repository trust gate matching section 4.1.
var TrustPrompt = kx.FC("TrustPrompt", func(props TrustPromptProps) kx.Node {
	sheet := styles.Use(NewTrustPromptStyles)

	folderPath := props.Status.Path
	parentPath := filepath.Dir(folderPath)

	headerNodes := []kx.Node{
		ui.Box.Style(
			sheet.Section,
			ui.Box.Style(
				sheet.Row,
				ui.Span.Style(
					sheet.Title, kx.Text(folderPath)),
			),
		),
	}
	if props.Busy {
		headerNodes = append(headerNodes, uicomponents.Alert.Props(uicomponents.AlertProps{
			Tone:         uicomponents.ToneWarning,
			MarginBottom: 1,
			Message:      "Loading… Applying trust decision.",
		}))
	}

	if props.Status.FingerprintChanged {
		headerNodes = append(headerNodes, uicomponents.Alert.Props(uicomponents.AlertProps{
			Tone:         uicomponents.ToneWarning,
			MarginBottom: 1,
			Message:      "Executable configuration changed since approval. Review it before trusting again.",
		}))
	}

	execs := props.Status.Executables
	if len(execs.MCPServers) > 0 || len(execs.CustomTools) > 0 || len(execs.Decisions) > 0 || execs.HasEnv {
		execRow := func(prefix, detail string) kx.Node {
			return ui.Box.Style(
				sheet.Row,
				ui.Span.Style(sheet.Warning, kx.Text("  "+prefix)),
				ui.Span.Style(sheet.Muted, kx.Text(detail)),
			)
		}

		var execLines []kx.Node
		execLines = append(execLines, ui.Span.Style(
			sheet.Secondary, kx.Text("This project ships executable configuration:")))

		if len(execs.MCPServers) > 0 {
			execLines = append(execLines, execRow(
				fmt.Sprintf("▸ %d MCP server(s)  ", len(execs.MCPServers)),
				strings.Join(execs.MCPServers, ", "),
			))
		}

		if len(execs.CustomTools) > 0 {
			execLines = append(execLines, execRow(
				fmt.Sprintf("▸ %d custom tool(s) ", len(execs.CustomTools)),
				strings.Join(execs.CustomTools, ", "),
			))
		}

		if len(execs.Decisions) > 0 {
			execLines = append(execLines, execRow(
				fmt.Sprintf("▸ %d decision(s)   ", len(execs.Decisions)),
				strings.Join(execs.Decisions, ", "),
			))
		}

		if execs.HasEnv {
			execLines = append(execLines, execRow(
				"▸ .env               ",
				"loaded into tool environments",
			))
		}

		headerNodes = append(headerNodes, ui.Box.Style(
			sheet.Section, execLines...))
	} else {
		headerNodes = append(headerNodes, ui.Box.Style(
			sheet.Section,
			ui.Span.Style(
				sheet.Muted, kx.Text("No project tools or MCP servers found.")),
		))
	}

	header := ui.Box.Style(
		sheet.Column, headerNodes...)

	options := []uicomponents.Option{
		{
			Value:       string(TrustDecisionFolder),
			Label:       "Trust this folder",
			Description: "Load project agents, tools, MCP servers and .env",
		},
		{
			Value:       string(TrustDecisionParent),
			Label:       fmt.Sprintf("Trust all folders in %s", parentPath),
			Description: "Remember trust for every repo under the parent directory",
		},
		{
			Value:       string(TrustDecisionRestricted),
			Label:       "Restricted mode",
			Description: "Read-only session. Project tools, MCP and .env are ignored",
		},
		{
			Value:       string(TrustDecisionExit),
			Label:       "Exit",
			Description: "Quit without running TaskSmith",
		},
	}

	pickerProps := PickerProps{
		Title:  "Do you trust the files in this folder?",
		Header: header,
		Bindings: []uicomponents.KeyBinding{
			{Key: "↑/↓", Label: "navigate"},
			{Key: "enter", Label: "select"},
			{Key: "esc", Label: "exit"},
		},
		Options: options,
		OnSelect: func(opt uicomponents.Option) {
			if props.OnSelect != nil {
				props.OnSelect(TrustDecision(opt.Value))
			}
		},
		OnCancel: func() {
			if props.OnCancel != nil {
				props.OnCancel()
			} else if props.OnSelect != nil {
				props.OnSelect(TrustDecisionExit)
			}
		},
	}

	return Picker.Props(pickerProps)
})

type InlineTrustPromptProps struct{ Status api.WorkspaceStatus }

var InlineTrustPrompt = kx.FC("InlineTrustPrompt", func(props InlineTrustPromptProps) kx.Node {
	status := props.Status
	st := controller.Use()
	sheet := styles.UseCommon()
	failure, setFailure := kx.UseState("")
	trusting, setTrusting := kx.UseState(false)

	return kx.Fragment(
		kx.If(failure() != "", func() kx.Node {
			return ui.Span.Style(sheet.Error, kx.Text(failure()))
		}),
		TrustPrompt.Props(TrustPromptProps{
			Status: toTrustStatus(status),
			Busy:   trusting(),
			OnSelect: func(decision TrustDecision) {
				switch decision {
				case TrustDecisionFolder, TrustDecisionParent:
					scope := api.TrustScope(decision)

					if trusting() {
						return
					}
					setTrusting(true)
					setFailure("")

					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
						defer cancel()

						if err := st.TrustWorkspace(ctx, st.Client(), scope, status); err != nil {
							setTrusting(false)
							setFailure("Could not trust workspace: " + err.Error())
						} else {
							setTrusting(false)
						}
					}()
				case TrustDecisionRestricted:
					st.Slot.Update((*uistate.SlotState).DismissWorkspaceTrust)
				case TrustDecisionExit:
					st.App.Update((*uistate.AppState).RequestExit)
				}
			},
		}),
	)
})

// TrustDecision represents the user's selected trust action.
type TrustDecision string

const (
	TrustDecisionFolder     TrustDecision = "folder"
	TrustDecisionParent     TrustDecision = "parent"
	TrustDecisionRestricted TrustDecision = "restricted"
	TrustDecisionExit       TrustDecision = "exit"
)
