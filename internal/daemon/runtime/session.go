package runtime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/journal"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
)

func (w *Workspace) sessionOwnerOrSelf() *Workspace {
	if w.sessionOwner != nil {
		return w.sessionOwner
	}

	return w
}

func (w *Workspace) getLiveSession(ctx context.Context, id string) (*session.Session, error) {
	return w.getLiveSessionWithLock(ctx, id, false)
}

func (w *Workspace) getLiveSessionWithLock(
	ctx context.Context,
	id string,
	createMuHeld bool,
) (*session.Session, error) {
	owner := w.sessionOwnerOrSelf()
	if sess, ok := owner.sessions.Snapshot().Get(id); ok && sess.Touch() {
		return sess, nil
	}

	dbSess, err := owner.sessionStore.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	return w.loadOrCacheSession(ctx, dbSess, createMuHeld)
}

// sessionRuntimeForWorkDir resolves the Workspace matching dbSess.WorkDir
// so a persisted subproject session restored from SQLite retains its subproject
// Workspace (AGENTS.md, .agents/, .env) and model Catalog instead of falling back
// to whichever runtime triggered the load.
func (w *Workspace) sessionRuntimeForWorkDir(ctx context.Context, dbSess *session.Session) *Workspace {
	owner := w.sessionOwnerOrSelf()

	targetDir := strings.TrimSpace(dbSess.WorkDir)
	if targetDir == "" {
		return w
	}

	// Managed subagent worktrees live under <xdgWorkspaceDir>/trees/<id> outside
	// the repository root; resolve their Workspace/Catalog from the parent's
	// WorkDir so reopening never creates a synthetic workspace for the tree dir.
	if wsDataDir, err := xdg.WorkspaceDir(owner.ws.RootDir()); err == nil {
		treesDir := filepath.Join(wsDataDir, "trees")
		if fsutils.IsInsideDir(targetDir, treesDir) && targetDir != treesDir {
			if dbSess.ParentID != "" {
				if parentDB, err := owner.sessionStore.Get(ctx, dbSess.ParentID); err == nil {
					targetDir = strings.TrimSpace(parentDB.WorkDir)
				} else {
					targetDir = ""
				}
			} else {
				targetDir = ""
			}
		}
	}

	if targetDir == "" {
		return owner
	}

	if targetDir == w.dir {
		return w
	}

	if targetDir == owner.dir {
		return owner
	}

	if w.resolveWorkspace != nil {
		resolved, err := w.resolveWorkspace(ctx, targetDir)
		if err == nil && resolved.ws.RootDir() == owner.ws.RootDir() {
			return resolved
		}

		if err != nil && owner.logger != nil {
			owner.logger.Warn(
				"daemon: resolve subproject workspace for session restore; falling back to workspace root",
				log.String("session", dbSess.ID),
				log.String("work_dir", targetDir),
				log.String("error", err.Error()),
			)
		}
	}

	return owner
}

