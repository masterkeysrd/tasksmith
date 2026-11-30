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

func (s *Store) cancelPendingSwitchLocked() {
	s.navigation.switchGen++
	if s.navigation.cancel != nil {
		s.navigation.cancel()
		s.navigation.cancel = nil
	}
}

func (s *Store) invalidateNavigationLocked() {
	s.navigation.generation++
	s.cancelPendingSwitchLocked()

	if s.navigation.creating != nil {
		s.navigation.creating.cancel()
		s.navigation.creating = nil
	}
}

func (s *Store) navigationGeneration() uint64 {
	s.navigation.Lock()
	defer s.navigation.Unlock()

	return s.navigation.generation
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

func (s *Store) ensureLifecycleLocked() *sessionLifecycle {
	if s.activeLifecycle != nil {
		return s.activeLifecycle
	}
	s.sessionGen++
	lc := newSessionLifecycle(s.activeCtx, s.sessionGen)
	s.activeLifecycle = lc
	s.activeCtx = lc.ctx
	s.activeCancel = lc.cancel

	return lc
}

func (s *Store) isActiveLifecycle(lc *sessionLifecycle) bool {
	s.sessMu.Lock()
	active := s.activeLifecycle == lc && !lc.isClosed()
	s.sessMu.Unlock()

	return active
}

func (s *Store) cancelModeDebounceLocked() {
	if s.modeDebounceTimer != nil {
		s.modeDebounceTimer.Stop()
		s.modeDebounceTimer = nil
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
func (s *Store) InitSession(ctx context.Context, c *client.Client, opts InitSessionOptions) {
	s.navigation.Lock()
	s.invalidateNavigationLocked()
	s.navigation.Unlock()
	s.sessMu.Lock()
	s.cancelModeDebounceLocked()
	prev := s.activeLifecycle

	s.activeLifecycle = nil
	if s.activeCancel != nil {
		s.activeCancel()
		s.activeCancel = nil
	}

	if s.streamCancel != nil {
		s.streamCancel()
		s.streamCancel = nil
	}
	s.sessMu.Unlock()

	if prev != nil {
		prev.stopAndWait()
	}

	s.sessMu.Lock()
	s.sessionGen++
	lc := newSessionLifecycle(ctx, s.sessionGen)
	s.activeLifecycle = lc
	s.activeCtx = lc.ctx
	s.activeCancel = lc.cancel
	s.activeClient = c
	s.activeOpts = opts
	s.workspaceSandboxMode = ""
	s.sessMu.Unlock()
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
					s.AppendWarning(
						fmt.Sprintf("Could not update resumed session; original configuration remains active: %v", err),
					)
				} else {
					sess = updated
				}
			}
			requested := api.SandboxMode(strings.ToLower(strings.TrimSpace(string(opts.Sandbox))))

			active := api.SandboxMode(strings.ToLower(string(sess.SandboxMode)))
			if requested != "" && active != "" && requested != active {
				s.AppendWarning(
					fmt.Sprintf(
						"Session %s already runs under the %s sandbox backend; "+
							"the --sandbox %s request cannot be applied to an existing session.",
						sid,
						sess.SandboxMode,
						requested,
					),
				)
			}
			s.SetSession(sess)
			s.conversation.reset()
			s.conversation.setSessionID(sid)
		}
	}

	var ws *api.Workspace
	if loaded, err := c.GetWorkspace(subCtx); err == nil {
		ws = loaded
		s.updateRestriction(subCtx, c, lc, ws.IsRestricted, sess != nil, opts.WorkspaceStatus)
		s.SetWorkspaceWarnings(ws.Warnings, ws.SandboxWarnings...)
		s.sessMu.Lock()
		s.workspaceSandboxMode = api.SandboxMode(strings.ToLower(strings.TrimSpace(string(ws.SandboxMode))))
		s.sessMu.Unlock()
		s.SetDefaultAgent(strings.TrimSpace(ws.DefaultAgent))
	}
	// MCP servers connect in the background when the workspace opens, so the
	// workspace payload fetched above can still describe them as connecting. Cache
	// the listing now and keep watching briefly so a server that needs a login or
	// failed to start reports itself in the timeline instead of staying invisible.
	var catalogs sync.WaitGroup
	catalogs.Go(func() {
		if servers, err := c.ListMCPs(subCtx); err == nil {
			s.SetWorkspaceMCPServers(servers)
			s.watchMCPSettlement(subCtx, c, servers, lc)
		}
	})
	catalogs.Go(func() {
		if cmds, err := c.ListCommands(subCtx); err == nil {
			s.SetWorkspaceCommands(cmds)
		}
	})
	catalogs.Go(func() {
		if skills, err := c.ListSkills(subCtx); err == nil {
			s.SetWorkspaceSkills(skills)
		}
	})
	catalogs.Go(func() {
		if rules, err := c.ListRules(subCtx); err == nil {
			s.SetWorkspaceRules(rules)
		}
	})

	toolsNeedAgentValidation := sess == nil && strings.TrimSpace(opts.Agent) != ""
	if !toolsNeedAgentValidation {
		agent := strings.TrimSpace(s.GetApp().DefaultAgent)
		if sess != nil {
			agent = s.effectiveToolAgent()
		}
		catalogs.Go(func() { s.refreshWorkspaceTools(subCtx, c, agent) })
	}

	var agents []api.Agent
	if ags, err := c.ListAgents(subCtx); err == nil {
		agents = ags
		s.SetWorkspaceAgents(ags)
	}

	if sess == nil {
		cfg := s.GetSession().Config

		cfg.Agent, cfg.Model = opts.Agent, opts.Model
		if agent := strings.TrimSpace(opts.Agent); agent != "" {
			for _, ag := range agents {
				if ag.Name == agent {
					if !ag.CanHumanTrigger() {
						s.AppendError(
							"Error",
							fmt.Sprintf(
								"Agent %q cannot be triggered by human (triggers: %s)",
								ag.Name,
								strings.Join(ag.Triggers, ", "),
							),
						)
						cfg.Agent = ""
					}

					break
				}
			}
		}
		s.session.Set(func(state SessionState) SessionState {
			state.Config = cfg
			state.SandboxMode = s.draftSandboxMode()

			return state
		})

		if ws != nil && strings.TrimSpace(cfg.Agent) == "" && strings.TrimSpace(cfg.Model) == "" {
			s.SetSessionModelInfo(ws.DefaultModel, cfg.Thinking)
		} else {
			s.updateDraftModel(subCtx, c, cfg)
		}
	}

	if toolsNeedAgentValidation {
		s.refreshWorkspaceTools(subCtx, c, s.effectiveToolAgent())
	}
	catalogs.Wait()

	if sid != "" && sess != nil {
		s.FreezeTranscript()

		if tl, err := c.Timeline(subCtx, sid); err == nil {
			s.conversation.loadTimelineSnapshot(sess, tl, sess.PendingQuestions, sess.PendingPlanReviews)
		}

		if len(sess.PendingPermissions) > 0 {
			s.conversation.SeedPermissions(sess.PendingPermissions)
		}
		s.conversation.SeedQuestions(sess.PendingQuestions)
		s.conversation.SeedPlanReviews(sess.PendingPlanReviews)

		if len(sess.Queue) > 0 {
			s.SeedQueue(sess.Queue)
		}

		if len(sess.Todos) > 0 {
			s.SeedTodos(sess.Todos)
		}
		s.conversation.ReconcileStreamStatus(sess)
		s.showSessionDiagnostics(sess, true)
		s.startSessionStreamWatcher(lc, sid, watchSince)
	}

	s.startSessionsWatcher(lc)
}

