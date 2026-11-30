package store

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
)

// startSessionStreamWatcher watches a session's event stream. since anchors
// the first subscription: callers pass a cursor captured before they fetched
// GetSession/Timeline so events published during the snapshot fetch are
// replayed from the daemon's ring instead of falling into the gap between the
// fetch and the subscription. An empty since subscribes live-only.
func (s *Store) stopSessionStreamWatcher() {
	s.sessMu.Lock()
	if s.streamCancel != nil {
		s.streamCancel()
		s.streamCancel = nil
	}
	done := s.streamDone
	s.streamDone = nil
	s.sessMu.Unlock()

	if done != nil {
		<-done
	}
}

func (s *Store) startSessionStreamWatcher(lc *sessionLifecycle, sessionID string, since string) {
	s.sessMu.Lock()
	if s.activeLifecycle != lc || s.activeClient == nil || sessionID == "" {
		s.sessMu.Unlock()
		return
	}

	if s.streamCancel != nil {
		s.streamCancel()
	}
	watchCtx, cancel := context.WithCancel(lc.ctx)
	done := make(chan struct{})
	s.streamDone = done
	s.streamCancel = cancel
	c := s.activeClient
	s.sessMu.Unlock()

	lc.goRun(func(context.Context) {
		s.loadSessionUsage(watchCtx, c, sessionID)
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
						s.loadSessionUsage(watchCtx, c, sessionID)

						sess, sessErr := c.GetSession(watchCtx, sessionID)
						if watchCtx.Err() != nil {
							return
						}

						if sessErr == nil && sess != nil {
							s.SetSession(sess)
						}

						if tl, tlErr := c.Timeline(watchCtx, sessionID); tlErr == nil {
							if watchCtx.Err() != nil {
								return
							}

							if sessErr == nil && sess != nil {
								s.conversation.loadTimelineSnapshot(
									sess,
									tl,
									sess.PendingQuestions,
									sess.PendingPlanReviews,
								)
							} else {
								s.conversation.loadTimeline(tl)
							}
						}

						if watchCtx.Err() != nil {
							return
						}

						if sessErr == nil && sess != nil {
							s.conversation.reconcilePermissions(sess.PendingPermissions)
							s.conversation.SeedQuestions(sess.PendingQuestions)
							s.conversation.SeedPlanReviews(sess.PendingPlanReviews)
							s.conversation.ReconcileStreamStatus(sess)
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
				s.conversation.applyEvent(ev)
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

func (s *Store) startSessionsWatcher(lc *sessionLifecycle) {
	s.sessMu.Lock()
	if s.activeLifecycle != lc || s.activeClient == nil {
		s.sessMu.Unlock()
		return
	}
	c := s.activeClient
	s.sessMu.Unlock()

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
						if !s.reconnectDaemon(ctx, c, lc) {
							return
						}

						since = ""
					}

					break
				}

				if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
					return
				}

				if ev.ID != "" {
					since = ev.ID
				}

				if p, ok := ev.Payload.(api.SessionUpdatedEvent); ok && s.applySessionUpdate(p.Session) {
					if ws, err := c.GetWorkspace(ctx); err == nil {
						s.updateRestriction(ctx, c, lc, ws.IsRestricted, true, nil)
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

var (
	daemonReconnectInitialDelay = 500 * time.Millisecond
	daemonReconnectMaxDelay     = 3 * time.Second
)

func (s *Store) reconnectDaemon(ctx context.Context, c *client.Client, lc *sessionLifecycle) bool {
	if !s.daemonOps.TryLock() {
		return true
	}

	locked := true
	defer func() {
		if locked {
			s.daemonOps.Unlock()
		}
	}()

	delay := daemonReconnectInitialDelay
	for attempt := 1; ctx.Err() == nil && s.isActiveLifecycle(lc); attempt++ {
		st := s.GetStream()
		if attempt == 1 && (st.Streaming || st.WaitingPermission || st.WaitingQuestion ||
			st.WaitingPlanReview || st.PendingCommand != "") {
			s.CancelTurn()
		}

		s.SetDaemonReconnectState(DaemonDisconnected, "", attempt, time.Now().Add(delay))
		locked = false
		s.daemonOps.Unlock()

		select {
		case <-ctx.Done():
			return false
		case <-time.After(delay):
		}

		s.daemonOps.Lock()
		locked = true

		if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
			return false
		}

		if s.GetApp().DaemonStatus == DaemonConnected {
			return true
		}

		s.SetDaemonReconnectState(DaemonDisconnected, "Checking daemon connection...", attempt, time.Time{})

		if isDaemonHealthy(ctx, c) {
			s.setDaemonPhase("Reconnected — syncing session state...")
			s.resyncDaemonState(ctx, c, lc)

			if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
				return false
			}

			s.SetDaemonStatus(DaemonConnected)

			return true
		}

		delay = min(2*delay, daemonReconnectMaxDelay)
	}

	return false
}

func (s *Store) setDaemonPhase(detail string) {
	s.SetDaemonReconnectState(DaemonRestarting, detail, 0, time.Time{})
}

func (s *Store) applySessionUpdate(updated api.Session) bool {
	s.navigation.Lock()
	defer s.navigation.Unlock()

	current := s.GetSession().Session
	if current == nil {
		return false
	}

	if current.ID == updated.ID {
		s.SetSession(&updated)
		s.showSessionDiagnostics(&updated, false)

		return true
	}

	if updated.ParentID == current.ID {
		s.UpsertSubagent(updated)
		s.refreshSubagentState()
	}

	return false
}

// UpsertTask updates an existing task in SessionState by ID, or appends it.
func (s *Store) UpsertTask(task api.Task) {
	s.session.Set(func(state SessionState) SessionState {
		var current []api.Task
		if state.Tasks != nil {
			current = make([]api.Task, len(*state.Tasks))
			copy(current, *state.Tasks)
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

		state.Tasks = &current
		if state.Session != nil {
			state.Session.Tasks = current
		}

		return state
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
func (s *Store) GetTasks() []api.Task {
	st := s.GetSession()
	if st.Tasks == nil {
		return nil
	}

	return *st.Tasks
}

// GetRunningTasks returns a snapshot of active running and pending tasks for the active session.
func (s *Store) GetRunningTasks() []api.Task {
	all := s.GetTasks()
	var running []api.Task

	for _, t := range all {
		if t.Status == api.TaskStatusRunning || t.Status == api.TaskStatusPending {
			running = append(running, t)
		}
	}

	return running
}

// KillTask sends a kill request for an active background task in the active session.
func (s *Store) KillTask(taskID string) error {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return errors.New("repl: task ID must not be empty")
	}
	s.sessMu.Lock()
	c := s.activeClient
	ctx := s.activeCtx
	sess := s.GetSession().Session
	s.sessMu.Unlock()

	if sess == nil || sess.ID == "" {
		return errors.New("repl: no active session")
	}

	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}

	return c.KillTask(ctx, sess.ID, taskID)
}

// StreamTaskOutput streams live output chunks for a background task.
func (s *Store) StreamTaskOutput(ctx context.Context, taskID string) iter.Seq2[string, error] {
	s.sessMu.Lock()
	c := s.activeClient
	sess := s.GetSession().Session
	s.sessMu.Unlock()

	if sess == nil || sess.ID == "" {
		return func(yield func(string, error) bool) {
			yield("", errors.New("repl: no active session"))
		}
	}

	return c.StreamTaskOutput(ctx, sess.ID, taskID)
}

// SetClient sets the active daemon client in the session store.
func (s *Store) SetClient(c *client.Client) {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	s.activeClient = c
}

// Client returns the currently active daemon client, if any.
func (s *Store) Client() *client.Client {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()

	return s.activeClient
}

// SocketPath returns the Unix domain socket path of the active client, if any.
func (s *Store) SocketPath() string {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()

	if s.activeClient != nil {
		return s.activeClient.SocketPath()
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

func (s *Store) resyncDaemonState(ctx context.Context, c *client.Client, lc *sessionLifecycle) {
	if c == nil || ctx.Err() != nil || !s.isActiveLifecycle(lc) {
		return
	}

	if ws, err := c.GetWorkspace(ctx); err == nil && ws != nil {
		if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
			return
		}
		s.updateRestriction(ctx, c, lc, ws.IsRestricted, true, nil)
		s.SetWorkspaceWarnings(ws.Warnings, ws.SandboxWarnings...)
		s.sessMu.Lock()
		s.workspaceSandboxMode = api.SandboxMode(strings.ToLower(strings.TrimSpace(string(ws.SandboxMode))))
		s.sessMu.Unlock()
		s.SetDefaultAgent(strings.TrimSpace(ws.DefaultAgent))
	}
	// A resync follows a daemon restart, so MCP connections are starting over and
	// the cached health is stale; re-list and keep watching while they settle.
	if servers, err := c.ListMCPs(ctx); err == nil {
		if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
			return
		}
		s.SetWorkspaceMCPServers(servers)
		s.watchMCPSettlement(ctx, c, servers, lc)
	}

	if cmds, err := c.ListCommands(ctx); err == nil {
		if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
			return
		}
		s.SetWorkspaceCommands(cmds)
	}

	if skills, err := c.ListSkills(ctx); err == nil {
		if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
			return
		}
		s.SetWorkspaceSkills(skills)
	}

	if rules, err := c.ListRules(ctx); err == nil {
		if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
			return
		}
		s.SetWorkspaceRules(rules)
	}

	if agents, err := c.ListAgents(ctx); err == nil {
		if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
			return
		}
		s.SetWorkspaceAgents(agents)
	}

	if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
		return
	}
	s.refreshWorkspaceTools(ctx, c, s.effectiveToolAgent())

	s.sessMu.Lock()
	sess := s.GetSession().Session
	opts := s.activeOpts
	s.sessMu.Unlock()

	if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
		return
	}

	if sess == nil {
		cfg := s.GetSession().Config
		cfg.Agent, cfg.Model = opts.Agent, opts.Model
		s.session.Set(func(state SessionState) SessionState {
			state.Config = cfg
			state.SandboxMode = s.draftSandboxMode()

			return state
		})

		ws, _ := c.GetWorkspace(ctx)
		if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
			return
		}

		if ws != nil && strings.TrimSpace(cfg.Agent) == "" && strings.TrimSpace(cfg.Model) == "" {
			s.SetSessionModelInfo(ws.DefaultModel, cfg.Thinking)
		} else {
			s.updateDraftModel(ctx, c, cfg)
		}
	} else {
		generation := s.navigationGeneration()
		watchSince := client.NewCursor()
		loadedSess, sessErr := c.GetSession(ctx, sess.ID)
		tl, timelineErr := c.Timeline(ctx, sess.ID)
		s.navigation.Lock()
		defer s.navigation.Unlock()

		current := s.GetSession().Session
		if generation != s.navigation.generation || current == nil || current.ID != sess.ID ||
			ctx.Err() != nil || !s.isActiveLifecycle(lc) {
			return
		}
		s.stopSessionStreamWatcher()

		if sessErr == nil {
			s.SetSession(loadedSess)
			sess = loadedSess
		}

		if timelineErr == nil {
			s.conversation.loadTimelineSnapshot(sess, tl, sess.PendingQuestions, sess.PendingPlanReviews)
		}

		if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
			return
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
		s.showSessionDiagnostics(sess, false)
		s.startSessionStreamWatcher(lc, sess.ID, watchSince)
	}
}

