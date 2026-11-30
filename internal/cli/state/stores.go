package state

import (
	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
)

var (
	AppCtx        = kites.NewContext(AppState{Hint: DefaultHint, DaemonStatus: DaemonConnected})
	StreamCtx     = kites.NewContext(StreamState{})
	WorkspaceCtx  = kites.NewContext(WorkspaceState{})
	SessionCtx    = kites.NewContext(SessionState{Config: api.SessionConfig{Mode: api.ModeDefault}})
	SlotCtx       = kites.NewContext(SlotState{})
	StatusLineCtx = kites.NewContext(StatusLineState{cfg: defaultStatusLine(false)})
	TranscriptCtx = kites.NewContext(TranscriptState{})
)

func NewApp() *kites.Store[AppState] {
	return kites.Create(AppCtx.Default().Initial())
}

func NewStream() *kites.Store[StreamState] {
	return kites.Create(StreamCtx.Default().Initial())
}

func NewWorkspace() *kites.Store[WorkspaceState] {
	return kites.Create(WorkspaceCtx.Default().Initial())
}

func NewSession() *kites.Store[SessionState] {
	return kites.Create(SessionCtx.Default().Initial())
}

func NewSlot() *kites.Store[SlotState] {
	return kites.Create(SlotCtx.Default().Initial())
}

func NewStatusLine() *kites.Store[StatusLineState] {
	return kites.Create(StatusLineCtx.Default().Initial())
}

func NewTranscript() *kites.Store[TranscriptState] {
	return kites.Create(TranscriptCtx.Default().Initial())
}

type Stores struct {
	App        *kites.Store[AppState]
	Stream     *kites.Store[StreamState]
	Workspace  *kites.Store[WorkspaceState]
	Session    *kites.Store[SessionState]
	Slot       *kites.Store[SlotState]
	StatusLine *kites.Store[StatusLineState]
	Transcript *kites.Store[TranscriptState]
}

func New() *Stores {
	return &Stores{
		App:        NewApp(),
		Stream:     NewStream(),
		Workspace:  NewWorkspace(),
		Session:    NewSession(),
		Slot:       NewSlot(),
		StatusLine: NewStatusLine(),
		Transcript: NewTranscript(),
	}
}

func Provider(s *Stores, children ...kitex.Node) kitex.Node {
	if s == nil {
		panic("state.Provider requires a non-nil *state.Stores")
	}

	return AppCtx.Provider(s.App,
		StreamCtx.Provider(s.Stream,
			WorkspaceCtx.Provider(s.Workspace,
				SessionCtx.Provider(s.Session,
					SlotCtx.Provider(s.Slot,
						StatusLineCtx.Provider(s.StatusLine,
							TranscriptCtx.Provider(s.Transcript, children...),
						),
					),
				),
			),
		),
	)
}