func (s *Store) getOrCreateSession(ctx context.Context, lc *sessionLifecycle, generation uint64) (*api.Session, error) {
	s.navigation.Lock()
	if generation != s.navigation.generation || !s.isActiveLifecycle(lc) {
		s.navigation.Unlock()
		return nil, context.Canceled
	}

	if pending := s.navigation.creating; pending != nil {
		s.navigation.Unlock()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-pending.done:
			return pending.session, pending.err
		}
	}
	state := s.GetSession()

	sess := state.Session
	if sess != nil {
		s.navigation.Unlock()
		return sess, nil
	}
	s.sessMu.Lock()
	if s.activeClient == nil {
		s.sessMu.Unlock()
		s.navigation.Unlock()

		return nil, errors.New("repl: no active client to create session")
	}
	title := strings.TrimSpace(s.activeOpts.Title)
	c := s.activeClient
	agent := s.activeOpts.Agent
	model := s.activeOpts.Model
	sandbox := s.activeOpts.Sandbox
	cfg := state.Config
	mode := cfg.Mode
	s.sessMu.Unlock()

	createCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	pending := &draftCreation{done: make(chan struct{}), cancel: cancel}
	s.navigation.creating = pending
	s.navigation.Unlock()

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
	s.navigation.Lock()
	defer s.navigation.Unlock()
	defer close(pending.done)

	if s.navigation.creating != pending || !s.isActiveLifecycle(lc) {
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
	s.navigation.creating = nil

	pending.session, pending.err = created, err
	if err != nil {
		return nil, err
	}
	s.cancelPendingSwitchLocked()
	s.SetSession(created)
	s.conversation.setSessionID(created.ID)
	s.showSessionDiagnostics(created, false)
	s.startSessionStreamWatcher(lc, created.ID, "")

	return created, nil
}

