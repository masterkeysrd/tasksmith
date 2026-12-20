package components

import (
	"cmp"
	"context"
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/promise"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/clipboard"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type OAuthPromptStyles struct {
	styles.Common
	Body  style.Style
	URL   style.Style
	Input style.Style
}

func NewOAuthPromptStyles(s *theme.Scheme) OAuthPromptStyles {
	common := styles.NewCommon(s)

	return OAuthPromptStyles{
		Common: common,
		Body: common.Column.
			Gap(1, 0),
		URL: common.Accent.
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		Input: style.S().
			Flex(1).
			MinWidth(style.Cells(0)),
	}
}

type OAuthPromptProps struct {
	Title       string
	AuthURL     string
	Status      string
	BrowserOnly bool
	EscLabel    string
	OnCopy      func()
	OnSubmit    func(callbackURL string)
	OnClose     func()
}

var OAuthPrompt = kx.FC("OAuthPrompt", func(props OAuthPromptProps) kx.Node {
	st := styles.Use(NewOAuthPromptStyles)
	terminal := ui.UseTerminal()
	input := kx.UseRef[dom.Element](nil)
	value, setValue := kx.UseState("")
	copyNotice, setCopyNotice := kx.UseState("")
	trail.UseFocus(input, trail.FocusOptions{AutoFocus: true, IsActive: !props.BrowserOnly})
	cancelWrite := kx.UseRef[context.CancelFunc](nil)
	stopWrite := func() {
		if cancelWrite.Current != nil {
			cancelWrite.Current()
		}
	}
	kx.UseEffectCleanup(func() func() {
		setCopyNotice("")
		return stopWrite
	}, props.Status, props.AuthURL)

	bindings := UseKeyMap([]KeyAction{
		{
			Keys:     []string{"ctrl+y"},
			Hint:     "ctrl+y",
			Label:    "Copy URL",
			Disabled: props.BrowserOnly || strings.TrimSpace(props.AuthURL) == "",
			OnPress: func() {
				stopWrite()
				setCopyNotice("")

				ctx, cancel := context.WithCancel(context.Background())

				write := clipboard.WriteText(ctx, terminal(), props.AuthURL)
				if write == nil {
					cancel()
					setCopyNotice("Clipboard unavailable.")

					return
				}

				cancelWrite.Current = cancel
				write.Then(func(promise.None) {
					if ctx.Err() != nil {
						return
					}

					setCopyNotice("Copied authorization URL to clipboard.")

					if props.OnCopy != nil {
						props.OnCopy()
					}
				}, func(err error) {
					if ctx.Err() == nil {
						setCopyNotice("Failed to copy authorization URL: " + err.Error())
					}
				})
			},
		},
		{
			Keys:     []string{"enter"},
			Label:    "Submit pasted URL",
			Disabled: props.BrowserOnly,
			OnPress: func() {
				if pasted := strings.TrimSpace(value()); pasted != "" && props.OnSubmit != nil {
					setValue("")
					props.OnSubmit(pasted)
				}
			},
		},
		{
			Keys:    []string{"esc", "escape"},
			Hint:    "esc",
			Label:   cmp.Or(strings.TrimSpace(props.EscLabel), "Back"),
			OnPress: props.OnClose,
		},
	}, true)

	line := func(face style.Style, text string) kx.Node {
		return ui.Box.Style(st.Row,
			ui.Span.Style(face, kx.Text(text)),
		)
	}

	return Panel.Props(PanelProps{Title: props.Title, Bindings: bindings},
		ui.Box.Style(st.Body,
			line(st.Secondary, "✻ A browser window will open for authentication"),
			kx.If(props.Status != "", func() kx.Node {
				return line(st.Warning, props.Status)
			}),
			kx.If(!props.BrowserOnly, func() kx.Node {
				return kx.Fragment(
					line(st.Secondary, "If your browser doesn't open automatically, copy this URL manually:"),
					line(st.URL, cmp.Or(props.AuthURL, "Waiting for the authorization URL…")),
					kx.If(copyNotice() != "", func() kx.Node {
						return line(st.Secondary, copyNotice())
					}),
					line(
						st.Secondary,
						"If the redirect page shows a connection error, paste the URL from your browser's address bar:",
					),
					ui.Box.Style(st.Row,
						ui.Span.Style(st.Secondary, kx.Text("URL > ")),
						ui.Input(ui.InputProps{
							Ref:           input,
							Style:         st.Input,
							Value:         value(),
							OnValueChange: setValue,
						}),
					),
					line(st.Muted, "Return here after authenticating in your browser. Press Esc to go back."),
				)
			}),
		),
	)
})
