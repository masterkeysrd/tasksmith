package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/hash"
	"github.com/masterkeysrd/tasksmith/internal/core/mentions"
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

// startSessionStreamWatcher watches a session's event stream. since anchors
// the first subscription: callers pass a cursor captured before they fetched
// GetSession/Timeline so events published during the snapshot fetch are
// replayed from the daemon's ring instead of falling into the gap between the
// fetch and the subscription. An empty since subscribes live-only.
func stopSessionStreamWatcher() {
	sessMu.Lock()
	if streamCancel != nil {
		streamCancel()
		streamCancel = nil
	}
	done := streamDone
	streamDone = nil
	sessMu.Unlock()
	if done != nil {
		<-done
	}
}

func startSessionStreamWatcher(lc *sessionLifecycle, sessionID string, since string) {
	sessMu.Lock()
	if activeLifecycle != lc || activeClient == nil || sessionID == "" {
		sessMu.Unlock()
		return
	}
	if streamCancel != nil {
		streamCancel()
	}
	watchCtx, cancel := context.WithCancel(lc.ctx)
	done := make(chan struct{})
	streamDone = done
	streamCancel = cancel
	c := activeClient
	sessMu.Unlock()

	lc.goRun(func(context.Context) {
		loadSessionUsage(watchCtx, c, sessionID)
	})

	if !lc.goRun(func(context.Context) {
		defer close(done)
		defer cancel()
		for {
			if watchCtx.Err() != nil {
				return
			}
			for ev, err := range c.Watch(watchCtx, since, api.SessionStreamTopic(sessionID)) {
				if err != nil {
					if watchCtx.Err() != nil {
						return
					}
					if client.IsNeedSync(err) {
						resyncSince := client.NewCursor()
						loadSessionUsage(watchCtx, c, sessionID)
						sess, sessErr := c.GetSession(watchCtx, sessionID)
						if watchCtx.Err() != nil {
							return
						}
						if sessErr == nil && sess != nil {
							SetSession(sess)
						}
						if tl, tlErr := c.Timeline(watchCtx, sessionID); tlErr == nil {
							if watchCtx.Err() != nil {
								return
							}
							if sessErr == nil && sess != nil {
								globalConversation.loadTimelineSnapshot(sess, tl, sess.PendingQuestions, sess.PendingPlanReviews)
							} else {
								globalConversation.loadTimeline(tl)
							}
						}
						if watchCtx.Err() != nil {
							return
						}
						if sessErr == nil && sess != nil {
							globalConversation.reconcilePermissions(sess.PendingPermissions)
							globalConversation.SeedQuestions(sess.PendingQuestions)
							globalConversation.SeedPlanReviews(sess.PendingPlanReviews)
							globalConversation.ReconcileStreamStatus(sess)
						}
						since = resyncSince
					}
					break
				}
				if watchCtx.Err() != nil {
					return
				}
				if ev.ID != "" {
					since = ev.ID
				}
				globalConversation.applyEvent(ev)
			}
			select {
			case <-watchCtx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}) {
		cancel()
		close(done)
	}
}

func startSessionsWatcher(lc *sessionLifecycle) {
	sessMu.Lock()
	if activeLifecycle != lc || activeClient == nil {
		sessMu.Unlock()
		return
	}
	c := activeClient
	sessMu.Unlock()

	lc.goRun(func(ctx context.Context) {
		var since string
		for {
			if ctx.Err() != nil {
				return
			}
			for ev, err := range c.Watch(ctx, since, api.TopicSessions) {
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					if client.IsNeedSync(err) {
						since = ""
						break
					}
					if !isDaemonHealthy(ctx, c) {
						if ctx.Err() != nil || !isActiveLifecycle(lc) {
							return
						}
						if GetApp().DaemonStatus == DaemonConnected {
							SetDaemonStatus(DaemonDisconnected)
							st := GetStream()
							if st.Streaming || st.WaitingPermission || st.WaitingQuestion || st.WaitingPlanReview || st.PendingCommand != "" {
								CancelTurn()
							}
						}

						ticker := time.NewTicker(250 * time.Millisecond)
						for !isDaemonHealthy(ctx, c) {
							select {
							case <-ctx.Done():
								ticker.Stop()
								return
							case <-ticker.C:
							}
						}
						ticker.Stop()

						if ctx.Err() != nil || !isActiveLifecycle(lc) {
							return
						}
						since = ""
						resyncDaemonState(ctx, c, lc)
						if ctx.Err() != nil || !isActiveLifecycle(lc) {
							return
						}
						SetDaemonStatus(DaemonConnected)
					}
					break
				}
				if ctx.Err() != nil || !isActiveLifecycle(lc) {
					return
				}
				if ev.ID != "" {
					since = ev.ID
				}
				if p, ok := ev.Payload.(api.SessionUpdatedEvent); ok && applySessionUpdate(p.Session) {
					if ws, err := c.GetWorkspace(ctx); err == nil {
						updateRestriction(ctx, c, lc, ws.IsRestricted, true, nil)
					}
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	})
}

func applySessionUpdate(updated api.Session) bool {
	navigation.Lock()
	defer navigation.Unlock()
	current := GetSession().Session
	if current == nil {
		return false
	}
	if current.ID == updated.ID {
		SetSession(&updated)
		showSessionDiagnostics(&updated, false)
		return true
	}
	if updated.ParentID == current.ID {
		UpsertSubagent(updated)
		refreshSubagentState()
	}
	return false
}

// draftSandboxMode predicts the sandbox backend a draft session will get:
// an explicit local request is always honored, otherwise the workspace's
// host default (native when the kernel backend is available).
func draftSandboxMode() api.SandboxMode {
	sessMu.Lock()
	requested := api.SandboxMode(strings.ToLower(strings.TrimSpace(string(activeOpts.Sandbox))))
	wsMode := workspaceSandboxMode
	sessMu.Unlock()
	if requested == api.SandboxLocal {
		return api.SandboxLocal
	}
	if wsMode != "" {
		return wsMode
	}
	return api.SandboxNative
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

// Send sends a user prompt message to the active session. If no session exists yet,
// one is created lazily.
// Send sends a prompt to the active session, creating one lazily if needed.
func Send(text string, attachments ...api.Attachment) {
	SendWithUserText(text, text, attachments...)
}

// SendWithUserText sends text to the active session while scanning only userText
// (rather than any server-rendered prompt or MCP resource body in text) for
// structured @-mention reconciliation and 3.4 fallback lookup.
func SendWithUserText(text, userText string, attachments ...api.Attachment) {
	sendWithUserText(text, userText, "", attachments...)
}

// SetModeAndSend switches the session permission mode synchronously (canceling
// any pending mode debounce) and immediately submits text as a turn in that mode.
func SetModeAndSend(mode api.PermissionMode, text string, attachments ...api.Attachment) {
	if mode == "" {
		mode = api.ModeDefault
	}
	sessMu.Lock()
	cancelModeDebounceLocked()
	sessMu.Unlock()

	session.Set(func(s SessionState) SessionState {
		s.Config.Mode = mode
		return s
	})
	sendWithUserText(text, text, mode, attachments...)
}

func sendWithUserText(text, userText string, modeOverride api.PermissionMode, attachments ...api.Attachment) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	navigation.Lock()
	defer navigation.Unlock()
	reconciled := mentions.Resolve(userText, attachments, nil)
	sessMu.Lock()
	for _, att := range reconciled {
		if item, ok := stagedMedia[att.Target]; ok && att.Kind == api.AttachmentMedia {
			item.submitted = true
			stagedMedia[att.Target] = item
		}
	}
	sessMu.Unlock()
	FreezeTranscript()
	msgID := uuid.Must(uuid.NewV7()).String()
	globalConversation.addPendingUser(msgID, text, reconciled)

	if status := GetApp().DaemonStatus; status == DaemonDisconnected || status == DaemonRestarting {
		globalConversation.cancelPendingUser(msgID, errors.New("daemon is not running (run /daemon start or /daemon restart)"))
		return
	}

	sessMu.Lock()
	c := activeClient
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

	if c == nil {
		globalConversation.cancelPendingUser(msgID, errors.New("repl: no active client"))
		return
	}

	generation := navigation.generation
	lc.goRun(func(ctx context.Context) {
		sess, err := getOrCreateSession(ctx, lc, generation)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
				globalConversation.cancelPendingUser(msgID, err)
			}
			return
		}
		if modeOverride != "" && cmp.Or(sess.Config.Mode, api.ModeDefault) != modeOverride {
			updated, uerr := c.UpdateSession(ctx, sess.ID, api.UpdateSessionRequest{
				Config: api.SessionConfig{Mode: modeOverride},
			})
			if uerr != nil {
				if ctx.Err() == nil {
					globalConversation.cancelPendingUser(msgID, uerr)
				}
				return
			}
			if updated != nil {
				sess = updated
			}
			session.Set(func(s SessionState) SessionState {
				if s.Session != nil && s.Session.ID == sess.ID {
					s.Session.Config.Mode = modeOverride
				}
				return s
			})
		}

		finalAttachments := c.ResolveMentions(ctx, sess.ID, userText, reconciled)
		if len(finalAttachments) > len(reconciled) {
			globalConversation.setPendingUserAttachments(msgID, finalAttachments)
		}

		for i := range finalAttachments {
			att := &finalAttachments[i]
			if att.Kind != api.AttachmentMedia {
				continue
			}
			staged, ok := readStagedMedia(att.Target)
			if !ok {
				continue
			}
			uploaded, uerr := c.UploadMedia(ctx, sess.ID, staged.Data, staged.MIMEType, staged.DisplayName)
			if uerr != nil {
				if ctx.Err() == nil {
					globalConversation.cancelPendingUser(msgID, uerr)
				}
				return
			}
			sessMu.Lock()
			if item, ok := stagedMedia[att.Target]; ok {
				if item.drafts == 0 {
					delete(stagedMedia, att.Target)
				} else {
					item.submitted = false
					stagedMedia[att.Target] = item
				}
			}
			sessMu.Unlock()
			att.Target = uploaded.SHA256
			att.Media = uploaded
		}

		err = c.Send(ctx, sess.ID, api.SendRequest{
			ID:          msgID,
			Content:     text,
			Attachments: finalAttachments,
		})
		if err != nil && ctx.Err() == nil {
			globalConversation.cancelPendingUser(msgID, err)
		}
	})
}

// SendCommand executes a direct user shell command (!) in the active session sandbox
// without triggering an LLM turn. If no session exists yet, one is created lazily.
func SendCommand(cmd string) {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return
	}
	navigation.Lock()
	defer navigation.Unlock()
	FreezeTranscript()
	msgID := uuid.Must(uuid.NewV7()).String()
	globalConversation.addPendingCommand(msgID, trimmed)

	if status := GetApp().DaemonStatus; status == DaemonDisconnected || status == DaemonRestarting {
		globalConversation.cancelPendingUser(msgID, errors.New("daemon is not running (run /daemon start or /daemon restart)"))
		return
	}

	sessMu.Lock()
	c := activeClient
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

	generation := navigation.generation
	lc.goRun(func(ctx context.Context) {
		sess, err := getOrCreateSession(ctx, lc, generation)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
				globalConversation.cancelPendingUser(msgID, err)
			}
			return
		}

		err = c.Send(ctx, sess.ID, api.SendRequest{
			ID:      msgID,
			Command: trimmed,
		})
		if err != nil && ctx.Err() == nil {
			globalConversation.cancelPendingUser(msgID, err)
		}
	})
}