func (w *Workspace) loadOrCacheSession(
	ctx context.Context,
	dbSess *session.Session,
	createMuHeld bool,
) (*session.Session, error) {
	owner := w.sessionOwnerOrSelf()
	if sess, ok := owner.sessions.Snapshot().Get(dbSess.ID); ok && sess.Touch() {
		return sess, nil
	}

	sessionRT := w.sessionRuntimeForWorkDir(ctx, dbSess)
	cfg := session.Config{
		DB:              owner.db,
		Workspace:       sessionRT.ws,
		Gateway:         func() session.Gateway { return sessionRT.Gateway() },
		Catalog:         func() session.ModelCatalog { return sessionRT.Catalog() },
		Permissions:     owner.perms,
		SandboxSettings: sessionRT.SandboxConfig(),
		Publisher:       owner.publisher,
		SandboxFactory:  owner.sandboxFactory,
		Logger:          owner.logger,
		Metrics:         owner.metrics,
		ReloadLock:      owner.reloadMu,
		Context:         owner.bgCtx,
		WaitGroup:       &owner.wg,
		OnDiscard:       owner.discardSession,
		HydrateChild: func(ctx context.Context, id string) (*session.Session, error) {
			return sessionRT.GetSession(ctx, id)
		},
		// Restored sessions need the caller too, or a session resumed after a
		// daemon restart would silently lose every MCP tool.
		MCPCaller: sessionRT.mcpCaller,
	}

	sess, opened, err := func() (*session.Session, bool, error) {
		if !createMuHeld {
			owner.createMu.Lock()
			defer owner.createMu.Unlock()
		}

		if existing, ok := owner.sessions.Snapshot().Get(dbSess.ID); ok {
			existing.Touch()
			return existing, false, nil
		}

		current, err := owner.sessionStore.Get(ctx, dbSess.ID)
		if err != nil {
			return nil, false, err
		}
		cfg.OnUpdate = func(ctx context.Context, updated *session.Session) error {
			if updated == current {
				return updated.CheckpointTo(ctx, owner.sessionStore)
			}

			return owner.persistSession(ctx, updated)
		}

		live, err := session.Open(ctx, current, cfg)
		if err != nil {
			return nil, false, err
		}
		owner.sessions.Save(live)

		return live, true, nil
	}()
	if !opened {
		return sess, err
	}

	if sess.ParentID == "" {
		owner.attachChildren(ctx, sessionRT, sess, createMuHeld)
	}

	return sess, nil
}

// attachChildren links persisted child sessions onto a newly opened parent.
// Already-resident children and children paused on interactive prompts
// (permissions, questions, or plan reviews) are attached live; completed
// historical children remain cold metadata snapshots until interacted with.
func (w *Workspace) attachChildren(
	ctx context.Context,
	sessionRT *Workspace,
	parent *session.Session,
	createMuHeld bool,
) {
	children, err := w.sessionStore.List(ctx, session.ListFilter{ParentID: new(parent.ID)})
	if err != nil || len(children) == 0 {
		return
	}

	resident := w.sessions.Snapshot()

	var coldChildren []*session.Session

	for _, chDB := range children {
		if live, ok := resident.Get(chDB.ID); ok && live.Touch() {
			parent.AddChild(live)
			live.SetParent(parent)

			continue
		}

		coldChildren = append(coldChildren, chDB)
	}

	if len(coldChildren) == 0 {
		return
	}

	coldIDs := make([]string, len(coldChildren))
	for i, ch := range coldChildren {
		coldIDs[i] = ch.ID
	}

	interrupted, _ := harness.InterruptedThreads(ctx, w.db, coldIDs)

	for _, chDB := range coldChildren {
		if interrupted[chDB.ID] {
			if live, err := sessionRT.getLiveSessionWithLock(ctx, chDB.ID, createMuHeld); err == nil {
				parent.AddChild(live)
				live.SetParent(parent)

				continue
			}
		}

		parent.AddChild(chDB)
	}
}

// CreateSession initializes and registers a new session in SQLite and in-memory cache.
func (w *Workspace) CreateSession(ctx context.Context, req api.CreateSessionRequest) (*session.Session, bool, error) {
	owner := w.sessionOwnerOrSelf()

	owner.reloadMu.RLock()
	defer owner.reloadMu.RUnlock()

	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	id := strings.TrimSpace(req.ID)
	if id != "" {
		owner.createMu.Lock()
		defer owner.createMu.Unlock()

		existing, err := w.getLiveSessionWithLock(ctx, id, true)
		switch {
		case err == nil:
			if err := existing.Matches(req); err != nil {
				return nil, false, err
			}

			return existing, false, nil
		case !errors.Is(err, session.ErrSessionNotFound):
			return nil, false, err
		}
	}

	cfg := session.Config{
		ID:              id,
		Title:           req.Title,
		WorkDir:         w.dir,
		Session:         req.Config,
		DB:              owner.db,
		Workspace:       w.ws,
		Gateway:         func() session.Gateway { return w.Gateway() },
		Catalog:         func() session.ModelCatalog { return w.Catalog() },
		Permissions:     owner.perms,
		SandboxSettings: w.SandboxConfig(),
		Publisher:       owner.publisher,
		SandboxFactory:  owner.sandboxFactory,
		Logger:          owner.logger,
		Metrics:         owner.metrics,
		ReloadLock:      owner.reloadMu,
		Context:         owner.bgCtx,
		WaitGroup:       &owner.wg,
		OnDiscard:       owner.discardSession,
		HydrateChild: func(ctx context.Context, id string) (*session.Session, error) {
			return w.GetSession(ctx, id)
		},
		MCPCaller: w.mcpCaller,
		OnUpdate:  owner.persistSession,
	}

	newSession, err := session.New(ctx, cfg)
	if err != nil {
		return nil, false, err
	}

	if err := newSession.CheckpointTo(ctx, owner.sessionStore); err != nil {
		_ = newSession.Close()
		return nil, false, err
	}

	owner.sessions.Save(newSession)

	owner.publisher.Publish(api.TopicSessions, api.SessionCreatedEvent{
		Workspace: w.ws.RootDir(),
		Session:   session.ToAPISession(newSession),
	})

	return newSession, true, nil
}

