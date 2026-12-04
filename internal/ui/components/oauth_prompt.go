package components

import (
	"cmp"
	"context"
	"strings"

	"github.com/masterkeysrd/kite/dom"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/clipboard"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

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

type oauthPromptStyles struct {
	styles.Common
	Body  style.Style
	URL   style.Style
	Input style.Style
}

func newOAuthPromptStyles(s *theme.Scheme) oauthPromptStyles {
	common := styles.NewCommon(s)

	return oauthPromptStyles{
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

func OAuthPrompt(props OAuthPromptProps) kitex.Node {
	return oauthPromptFC.Props(props)
}

var oauthPromptFC = kitex.FC("OAuthPrompt", func(props OAuthPromptProps) kitex.Node {
	st := styles.Use(newOAuthPromptStyles)
	term := kitex.UseTerminal()
	input := kitex.UseRef[dom.Element](nil)
	value, setValue := kitex.UseState("")
	copyNotice, setCopyNotice := kitex.UseState("")
	trail.UseFocus(input, trail.FocusOptions{AutoFocus: true, IsActive: !props.BrowserOnly})
	cancelWrite := kitex.UseRef[context.CancelFunc](nil)
	stopWrite := func() {
		if cancelWrite.Current != nil {
			cancelWrite.Current()
		}
	}
	kitex.UseEffectCleanup(func() func() {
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

				write := clipboard.WriteText(term(), props.AuthURL)
				if write == nil {
					setCopyNotice("Clipboard unavailable.")
					return
				}

				ctx, cancel := context.WithCancel(context.Background())
				cancelWrite.Current = cancel
				write.Then(func(struct{}) {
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

	line := func(face style.Style, text string) kitex.Node {
		return kitex.Box.Style(st.Row,
			kitex.Span.Style(face, kitex.Text(text)),
		)
	}

	return Panel(PanelProps{Title: props.Title, Bindings: bindings},
		kitex.Box.Style(st.Body,
			line(st.Secondary, "✻ A browser window will open for authentication"),
			kitex.If(props.Status != "", func() kitex.Node {
				return line(st.Warning, props.Status)
			}),
			kitex.If(!props.BrowserOnly, func() kitex.Node {
				return kitex.Fragment(
					line(st.Secondary, "If your browser doesn't open automatically, copy this URL manually:"),
					line(st.URL, cmp.Or(props.AuthURL, "Waiting for the authorization URL…")),
					kitex.If(copyNotice() != "", func() kitex.Node {
						return line(st.Secondary, copyNotice())
					}),
					line(
						st.Secondary,
						"If the redirect page shows a connection error, paste the URL from your browser's address bar:",
					),
					kitex.Box.Style(st.Row,
						kitex.Span.Style(st.Secondary, kitex.Text("URL > ")),
						kitex.Input(kitex.InputProps{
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