// SendCompact triggers manual context compaction for the active session.
func SendCompact(focus string) {
	if status := GetApp().DaemonStatus; status == DaemonDisconnected || status == DaemonRestarting {
		AppendError("Error", "daemon is not running (run /daemon start or /daemon restart)")
		return
	}

	sessMu.Lock()
	sess := GetSession().Session
	c := activeClient
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

	if sess == nil || sess.ID == "" {
		AppendNotice("Nothing to compact")
		return
	}

	FreezeTranscript()
	msgID := uuid.Must(uuid.NewV7()).String()

	if c == nil {
		AppendError("Error", "repl: no active client")
		return
	}

	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, sess.ID, api.SendRequest{
			ID:      msgID,
			Compact: &api.CompactRequest{Focus: strings.TrimSpace(focus)},
		})
		if err != nil && ctx.Err() == nil {
			AppendError("Error", err.Error())
		}
	})
}

// Cancel aborts the active turn if streaming.
func Cancel() {
	if !GetStream().Streaming {
		return
	}
	sessMu.Lock()
	c := activeClient
	lc := ensureLifecycleLocked()
	sess := GetSession().Session
	sessMu.Unlock()

	if sess == nil || sess.ID == "" {
		globalConversation.cancelTurn()
		return
	}

	lc.goRun(func(ctx context.Context) {
		_ = c.Cancel(ctx, sess.ID)
		if ctx.Err() == nil {
			globalConversation.cancelTurn()
		}
	})
}

func SubmitQuestion(req api.QuestionRequest, response api.QuestionResponse, done func(error)) {
	sessMu.Lock()
	c, lc := activeClient, ensureLifecycleLocked()
	sess := GetSession().Session
	sessMu.Unlock()
	if sess == nil || sess.ID == "" || req.ID == "" {
		if done != nil {
			done(fmt.Errorf("no active session for question"))
		}
		return
	}
	response.RequestID, response.ToolCallID = req.ID, req.ToolCallID
	sessionID := sess.ID
	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, sessionID, api.SendRequest{Question: &response})
		if err == nil && ctx.Err() == nil {
			globalConversation.mu.Lock()
			if globalConversation.sessionID == sessionID {
				globalConversation.removeQuestionLocked(req.ID)
				globalConversation.publishLocked()
			}
			globalConversation.mu.Unlock()
		}
		if done != nil {
			done(err)
		}
	})
}

// SubmitPlanReview submits a user approval or keep-planning decision for a pending plan review.
func SubmitPlanReview(req api.PlanReviewRequest, decision api.PlanReviewDecision, done func(error)) {
	sessMu.Lock()
	c, lc := activeClient, ensureLifecycleLocked()
	sess := GetSession().Session
	sessMu.Unlock()
	if sess == nil || sess.ID == "" || req.ID == "" {
		if done != nil {
			done(fmt.Errorf("no active session for plan review"))
		}
		return
	}
	decision.RequestID, decision.ToolCallID = req.ID, req.ToolCallID
	sessionID := sess.ID
	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, sessionID, api.SendRequest{PlanReview: &decision})
		if err == nil && ctx.Err() == nil {
			globalConversation.mu.Lock()
			if globalConversation.sessionID == sessionID {
				globalConversation.removePlanReviewLocked(req.ID)
				globalConversation.publishLocked()
			}
			globalConversation.mu.Unlock()
		}
		if done != nil {
			done(err)
		}
	})
}

