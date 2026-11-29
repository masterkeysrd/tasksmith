package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
)

// SessionState holds the active session and its configuration, permission mode,
// display model label, background tasks, and context window state.
type SessionState struct {
	Session    *api.Session
	Config     api.SessionConfig
	Context    api.ContextState
	Usage      api.SessionUsage
	ModelLabel string
	// ModelID is the identifier of the model ModelLabel was derived from. A
	// session with no explicit model selection still resolves to one (agent or
	// workspace default), so this is what identifies the active model when
	// Config.Model is empty or an alias.
	ModelID   string
	Model     *api.Model
	Thinking  string
	Tasks     *[]api.Task
	Subagents *[]api.Session
	Ready     bool

	// ModelQuotaBilled reports the active model is billed against a
	// subscription window rather than per token, so usage readouts show
	// remaining capacity instead of a dollar figure.
	ModelQuotaBilled bool
	// Quota is the most recent quota reading for the active model, pushed by
	// the daemon after each turn and on rate limits. nil until first known.
	Quota *api.ModelQuota

	// SandboxMode is the sandbox isolation backend the active or draft session
	// runs under ("native" or "local").
	SandboxMode api.SandboxMode
}

var session = kites.Create(SessionState{Config: api.SessionConfig{Mode: api.ModeDefault}})

// ActiveModelID reports which model the session actually runs on. A draft
// session selects none explicitly — the daemon resolves it to the agent or
// workspace default — and an explicit selection may be an alias, so the
// resolved identifier takes precedence over the raw configuration values.
func (s SessionState) ActiveModelID() string {
	if id := strings.TrimSpace(s.ModelID); id != "" {
		return id
	}
	if s.Session != nil {
		if id := modelIdentifier(s.Session.Model); id != "" {
			return id
		}
		return strings.TrimSpace(s.Session.Config.Model)
	}
	return strings.TrimSpace(s.Config.Model)
}

type ModelLabels struct {
	Full, Compact string
}

func (s SessionState) ModelLabels() ModelLabels {
	label := cmp.Or(strings.Join(strings.Fields(s.ModelLabel), " "), "default")
	if s.Model == nil && strings.TrimSpace(s.ModelID) == "" {
		return ModelLabels{label, label}
	}
	var provider string
	if s.Model != nil {
		provider = strings.Join(strings.Fields(s.Model.Provider), " ")
	}
	for _, id := range []string{s.ModelID, s.Config.Model} {
		if provider != "" {
			break
		}
		if prefix, model, ok := strings.Cut(id, "/"); ok && strings.TrimSpace(model) != "" {
			provider = strings.Join(strings.Fields(prefix), " ")
		}
	}
	if provider == "" {
		return ModelLabels{label, label}
	}
	suffix := " (" + provider + ")"
	if short, ok := strings.CutPrefix(label, provider+"/"); ok && short != "" {
		return ModelLabels{label, short}
	}
	if short, ok := strings.CutSuffix(label, suffix); ok && short != "" {
		return ModelLabels{label, short}
	}
	return ModelLabels{label + suffix, label}
}

type draftCreation struct {
	cancel  context.CancelFunc
	done    chan struct{}
	session *api.Session
	err     error
}

var navigation struct {
	sync.Mutex
	generation uint64
	switchGen  uint64
	cancel     context.CancelFunc
	creating   *draftCreation
}

func cancelPendingSwitchLocked() {
	navigation.switchGen++
	if navigation.cancel != nil {
		navigation.cancel()
		navigation.cancel = nil
	}
}

func invalidateNavigationLocked() {
	navigation.generation++
	cancelPendingSwitchLocked()
	if navigation.creating != nil {
		navigation.creating.cancel()
		navigation.creating = nil
	}
}

func navigationGeneration() uint64 {
	navigation.Lock()
	defer navigation.Unlock()
	return navigation.generation
}

type sessionLifecycle struct {
	gen    uint64
	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

func newSessionLifecycle(parent context.Context, gen uint64) *sessionLifecycle {
	if parent == nil {
		parent = context.Background()
	}
	subCtx, cancel := context.WithCancel(parent)
	return &sessionLifecycle{
		gen:    gen,
		ctx:    subCtx,
		cancel: cancel,
	}
}

func (l *sessionLifecycle) goRun(fn func(ctx context.Context)) bool {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return false
	}
	l.wg.Add(1)
	l.mu.Unlock()

	go func() {
		defer l.wg.Done()
		fn(l.ctx)
	}()
	return true
}