// watchMCPSettlement refreshes the cached MCP listing in the background until no
// server is still connecting, the wait expires, or the session context ends.
func (s *Store) watchMCPSettlement(
	ctx context.Context,
	c *client.Client,
	servers []api.MCPServer,
	lc *sessionLifecycle,
) {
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
		deadline := time.Now().Add(s.mcpSettleTimeout)

		ticker := time.NewTicker(s.mcpSettleInterval)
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
			s.SetWorkspaceMCPServers(updated)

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
func (s *Store) StartDaemon(ctx context.Context) (*api.HealthResponse, error) {
	s.daemonOps.Lock()
	defer s.daemonOps.Unlock()

	s.sessMu.Lock()
	c := s.activeClient
	starter := s.activeOpts.StartDaemon
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	if c == nil {
		return nil, errors.New("repl: no active client")
	}

	if h, err := c.Health(ctx); err == nil {
		s.SetDaemonStatus(DaemonConnected)
		return h, nil
	}

	return s.startReplacement(ctx, c, starter, lc, 5*time.Second)
}

func (s *Store) startReplacement(
	ctx context.Context,
	c *client.Client,
	starter func(context.Context, string) error,
	lc *sessionLifecycle,
	timeout time.Duration,
) (*api.HealthResponse, error) {
	s.setDaemonPhase("Waiting for previous daemon to finish shutting down...")

	h, err := waitForDaemonLockOrHealthy(ctx, c)
	if err != nil {
		s.SetDaemonStatus(DaemonDisconnected)

		return nil, err
	}

	if h == nil {
		s.setDaemonPhase("Starting Brain Daemon...")

		spawned, spawnErr := spawnDaemon(c, starter, ctx)
		if spawnErr != nil {
			s.SetDaemonStatus(DaemonDisconnected)
			return nil, fmt.Errorf("spawn daemon: %w", spawnErr)
		}

		h, err = awaitSpawnedDaemon(ctx, c, spawned, timeout)
		if err != nil {
			s.SetDaemonStatus(DaemonDisconnected)
			return nil, err
		}
	}

	s.setDaemonPhase("Syncing session state...")
	s.resyncDaemonState(ctx, c, lc)
	s.SetDaemonStatus(DaemonConnected)

	return h, nil
}

func waitForDaemonLockOrHealthy(ctx context.Context, c *client.Client) (*api.HealthResponse, error) {
	lockPath := client.LockPathForSocket(c.SocketPath())
	if _, err := os.Stat(lockPath); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		err := sys.WaitForLockRelease(waitCtx, lockPath, 200*time.Millisecond, 50*time.Millisecond)
		if err == nil {
			return nil, nil
		}

		pingCtx, pingCancel := context.WithTimeout(waitCtx, 300*time.Millisecond)
		h, healthErr := c.Health(pingCtx)
		pingCancel()

		if healthErr == nil {
			return h, nil
		}

		if !errors.Is(err, sys.ErrLocked) {
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, ctx.Err()
			}

			return nil, fmt.Errorf("timed out waiting for previous daemon to release %q: %w", lockPath, err)
		}
	}
}

