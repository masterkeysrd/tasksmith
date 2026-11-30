package store

import (
	"context"
	"sync"
	"time"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

type Store struct {
	Stores *uistate.Stores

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

func New() *Store {
	s := &Store{
		Stores: uistate.New(),

		modeDebounceDelay: 500 * time.Millisecond,
		stagedMedia:       make(map[string]stagedMediaItem),
		mcpSettleInterval: 400 * time.Millisecond,
		mcpSettleTimeout:  10 * time.Second,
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

var storeContext = kitex.CreateContext[*Store](nil)

func Provider(s *Store, children ...kitex.Node) kitex.Node {
	if s == nil {
		panic("store.Provider requires a non-nil *store.Store")
	}

	return uistate.Provider(s.Stores, storeContext.Provider(s, children...))
}

func Use() *Store {
	if s := kitex.UseContext(storeContext); s != nil {
		return s
	}

	panic("store.Use called outside store.Provider")
}