func (l *sessionLifecycle) isClosed() bool {
	l.mu.Lock()
	closed := l.closed
	l.mu.Unlock()
	return closed
}

func (l *sessionLifecycle) stopAndWait() {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	l.cancel()
	l.wg.Wait()
}

var (
	sessMu               sync.Mutex
	activeClient         *client.Client
	activeOpts           InitSessionOptions
	activeCtx            context.Context
	activeCancel         context.CancelFunc
	activeLifecycle      *sessionLifecycle
	sessionGen           uint64
	streamCancel         context.CancelFunc
	streamDone           chan struct{}
	modeDebounceTimer    *time.Timer
	modeDebounceDelay    = 500 * time.Millisecond
	workspaceSandboxMode api.SandboxMode
	diagnosticSession    string
	diagnosticConfig     api.SessionConfig
	displayedDiagnostics []api.SessionDiagnostic
)

func ensureLifecycleLocked() *sessionLifecycle {
	if activeLifecycle != nil {
		return activeLifecycle
	}
	sessionGen++
	lc := newSessionLifecycle(activeCtx, sessionGen)
	activeLifecycle = lc
	activeCtx = lc.ctx
	activeCancel = lc.cancel
	return lc
}

func isActiveLifecycle(lc *sessionLifecycle) bool {
	sessMu.Lock()
	active := activeLifecycle == lc && !lc.isClosed()
	sessMu.Unlock()
	return active
}

func cancelModeDebounceLocked() {
	if modeDebounceTimer != nil {
		modeDebounceTimer.Stop()
		modeDebounceTimer = nil
	}
}

// InitSessionOptions specifies options for initializing or connecting to a session.
type InitSessionOptions struct {
	WorkspaceStatus *api.WorkspaceStatus
	SessionID       string
	Agent           string
	Model           string
	Title           string

	// Sandbox is the requested sandbox isolation backend ("native" or
	// "local") for sessions this REPL creates; empty lets the daemon
	// resolve the host default.
	Sandbox     api.SandboxMode
	StartDaemon func(ctx context.Context, socketPath string) error
}

