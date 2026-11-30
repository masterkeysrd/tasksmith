package controller

import (
	"context"
	"github.com/masterkeysrd/kite/extras/kites"
	"sync"
	"time"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

type Controller struct {
	App        *kites.Store[uistate.AppState]
	Stream     *kites.Store[uistate.StreamState]
	Workspace  *kites.Store[uistate.WorkspaceState]
	Session    *kites.Store[uistate.SessionState]
	Slot       *kites.Store[uistate.SlotState]
	Transcript *kites.Store[uistate.TranscriptState]

	conversation *conversationAccumulator

	navigation struct {
		sync.Mutex
		generation uint64
		switchGen  uint64
		cancel     context.CancelFunc
		creating   *draftCreation
	}
	daemonOps             sync.Mutex
	sessMu                sync.Mutex
	activeClient          *client.Client
	activeOpts            InitSessionOptions
	activeCtx             context.Context
	activeCancel          context.CancelFunc
	activeLifecycle       *sessionLifecycle
	sessionGen            uint64
	streamCancel          context.CancelFunc
	streamDone            chan struct{}
	modeDebounceTimer     *time.Timer
	modeDebounceDelay     time.Duration
	workspaceSandboxMode  api.SandboxMode
	diagnosticSession     string
	diagnosticConfig      api.SessionConfig
	displayedDiagnostics  []api.SessionDiagnostic
	stagedMedia           map[string]stagedMediaItem
	mcpSettleInterval     time.Duration
	mcpSettleTimeout      time.Duration
	quotaPrefetchMu       sync.Mutex
	quotaPrefetchInFlight bool

	providerAuthLauncherMu sync.RWMutex
	providerAuthLauncher   func(provider string)

	subagentOpenerMu sync.RWMutex
	subagentOpener   func(string)
}

func New() *Controller {
	s := &Controller{
		App:        uistate.NewApp(),
		Stream:     uistate.NewStream(),
		Workspace:  uistate.NewWorkspace(),
		Session:    uistate.NewSession(),
		Slot:       uistate.NewSlot(),
		Transcript: uistate.NewTranscript(),

		modeDebounceDelay: 500 * time.Millisecond,
		stagedMedia:       make(map[string]stagedMediaItem),
		mcpSettleInterval: 400 * time.Millisecond,
		mcpSettleTimeout:  10 * time.Second,
	}
	s.conversation = s.newConversationAccumulator()
	s.conversation.frame = 25 * time.Millisecond

	return s
}

func (s *Controller) Close() {
	s.ResetSession()
	s.conversation.reset()
	s.Slot.Reset()
	s.SetProviderAuthLauncher(nil)
	s.SetSubagentOpener(nil)
}

var controllerContext = kitex.CreateContext[*Controller](nil)

func Provider(s *Controller, children ...kitex.Node) kitex.Node {
	if s == nil {
		panic("controller.Provider requires a non-nil *controller.Controller")
	}

	var node kitex.Node = controllerContext.Provider(s, children...)
	node = uistate.TranscriptCtx.Provider(s.Transcript, node)
	node = uistate.SlotCtx.Provider(s.Slot, node)
	node = uistate.SessionCtx.Provider(s.Session, node)
	node = uistate.WorkspaceCtx.Provider(s.Workspace, node)
	node = uistate.StreamCtx.Provider(s.Stream, node)

	return uistate.AppCtx.Provider(s.App, node)
}

func Use() *Controller {
	if s := kitex.UseContext(controllerContext); s != nil {
		return s
	}

	panic("controller.Use called outside controller.Provider")
}

// SetProviderAuthLauncher registers the callback invoked when the inline
// re-authentication prompt starts a provider sign-in flow.
func (s *Controller) SetProviderAuthLauncher(fn func(provider string)) {
	s.providerAuthLauncherMu.Lock()
	s.providerAuthLauncher = fn
	s.providerAuthLauncherMu.Unlock()
}

// LaunchProviderAuth triggers the registered provider sign-in screen, if any.
func (s *Controller) LaunchProviderAuth(provider string) {
	s.providerAuthLauncherMu.RLock()
	fn := s.providerAuthLauncher
	s.providerAuthLauncherMu.RUnlock()

	if fn != nil {
		fn(provider)
	}
}