// DecidePermission submits a user decision on a pending permission request.
func DecidePermission(req api.PermissionRequest, dec api.PermissionDecision) {
	if req.ID == "" {
		return
	}
	dec.RequestID = req.ID
	dec.ToolCallID = req.ToolCallID

	RemoveSlot("perm-" + req.ID)
	globalConversation.removePermission(req.ID)

	sessMu.Lock()
	c := activeClient
	lc := ensureLifecycleLocked()
	sess := GetSession().Session
	sessMu.Unlock()

	if c == nil || sess == nil || sess.ID == "" {
		return
	}

	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, sess.ID, api.SendRequest{Decision: &dec})
		if err != nil && ctx.Err() == nil {
			AppendError("Error", err.Error())
			globalConversation.SeedPermissions([]api.PermissionRequest{req})
		}
	})
}

func ApprovePermissionAndAcceptEdits(req api.PermissionRequest) {
	sessMu.Lock()
	c, lc, sess := activeClient, ensureLifecycleLocked(), GetSession().Session
	cancelModeDebounceLocked()
	sessMu.Unlock()

	if c == nil || sess == nil || sess.ID == "" {
		AppendError("Could not switch to accept_edits", "No active session connection")
		return
	}
	lc.goRun(func(ctx context.Context) {
		approvePermissionAndAcceptEdits(ctx, c, sess.ID, req.ID)
	})
}

func approvePermissionAndAcceptEdits(ctx context.Context, c *client.Client, sessionID, requestID string) {
	updated, err := c.UpdateSession(ctx, sessionID, api.UpdateSessionRequest{
		Config: api.SessionConfig{Mode: api.ModeAcceptEdits},
	})
	if err != nil {
		AppendError("Could not switch to accept_edits", err.Error())
		return
	}

	for _, pending := range updated.PendingPermissions {
		if pending.ID != requestID {
			continue
		}
		dec := api.PermissionDecision{RequestID: pending.ID, ToolCallID: pending.ToolCallID, Kind: api.DecisionAllowOnce}
		if err := c.Send(ctx, sessionID, api.SendRequest{Decision: &dec}); err != nil {
			AppendError("Could not approve permission", err.Error())
		}
		return
	}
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

// loadSessionUsage fetches the persisted usage of a session so that totals
// are available before the first usage_updated event arrives.
func loadSessionUsage(parent context.Context, c *client.Client, sessionID string) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	usage, err := c.SessionUsage(ctx, sessionID)
	if err != nil || parent.Err() != nil {
		return
	}
	SetUsage(usage)
}

// quotaPrefetchMu guards the in-flight flag so a model switch or a busy
// session_updated stream never stacks duplicate quota requests.
var quotaPrefetchMu sync.Mutex
var quotaPrefetchInFlight bool

// refreshQuotaSoon schedules one background quota fetch for a subscription-billed
// model that has no reading yet. The guard lives inside the goroutine so the
// caller never holds a lock, and loadModelQuota re-checks the active model so
// a busy session_updated stream never stacks duplicate requests.
func refreshQuotaSoon(c *client.Client) {
	if c == nil {
		return
	}
	sessMu.Lock()
	if activeClient != c {
		sessMu.Unlock()
		return
	}
	lc := ensureLifecycleLocked()
	sessMu.Unlock()
	lc.goRun(func(ctx context.Context) {
		loadModelQuota(ctx, c)
	})
}

// loadModelQuota fetches the active model's quota once so the status line can
// show a subscription window before the first turn pushes an update. Models
// billed per token are skipped: they have no window to show. When another
// read is already in flight (typically for a model the user just switched
// away from), this waits briefly for it to finish and then fetches for the
// current model, so a fast model switch never leaves the new window blank.
func loadModelQuota(parent context.Context, c *client.Client) {
	claimed := false
	for attempt := 0; attempt < 40 && !claimed; attempt++ {
		if parent.Err() != nil {
			return
		}
		state := GetSession()
		if !state.ModelQuotaBilled || state.Quota != nil || state.ActiveModelID() == "" {
			return
		}
		quotaPrefetchMu.Lock()
		if !quotaPrefetchInFlight {
			quotaPrefetchInFlight = true
			claimed = true
		}
		quotaPrefetchMu.Unlock()
		if !claimed {
			select {
			case <-parent.Done():
				return
			case <-time.After(125 * time.Millisecond):
			}
		}
	}
	if !claimed {
		return
	}
	defer func() {
		quotaPrefetchMu.Lock()
		quotaPrefetchInFlight = false
		quotaPrefetchMu.Unlock()
	}()

	if parent.Err() != nil {
		return
	}
	state := GetSession()
	if !state.ModelQuotaBilled || state.Quota != nil {
		return
	}
	id := state.ActiveModelID()
	if id == "" {
		return
	}

	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	quota, err := c.GetModelQuota(ctx, id)
	if err != nil || quota == nil || parent.Err() != nil {
		return
	}
	SetQuota(*quota)
}

// SetUsage stores usage as the active session's usage when it belongs to that session.
func SetUsage(usage api.SessionUsage) {
	session.Set(func(s SessionState) SessionState {
		if s.Session != nil && s.Session.ID == usage.SessionID {
			s.Usage = usage
		}
		return s
	})
}

// UsageTotals is the comparable subset of session usage shown in the status line.
type UsageTotals struct {
	Calls         int64
	UnpricedCalls int64
	QuotaCalls    int64
	CostNano      int64
	InputTokens   int64
	OutputTokens  int64
}

// UseUsageTotals subscribes a component to the active session's usage totals.
func UseUsageTotals() UsageTotals {
	return UseSession(func(s SessionState) UsageTotals {
		t := s.Usage.Totals
		return UsageTotals{Calls: t.Calls, UnpricedCalls: t.UnpricedCalls, QuotaCalls: t.QuotaCalls, CostNano: t.CostNano, InputTokens: t.Tokens.Input, OutputTokens: t.Tokens.Output}
	})
}

// SetQuota records a quota reading for the active session's model. A reading
// for a different model is ignored, since showing another model's window would
// be a false fact.
func SetQuota(quota api.ModelQuota) {
	session.Set(func(s SessionState) SessionState {
		if id := s.ActiveModelID(); id != "" && quota.Model != "" && id != quota.Model {
			return s
		}
		reading := quota
		s.Quota = &reading
		return s
	})
}

// QuotaState is the comparable snapshot of the active model's bottleneck
// quota bucket shown in the status line.
type QuotaState struct {
	Known    bool
	BucketID string
	// RemainingPct is whole percent of the window still available (0-100).
	RemainingPct int
	Unlimited    bool
	// ResetAt is when the window refills; zero when the provider did not say.
	ResetAt time.Time
	// Account is the authenticated identity behind the window, when known.
	Account string
}

// UseQuota subscribes a component to the active model's bottleneck quota reading.
func UseQuota() QuotaState {
	return UseSession(func(s SessionState) QuotaState {
		if !s.ModelQuotaBilled || s.Quota == nil {
			return QuotaState{}
		}
		bucket, ok := s.Quota.Bottleneck()
		if !ok {
			return QuotaState{}
		}
		pct := quotaPercent(bucket.RemainingFraction)
		if bucket.Unlimited {
			pct = 100
		}
		var resetAt time.Time
		if bucket.ResetAt != nil {
			resetAt = *bucket.ResetAt
		}
		return QuotaState{
			Known:        true,
			BucketID:     bucket.ID,
			RemainingPct: pct,
			Unlimited:    bucket.Unlimited,
			ResetAt:      resetAt,
			Account:      s.Quota.Account,
		}
	})
}