// InitSession initializes or attaches to a session. It starts background watchers
// for session metadata and stream events.
func InitSession(ctx context.Context, c *client.Client, opts InitSessionOptions) {
	navigation.Lock()
	invalidateNavigationLocked()
	navigation.Unlock()
	sessMu.Lock()
	cancelModeDebounceLocked()
	prev := activeLifecycle
	activeLifecycle = nil
	if activeCancel != nil {
		activeCancel()
		activeCancel = nil
	}
	if streamCancel != nil {
		streamCancel()
		streamCancel = nil
	}
	sessMu.Unlock()

	if prev != nil {
		prev.stopAndWait()
	}

	sessMu.Lock()
	sessionGen++
	lc := newSessionLifecycle(ctx, sessionGen)
	activeLifecycle = lc
	activeCtx = lc.ctx
	activeCancel = lc.cancel
	activeClient = c
	activeOpts = opts
	workspaceSandboxMode = ""
	sessMu.Unlock()
	subCtx := lc.ctx

	var sess *api.Session
	sid := strings.TrimSpace(opts.SessionID)
	var watchSince string
	if sid != "" {
		// Anchor the later subscription to a cursor taken before the snapshot
		// fetch so anything published while the snapshot was in flight replays
		// from the daemon ring instead of being lost between fetch and watch.
		watchSince = client.NewCursor()
		if loaded, err := c.GetSession(subCtx, sid); err == nil && loaded != nil {
			sess = loaded
			title := strings.TrimSpace(opts.Title)
			agent := strings.TrimSpace(opts.Agent)
			model := strings.TrimSpace(opts.Model)
			if title != "" || agent != "" || model != "" {
				if updated, err := c.UpdateSession(subCtx, sid, api.UpdateSessionRequest{
					Title: title,
					Config: api.SessionConfig{
						Agent: agent,
						Model: model,
					},
				}); err != nil {
					AppendWarning(fmt.Sprintf("Could not update resumed session; original configuration remains active: %v", err))
				} else {
					sess = updated
				}
			}
			requested := api.SandboxMode(strings.ToLower(strings.TrimSpace(string(opts.Sandbox))))
			active := api.SandboxMode(strings.ToLower(string(sess.SandboxMode)))
			if requested != "" && active != "" && requested != active {
				AppendWarning(fmt.Sprintf("Session %s already runs under the %s sandbox backend; the --sandbox %s request cannot be applied to an existing session.", sid, sess.SandboxMode, requested))
			}
			SetSession(sess)
			globalConversation.reset()
			globalConversation.setSessionID(sid)
		}
	}

	var ws *api.Workspace
	if loaded, err := c.GetWorkspace(subCtx); err == nil {
		ws = loaded
		updateRestriction(subCtx, c, lc, ws.IsRestricted, sess != nil, opts.WorkspaceStatus)
		SetWorkspaceWarnings(ws.Warnings, ws.SandboxWarnings...)
		sessMu.Lock()
		workspaceSandboxMode = api.SandboxMode(strings.ToLower(strings.TrimSpace(string(ws.SandboxMode))))
		sessMu.Unlock()
		SetDefaultAgent(strings.TrimSpace(ws.DefaultAgent))
	}
	// MCP servers connect in the background when the workspace opens, so the
	// workspace payload fetched above can still describe them as connecting. Cache
	// the listing now and keep watching briefly so a server that needs a login or
	// failed to start reports itself in the timeline instead of staying invisible.
	var catalogs sync.WaitGroup
	catalogs.Go(func() {
		if servers, err := c.ListMCPs(subCtx); err == nil {
			SetWorkspaceMCPServers(servers)
			watchMCPSettlement(subCtx, c, servers, lc)
		}
	})
	catalogs.Go(func() {
		if cmds, err := c.ListCommands(subCtx); err == nil {
			SetWorkspaceCommands(cmds)
		}
	})
	catalogs.Go(func() {
		if skills, err := c.ListSkills(subCtx); err == nil {
			SetWorkspaceSkills(skills)
		}
	})
	catalogs.Go(func() {
		if rules, err := c.ListRules(subCtx); err == nil {
			SetWorkspaceRules(rules)
		}
	})

	toolsNeedAgentValidation := sess == nil && strings.TrimSpace(opts.Agent) != ""
	if !toolsNeedAgentValidation {
		agent := strings.TrimSpace(GetApp().DefaultAgent)
		if sess != nil {
			agent = effectiveToolAgent()
		}
		catalogs.Go(func() { refreshWorkspaceTools(subCtx, c, agent) })
	}

	var agents []api.Agent
	if ags, err := c.ListAgents(subCtx); err == nil {
		agents = ags
		SetWorkspaceAgents(ags)
	}

	if sess == nil {
		cfg := GetSession().Config
		cfg.Agent, cfg.Model = opts.Agent, opts.Model
		if agent := strings.TrimSpace(opts.Agent); agent != "" {
			for _, ag := range agents {
				if ag.Name == agent {
					if !ag.CanHumanTrigger() {
						AppendError("Error", fmt.Sprintf("Agent %q cannot be triggered by human (triggers: %s)", ag.Name, strings.Join(ag.Triggers, ", ")))
						cfg.Agent = ""
					}
					break
				}
			}
		}
		session.Set(func(s SessionState) SessionState {
			s.Config = cfg
			s.SandboxMode = draftSandboxMode()
			return s
		})

		if ws != nil && strings.TrimSpace(cfg.Agent) == "" && strings.TrimSpace(cfg.Model) == "" {
			SetSessionModelInfo(ws.DefaultModel, cfg.Thinking)
		} else {
			updateDraftModel(subCtx, c, cfg)
		}
	}

	if toolsNeedAgentValidation {
		refreshWorkspaceTools(subCtx, c, effectiveToolAgent())
	}
	catalogs.Wait()

	if sid != "" && sess != nil {
		FreezeTranscript()
		if tl, err := c.Timeline(subCtx, sid); err == nil {
			globalConversation.loadTimelineSnapshot(sess, tl, sess.PendingQuestions, sess.PendingPlanReviews)
		}
		if len(sess.PendingPermissions) > 0 {
			globalConversation.SeedPermissions(sess.PendingPermissions)
		}
		globalConversation.SeedQuestions(sess.PendingQuestions)
		globalConversation.SeedPlanReviews(sess.PendingPlanReviews)
		if len(sess.Queue) > 0 {
			SeedQueue(sess.Queue)
		}
		if len(sess.Todos) > 0 {
			SeedTodos(sess.Todos)
		}
		globalConversation.ReconcileStreamStatus(sess)
		showSessionDiagnostics(sess, true)
		startSessionStreamWatcher(lc, sid, watchSince)
	}

	startSessionsWatcher(lc)
}

