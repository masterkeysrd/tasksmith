package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

type draftCreation struct {
	cancel  context.CancelFunc
	done    chan struct{}
	session *api.Session
	err     error
}

func (s *Controller) cancelPendingSwitchLocked() {
	s.navigation.switchGen++
	if s.navigation.cancel != nil {
		s.navigation.cancel()
		s.navigation.cancel = nil
	}
}

func (s *Controller) invalidateNavigationLocked() {
	s.navigation.generation++
	s.cancelPendingSwitchLocked()

	if s.navigation.creating != nil {
		s.navigation.creating.cancel()
		s.navigation.creating = nil
	}
}

func (s *Controller) navigationGeneration() uint64 {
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

func (s *Controller) ensureLifecycleLocked() *sessionLifecycle {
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

func (s *Controller) isActiveLifecycle(lc *sessionLifecycle) bool {
	s.sessMu.Lock()
	active := s.activeLifecycle == lc && !lc.isClosed()
	s.sessMu.Unlock()

	return active
}

func (s *Controller) cancelModeDebounceLocked() {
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
func (s *Controller) InitSession(ctx context.Context, c *client.Client, opts InitSessionOptions) {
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

			loadedActivity := loaded.UpdatedAt
			if loadedActivity.IsZero() {
				loadedActivity = loaded.CreatedAt
			}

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
			s.setSession(sess, loadedActivity)
			s.conversation.reset()
			s.conversation.setSessionID(sid)
		}
	}

	var ws *api.Workspace
	if loaded, err := c.GetWorkspace(subCtx); err == nil {
		ws = loaded
		s.updateRestriction(subCtx, c, lc, ws.IsRestricted, sess != nil, opts.WorkspaceStatus)
		s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetWarnings, uistate.WorkspaceWarnings{
			Warnings: ws.Warnings,
			Sandbox:  ws.SandboxWarnings,
		}))
		s.sessMu.Lock()
		s.workspaceSandboxMode = api.SandboxMode(strings.ToLower(strings.TrimSpace(string(ws.SandboxMode))))
		s.sessMu.Unlock()
		s.Workspace.Update(
			kites.Bind((*uistate.WorkspaceState).SetDefaultAgent, strings.TrimSpace(ws.DefaultAgent)),
		)
		s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetShellFlavor, ws.ShellFlavor))
	}

	if opts.WorkspaceStatus != nil {
		s.Workspace.Update(
			kites.Bind((*uistate.WorkspaceState).SetHasAgentsMD, opts.WorkspaceStatus.HasAgentsMD),
		)
	} else if ws != nil && strings.TrimSpace(ws.RootDir) != "" {
		_, statErr := os.Stat(filepath.Join(ws.RootDir, "AGENTS.md"))
		s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetHasAgentsMD, statErr == nil))
	}
	// MCP servers connect in the background when the workspace opens, so the
	// workspace payload fetched above can still describe them as connecting. Cache
	// the listing now and keep watching briefly so a server that needs a login or
	// failed to start reports itself in the timeline instead of staying invisible.
	var catalogs sync.WaitGroup
	catalogs.Go(func() {
		if servers, err := c.ListMCPs(subCtx); err == nil {
			s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetMCPServers, servers))
			s.watchMCPSettlement(subCtx, c, servers, lc)
		}
	})
	catalogs.Go(func() {
		if cmds, err := c.ListCommands(subCtx); err == nil {
			s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetCommands, cmds))
		}
	})
	catalogs.Go(func() {
		if skills, err := c.ListSkills(subCtx); err == nil {
			s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetSkills, skills))
		}
	})

	var agents []api.Agent
	if ags, err := c.ListAgents(subCtx); err == nil {
		agents = ags
		s.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetAgents, ags))
	}

	if sess == nil {
		cfg := s.Session.Get().Config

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
		s.Session.Set(func(state uistate.SessionState) uistate.SessionState {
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

func (s *Controller) getOrCreateSession(
	ctx context.Context,
	lc *sessionLifecycle,
	generation uint64,
) (*api.Session, error) {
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
	state := s.Session.Get()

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

func (s *Controller) showSessionDiagnostics(sess *api.Session, force bool) {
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
func (s *Controller) SetSession(sess *api.Session) {
	s.setSession(sess, time.Time{})
}

func (s *Controller) setSession(sess *api.Session, activitySeed time.Time) {
	s.sessMu.Lock()
	s.cancelModeDebounceLocked()
	s.sessMu.Unlock()

	s.Session.Set(func(snapshot uistate.SessionState) uistate.SessionState {
		sameSession := sess != nil && snapshot.Session != nil && snapshot.Session.ID == sess.ID
		if !sameSession {
			snapshot.Usage = api.SessionUsage{}
		}
		quotaBilled := sess != nil && sess.Model != nil && sess.Model.QuotaBilled
		// A reading belongs to one model's window: switching between two
		// quota-billed models must drop the previous window just as switching
		// to or from a per-token model does.
		if quotaBilled != snapshot.ModelQuotaBilled ||
			(quotaBilled && uistate.ModelIdentifier(sess.Model) != snapshot.ModelID) {
			snapshot.Quota = nil
			snapshot.QuotaError = nil
		}
		snapshot.ModelQuotaBilled = quotaBilled

		snapshot.Session = sess
		if sess != nil {
			snapshot.Model = sess.Model
			snapshot.ModelID = uistate.ModelIdentifier(sess.Model)
			snapshot.ModelLabel, snapshot.Thinking = uistate.ModelDisplay(sess.Model, sess.Config.Thinking)
			snapshot.SandboxMode = sess.SandboxMode
			snapshot.Ready = true
			snapshot.Context = sess.Context

			sessActivity := activitySeed
			if sessActivity.IsZero() {
				sessActivity = sess.UpdatedAt
				if sessActivity.IsZero() {
					sessActivity = sess.CreatedAt
				}
			}

			if !sameSession || snapshot.LastActivityAt.IsZero() {
				snapshot.LastActivityAt = sessActivity
			}

			snapshot.Config = sess.Config
			if snapshot.Config.Mode == "" {
				snapshot.Config.Mode = api.ModeDefault
			}

			if snapshot.Session.Config.Mode == "" {
				snapshot.Session.Config.Mode = api.ModeDefault
			}

			snapshot.Tasks = slices.Clone(sess.Tasks)

			snapshot.Subagents = slices.Clone(sess.Subagents)
		} else {
			snapshot.Tasks = nil
			snapshot.Subagents = nil
			snapshot.SandboxMode = ""
			snapshot.LastActivityAt = time.Time{}
		}

		return snapshot
	})

	if state := s.Session.Get(); state.ModelQuotaBilled && state.Quota == nil && state.QuotaError == nil {
		s.sessMu.Lock()
		c := s.activeClient
		s.sessMu.Unlock()
		s.refreshQuotaSoon(c)
	}
}

// NewDraftSession resets the REPL to a new draft session, preserving mode.
func (s *Controller) NewDraftSession(modelOverride string) {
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

	currentMode := s.Session.Get().Config.Mode
	if currentMode == "" {
		currentMode = api.ModeDefault
	}
	targetModel := cmp.Or(strings.TrimSpace(modelOverride), defModel)
	cfg := api.SessionConfig{
		Mode:  currentMode,
		Agent: defAgent,
		Model: targetModel,
	}

	s.Session.Set(func(state uistate.SessionState) uistate.SessionState {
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
		state.QuotaError = nil
		state.LastActivityAt = time.Time{}
		state.DraftGen++

		return state
	})

	s.Transcript.Update((*uistate.TranscriptState).ResetToDraft)
	s.navigation.Unlock()

	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	s.updateDraftModel(ctx, c, cfg)
}

// SwitchSession loads an existing session and switches to it asynchronously.
func (s *Controller) SwitchSession(sessionID string) {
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
func (s *Controller) ForkSession(sessionID, title string) {
	s.sessMu.Lock()
	c := s.activeClient
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		if active := s.Session.Get().Session; active != nil {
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
func (s *Controller) ResetSession() {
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

	s.App.Update(kites.Bind((*uistate.AppState).ClearRecalledDraft, uint64(0)))
	s.Session.Reset()
}