// GetQuota returns the active model's latest quota reading, or nil.
func GetQuota() *api.ModelQuota {
	return GetSession().Quota
}

// quotaPercent clamps a remaining fraction to a whole percentage.
func quotaPercent(fraction float64) int {
	pct := int(fraction * 100)
	return min(max(pct, 0), 100)
}

// GetUsage returns the active session's usage snapshot.
func GetUsage() api.SessionUsage {
	return GetSession().Usage
}

// UpsertTask updates an existing task in SessionState by ID, or appends it.
func UpsertTask(task api.Task) {
	session.Set(func(s SessionState) SessionState {
		var current []api.Task
		if s.Tasks != nil {
			current = make([]api.Task, len(*s.Tasks))
			copy(current, *s.Tasks)
		}
		found := false
		for i, t := range current {
			if t.ID == task.ID {
				current[i] = task
				found = true
				break
			}
		}
		if !found {
			current = append(current, task)
		}
		s.Tasks = &current
		if s.Session != nil {
			s.Session.Tasks = current
		}
		return s
	})
}

// UseTasks subscribes a component to the active session's tasks.
func UseTasks() []api.Task {
	tasks := UseSession(func(s SessionState) *[]api.Task {
		return s.Tasks
	})
	if tasks == nil {
		return nil
	}
	return *tasks
}

// UseRunningTasks subscribes a component to the active session's running and pending tasks.
func UseRunningTasks() []api.Task {
	all := UseTasks()
	var running []api.Task
	for _, t := range all {
		if t.Status == api.TaskStatusRunning || t.Status == api.TaskStatusPending {
			running = append(running, t)
		}
	}
	return running
}

// GetTasks returns a snapshot of background tasks for the active session.
func GetTasks() []api.Task {
	st := GetSession()
	if st.Tasks == nil {
		return nil
	}
	return *st.Tasks
}

// GetRunningTasks returns a snapshot of active running and pending tasks for the active session.
func GetRunningTasks() []api.Task {
	all := GetTasks()
	var running []api.Task
	for _, t := range all {
		if t.Status == api.TaskStatusRunning || t.Status == api.TaskStatusPending {
			running = append(running, t)
		}
	}
	return running
}

// KillTask sends a kill request for an active background task in the active session.
func KillTask(taskID string) error {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return errors.New("repl: task ID must not be empty")
	}
	sessMu.Lock()
	c := activeClient
	ctx := activeCtx
	sess := GetSession().Session
	sessMu.Unlock()

	if sess == nil || sess.ID == "" {
		return errors.New("repl: no active session")
	}
	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	return c.KillTask(ctx, sess.ID, taskID)
}

// StreamTaskOutput streams live output chunks for a background task.
func StreamTaskOutput(ctx context.Context, taskID string) iter.Seq2[string, error] {
	sessMu.Lock()
	c := activeClient
	sess := GetSession().Session
	sessMu.Unlock()

	if sess == nil || sess.ID == "" {
		return func(yield func(string, error) bool) {
			yield("", errors.New("repl: no active session"))
		}
	}
	return c.StreamTaskOutput(ctx, sess.ID, taskID)
}

// NextPermissionMode returns the next permission mode in the cycle sequence:
// default -> accept_edits -> plan -> ask -> auto -> default.
func NextPermissionMode(current api.PermissionMode) api.PermissionMode {
	switch current {
	case "", api.ModeDefault:
		return api.ModeAcceptEdits
	case api.ModeAcceptEdits:
		return api.ModePlan
	case api.ModePlan:
		return api.ModeAsk
	case api.ModeAsk:
		return api.ModeAuto
	default:
		return api.ModeDefault
	}
}

// CycleMode atomically advances to the next permission mode in sequence and returns the new mode.
func CycleMode() api.PermissionMode {
	next := NextPermissionMode(GetSession().Config.Mode)
	SetMode(next)
	return next
}

// SetSessionMode updates the permission mode in SessionState without syncing to the daemon.
func SetSessionMode(mode api.PermissionMode) {
	if mode == "" {
		mode = api.ModeDefault
	}
	session.Set(func(s SessionState) SessionState {
		s.Config.Mode = mode
		if s.Session != nil {
			s.Session.Config.Mode = mode
		}
		return s
	})
}

// SetMode updates the active permission mode immediately and debounces syncing to the daemon.
func SetMode(mode api.PermissionMode) {
	if mode == "" {
		mode = api.ModeDefault
	}
	var sessID string
	session.Set(func(s SessionState) SessionState {
		s.Config.Mode = mode
		if s.Session != nil {
			sessID = s.Session.ID
		}
		return s
	})
	if sessID != "" {
		sessMu.Lock()
		defer sessMu.Unlock()
		cancelModeDebounceLocked()
		c := activeClient
		if c == nil {
			return
		}
		lc := ensureLifecycleLocked()
		targetSessID := sessID
		modeDebounceTimer = time.AfterFunc(modeDebounceDelay, func() {
			lc.goRun(func(ctx context.Context) {
				sessMu.Lock()
				cl := activeClient
				sameLifecycle := activeLifecycle == lc
				sessMu.Unlock()
				if cl == nil || !sameLifecycle {
					return
				}
				current := GetSession()
				if current.Session == nil || current.Session.ID != targetSessID {
					return
				}
				currentMode := cmp.Or(current.Config.Mode, api.ModeDefault)
				persistedMode := cmp.Or(current.Session.Config.Mode, api.ModeDefault)
				if currentMode == persistedMode {
					return
				}
				updated, err := cl.UpdateSession(ctx, targetSessID, api.UpdateSessionRequest{
					Config: api.SessionConfig{Mode: currentMode},
				})
				if err == nil && updated != nil && ctx.Err() == nil {
					session.Set(func(s SessionState) SessionState {
						if s.Session != nil && s.Session.ID == targetSessID {
							s.Session.Config.Mode = currentMode
						}
						return s
					})
				}
			})
		})
	}
}

// SetModelInfo sets the display model label and reasoning effort.
func SetModelInfo(label, thinking string) {
	session.Set(func(s SessionState) SessionState {
		s.ModelLabel = label
		s.Thinking = thinking
		s.Ready = true
		return s
	})
}

// SetSessionModelInfo records a resolved model: its identifier, display label,
// and reasoning effort. The identifier is what lets `/model` highlight the
// active row even when no model was selected explicitly.
func SetSessionModelInfo(model *api.Model, setting *api.ThinkingSetting) {
	label, thinking := modelDisplay(model, setting)
	session.Set(func(s SessionState) SessionState {
		quotaBilled := model != nil && model.QuotaBilled
		if quotaBilled != s.ModelQuotaBilled || quotaBilled && modelIdentifier(model) != s.ModelID {
			s.Quota = nil
		}
		s.ModelQuotaBilled = quotaBilled
		s.Model = model
		s.ModelID = modelIdentifier(model)
		s.ModelLabel = label
		s.Thinking = thinking
		s.Ready = true
		return s
	})
	if state := GetSession(); state.ModelQuotaBilled && state.Quota == nil {
		sessMu.Lock()
		c := activeClient
		sessMu.Unlock()
		refreshQuotaSoon(c)
	}
}

