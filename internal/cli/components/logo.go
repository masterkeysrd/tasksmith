package components

import (
	"image/color"
	"time"

	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type MascotMarkStyles struct {
	Root, Top, Center, Base style.Style
}

func NewMascotMarkStyles(s *theme.Scheme) MascotMarkStyles {
	row := style.S().WhiteSpace(style.WhiteSpacePre)
	colors := s.Color.BrandMark

	return MascotMarkStyles{
		Root:   styles.NewCommon(s).Column.Display(style.DisplayFlex).MarginRight(3),
		Top:    row.Foreground(colors.Top),
		Center: row.Foreground(colors.Center),
		Base:   row.Foreground(colors.Base),
	}
}

type MascotMarkProps struct{ Pose mascotPose }

var MascotMark = kx.FC("MascotMark", func(props MascotMarkProps) kx.Node {
	sheet := styles.Use(NewMascotMarkStyles)
	rows := mascotRows[props.Pose]

	return term.Box.Style(sheet.Root,
		term.Span.Style(sheet.Top, kx.Text(rows[0])),
		term.Span.Style(sheet.Center, kx.Text(rows[1])),
		term.Span.Style(sheet.Base, kx.Text(rows[2])),
	)
})

type AnimatedMascotProps struct{ IdleWait time.Duration }

var AnimatedMascot = kx.FC("AnimatedMascot", func(props AnimatedMascotProps) kx.Node {
	getState, setState := kx.UseState(mascotAnimationState{})
	state := getState()

	frame := mascotAnimation[state.step]
	if state.step == mascotIdleStep {
		frame.delay = props.IdleWait
	}

	onInput := func() {
		setState(mascotAnimationState{step: mascotIdleStep, activity: getState().activity + 1})
	}
	trail.UseInput(func(_ string, _ event.KeyEvent) { onInput() })

	doc := term.UseDocument()
	kx.UseEffectCleanup(func() func() {
		if d := doc(); d != nil {
			sub := d.AddEventListener(event.EventPaste, func(event.Event) { onInput() }, event.Capture())
			return sub.Cancel
		}

		return nil
	})

	kx.UseTimeout(func() {
		if getState() != state {
			return
		}

		next := state.step + 1
		if next == len(mascotAnimation) {
			next = mascotIdleStep
		}
		setState(mascotAnimationState{step: next, activity: state.activity})
	}, frame.delay, state)

	return MascotMark.Props(MascotMarkProps{Pose: frame.pose})
})

const (
	logoLine1 = " ◥██████████◣"
	logoLine2 = "     ▐██▌    "
	logoLine3 = "    ◢████◣   "
)

// LogoLines returns the resting mascot rows paired with their per-row colors
// for callers rendering the mark outside the component tree, such as the
// post-REPL exit summary.
func LogoLines() ([]string, []color.Color) {
	colors := theme.BrandMarkColors()
	rows := mascotRows[mascotReady]

	return rows[:], []color.Color{colors.Top, colors.Center, colors.Base}
}

type mascotPose uint8

const (
	mascotReady mascotPose = iota
	mascotT
	mascotMorph
	mascotBlink
	mascotLeft
	mascotRight
)

const (
	mascotHelmet   = "  ▜████████▛ "
	mascotBoots    = "    ▟▛▀▀▜▙   "
	mascotIdleStep = 2
	mascotIdleWait = 4 * time.Second
)

var mascotRows = [...][3]string{
	mascotReady: {mascotHelmet, "     █▜▛█    ", mascotBoots},
	mascotT:     {logoLine1, logoLine2, logoLine3},
	mascotMorph: {mascotHelmet, logoLine2, mascotBoots},
	mascotBlink: {mascotHelmet, "     ████    ", mascotBoots},
	mascotLeft:  {mascotHelmet, "     ▛█▜█    ", mascotBoots},
	mascotRight: {mascotHelmet, "     █▛█▜    ", mascotBoots},
}

var mascotAnimation = [...]struct {
	pose  mascotPose
	delay time.Duration
}{
	{mascotT, 400 * time.Millisecond},
	{mascotMorph, 300 * time.Millisecond},
	{mascotReady, mascotIdleWait},
	{mascotBlink, 140 * time.Millisecond},
	{mascotReady, 700 * time.Millisecond},
	{mascotLeft, 350 * time.Millisecond},
	{mascotRight, 350 * time.Millisecond},
}

type mascotAnimationState struct {
	step     int
	activity uint64
}