// UseSession subscribes a component to a comparable slice of SessionState.
func UseSession[U comparable](selector func(SessionState) U) U {
	s := Use()
	return kites.Use(s.session, selector)
}

// GetSession returns the current SessionState snapshot.
func (s *Store) GetSession() SessionState {
	return s.session.Get()
}

// UseContext subscribes a component to the active session's ContextState.
func UseContext() api.ContextState {
	return UseSession(func(s SessionState) api.ContextState {
		return s.Context
	})
}

// GetContext returns the current ContextState snapshot.
func (s *Store) GetContext() api.ContextState {
	return s.GetSession().Context
}

// UseMode returns the active permission mode, defaulting to api.ModeDefault if unset.
func UseMode() api.PermissionMode {
	return UseSession(func(s SessionState) api.PermissionMode {
		return cmp.Or(s.Config.Mode, api.ModeDefault)
	})
}

func (s *Store) showSessionDiagnostics(sess *api.Session, force bool) {
	if sess == nil {
		return
	}
	s.sessMu.Lock()
	changed := force || s.diagnosticSession != sess.ID || s.diagnosticConfig.Agent != sess.Config.Agent ||
		s.diagnosticConfig.Model != sess.Config.Model ||
		!reflect.DeepEqual(s.diagnosticConfig.Thinking, sess.Config.Thinking)

	previous := s.displayedDiagnostics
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
	s.diagnosticSession = sess.ID

	s.diagnosticConfig = sess.Config
	if sess.Config.Thinking != nil {
		thinking := *sess.Config.Thinking
		s.diagnosticConfig.Thinking = &thinking
	}
	s.displayedDiagnostics = slices.Clone(sess.Diagnostics)
	s.sessMu.Unlock()

	for _, notice := range notices {
		s.AppendWarning("Warning: " + notice)
	}
}