// SetActiveModelID records the identifier of the model the current label refers
// to, for updates that carry an identifier but no model description.
func SetActiveModelID(id string) {
	session.Set(func(s SessionState) SessionState {
		s.ModelID = strings.TrimSpace(id)
		if modelIdentifier(s.Model) != s.ModelID {
			s.Model = nil
		}
		return s
	})
}

func modelIdentifier(model *api.Model) string {
	if model == nil {
		return ""
	}
	return strings.TrimSpace(model.ID)
}

// SetSessionAgent updates the active agent name in SessionState.
func SetSessionAgent(agent string) {
	session.Set(func(s SessionState) SessionState {
		s.Config.Agent = agent
		if s.Session != nil {
			s.Session.Config.Agent = agent
		}
		return s
	})
}

// SetClient sets the active daemon client in the session store.
func SetClient(c *client.Client) {
	sessMu.Lock()
	defer sessMu.Unlock()
	activeClient = c
}

// Client returns the currently active daemon client, if any.
func Client() *client.Client {
	sessMu.Lock()
	defer sessMu.Unlock()
	return activeClient
}

// SocketPath returns the Unix domain socket path of the active client, if any.
func SocketPath() string {
	sessMu.Lock()
	defer sessMu.Unlock()
	if activeClient != nil {
		return activeClient.SocketPath()
	}
	return ""
}

func isDaemonHealthy(ctx context.Context, c *client.Client) bool {
	if c == nil {
		return false
	}
	pingCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	_, err := c.Health(pingCtx)
	return err == nil
}

// effectiveToolAgent returns the agent whose tool statuses should be cached:
// the active session's agent, falling back to the draft config agent and then
// the workspace default agent.
func effectiveToolAgent() string {
	st := GetSession()
	if agent := strings.TrimSpace(st.Config.Agent); agent != "" {
		return agent
	}
	return strings.TrimSpace(GetApp().DefaultAgent)
}

// RefreshWorkspaceTools fetches the workspace tools classified for agent using
// the active client and caches them in AppState. It returns the number of
// cached tools, and is a no-op when the cache already holds tools for that
// agent.
func RefreshWorkspaceTools(ctx context.Context, agent string) (int, error) {
	return refreshWorkspaceToolsForce(ctx, Client(), agent, false)
}

// ForceRefreshWorkspaceTools refetches tools for the effective agent and
// replaces the AppState cache even when it already looks fresh. Use it after a
// daemon-side mutation (such as enabling or disabling a tool) whose response is
// not agent-classified.
func ForceRefreshWorkspaceTools(ctx context.Context) (int, error) {
	return refreshWorkspaceToolsForce(ctx, Client(), effectiveToolAgent(), true)
}

// refreshWorkspaceTools fetches the workspace tools classified for agent and
// caches them in AppState. The fetch is skipped when the cache already holds
// tools for the same agent, unless force is true.
func refreshWorkspaceTools(ctx context.Context, c *client.Client, agent string) {
	_, _ = refreshWorkspaceToolsForce(ctx, c, agent, false)
}

func refreshWorkspaceToolsForce(ctx context.Context, c *client.Client, agent string, force bool) (int, error) {
	if c == nil {
		return 0, errors.New("no daemon connection")
	}
	// The recorded agent plus the fetched flag form the freshness key: an empty
	// toolset is a valid cached result and must not trigger a re-fetch.
	if appState := GetApp(); !force && appState.ToolsFetched && appState.ToolsAgent == agent {
		return 0, nil
	}
	tools, err := c.ListTools(ctx, agent)
	if err != nil {
		if agent == "" {
			return 0, err
		}
		// An agent the daemon no longer resolves would otherwise leave the tool
		// browser empty, so fall back to the unclassified workspace listing while
		// still marking the cache as belonging to the requested agent.
		unscoped, fallbackErr := c.ListTools(ctx, "")
		if fallbackErr != nil {
			return 0, err
		}
		tools = unscoped
	}
	SetWorkspaceTools(tools, agent)
	return len(tools), nil
}

