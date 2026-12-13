package components

import (
	"cmp"
	"context"
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/internal/ui/clipboard"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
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
	terminal := term.UseTerminal()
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

				write := clipboard.WriteText(terminal(), props.AuthURL)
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

	line := func(face style.Style, text string) kx.Node {
		return term.Box.Style(st.Row,
			term.Span.Style(face, kx.Text(text)),
		)
	}

	return Panel.Props(PanelProps{Title: props.Title, Bindings: bindings},
		term.Box.Style(st.Body,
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
					term.Box.Style(st.Row,
						term.Span.Style(st.Secondary, kx.Text("URL > ")),
						term.Input(term.InputProps{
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