// spawnDaemon starts a daemon through the injected starter when present,
// otherwise by spawning the current executable detached.
func spawnDaemon(
	c *client.Client,
	starter func(context.Context, string) error,
	ctx context.Context,
) (*client.SpawnedDaemon, error) {
	if starter != nil {
		return nil, starter(ctx, c.SocketPath())
	}

	return client.SpawnDetached(c.SocketPath())
}

// awaitSpawnedDaemon waits for a freshly spawned daemon to answer health checks,
// bounded so a hung or dead child fails with a diagnostic instead of blocking
// the REPL. A caller-provided deadline on ctx takes precedence over timeout.
func awaitSpawnedDaemon(
	ctx context.Context,
	c *client.Client,
	spawned *client.SpawnedDaemon,
	timeout time.Duration,
) (*api.HealthResponse, error) {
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
func (s *Store) StopDaemon(ctx context.Context) error {
	s.daemonOps.Lock()
	defer s.daemonOps.Unlock()

	s.sessMu.Lock()
	c := s.activeClient
	s.sessMu.Unlock()

	if c == nil {
		return errors.New("repl: no active client")
	}

	s.setDaemonPhase("Stopping previous daemon...")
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

	s.setDaemonPhase("Waiting for previous daemon to finish shutting down...")
	waitForDaemonLockRelease(ctx, c)

	s.CancelTurn()
	s.SetDaemonStatus(DaemonDisconnected)

	return nil
}

// RestartDaemon stops any running daemon, spawns a new background process,
// waits for it to become healthy, and resyncs state.
func (s *Store) RestartDaemon(ctx context.Context) (*api.HealthResponse, error) {
	s.daemonOps.Lock()
	defer s.daemonOps.Unlock()

	s.sessMu.Lock()
	c := s.activeClient
	starter := s.activeOpts.StartDaemon
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	if c == nil {
		return nil, errors.New("repl: no active client")
	}

	s.setDaemonPhase("Stopping previous daemon...")
	s.CancelTurn()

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
	}

	return s.startReplacement(ctx, c, starter, lc, 10*time.Second)
}

func UpsertTask(task api.Task) { defaultStore.UpsertTask(task) }

func GetTasks() []api.Task { return defaultStore.GetTasks() }

func GetRunningTasks() []api.Task { return defaultStore.GetRunningTasks() }

func KillTask(taskID string) error { return defaultStore.KillTask(taskID) }

func StreamTaskOutput(ctx context.Context, taskID string) iter.Seq2[string, error] {
	return defaultStore.StreamTaskOutput(ctx, taskID)
}

func SetClient(c *client.Client) { defaultStore.SetClient(c) }

func Client() *client.Client { return defaultStore.Client() }

func SocketPath() string { return defaultStore.SocketPath() }

func StartDaemon(ctx context.Context) (*api.HealthResponse, error) {
	return defaultStore.StartDaemon(ctx)
}

func StopDaemon(ctx context.Context) error { return defaultStore.StopDaemon(ctx) }

func RestartDaemon(ctx context.Context) (*api.HealthResponse, error) {
	return defaultStore.RestartDaemon(ctx)
}
