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
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"

	"github.com/masterkeysrd/kite/term"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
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
		term.Box.Style(
			sheet.Section,
			term.Box.Style(
				sheet.Row,
				term.Span.Style(
					sheet.Title, kx.Text(folderPath)),
			),
		),
	}
	if props.Busy {
		headerNodes = append(headerNodes, term.Span.Style(
			sheet.Warning,
			kx.Text("Loading… Applying trust decision.")))
	}

	if props.Status.FingerprintChanged {
		headerNodes = append(headerNodes, term.Span.Style(
			sheet.Warning,
			kx.Text("Executable configuration changed since approval. Review it before trusting again.")))
	}

	execs := props.Status.Executables
	if len(execs.MCPServers) > 0 || len(execs.CustomTools) > 0 || len(execs.Decisions) > 0 || execs.HasEnv {
		var execLines []kx.Node
		execLines = append(execLines, term.Span.Style(
			sheet.Secondary, kx.Text("This project ships executable configuration:")))

		if len(execs.MCPServers) > 0 {
			label := fmt.Sprintf(
				"  ▸ %d MCP server(s)  %s",
				len(execs.MCPServers),
				strings.Join(execs.MCPServers, ", "),
			)
			execLines = append(execLines, term.Span.Style(
				sheet.Muted, kx.Text(label)))
		}

		if len(execs.CustomTools) > 0 {
			label := fmt.Sprintf(
				"  ▸ %d custom tool(s) %s",
				len(execs.CustomTools),
				strings.Join(execs.CustomTools, ", "),
			)
			execLines = append(execLines, term.Span.Style(
				sheet.Muted, kx.Text(label)))
		}

		if len(execs.Decisions) > 0 {
			label := fmt.Sprintf("  ▸ %d decision(s)   %s", len(execs.Decisions), strings.Join(execs.Decisions, ", "))
			execLines = append(execLines, term.Span.Style(
				sheet.Muted, kx.Text(label)))
		}

		if execs.HasEnv {
			execLines = append(execLines, term.Span.Style(
				sheet.Muted, kx.Text("  ▸ .env               loaded into tool environments")))
		}

		headerNodes = append(headerNodes, term.Box.Style(
			sheet.Section, execLines...))
	} else {
		headerNodes = append(headerNodes, term.Box.Style(
			sheet.Section,
			term.Span.Style(
				sheet.Muted, kx.Text("No project tools or MCP servers found.")),
		))
	}

	header := term.Box.Style(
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
			return term.Span.Style(sheet.Error, kx.Text(failure()))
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