func getOrCreateSession(ctx context.Context, lc *sessionLifecycle, generation uint64) (*api.Session, error) {
	navigation.Lock()
	if generation != navigation.generation || !isActiveLifecycle(lc) {
		navigation.Unlock()
		return nil, context.Canceled
	}
	if pending := navigation.creating; pending != nil {
		navigation.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-pending.done:
			return pending.session, pending.err
		}
	}
	state := GetSession()
	sess := state.Session
	if sess != nil {
		navigation.Unlock()
		return sess, nil
	}
	sessMu.Lock()
	if activeClient == nil {
		sessMu.Unlock()
		navigation.Unlock()
		return nil, errors.New("repl: no active client to create session")
	}
	title := strings.TrimSpace(activeOpts.Title)
	c := activeClient
	agent := activeOpts.Agent
	model := activeOpts.Model
	sandbox := activeOpts.Sandbox
	cfg := state.Config
	mode := cfg.Mode
	sessMu.Unlock()

	createCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	pending := &draftCreation{done: make(chan struct{}), cancel: cancel}
	navigation.creating = pending
	navigation.Unlock()

	created, err := c.CreateSession(createCtx, api.CreateSessionRequest{
		Title: title,
		Config: api.SessionConfig{
			Agent:    cmp.Or(cfg.Agent, agent),
			Model:    cmp.Or(cfg.Model, model),
			Thinking: cfg.Thinking,
			Mode:     mode,
			Sandbox:  sandbox,
		},
	})
	navigation.Lock()
	defer navigation.Unlock()
	defer close(pending.done)
	if navigation.creating != pending || !isActiveLifecycle(lc) {
		pending.err = context.Canceled
		if err == nil && created != nil {
			createdID := created.ID
			go func() {
				delCtx, delCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer delCancel()
				_ = c.DeleteSession(delCtx, createdID)
			}()
		}
		return nil, pending.err
	}
	navigation.creating = nil
	pending.session, pending.err = created, err
	if err != nil {
		return nil, err
	}
	cancelPendingSwitchLocked()
	SetSession(created)
	globalConversation.setSessionID(created.ID)
	showSessionDiagnostics(created, false)
	startSessionStreamWatcher(lc, created.ID, "")
	return created, nil
}

// UseSession subscribes a component to a comparable slice of SessionState.
func UseSession[U comparable](selector func(SessionState) U) U {
	return kites.Use(session, selector)
}

// GetSession returns the current SessionState snapshot.
func GetSession() SessionState {
	return session.Get()
}

// UseContext subscribes a component to the active session's ContextState.
func UseContext() api.ContextState {
	return UseSession(func(s SessionState) api.ContextState {
		return s.Context
	})
}

// GetContext returns the current ContextState snapshot.
func GetContext() api.ContextState {
	return GetSession().Context
}

// UseMode returns the active permission mode, defaulting to api.ModeDefault if unset.
func UseMode() api.PermissionMode {
	return UseSession(func(s SessionState) api.PermissionMode {
		return cmp.Or(s.Config.Mode, api.ModeDefault)
	})
}

