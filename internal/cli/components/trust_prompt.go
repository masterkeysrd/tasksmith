package components

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"

	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// TrustDecision represents the user's selected trust action.
type TrustDecision string

const (
	TrustDecisionFolder     TrustDecision = "folder"
	TrustDecisionParent     TrustDecision = "parent"
	TrustDecisionRestricted TrustDecision = "restricted"
	TrustDecisionExit       TrustDecision = "exit"
)

// TrustPromptProps configures the interactive TrustPrompt component.
type TrustPromptProps struct {
	Status   api.TrustStatus
	OnSelect func(decision TrustDecision)
	OnCancel func()
}

func inlineTrustPrompt(status api.WorkspaceStatus) kitex.Node {
	return inlineTrustPromptFC.Props(status)
}

var inlineTrustPromptFC = kitex.FC("InlineTrustPrompt", func(status api.WorkspaceStatus) kitex.Node {
	st := controller.Use()
	sheet := styles.UseCommon()
	failure, setFailure := kitex.UseState("")

	return kitex.Fragment(
		kitex.If(failure() != "", func() kitex.Node {
			return kitex.Span.Style(sheet.Error, kitex.Text(failure()))
		}),
		TrustPrompt(TrustPromptProps{
			Status: toTrustStatus(status),
			OnSelect: func(decision TrustDecision) {
				switch decision {
				case TrustDecisionFolder, TrustDecisionParent:
					scope := api.TrustScope(decision)
					if err := st.TrustWorkspace(context.Background(), st.Client(), scope, status); err != nil {
						setFailure("Could not trust workspace: " + err.Error())
					}
				case TrustDecisionRestricted:
					st.Slot.Update((*uistate.SlotState).DismissWorkspaceTrust)
				case TrustDecisionExit:
					st.App.Update((*uistate.AppState).RequestExit)
				}
			},
		}),
	)
})

type trustPromptStyles struct {
	styles.Common
	section style.Style
}

func newTrustPromptStyles(s *theme.Scheme) trustPromptStyles {
	common := styles.NewCommon(s)

	return trustPromptStyles{
		Common:  common,
		section: common.Column.MarginBottom(1),
	}
}

// TrustPrompt renders the interactive repository trust gate matching section 4.1.
func TrustPrompt(props TrustPromptProps) kitex.Node {
	return trustPromptFC.Props(props)
}

var trustPromptFC = kitex.FC("TrustPrompt", func(props TrustPromptProps) kitex.Node {
	sheet := styles.Use(newTrustPromptStyles)

	folderPath := props.Status.Path
	parentPath := filepath.Dir(folderPath)

	headerNodes := []kitex.Node{
		kitex.Box.Style(
			sheet.section,
			kitex.Box.Style(
				sheet.Row,
				kitex.Span.Style(
					sheet.Title, kitex.Text(folderPath)),
			),
		),
	}

	if props.Status.FingerprintChanged {
		headerNodes = append(headerNodes, kitex.Span.Style(
			sheet.Warning,
			kitex.Text("Executable configuration changed since approval. Review it before trusting again.")))
	}

	execs := props.Status.Executables
	if len(execs.MCPServers) > 0 || len(execs.CustomTools) > 0 || len(execs.Decisions) > 0 || execs.HasEnv {
		var execLines []kitex.Node
		execLines = append(execLines, kitex.Span.Style(
			sheet.Secondary, kitex.Text("This project ships executable configuration:")))

		if len(execs.MCPServers) > 0 {
			label := fmt.Sprintf(
				"  ▸ %d MCP server(s)  %s",
				len(execs.MCPServers),
				strings.Join(execs.MCPServers, ", "),
			)
			execLines = append(execLines, kitex.Span.Style(
				sheet.Muted, kitex.Text(label)))
		}

		if len(execs.CustomTools) > 0 {
			label := fmt.Sprintf(
				"  ▸ %d custom tool(s) %s",
				len(execs.CustomTools),
				strings.Join(execs.CustomTools, ", "),
			)
			execLines = append(execLines, kitex.Span.Style(
				sheet.Muted, kitex.Text(label)))
		}

		if len(execs.Decisions) > 0 {
			label := fmt.Sprintf("  ▸ %d decision(s)   %s", len(execs.Decisions), strings.Join(execs.Decisions, ", "))
			execLines = append(execLines, kitex.Span.Style(
				sheet.Muted, kitex.Text(label)))
		}

		if execs.HasEnv {
			execLines = append(execLines, kitex.Span.Style(
				sheet.Muted, kitex.Text("  ▸ .env               loaded into tool environments")))
		}

		headerNodes = append(headerNodes, kitex.Box.Style(
			sheet.section, execLines...))
	} else {
		headerNodes = append(headerNodes, kitex.Box.Style(
			sheet.section,
			kitex.Span.Style(
				sheet.Muted, kitex.Text("No project tools or MCP servers found.")),
		))
	}

	header := kitex.Box.Style(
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

	return Picker(pickerProps)
})
