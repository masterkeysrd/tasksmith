package store

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
)

type Store struct {
	app          *kites.Store[AppState]
	stream       *kites.Store[StreamState]
	conversation *conversationAccumulator
	onboarding   *kites.Store[OnboardingState]
	session      *kites.Store[SessionState]
	navigation   struct {
		sync.Mutex
		generation uint64
		switchGen  uint64
		cancel     context.CancelFunc
		creating   *draftCreation
	}
	daemonOps              sync.Mutex
	sessMu                 sync.Mutex
	activeClient           *client.Client
	activeOpts             InitSessionOptions
	activeCtx              context.Context
	activeCancel           context.CancelFunc
	activeLifecycle        *sessionLifecycle
	sessionGen             uint64
	streamCancel           context.CancelFunc
	streamDone             chan struct{}
	modeDebounceTimer      *time.Timer
	modeDebounceDelay      time.Duration
	workspaceSandboxMode   api.SandboxMode
	diagnosticSession      string
	diagnosticConfig       api.SessionConfig
	displayedDiagnostics   []api.SessionDiagnostic
	stagedMedia            map[string]stagedMediaItem
	mcpSettleInterval      time.Duration
	mcpSettleTimeout       time.Duration
	quotaPrefetchMu        sync.Mutex
	quotaPrefetchInFlight  bool
	slot                   *kites.Store[SlotState]
	nextSlotID             atomic.Uint64
	providerAuthLauncherMu sync.RWMutex
	providerAuthLauncher   func(provider string)
	statusLine             *kites.Store[statusLineState]
	subagentOpenerMu       sync.RWMutex
	subagentOpener         func(string)
	transcript             *kites.Store[TranscriptState]
}

func New() *Store {
	s := &Store{
		app:    kites.Create(AppState{Hint: DefaultHint, DaemonStatus: DaemonConnected}),
		stream: kites.Create(StreamState{}),
		onboarding: kites.Create(OnboardingState{
			DisabledTools: make(map[string]bool),
			DisabledMCPs:  make(map[string]bool),
			DefaultMode:   api.ModeDefault,
			Scope:         "workspace",
		}),
		session:           kites.Create(SessionState{Config: api.SessionConfig{Mode: api.ModeDefault}}),
		modeDebounceDelay: 500 * time.Millisecond,
		stagedMedia:       make(map[string]stagedMediaItem),
		mcpSettleInterval: 400 * time.Millisecond,
		mcpSettleTimeout:  10 * time.Second,
		slot:              kites.Create(SlotState{}),
		statusLine:        kites.Create(statusLineState{cfg: defaultStatusLine(false)}),
		transcript:        kites.Create(TranscriptState{}),
	}
	s.conversation = s.newConversationAccumulator()
	s.conversation.frame = 25 * time.Millisecond

	return s
}

func (s *Store) Close() {
	s.ResetSession()
	s.conversation.reset()
	s.ClearSlot()
	s.SetProviderAuthLauncher(nil)
	s.SetSubagentOpener(nil)
}

var defaultStore = New()

func Default() *Store { return defaultStore }

var storeContext = kitex.CreateContext[*Store](defaultStore)

func Provider(s *Store, children ...trail.Node) trail.Node {
	if s == nil {
		s = defaultStore
	}

	return storeContext.Provider(s, children...)
}

func Use() *Store {
	if s := kitex.UseContext(storeContext); s != nil {
		return s
	}

	return defaultStore
}