func showSessionDiagnostics(sess *api.Session, force bool) {
	if sess == nil {
		return
	}
	sessMu.Lock()
	changed := force || diagnosticSession != sess.ID || diagnosticConfig.Agent != sess.Config.Agent || diagnosticConfig.Model != sess.Config.Model || !reflect.DeepEqual(diagnosticConfig.Thinking, sess.Config.Thinking)
	previous := displayedDiagnostics
	if changed {
		previous = nil
	}
	var notices []string
	seen := slices.Clone(previous)
	for _, diagnostic := range sess.Diagnostics {
		if !slices.Contains(seen, diagnostic) {
			notices = append(notices, diagnostic.Message)
			seen = append(seen, diagnostic)
		}
	}
	diagnosticSession = sess.ID
	diagnosticConfig = sess.Config
	if sess.Config.Thinking != nil {
		thinking := *sess.Config.Thinking
		diagnosticConfig.Thinking = &thinking
	}
	displayedDiagnostics = slices.Clone(sess.Diagnostics)
	sessMu.Unlock()
	for _, notice := range notices {
		AppendWarning("Warning: " + notice)
	}
}

// SetSession updates the session and its configuration. If sess is non-nil,
// Mode defaults to api.ModeDefault if empty.
func SetSession(sess *api.Session) {
	sessMu.Lock()
	cancelModeDebounceLocked()
	sessMu.Unlock()

	session.Set(func(s SessionState) SessionState {
		if sess == nil || s.Session == nil || s.Session.ID != sess.ID {
			s.Usage = api.SessionUsage{}
		}
		quotaBilled := sess != nil && sess.Model != nil && sess.Model.QuotaBilled
		// A reading belongs to one model's window: switching between two
		// quota-billed models must drop the previous window just as switching
		// to or from a per-token model does.
		if quotaBilled != s.ModelQuotaBilled || (quotaBilled && modelIdentifier(sess.Model) != s.ModelID) {
			s.Quota = nil
		}
		s.ModelQuotaBilled = quotaBilled
		s.Session = sess
		if sess != nil {
			s.Model = sess.Model
			s.ModelID = modelIdentifier(sess.Model)
			s.ModelLabel, s.Thinking = modelDisplay(sess.Model, sess.Config.Thinking)
			s.SandboxMode = sess.SandboxMode
			s.Ready = true
			s.Context = sess.Context
			s.Config = sess.Config
			if s.Config.Mode == "" {
				s.Config.Mode = api.ModeDefault
			}
			if s.Session.Config.Mode == "" {
				s.Session.Config.Mode = api.ModeDefault
			}
			if sess.Tasks != nil {
				tasksCopy := make([]api.Task, len(sess.Tasks))
				copy(tasksCopy, sess.Tasks)
				s.Tasks = &tasksCopy
			} else {
				s.Tasks = nil
			}
			if sess.Subagents != nil {
				subagentsCopy := make([]api.Session, len(sess.Subagents))
				copy(subagentsCopy, sess.Subagents)
				s.Subagents = &subagentsCopy
			} else {
				s.Subagents = nil
			}
		} else {
			s.Tasks = nil
			s.Subagents = nil
			s.SandboxMode = ""
		}
		return s
	})

	if state := GetSession(); state.ModelQuotaBilled && state.Quota == nil {
		sessMu.Lock()
		c := activeClient
		sessMu.Unlock()
		refreshQuotaSoon(c)
	}
}

// NewDraftSession resets the REPL to a new draft session, preserving mode.
func NewDraftSession(modelOverride string) {
	navigation.Lock()
	invalidateNavigationLocked()
	sessMu.Lock()
	cancelModeDebounceLocked()
	c := activeClient
	ctx := activeCtx
	defAgent := activeOpts.Agent
	defModel := activeOpts.Model
	sessMu.Unlock()
	stopSessionStreamWatcher()

	ResetStream()

	currentMode := GetSession().Config.Mode
	if currentMode == "" {
		currentMode = api.ModeDefault
	}
	targetModel := cmp.Or(strings.TrimSpace(modelOverride), defModel)
	cfg := api.SessionConfig{
		Mode:  currentMode,
		Agent: defAgent,
		Model: targetModel,
	}

	session.Set(func(s SessionState) SessionState {
		s.Session = nil
		s.Config = cfg
		s.Tasks = nil
		s.Subagents = nil
		s.Usage = api.SessionUsage{}
		s.SandboxMode = draftSandboxMode()
		// A draft has no resolved model yet: any window carried over from the
		// previous session belongs to a model this draft may never run.
		s.ModelQuotaBilled = false
		s.Quota = nil
		return s
	})

	ResetToDraft()
	navigation.Unlock()

	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	updateDraftModel(ctx, c, cfg)
}

