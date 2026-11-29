package store

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
)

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