// SetSession updates the session and its configuration. If sess is non-nil,
// Mode defaults to api.ModeDefault if empty.
func (s *Store) SetSession(sess *api.Session) {
	s.sessMu.Lock()
	s.cancelModeDebounceLocked()
	s.sessMu.Unlock()

	s.session.Set(func(snapshot SessionState) SessionState {
		if sess == nil || snapshot.Session == nil || snapshot.Session.ID != sess.ID {
			snapshot.Usage = api.SessionUsage{}
		}
		quotaBilled := sess != nil && sess.Model != nil && sess.Model.QuotaBilled
		// A reading belongs to one model's window: switching between two
		// quota-billed models must drop the previous window just as switching
		// to or from a per-token model does.
		if quotaBilled != snapshot.ModelQuotaBilled ||
			(quotaBilled && modelIdentifier(sess.Model) != snapshot.ModelID) {
			snapshot.Quota = nil
		}
		snapshot.ModelQuotaBilled = quotaBilled

		snapshot.Session = sess
		if sess != nil {
			snapshot.Model = sess.Model
			snapshot.ModelID = modelIdentifier(sess.Model)
			snapshot.ModelLabel, snapshot.Thinking = modelDisplay(sess.Model, sess.Config.Thinking)
			snapshot.SandboxMode = sess.SandboxMode
			snapshot.Ready = true
			snapshot.Context = sess.Context

			snapshot.Config = sess.Config
			if snapshot.Config.Mode == "" {
				snapshot.Config.Mode = api.ModeDefault
			}

			if snapshot.Session.Config.Mode == "" {
				snapshot.Session.Config.Mode = api.ModeDefault
			}

			if sess.Tasks != nil {
				tasksCopy := make([]api.Task, len(sess.Tasks))
				copy(tasksCopy, sess.Tasks)
				snapshot.Tasks = &tasksCopy
			} else {
				snapshot.Tasks = nil
			}

			if sess.Subagents != nil {
				subagentsCopy := make([]api.Session, len(sess.Subagents))
				copy(subagentsCopy, sess.Subagents)
				snapshot.Subagents = &subagentsCopy
			} else {
				snapshot.Subagents = nil
			}
		} else {
			snapshot.Tasks = nil
			snapshot.Subagents = nil
			snapshot.SandboxMode = ""
		}

		return snapshot
	})

	if state := s.GetSession(); state.ModelQuotaBilled && state.Quota == nil {
		s.sessMu.Lock()
		c := s.activeClient
		s.sessMu.Unlock()
		s.refreshQuotaSoon(c)
	}
}

// NewDraftSession resets the REPL to a new draft session, preserving mode.
func (s *Store) NewDraftSession(modelOverride string) {
	s.navigation.Lock()
	s.invalidateNavigationLocked()
	s.sessMu.Lock()
	s.cancelModeDebounceLocked()
	c := s.activeClient
	ctx := s.activeCtx
	defAgent := s.activeOpts.Agent
	defModel := s.activeOpts.Model
	s.sessMu.Unlock()
	s.stopSessionStreamWatcher()

	s.ResetStream()

	currentMode := s.GetSession().Config.Mode
	if currentMode == "" {
		currentMode = api.ModeDefault
	}
	targetModel := cmp.Or(strings.TrimSpace(modelOverride), defModel)
	cfg := api.SessionConfig{
		Mode:  currentMode,
		Agent: defAgent,
		Model: targetModel,
	}

	s.session.Set(func(state SessionState) SessionState {
		state.Session = nil
		state.Config = cfg
		state.Tasks = nil
		state.Subagents = nil
		state.Usage = api.SessionUsage{}
		state.SandboxMode = s.draftSandboxMode()
		// A draft has no resolved model yet: any window carried over from the
		// previous session belongs to a model this draft may never run.
		state.ModelQuotaBilled = false
		state.Quota = nil

		return state
	})

	s.ResetToDraft()
	s.navigation.Unlock()

	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	s.updateDraftModel(ctx, c, cfg)
}