func (w *Workspace) discardSession(ctx context.Context, id string) error {
	w.createMu.Lock()
	defer w.createMu.Unlock()
	w.sessions.Delete(id)
	w.metrics.Evict(id)

	err := w.sessionStore.Delete(ctx, id)
	if errors.Is(err, session.ErrSessionNotFound) {
		return nil
	}

	return err
}

// persistSession checkpoints a live session unless teardown has started.
// Serializing with DeleteSession on createMu prevents background goroutines
// (such as async title generation) from resurrecting a deleted session row.
func (w *Workspace) persistSession(ctx context.Context, s *session.Session) error {
	owner := w.sessionOwnerOrSelf()
	owner.createMu.Lock()
	defer owner.createMu.Unlock()

	if owner.bgCtx.Err() != nil || s.IsClosing() {
		return nil
	}

	if err := s.CheckpointTo(ctx, owner.sessionStore); err != nil {
		return err
	}
	owner.sessions.Save(s)

	return nil
}

// PreviewSession inspects the proposed session configuration without creating a session.
func (w *Workspace) PreviewSession(
	ctx context.Context,
	config api.SessionConfig,
) (api.SessionConfig, models.Model, []api.SessionDiagnostic, bool, error) {
	owner := w.sessionOwnerOrSelf()

	owner.reloadMu.RLock()
	defer owner.reloadMu.RUnlock()

	if err := ctx.Err(); err != nil {
		return api.SessionConfig{}, models.Model{}, nil, false, err
	}

	return session.Preview(ctx, w.ws, w.Catalog(), config)
}

// GetSession returns an active or persisted session by ID.
func (w *Workspace) GetSession(ctx context.Context, id string) (*session.Session, error) {
	owner := w.sessionOwnerOrSelf()

	owner.reloadMu.RLock()
	defer owner.reloadMu.RUnlock()

	id = strings.TrimSpace(id)
	if id == "" {
		return nil, session.ErrEmptySessionID
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	sess, err := w.getLiveSession(ctx, id)
	if err != nil {
		return nil, err
	}

	if sess.ParentID != "" && sess.Parent() == nil {
		if parent, err := w.getLiveSession(ctx, sess.ParentID); err == nil {
			parent.AddChild(sess)
			sess.SetParent(parent)
		}
	}

	return sess, nil
}

// LatestSessionMeta returns metadata for the most recently updated top-level
// session in this runtime's WorkDir without hydrating any session runtime,
// backing quick resume (`-c` / `--continue`). It reports ErrSessionNotFound
// when the target directory has no sessions, and overlays the live status when
// the newest session happens to be resident.
func (w *Workspace) LatestSessionMeta(ctx context.Context) (api.Session, error) {
	if err := ctx.Err(); err != nil {
		return api.Session{}, err
	}
	owner := w.sessionOwnerOrSelf()

	dbSess, err := owner.sessionStore.Latest(ctx, session.LatestFilter{
		WorkDir:             w.dir,
		IncludeEmptyWorkDir: w.ws == nil || w.dir == w.ws.RootDir(),
	})
	if err != nil {
		return api.Session{}, err
	}

	meta := session.ToAPISession(dbSess)
	if live, ok := owner.sessions.Snapshot().Get(dbSess.ID); ok {
		meta = session.ToAPISession(live)
	}

	return meta, nil
}

// ListSessions lists all sessions for this workspace runtime.
func (w *Workspace) ListSessions(ctx context.Context) ([]api.Session, error) {
	owner := w.sessionOwnerOrSelf()

	owner.reloadMu.RLock()
	defer owner.reloadMu.RUnlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	list, err := owner.sessionStore.List(ctx, session.ListFilter{})
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*session.Session, len(list))

	resident := owner.sessions.Snapshot()
	for i, row := range list {
		if live, ok := resident.Get(row.ID); ok {
			row = live.Clone()
			list[i] = row
		}
		byID[row.ID] = row
	}

	for _, sess := range list {
		if sess.ParentID != "" {
			if parent, ok := byID[sess.ParentID]; ok {
				parent.AddChild(sess)
			}
		}
	}

	roots := make([]api.Session, 0)

	for _, sess := range list {
		if sess.ParentID == "" {
			roots = append(roots, session.ToAPISession(sess))
		}
	}

	return roots, nil
}