func resyncDaemonState(ctx context.Context, c *client.Client, lc *sessionLifecycle) {
	if c == nil || ctx.Err() != nil || !isActiveLifecycle(lc) {
		return
	}
	if ws, err := c.GetWorkspace(ctx); err == nil && ws != nil {
		if ctx.Err() != nil || !isActiveLifecycle(lc) {
			return
		}
		updateRestriction(ctx, c, lc, ws.IsRestricted, true, nil)
		SetWorkspaceWarnings(ws.Warnings, ws.SandboxWarnings...)
		sessMu.Lock()
		workspaceSandboxMode = api.SandboxMode(strings.ToLower(strings.TrimSpace(string(ws.SandboxMode))))
		sessMu.Unlock()
		SetDefaultAgent(strings.TrimSpace(ws.DefaultAgent))
	}
	// A resync follows a daemon restart, so MCP connections are starting over and
	// the cached health is stale; re-list and keep watching while they settle.
	if servers, err := c.ListMCPs(ctx); err == nil {
		if ctx.Err() != nil || !isActiveLifecycle(lc) {
			return
		}
		SetWorkspaceMCPServers(servers)
		watchMCPSettlement(ctx, c, servers, lc)
	}
	if cmds, err := c.ListCommands(ctx); err == nil {
		if ctx.Err() != nil || !isActiveLifecycle(lc) {
			return
		}
		SetWorkspaceCommands(cmds)
	}
	if skills, err := c.ListSkills(ctx); err == nil {
		if ctx.Err() != nil || !isActiveLifecycle(lc) {
			return
		}
		SetWorkspaceSkills(skills)
	}
	if rules, err := c.ListRules(ctx); err == nil {
		if ctx.Err() != nil || !isActiveLifecycle(lc) {
			return
		}
		SetWorkspaceRules(rules)
	}
	if agents, err := c.ListAgents(ctx); err == nil {
		if ctx.Err() != nil || !isActiveLifecycle(lc) {
			return
		}
		SetWorkspaceAgents(agents)
	}
	if ctx.Err() != nil || !isActiveLifecycle(lc) {
		return
	}
	refreshWorkspaceTools(ctx, c, effectiveToolAgent())

	sessMu.Lock()
	sess := GetSession().Session
	opts := activeOpts
	sessMu.Unlock()

	if ctx.Err() != nil || !isActiveLifecycle(lc) {
		return
	}

	if sess == nil {
		cfg := GetSession().Config
		cfg.Agent, cfg.Model = opts.Agent, opts.Model
		session.Set(func(s SessionState) SessionState {
			s.Config = cfg
			s.SandboxMode = draftSandboxMode()
			return s
		})

		ws, _ := c.GetWorkspace(ctx)
		if ctx.Err() != nil || !isActiveLifecycle(lc) {
			return
		}
		if ws != nil && strings.TrimSpace(cfg.Agent) == "" && strings.TrimSpace(cfg.Model) == "" {
			SetSessionModelInfo(ws.DefaultModel, cfg.Thinking)
		} else {
			updateDraftModel(ctx, c, cfg)
		}
	} else {
		generation := navigationGeneration()
		watchSince := client.NewCursor()
		loadedSess, sessErr := c.GetSession(ctx, sess.ID)
		tl, timelineErr := c.Timeline(ctx, sess.ID)
		navigation.Lock()
		defer navigation.Unlock()
		current := GetSession().Session
		if generation != navigation.generation || current == nil || current.ID != sess.ID ||
			ctx.Err() != nil || !isActiveLifecycle(lc) {
			return
		}
		stopSessionStreamWatcher()
		if sessErr == nil {
			SetSession(loadedSess)
			sess = loadedSess
		}
		if timelineErr == nil {
			globalConversation.loadTimelineSnapshot(sess, tl, sess.PendingQuestions, sess.PendingPlanReviews)
		}
		if ctx.Err() != nil || !isActiveLifecycle(lc) {
			return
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
		showSessionDiagnostics(sess, false)
		startSessionStreamWatcher(lc, sess.ID, watchSince)
	}
}

// mcpSettleInterval and mcpSettleTimeout bound the background poll that waits for
// MCP servers still connecting when a session initializes. They are variables so
// tests can watch a whole settle without waiting out a real connect budget.
var (
	mcpSettleInterval = 400 * time.Millisecond
	mcpSettleTimeout  = 10 * time.Second
)

// watchMCPSettlement refreshes the cached MCP listing in the background until no
// server is still connecting, the wait expires, or the session context ends.
func watchMCPSettlement(ctx context.Context, c *client.Client, servers []api.MCPServer, lc *sessionLifecycle) {
	if !hasConnectingMCP(servers) {
		return
	}
	lc.goRun(func(lcCtx context.Context) {
		pollCtx, cancel := context.WithCancel(lcCtx)
		defer cancel()
		if ctx != nil && ctx != lcCtx {
			stop := context.AfterFunc(ctx, cancel)
			defer stop()
		}
		deadline := time.Now().Add(mcpSettleTimeout)
		ticker := time.NewTicker(mcpSettleInterval)
		defer ticker.Stop()
		for time.Now().Before(deadline) {
			select {
			case <-pollCtx.Done():
				return
			case <-ticker.C:
			}
			updated, err := c.ListMCPs(pollCtx)
			if err != nil || pollCtx.Err() != nil {
				return
			}
			SetWorkspaceMCPServers(updated)
			if !hasConnectingMCP(updated) {
				return
			}
		}
	})
}

// hasConnectingMCP reports whether any server in the listing is still connecting.
func hasConnectingMCP(servers []api.MCPServer) bool {
	return slices.ContainsFunc(servers, func(server api.MCPServer) bool {
		return server.Status == api.MCPStatusConnecting
	})
}

// StartDaemon ensures the background Brain Daemon is running.
func StartDaemon(ctx context.Context) (*api.HealthResponse, error) {
	sessMu.Lock()
	c := activeClient
	starter := activeOpts.StartDaemon
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

	if c == nil {
		return nil, errors.New("repl: no active client")
	}

	if h, err := c.Health(ctx); err == nil {
		SetDaemonStatus(DaemonConnected)
		return h, nil
	}

	SetDaemonStatus(DaemonRestarting)

	spawned, spawnErr := spawnDaemon(c, starter, ctx)
	if spawnErr != nil {
		SetDaemonStatus(DaemonDisconnected)
		return nil, fmt.Errorf("spawn daemon: %w", spawnErr)
	}

	h, err := awaitSpawnedDaemon(ctx, c, spawned, 5*time.Second)
	if err != nil {
		SetDaemonStatus(DaemonDisconnected)
		return nil, err
	}
	resyncDaemonState(ctx, c, lc)
	SetDaemonStatus(DaemonConnected)
	return h, nil
}

// spawnDaemon starts a daemon through the injected starter when present,
// otherwise by spawning the current executable detached.
func spawnDaemon(c *client.Client, starter func(context.Context, string) error, ctx context.Context) (*client.SpawnedDaemon, error) {
	if starter != nil {
		return nil, starter(ctx, c.SocketPath())
	}
	return client.SpawnDetached(c.SocketPath())
}

// awaitSpawnedDaemon waits for a freshly spawned daemon to answer health checks,
// bounded so a hung or dead child fails with a diagnostic instead of blocking
// the REPL. A caller-provided deadline on ctx takes precedence over timeout.
func awaitSpawnedDaemon(ctx context.Context, c *client.Client, spawned *client.SpawnedDaemon, timeout time.Duration) (*api.HealthResponse, error) {
	waitTimeout := timeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < waitTimeout {
			waitTimeout = remaining
		}
	}
	return client.WaitForSocketHealthy(ctx, c.SocketPath(), spawned, waitTimeout, c.Health)
}

// waitForDaemonLockRelease blocks until the lock paired with the client's socket
// is free. A stopping daemon closes its socket long before teardown finishes
// (workspaces, MCP children, and the lock are released last), so health failing
// alone does not mean a respawn can acquire the lock yet. A timeout is non-fatal:
// the spawned daemon retries lock acquisition itself for a short window.
func waitForDaemonLockRelease(ctx context.Context, c *client.Client) {
	_ = client.WaitForSocketLockRelease(ctx, c.SocketPath())
}

// StopDaemon gracefully stops the running Brain Daemon.
func StopDaemon(ctx context.Context) error {
	sessMu.Lock()
	c := activeClient
	sessMu.Unlock()

	if c == nil {
		return errors.New("repl: no active client")
	}

	_ = c.Shutdown(ctx)

	stopCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

loop:
	for isDaemonHealthy(stopCtx, c) {
		select {
		case <-stopCtx.Done():
			break loop
		case <-ticker.C:
		}
	}

	waitForDaemonLockRelease(ctx, c)

	CancelTurn()
	SetDaemonStatus(DaemonDisconnected)
	return nil
}

// RestartDaemon stops any running daemon, spawns a new background process,
// waits for it to become healthy, and resyncs state.
func RestartDaemon(ctx context.Context) (*api.HealthResponse, error) {
	sessMu.Lock()
	c := activeClient
	starter := activeOpts.StartDaemon
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

	if c == nil {
		return nil, errors.New("repl: no active client")
	}

	SetDaemonStatus(DaemonRestarting)
	CancelTurn()

	if isDaemonHealthy(ctx, c) {
		_ = c.Shutdown(ctx)
		stopCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		ticker := time.NewTicker(40 * time.Millisecond)
	loop:
		for isDaemonHealthy(stopCtx, c) {
			select {
			case <-stopCtx.Done():
				break loop
			case <-ticker.C:
			}
		}
		ticker.Stop()
		cancel()
		waitForDaemonLockRelease(ctx, c)
	}

	spawned, spawnErr := spawnDaemon(c, starter, ctx)
	if spawnErr != nil {
		SetDaemonStatus(DaemonDisconnected)
		return nil, fmt.Errorf("spawn daemon: %w", spawnErr)
	}

	h, err := awaitSpawnedDaemon(ctx, c, spawned, 10*time.Second)
	if err != nil {
		SetDaemonStatus(DaemonDisconnected)
		return nil, err
	}
	resyncDaemonState(ctx, c, lc)
	SetDaemonStatus(DaemonConnected)
	return h, nil
}

// DefaultAgent returns the default agent configured at startup.
func DefaultAgent() string {
	sessMu.Lock()
	defer sessMu.Unlock()
	return activeOpts.Agent
}

