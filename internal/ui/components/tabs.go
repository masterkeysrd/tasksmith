package components

import (
	"cmp"
	"slices"
	"strconv"

	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
)

type Tab struct {
	Label    string
	Meta     string
	MetaNode kx.Node
	Content  func() kx.Node
}

type TabChrome struct {
	Actions             []KeyAction
	OverrideBindings    []KeyBinding
	Notice, Error, Meta string
	LockKeys            bool
}

type TabsProps struct {
	Title, Subtitle, Notice, Error string
	Header                         kx.Node
	OuterStyle                     *style.Style
	Tabs                           []Tab
	Numbered                       bool
	Meta                           string
	MetaNode                       kx.Node
	DefaultActive                  int
	Active                         *int
	OnChange                       func(int)
	ArrowKeys                      bool
	SwitchHint, SwitchLabel        string
	FooterActions                  []KeyAction
}

var Tabs = kx.FC("Tabs", func(p TabsProps) kx.Node {
	selected, setSelected := kx.UseState(p.DefaultActive)

	active := selected()
	if p.Active != nil {
		active = *p.Active
	}
	active = ClampCursor(active, len(p.Tabs))
	change := func(i int) {
		if p.Active == nil {
			setSelected(i)
		}

		if p.OnChange != nil {
			p.OnChange(i)
		}
	}

	return TabPanel.Props(TabPanelProps{
		TabsProps: p,
		Key:       strconv.Itoa(active),
		Index:     active,
		Change:    change,
	})
})

type TabPanelProps struct {
	TabsProps
	Key    string
	Index  int
	Change func(int)
}

var TabPanel = kx.FC("TabPanel", func(p TabPanelProps) kx.Node {
	display, setDisplay := kx.UseState(tabDisplay{})
	publisher := kx.UseMemo(func() *tabPublisher {
		return &tabPublisher{publish: func(next tabDisplay) {
			prev := display()
			if prev.notice != next.notice || prev.failure != next.failure || prev.meta != next.meta ||
				prev.locked != next.locked || !slices.Equal(prev.bindings, next.bindings) {
				setDisplay(next)
			}
		}}
	})
	d := display()

	actions := TabKeyActions(len(p.Tabs), p.Index, p.Change, false)
	if len(actions) > 0 {
		if p.ArrowKeys {
			actions[0].Keys = append(actions[0].Keys, "right", "l")
			actions[1].Keys = append(actions[1].Keys, "left", "h")
		}
		actions[0].Hint = cmp.Or(p.SwitchHint, actions[0].Hint)
		actions[0].Label = cmp.Or(p.SwitchLabel, actions[0].Label)
	}
	navigation := UseKeyMap(actions, !d.locked)
	footer := UseKeyMap(p.FooterActions, !d.locked)

	bar := TabBarProps{
		Active:       p.Index,
		Numbered:     p.Numbered,
		Meta:         p.Meta,
		MetaNode:     p.MetaNode,
		MarginBottom: 1,
	}
	for _, t := range p.Tabs {
		bar.Tabs = append(bar.Tabs, TabItem{Label: t.Label})
	}
	var body kx.Node

	if len(p.Tabs) > 0 {
		t := p.Tabs[p.Index]
		if t.MetaNode != nil || t.Meta != "" {
			bar.Meta, bar.MetaNode = t.Meta, t.MetaNode
		}

		if d.meta != "" {
			bar.Meta, bar.MetaNode = d.meta, nil
		}

		if t.Content != nil {
			body = tabContext.Provider(publisher, TabContent.Props(TabContentProps{
				Content: t.Content,
			}))
		}
	}

	return Panel.Props(PanelProps{
		Title:      p.Title,
		Subtitle:   p.Subtitle,
		Header:     p.Header,
		OuterStyle: p.OuterStyle,
		Notice: cmp.Or(
			d.notice,
			p.Notice,
		),
		Error:    cmp.Or(d.failure, p.Error),
		Bindings: slices.Concat(navigation, d.bindings, footer),
	}, TabBar.Props(bar), body)
})

type TabContentProps struct{ Content func() kx.Node }

var TabContent = kx.FC("TabContent", func(p TabContentProps) kx.Node { return p.Content() })

type tabDisplay struct {
	bindings              []KeyBinding
	notice, failure, meta string
	locked                bool
}

type tabPublisher struct{ publish func(tabDisplay) }

var tabContext = kx.CreateContext(&tabPublisher{
	publish: func(tabDisplay) {},
})

func UseTabChrome(c TabChrome) {
	publisher := kx.UseContext(tabContext)

	bindings := UseKeyMap(c.Actions, !c.LockKeys)
	if c.LockKeys {
		bindings = c.OverrideBindings
	}
	next := tabDisplay{
		bindings: bindings,
		notice:   c.Notice,
		failure:  c.Error,
		meta:     c.Meta,
		locked:   c.LockKeys,
	}

	kx.UseLayoutEffect(func() {
		publisher.publish(next)
	}, next)

	kx.UseLayoutEffectCleanup(func() func() {
		return func() {
			publisher.publish(tabDisplay{})
		}
	})
}