// UpdateSession updates an existing session's configuration or title.
func (w *Workspace) UpdateSession(
	ctx context.Context,
	id string,
	req api.UpdateSessionRequest,
) (*session.Session, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, session.ErrEmptySessionID
	}

	sess, err := w.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}

	if err := sess.Update(ctx, req); err != nil {
		return nil, err
	}

	return sess, nil
}

// PopQueue atomically pops the trailing user command or all trailing contiguous
// user messages from a session's execution queue in FIFO order.
func (w *Workspace) PopQueue(ctx context.Context, id string) ([]api.QueueItem, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, session.ErrEmptySessionID
	}

	sess, err := w.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}

	return sess.PopQueue(), nil
}

// ForkSession branches an existing session into a new top-level session that
// starts from the source's full conversation, and registers it in SQLite and
// the in-memory cache.
func (w *Workspace) ForkSession(ctx context.Context, id string, req api.ForkSessionRequest) (*session.Session, error) {
	owner := w.sessionOwnerOrSelf()

	owner.reloadMu.RLock()
	defer owner.reloadMu.RUnlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	id = strings.TrimSpace(id)
	if id == "" {
		return nil, session.ErrEmptySessionID
	}

	source, err := w.getLiveSession(ctx, id)
	if err != nil {
		return nil, err
	}

	child, err := source.Fork(ctx, req.Title)
	if err != nil {
		return nil, err
	}

	if err := child.CheckpointTo(ctx, owner.sessionStore); err != nil {
		_ = child.Close()
		return nil, err
	}

	owner.sessions.Save(child)

	return child, nil
}