// DefaultModel returns the default model configured at startup.
func DefaultModel() string {
	sessMu.Lock()
	defer sessMu.Unlock()
	return activeOpts.Model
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

type stagedMediaItem struct {
	Data        []byte
	MIMEType    string
	DisplayName string
	drafts      int
	submitted   bool
}

const maxStagedMediaBytes = 64 << 20

var stagedMedia = make(map[string]stagedMediaItem)

func StagedClipboardBytes() int {
	sessMu.Lock()
	defer sessMu.Unlock()
	return stagedClipboardBytesLocked()
}

func stagedClipboardBytesLocked() int {
	total := 0
	for _, item := range stagedMedia {
		total += len(item.Data)
	}
	return total
}

// StageClipboardMedia buffers pasted media bytes in memory until the turn is
// submitted (avoiding orphaned session creation or disk writes on canceled
// drafts) and returns the corresponding Attachment descriptor.
func StageClipboardMedia(ref string, data []byte, mimeType, displayName string) (api.Attachment, error) {
	sha := hash.SHA256Hex(data)

	sessMu.Lock()
	defer sessMu.Unlock()
	item, exists := stagedMedia[sha]
	if !exists {
		if len(data) > maxStagedMediaBytes-stagedClipboardBytesLocked() {
			return api.Attachment{}, fmt.Errorf("clipboard image exceeds the total staged image limit of %d MiB", maxStagedMediaBytes>>20)
		}
		item = stagedMediaItem{Data: slices.Clone(data), MIMEType: mimeType, DisplayName: displayName}
	}
	item.drafts++
	stagedMedia[sha] = item

	return api.Attachment{
		Kind:   api.AttachmentMedia,
		Ref:    ref,
		Target: sha,
		Media: &api.Media{
			SHA256:      sha,
			MIMEType:    mimeType,
			ByteSize:    int64(len(data)),
			DisplayName: displayName,
		},
	}, nil
}

func RetainClipboardMedia(attachments []api.Attachment) func() {
	sessMu.Lock()
	var held []string
	for _, att := range attachments {
		if item, ok := stagedMedia[att.Target]; ok && att.Kind == api.AttachmentMedia {
			item.drafts++
			stagedMedia[att.Target] = item
			held = append(held, att.Target)
		}
	}
	sessMu.Unlock()
	return sync.OnceFunc(func() {
		for _, sha := range held {
			ReleaseClipboardMedia(sha)
		}
	})
}

func ReleaseClipboardMedia(sha string) {
	sessMu.Lock()
	defer sessMu.Unlock()
	if item, ok := stagedMedia[sha]; ok {
		item.drafts--
		if item.drafts == 0 && !item.submitted {
			delete(stagedMedia, sha)
		} else {
			stagedMedia[sha] = item
		}
	}
}

func readStagedMedia(sha string) (stagedMediaItem, bool) {
	sessMu.Lock()
	defer sessMu.Unlock()
	item, ok := stagedMedia[sha]
	return item, ok
}

// ActiveModelSupports reports whether the active (or draft) session model
// supports the requested input modality ("image", "pdf", "audio"), returning the
// model ID for notices when explicitly unsupported. Models with unknown
// modalities (nil InputModalities) report supported=true.
func ActiveModelSupports(mod string) (modelID string, supported bool) {
	st := GetSession()
	m := st.Model
	if st.Session != nil && st.Session.Model != nil {
		m = st.Session.Model
	}
	if m == nil {
		return st.ActiveModelID(), true
	}
	if m.Capabilities.InputModalities != nil && !slices.Contains(m.Capabilities.InputModalities, mod) {
		return m.ID, false
	}
	return m.ID, true
}

// SetModel updates the model for the session, either via daemon API or in draft config.
func SetModel(modelID string) {
	setModel(modelID, false)
}

// ForceSetModel updates the model for the session, omitting any unsupported
// historical media descriptors on future turns when switching drops modalities.
func ForceSetModel(modelID string) {
	setModel(modelID, true)
}

func setModel(modelID string, force bool) {
	st := GetSession()
	sessMu.Lock()
	c := activeClient
	ctx := activeCtx
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

	if st.Session != nil && st.Session.ID != "" {
		if c == nil {
			return
		}
		lc.goRun(func(ctx context.Context) {
			updated, err := c.UpdateSession(ctx, st.Session.ID, api.UpdateSessionRequest{
				Config: api.SessionConfig{Model: modelID},
				Force:  force,
			})
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				if apiErr, ok := client.IsCapabilityMismatch(err); ok {
					model, missing, _ := apiErr.CapabilityMismatch()
					EnqueueSlot(SlotItem{
						Kind: SlotKindModelSwitch,
						Data: ModelSwitchRequest{
							Model:             cmp.Or(model, modelID),
							MissingModalities: slices.Clone(missing),
						},
					})
					return
				}
				AppendError("Error", err.Error())
				return
			}
			if ctx.Err() != nil || !isActiveLifecycle(lc) {
				return
			}
			SetSession(updated)
			showSessionDiagnostics(updated, false)
		})
		return
	}

	if st.Config.Model != modelID && st.Config.Thinking != nil {
		AppendNotice("Thinking override cleared after changing the model.")
	}
	session.Set(func(s SessionState) SessionState {
		if s.Config.Model != modelID && s.Config.Thinking != nil {
			s.Config.Thinking = nil
		}
		s.Config.Model = modelID
		return s
	})
	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	cfg := GetSession().Config
	updateDraftModel(ctx, c, cfg)
	AppendCommandOutput("/model "+modelID, "Model set to "+modelID)
}