// SwitchSession loads an existing session and switches to it asynchronously.
func SwitchSession(sessionID string) {
	sessMu.Lock()
	cancelModeDebounceLocked()
	c := activeClient
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

	if c == nil || strings.TrimSpace(sessionID) == "" {
		return
	}

	navigation.Lock()
	cancelPendingSwitchLocked()
	switchGen := navigation.switchGen
	ctx, cancel := context.WithCancel(lc.ctx)
	navigation.cancel = cancel
	navigation.Unlock()

	lc.goRun(func(context.Context) {
		defer cancel()
		watchSince := client.NewCursor()
		loaded, err := c.GetSession(ctx, sessionID)
		if err != nil {
			if ctx.Err() == nil {
				AppendError("Error", err.Error())
			}
			return
		}

		tl, err := c.Timeline(ctx, loaded.ID)
		navigation.Lock()
		defer navigation.Unlock()
		if switchGen != navigation.switchGen || ctx.Err() != nil {
			return
		}
		if err != nil {
			AppendError("Error", err.Error())
			return
		}

		sessMu.Lock()
		if activeLifecycle != lc || activeClient != c {
			sessMu.Unlock()
			return
		}
		sessMu.Unlock()

		stopSessionStreamWatcher()
		invalidateNavigationLocked()

		SetSession(loaded)
		globalConversation.reset()
		globalConversation.setSessionID(loaded.ID)
		ResetForSessionSwitch()

		globalConversation.loadTimelineSnapshot(loaded, tl, loaded.PendingQuestions, loaded.PendingPlanReviews)
		if len(loaded.PendingPermissions) > 0 {
			globalConversation.SeedPermissions(loaded.PendingPermissions)
		}
		globalConversation.SeedQuestions(loaded.PendingQuestions)
		globalConversation.SeedPlanReviews(loaded.PendingPlanReviews)
		if len(loaded.Queue) > 0 {
			SeedQueue(loaded.Queue)
		}
		if len(loaded.Todos) > 0 {
			SeedTodos(loaded.Todos)
		}
		globalConversation.ReconcileStreamStatus(loaded)
		showSessionDiagnostics(loaded, true)
		startSessionStreamWatcher(lc, loaded.ID, watchSince)
	})
}

// ForkSession branches the given session (or the active session when
// sessionID is empty) into a new top-level session that starts from the same
// conversation, then switches to it. An empty title derives one from the
// source session's title.
func ForkSession(sessionID, title string) {
	sessMu.Lock()
	c := activeClient
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		if active := GetSession().Session; active != nil {
			sid = active.ID
		}
	}
	if c == nil || sid == "" {
		AppendWarning("There is no active session to fork. Start a session first or pass a session ID.")
		return
	}

	lc.goRun(func(ctx context.Context) {
		forked, err := c.ForkSession(ctx, sid, api.ForkSessionRequest{Title: strings.TrimSpace(title)})
		if err != nil {
			if ctx.Err() == nil {
				AppendError("Error forking session", err.Error())
			}
			return
		}
		if ctx.Err() != nil || !isActiveLifecycle(lc) {
			return
		}
		SwitchSession(forked.ID)
	})
}

// ResetSession resets the session state to its initial default mode, cancels
// any active watchers or session-scoped background goroutines, and waits for
// them to exit.
func ResetSession() {
	navigation.Lock()
	invalidateNavigationLocked()
	navigation.Unlock()
	sessMu.Lock()
	clear(stagedMedia)
	cancelModeDebounceLocked()
	prev := activeLifecycle
	activeLifecycle = nil
	if activeCancel != nil {
		activeCancel()
		activeCancel = nil
	}
	if streamCancel != nil {
		streamCancel()
		streamCancel = nil
	}
	activeClient = nil
	activeOpts = InitSessionOptions{}
	activeCtx = nil
	workspaceSandboxMode = ""
	diagnosticSession = ""
	diagnosticConfig = api.SessionConfig{}
	displayedDiagnostics = nil
	sessMu.Unlock()

	if prev != nil {
		prev.stopAndWait()
	}

	session.Set(func(SessionState) SessionState {
		return SessionState{Config: api.SessionConfig{Mode: api.ModeDefault}}
	})
}