// DeleteSession terminates, cancels, and purges a session and its data from SQLite and disk.
func (w *Workspace) DeleteSession(ctx context.Context, id string) error {
	owner := w.sessionOwnerOrSelf()

	id = strings.TrimSpace(id)
	if id == "" {
		return session.ErrEmptySessionID
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	owner.reloadMu.RLock()
	live, _ := owner.sessions.Snapshot().Get(id)

	var cold *session.Session
	if live == nil {
		cold, _ = owner.sessionStore.Get(ctx, id)
	}
	owner.reloadMu.RUnlock()

	var (
		workDir       string
		parentWorkDir string
	)

	if live != nil {
		var err error

		workDir, parentWorkDir, err = w.teardownLiveSession(ctx, live)
		if err != nil {
			return err
		}
	} else if cold != nil {
		workDir, parentWorkDir = owner.deleteColdArtifacts(ctx, cold)
	}

	owner.removeManagedWorktree(ctx, workDir, parentWorkDir)

	children, err := owner.sessionStore.List(ctx, session.ListFilter{ParentID: &id})
	if err != nil {
		return err
	}

	for _, child := range children {
		if err := w.DeleteSession(ctx, child.ID); err != nil {
			return err
		}
	}

	owner.createMu.Lock()
	owner.sessions.Delete(id)

	err = owner.sessionStore.Delete(ctx, id)
	if err != nil {
		owner.createMu.Unlock()
		return err
	}

	w.metrics.Evict(id)

	sessDir, err := session.SessionDir(owner.ws.RootDir(), id)
	if err == nil {
		_ = os.RemoveAll(sessDir)
	}

	owner.createMu.Unlock()

	owner.publisher.Publish(api.TopicSessions, api.SessionDeletedEvent{
		Workspace: owner.ws.RootDir(),
		SessionID: id,
	})
	owner.publisher.DeleteTopic(api.SessionStreamTopic(id))

	return nil
}

func (w *Workspace) teardownLiveSession(ctx context.Context, live *session.Session) (string, string, error) {
	var parentWorkDir string
	if parent := live.Parent(); parent != nil {
		parentWorkDir = parent.WorkDir
		parent.RemoveChild(live.ID)
	}

	_ = live.Cancel(ctx)
	_ = live.Close()

	for _, child := range live.Children() {
		if err := w.DeleteSession(ctx, child.ID); err != nil {
			return "", "", err
		}
	}

	if live.Timeline != nil {
		_ = live.Timeline.Delete(ctx)
	}

	if live.Journal != nil {
		_ = live.Journal.Delete(ctx)
	}

	return live.WorkDir, parentWorkDir, nil
}

func (w *Workspace) deleteColdArtifacts(ctx context.Context, cold *session.Session) (string, string) {
	var parentWorkDir string

	if cold.ParentID != "" {
		if parent, ok := w.sessions.Snapshot().Get(cold.ParentID); ok {
			parentWorkDir = parent.WorkDir
			parent.RemoveChild(cold.ID)
		}
	}

	if w.db != nil {
		if tl, err := timeline.New(ctx, w.db, cold.ID); err == nil {
			_ = tl.Delete(ctx)
		}

		if sessDir, err := session.SessionDir(w.ws.RootDir(), cold.ID); err == nil {
			blobsDir := filepath.Join(sessDir, "blobs")
			if jr, err := journal.New(ctx, w.db, cold.ID, blobsDir); err == nil {
				_ = jr.Delete(ctx)
			}
		}
	}

	return cold.WorkDir, parentWorkDir
}

// removeManagedWorktree removes a managed subagent git worktree under
// <wsDataDir>/trees/, never touching a user checkout or subproject WorkDir.
func (w *Workspace) removeManagedWorktree(ctx context.Context, workDir, parentWorkDir string) {
	if workDir == "" {
		return
	}

	wsDataDir, err := xdg.WorkspaceDir(w.ws.RootDir())
	if err != nil {
		return
	}

	treesDir := filepath.Join(wsDataDir, "trees")
	if !fsutils.IsInsideDir(workDir, treesDir) || workDir == treesDir {
		return
	}

	repoDir := w.ws.RootDir()
	if parentWorkDir != "" {
		repoDir = parentWorkDir
	}

	_ = exec.CommandContext(ctx, "git", "-C", repoDir, "worktree", "remove", "--force", workDir).Run()
	_ = os.RemoveAll(workDir)
}

// refreshSessions re-evaluates model diagnostics and harnesses for all live sessions.
func (w *Workspace) refreshSessions() {
	owner := w.sessionOwnerOrSelf()
	if owner.sessions == nil {
		return
	}

	ctx := owner.bgCtx
	if ctx == nil {
		ctx = context.Background()
	}

	for _, sess := range owner.sessions.Snapshot().All() {
		sess.Refresh(ctx)
	}
}

func (w *Workspace) FillSessionTitles(ctx context.Context, summary *api.UsageSummary) {
	owner := w.sessionOwnerOrSelf()
	resident := owner.sessions.Snapshot()

	for i := range summary.TopSessions {
		top := &summary.TopSessions[i]
		if live, ok := resident.Get(top.SessionID); ok {
			top.Title = live.GetTitle()
		} else if row, err := owner.sessionStore.Get(ctx, top.SessionID); err == nil {
			top.Title = row.Title
		}
	}
}