// SwitchSession loads an existing session and switches to it asynchronously.
func (s *Store) SwitchSession(sessionID string) {
	s.sessMu.Lock()
	s.cancelModeDebounceLocked()
	c := s.activeClient
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	if c == nil || strings.TrimSpace(sessionID) == "" {
		return
	}

	s.navigation.Lock()
	s.cancelPendingSwitchLocked()
	switchGen := s.navigation.switchGen
	ctx, cancel := context.WithCancel(lc.ctx)
	s.navigation.cancel = cancel
	s.navigation.Unlock()

	lc.goRun(func(context.Context) {
		defer cancel()
		watchSince := client.NewCursor()

		loaded, err := c.GetSession(ctx, sessionID)
		if err != nil {
			if ctx.Err() == nil {
				s.AppendError("Error", err.Error())
			}

			return
		}

		tl, err := c.Timeline(ctx, loaded.ID)
		s.navigation.Lock()
		defer s.navigation.Unlock()

		if switchGen != s.navigation.switchGen || ctx.Err() != nil {
			return
		}

		if err != nil {
			s.AppendError("Error", err.Error())
			return
		}

		s.sessMu.Lock()
		if s.activeLifecycle != lc || s.activeClient != c {
			s.sessMu.Unlock()
			return
		}
		s.sessMu.Unlock()

		s.stopSessionStreamWatcher()
		s.invalidateNavigationLocked()

		s.SetSession(loaded)
		s.conversation.reset()
		s.conversation.setSessionID(loaded.ID)
		s.ResetForSessionSwitch()

		s.conversation.loadTimelineSnapshot(loaded, tl, loaded.PendingQuestions, loaded.PendingPlanReviews)

		if len(loaded.PendingPermissions) > 0 {
			s.conversation.SeedPermissions(loaded.PendingPermissions)
		}
		s.conversation.SeedQuestions(loaded.PendingQuestions)
		s.conversation.SeedPlanReviews(loaded.PendingPlanReviews)

		if len(loaded.Queue) > 0 {
			s.SeedQueue(loaded.Queue)
		}

		if len(loaded.Todos) > 0 {
			s.SeedTodos(loaded.Todos)
		}
		s.conversation.ReconcileStreamStatus(loaded)
		s.showSessionDiagnostics(loaded, true)
		s.startSessionStreamWatcher(lc, loaded.ID, watchSince)
	})
}

// ForkSession branches the given session (or the active session when
// sessionID is empty) into a new top-level session that starts from the same
// conversation, then switches to it. An empty title derives one from the
// source session's title.
func (s *Store) ForkSession(sessionID, title string) {
	s.sessMu.Lock()
	c := s.activeClient
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		if active := s.GetSession().Session; active != nil {
			sid = active.ID
		}
	}

	if c == nil || sid == "" {
		s.AppendWarning("There is no active session to fork. Start a session first or pass a session ID.")
		return
	}

	lc.goRun(func(ctx context.Context) {
		forked, err := c.ForkSession(ctx, sid, api.ForkSessionRequest{Title: strings.TrimSpace(title)})
		if err != nil {
			if ctx.Err() == nil {
				s.AppendError("Error forking session", err.Error())
			}

			return
		}

		if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
			return
		}
		s.SwitchSession(forked.ID)
	})
}

// ResetSession resets the session state to its initial default mode, cancels
// any active watchers or session-scoped background goroutines, and waits for
// them to exit.
func (s *Store) ResetSession() {
	s.navigation.Lock()
	s.invalidateNavigationLocked()
	s.navigation.Unlock()
	s.sessMu.Lock()
	clear(s.stagedMedia)
	s.cancelModeDebounceLocked()
	prev := s.activeLifecycle

	s.activeLifecycle = nil
	if s.activeCancel != nil {
		s.activeCancel()
		s.activeCancel = nil
	}

	if s.streamCancel != nil {
		s.streamCancel()
		s.streamCancel = nil
	}
	s.activeClient = nil
	s.activeOpts = InitSessionOptions{}
	s.activeCtx = nil
	s.workspaceSandboxMode = ""
	s.diagnosticSession = ""
	s.diagnosticConfig = api.SessionConfig{}
	s.displayedDiagnostics = nil
	s.sessMu.Unlock()

	if prev != nil {
		prev.stopAndWait()
	}

	s.session.Set(func(SessionState) SessionState {
		return SessionState{Config: api.SessionConfig{Mode: api.ModeDefault}}
	})
}

func InitSession(ctx context.Context, c *client.Client, opts InitSessionOptions) {
	defaultStore.InitSession(ctx, c, opts)
}

func GetSession() SessionState { return defaultStore.GetSession() }

func GetContext() api.ContextState { return defaultStore.GetContext() }

func SetSession(sess *api.Session) { defaultStore.SetSession(sess) }

func NewDraftSession(modelOverride string) { defaultStore.NewDraftSession(modelOverride) }

func SwitchSession(sessionID string) { defaultStore.SwitchSession(sessionID) }

func ForkSession(sessionID, title string) { defaultStore.ForkSession(sessionID, title) }

func ResetSession() { defaultStore.ResetSession() }