// SetAgent updates the agent for the session, either via daemon API or in draft config.
func SetAgent(agentName string) {
	st := GetSession()
	sessMu.Lock()
	c := activeClient
	ctx := activeCtx
	lc := ensureLifecycleLocked()
	sessMu.Unlock()

	if st.Session != nil && st.Session.ID != "" {
		if c == nil {
			return
		}
		lc.goRun(func(ctx context.Context) {
			updated, err := c.UpdateSession(ctx, st.Session.ID, api.UpdateSessionRequest{
				Config: api.SessionConfig{Agent: agentName},
			})
			if err != nil {
				if ctx.Err() == nil {
					AppendError("Error", err.Error())
				}
				return
			}
			if ctx.Err() != nil || !isActiveLifecycle(lc) {
				return
			}
			SetSession(updated)
			showSessionDiagnostics(updated, false)
		})
		return
	}

	session.Set(func(s SessionState) SessionState {
		s.Config.Agent = agentName
		return s
	})
	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	cfg := GetSession().Config
	updateDraftModel(ctx, c, cfg)
	AppendCommandOutput("/agent "+agentName, "Agent set to "+agentName)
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

func modelDisplay(model *api.Model, setting *api.ThinkingSetting) (string, string) {
	label, thinking := "default", ThinkingProviderDefault
	if model != nil {
		label = cmp.Or(strings.TrimSpace(model.Label), strings.TrimSpace(model.Name), strings.TrimSpace(model.ID), label)
		if resolved := ModelThinkingDefault(model); resolved != nil {
			thinking = thinkingDisplay(resolved)
		}
	}
	if setting != nil {
		thinking = thinkingDisplay(setting)
	}
	return label, thinking
}

// ModelThinkingDefault reports the thinking a model applies without any session
// or agent override. The daemon resolves this into ThinkingDefault; the scan of
// declared capabilities keeps the status line correct when it does not.
func ModelThinkingDefault(model *api.Model) *api.ThinkingSetting {
	if model.ThinkingDefault != nil {
		return model.ThinkingDefault
	}
	for _, option := range model.Thinking {
		if option.IsDefault {
			return thinkingCapabilityDefault(option)
		}
	}
	for _, option := range model.Thinking {
		if option.Type == "effort" && option.Default != "" {
			return &api.ThinkingSetting{Type: "effort", Effort: option.Default}
		}
	}
	return nil
}

func thinkingCapabilityDefault(option api.ThinkingCapability) *api.ThinkingSetting {
	switch option.Type {
	case "effort":
		if option.Default == "" {
			return nil
		}
		return &api.ThinkingSetting{Type: "effort", Effort: option.Default}
	case "budget", "budget_tokens":
		budget, err := strconv.Atoi(option.Default)
		if err != nil || budget <= 0 {
			budget = option.Min
		}
		if budget <= 0 {
			return nil
		}
		return &api.ThinkingSetting{Type: "budget", Budget: budget}
	case "toggle":
		if option.Default == "false" {
			return nil
		}
		return &api.ThinkingSetting{Type: "toggle", Enabled: true}
	case "adaptive":
		return &api.ThinkingSetting{Type: "adaptive"}
	}
	return nil
}

// RefreshDraftModelPreview re-resolves the draft session's model preview
// against the daemon. Callers use it after workspace mutations (providers,
// aliases) so the composer badge tracks the patched manifests before the
// first turn creates a real session.
func RefreshDraftModelPreview(ctx context.Context) {
	state := GetSession()
	if state.Session != nil {
		return
	}
	updateDraftModel(ctx, Client(), state.Config)
}

func updateDraftModel(ctx context.Context, c *client.Client, cfg api.SessionConfig) {
	var model *api.Model
	if c != nil {
		if preview, _ := c.PreviewSession(ctx, api.PreviewSessionRequest{Config: cfg}); preview != nil {
			model = preview.Model
		}
	}
	label, thinking := modelDisplay(model, cfg.Thinking)
	quotaBilled := model != nil && model.QuotaBilled
	session.Set(func(s SessionState) SessionState {
		if s.Session == nil && s.Config.Agent == cfg.Agent && s.Config.Model == cfg.Model && reflect.DeepEqual(s.Config.Thinking, cfg.Thinking) {
			if quotaBilled != s.ModelQuotaBilled || (quotaBilled && modelIdentifier(model) != s.ModelID) {
				s.Quota = nil
			}
			s.ModelQuotaBilled = quotaBilled
			s.Model = model
			s.ModelID = modelIdentifier(model)
			s.ModelLabel, s.Thinking = label, thinking
			s.Context = api.ContextState{}
		}
		return s
	})
	if state := GetSession(); state.ModelQuotaBilled && state.Quota == nil {
		refreshQuotaSoon(c)
	}
}

const workspaceTrustSlot = "workspace-trust"

func updateRestriction(ctx context.Context, c *client.Client, lc *sessionLifecycle, restricted, prompt bool, status *api.WorkspaceStatus) {
	if ctx.Err() != nil || !isActiveLifecycle(lc) {
		return
	}
	if !restricted {
		RemoveSlot(workspaceTrustSlot)
	}
	if !SetWorkspaceRestricted(restricted) || !restricted || !prompt || GetOnboarding().Active {
		return
	}
	if status == nil {
		var err error
		status, err = c.GetWorkspaceStatus(ctx)
		if err != nil {
			AppendWarning("Could not load workspace trust details: " + err.Error())
			return
		}
	}
	if ctx.Err() == nil && isActiveLifecycle(lc) && GetApp().IsRestricted && !GetOnboarding().Active {
		EnqueueSlot(SlotItem{ID: workspaceTrustSlot, Kind: SlotKindTrust, Data: *status})
	}
}

func DismissWorkspaceTrust() {
	RemoveSlot(workspaceTrustSlot)
}

func TrustWorkspace(ctx context.Context, c *client.Client, scope api.TrustScope, reviewed api.WorkspaceStatus) error {
	target := c
	if scope == api.TrustScopeParent {
		base := strings.TrimSpace(reviewed.Path)
		if base == "" {
			base = filepath.Clean(c.CWD())
		}
		target = c.WithCWD(filepath.Dir(base))
	}
	if err := target.TrustWorkspace(ctx, scope); err != nil {
		return err
	}
	if scope == api.TrustScopeParent && reviewed.FingerprintChanged {
		current, err := c.GetWorkspaceStatus(ctx)
		if err != nil {
			return err
		}
		if current.IsTrusted && current.FingerprintChanged && current.Path == reviewed.Path &&
			reflect.DeepEqual(current.Executables, reviewed.Executables) {
			if err := c.TrustWorkspace(ctx, api.TrustScopeFolder); err != nil {
				return fmt.Errorf("parent trusted, but could not renew the reviewed folder grant: %w", err)
			}
		}
	}
	if err := refreshWorkspace(ctx, c); err != nil {
		return err
	}
	if GetApp().IsRestricted {
		return errors.New("workspace is still restricted; review the folder's executable configuration before trusting this folder")
	}
	return nil
}

func RevokeTrust(ctx context.Context) error {
	c := Client()
	if err := c.RevokeTrust(ctx); err != nil {
		return err
	}
	return refreshWorkspace(ctx, c)
}

// ReloadWorkspace instructs the daemon to reload workspace resources from disk
// and refreshes AppState with updated skills and commands.
func ReloadWorkspace(ctx context.Context) error {
	c := Client()
	if err := c.ReloadWorkspace(ctx); err != nil {
		return err
	}
	return refreshWorkspace(ctx, c)
}

func refreshWorkspace(ctx context.Context, c *client.Client) error {
	sessMu.Lock()
	lc := ensureLifecycleLocked()
	sessMu.Unlock()
	if sks, err := c.ListSkills(ctx); err == nil {
		SetWorkspaceSkills(sks)
	}
	if rules, err := c.ListRules(ctx); err == nil {
		SetWorkspaceRules(rules)
	}
	if ags, err := c.ListAgents(ctx); err == nil {
		SetWorkspaceAgents(ags)
	}
	if cmds, err := c.ListCommands(ctx); err == nil {
		SetWorkspaceCommands(cmds)
	}
	ws, err := c.GetWorkspace(ctx)
	if err != nil {
		return fmt.Errorf("refresh workspace: %w", err)
	}
	updateRestriction(ctx, c, lc, ws.IsRestricted, true, nil)
	SetWorkspaceWarnings(ws.Warnings, ws.SandboxWarnings...)
	sessMu.Lock()
	workspaceSandboxMode = api.SandboxMode(strings.ToLower(strings.TrimSpace(string(ws.SandboxMode))))
	sessMu.Unlock()
	SetDefaultAgent(strings.TrimSpace(ws.DefaultAgent))
	// A reload re-syncs MCP connections, so health captured before it is stale.
	if servers, err := c.ListMCPs(ctx); err == nil {
		SetWorkspaceMCPServers(servers)
		watchMCPSettlement(ctx, c, servers, lc)
	}
	state := GetSession()
	if state.Session == nil {
		updateDraftModel(ctx, c, state.Config)
	} else if updated, err := c.GetSession(ctx, state.Session.ID); err == nil && updated != nil {
		SetSession(updated)
	}
	_, _ = refreshWorkspaceToolsForce(ctx, c, effectiveToolAgent(), true)
	return nil
}
