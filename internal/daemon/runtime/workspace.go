package runtime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/guard"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/memdb"
	"github.com/masterkeysrd/tasksmith/internal/core/sqlite"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	providerauth "github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/journal"
	"github.com/masterkeysrd/tasksmith/internal/daemon/mcp"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandboxcfg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools/builtin"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

type catalogSlot struct {
	mu    sync.RWMutex
	value *models.Catalog
}

func (s *catalogSlot) get() *models.Catalog {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.value
}

func (s *catalogSlot) set(c *models.Catalog) {
	s.mu.Lock()
	s.value = c
	s.mu.Unlock()
}

type gatewaySlot struct {
	mu    sync.RWMutex
	value gateway.Gateway
}

func (s *gatewaySlot) get() gateway.Gateway {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.value
}

func (s *gatewaySlot) set(gw gateway.Gateway) gateway.Gateway {
	s.mu.Lock()
	old := s.value
	s.value = gw
	s.mu.Unlock()

	return old
}

type mcpLifecycle interface {
	workspace.MCPService
	Sync(context.Context)
	SyncTo(mcp.Syncer) error
	SetRuntimeContext(map[string]string, warp.MCPRenderOptions)
	Close() error
}

type Workspace struct {
	dir          string
	ws           *workspace.Workspace
	sessionOwner *Workspace
	reloadMu     *sync.RWMutex
	gw           *gatewaySlot
	catalog      *catalogSlot
	pool         gateway.Pool
	metrics      SessionMetrics
	perms        permissions.Manager
	sandboxCfg   sandboxcfg.Manager
	sessionStore session.Store
	sessions     *memdb.DB[*session.Session]
	bgCtx        context.Context
	bgCancel     context.CancelFunc
	wg           sync.WaitGroup
	createMu     sync.Mutex
	publisher    session.Publisher
	logger       log.Interface
	db           *sql.DB
	// mcpManager owns the workspace's live MCP connections. It is created once per
	// workspace root and shared with sibling worktrees, which resolve MCP servers
	// through the root workspace that the manager is attached to.
	mcpManager       mcpLifecycle
	toolCaller       tools.MCPCaller
	siblingsMu       sync.RWMutex
	siblings         []*Workspace
	resolveWorkspace func(ctx context.Context, dir string) (*Workspace, error)
	fileIndexMu      sync.Mutex
	fileIndex        *std.FileIndex
	sandboxFactory   func(sandbox.Config) (sandbox.Sandbox, error)
	indexSbx         sandbox.Sandbox
	indexPolicy      sandbox.FilesystemPolicy
}

func (w *Workspace) Dir() string                       { return w.dir }
func (w *Workspace) Workspace() *workspace.Workspace   { return w.ws }
func (w *Workspace) Gateway() gateway.Gateway          { return w.gw.get() }
func (w *Workspace) Catalog() *models.Catalog          { return w.catalog.get() }
func (w *Workspace) Permissions() permissions.Manager  { return w.perms }
func (w *Workspace) SandboxConfig() sandboxcfg.Manager { return w.sandboxCfg }
func (w *Workspace) SessionRuntime() *Workspace        { return w.sessionOwner }

func (w *Workspace) MCPRuntime() workspace.MCPService {
	return w.sessionOwner.mcpManager
}

// mcpCaller returns this workspace's MCP manager as the narrow contract a session's
// tool container needs to invoke MCP tools and read resources, or nil when no
// manager is attached.
func (w *Workspace) mcpCaller() tools.MCPCaller {
	if w == nil {
		return nil
	}

	owner := w.sessionOwner
	if owner == nil {
		owner = w
	}

	return owner.toolCaller
}

// RootWorkspace returns the workspace at the repository root. Requests that
// concern MCP servers resolve definitions and manifest paths there, since that is
// where the MCP manager registers the tools it discovers.
func (w *Workspace) RootWorkspace() *workspace.Workspace {
	if w == nil {
		return nil
	}

	owner := w.sessionOwner
	if owner == nil {
		owner = w
	}

	return owner.ws
}

func (w *Workspace) addSibling(rt *Workspace) {
	owner := w.sessionOwnerOrSelf()
	owner.siblingsMu.Lock()
	defer owner.siblingsMu.Unlock()

	if !slices.Contains(owner.siblings, rt) {
		owner.siblings = append(owner.siblings, rt)
	}
}

func (w *Workspace) snapshotSiblings() []*Workspace {
	owner := w.sessionOwnerOrSelf()

	owner.siblingsMu.RLock()
	defer owner.siblingsMu.RUnlock()

	if len(owner.siblings) == 0 {
		return []*Workspace{owner}
	}

	return slices.Clone(owner.siblings)
}

type multiWorkspaceSyncer struct {
	owner *Workspace
}

func (s *multiWorkspaceSyncer) SyncMCPTools(def *warp.MCP, rawTools []*warp.Tool) error {
	var errs []error

	for _, sib := range s.owner.snapshotSiblings() {
		if sib.ws == nil {
			continue
		}

		if err := sib.ws.SyncMCPTools(def, rawTools); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func (w *Workspace) Reload(ctx context.Context) error {
	return w.ApplyReload(ctx, func(reload func() error) error { return reload() })
}

func (w *Workspace) ApplyReload(ctx context.Context, edit func(reload func() error) error) error {
	w.reloadMu.Lock()
	defer w.reloadMu.Unlock()

	return edit(func() error { return w.reloadLocked(ctx) })
}

func (w *Workspace) reloadLocked(ctx context.Context) error {
	owner := w.sessionOwnerOrSelf()
	siblings := owner.snapshotSiblings()

	var commits []func()

	for _, sib := range siblings {
		commit, release, err := sib.prepareReload(ctx)
		if err != nil {
			return err
		}
		defer release()
		commits = append(commits, commit)
	}

	for _, commit := range commits {
		commit()
	}
	owner.reloadMCP(ctx, owner.ws)
	owner.refreshSessions()

	return nil
}

func (w *Workspace) prepareReload(ctx context.Context) (commit, release func(), err error) {
	next, publish, err := w.ws.PrepareReload(ctx)
	if err != nil {
		return nil, nil, err
	}

	gw, err := w.pool.Acquire(ctx, buildGatewayConfig(next))
	if err != nil {
		return nil, nil, err
	}

	catalog, err := models.BuildContext(ctx, next.Catalog(), gw)
	if err != nil {
		w.releaseGateway(gw)
		return nil, nil, fmt.Errorf("daemon: build model catalog: %w", err)
	}
	var once sync.Once
	commit = func() {
		once.Do(func() {
			publish()
			w.releaseGateway(w.gw.set(gw))
			w.catalog.set(catalog)
			w.sandboxCfg.SetRestricted(next.IsRestricted())
			w.invalidateFileIndex()
		})
	}
	release = func() { once.Do(func() { w.releaseGateway(gw) }) }

	return commit, release, nil
}

// reloadMCP reconfigures the root workspace's MCP manager with the reloaded
// environment and render context, then reconciles connections with the manifests
// now on disk. Reloading replaces the tool registry, so the reconciliation also
// re-registers the tools of servers that stayed connected.
func (w *Workspace) reloadMCP(ctx context.Context, rootWorkspace *workspace.Workspace) {
	owner := w.sessionOwnerOrSelf()
	if owner.mcpManager == nil {
		return
	}
	owner.mcpManager.SetRuntimeContext(rootWorkspace.Env(), rootWorkspace.RenderOptions())
	owner.mcpManager.Sync(ctx)
}

func (w *Workspace) sweepIdle(cutoff time.Time) {
	owner := w.sessionOwnerOrSelf()
	var retained []*session.Session
	var roots []*session.Session
	owner.createMu.Lock()
	for _, sess := range owner.sessions.Snapshot().All() {
		tree := sess.ClaimIdleTree(cutoff)
		if len(tree) == 0 {
			retained = append(retained, sess)
			continue
		}

		for _, node := range tree {
			owner.sessions.Delete(node.ID)
			owner.metrics.Evict(node.ID)
		}
		roots = append(roots, sess)
	}
	owner.createMu.Unlock()

	for _, sess := range retained {
		sess.ReclaimIdleSubagents(cutoff)
	}

	for _, sess := range roots {
		_ = sess.Close()
	}

	if len(roots) > 0 && owner.db != nil {
		owner.createMu.Lock()
		empty := owner.sessions.Snapshot().Len() == 0
		owner.createMu.Unlock()

		if empty {
			ctx, cancel := context.WithTimeout(owner.bgCtx, 2*time.Second)
			defer cancel()

			if _, err := owner.db.ExecContext(ctx, `PRAGMA shrink_memory;`); err != nil && owner.bgCtx.Err() == nil {
				slog.Warn("daemon: shrink sqlite memory", "workspace", owner.dir, "error", err)
			}
		}
	}
}

func (w *Workspace) startIdleSweeper(ttl time.Duration) {
	w.wg.Go(func() {
		ticker := time.NewTicker(max(ttl/2, time.Nanosecond))
		defer ticker.Stop()
		for {
			select {
			case <-w.bgCtx.Done():
				return
			case now := <-ticker.C:
				w.sweepIdle(now.Add(-ttl))
			}
		}
	})
}

func (w *Workspace) invalidateFileIndex() {
	w.fileIndexMu.Lock()
	if w.fileIndex != nil {
		_ = w.fileIndex.Close()
		w.fileIndex = nil
	}

	if w.indexSbx != nil {
		_ = w.indexSbx.Close()
		w.indexSbx = nil
	}
	w.fileIndexMu.Unlock()
}

func (w *Workspace) releaseGateway(gw gateway.Gateway) {
	if err := w.pool.Release(gw); err != nil {
		slog.Warn("daemon: release gateway", "workspace", w.dir, "error", err)
	}
}

func (w *Workspace) close() error {
	if w.sessionOwner != nil && w.sessionOwner != w {
		w.invalidateFileIndex()
		return w.sessionOwner.close()
	}

	if w.bgCancel != nil {
		w.bgCancel()
	}

	var closing sync.WaitGroup
	if w.mcpManager != nil {
		closing.Go(func() {
			if err := w.mcpManager.Close(); err != nil {
				slog.Warn("daemon: close MCP manager", "workspace", w.dir, "error", err)
			}
		})
	}

	if w.sessions != nil {
		w.reloadMu.Lock()
		w.createMu.Lock()
		sessions := w.sessions.Snapshot().All()
		w.sessions.Replace()
		w.createMu.Unlock()
		w.reloadMu.Unlock()

		for _, sess := range sessions {
			closing.Go(func() { _ = sess.Close() })
		}
	}

	closing.Wait()
	w.wg.Wait()

	for _, sib := range w.snapshotSiblings() {
		if sib.gw != nil {
			if gw := sib.gw.set(nil); gw != nil {
				sib.releaseGateway(gw)
			}
		}

		sib.invalidateFileIndex()
	}

	var dbErr error
	if w.db != nil {
		dbErr = w.db.Close()
	}

	return dbErr
}

func (w *Workspace) getFileIndex(sess *session.Session) (*std.FileIndex, error) {
	w.fileIndexMu.Lock()
	defer w.fileIndexMu.Unlock()

	if w.fileIndex != nil {
		if sess != nil && !sess.HasIndexPolicy(w.indexPolicy) {
			return sess.GetFileIndex()
		}
		w.fileIndex.SetAllowExec(w.ws != nil && !w.ws.IsRestricted())

		return w.fileIndex, nil
	}

	// The indexer executes git/rg inside the repository, so it gets the same
	// kernel backend, credential masking, and protected-path rules as sessions,
	// plus the user's configured read posture so rg/git indexing never reads
	// what a session is forbidden to read. Write lists are skipped: the indexer
	// runs read-only.
	fsPolicy := sandbox.FilesystemPolicy{
		DeniedReadPaths:  guard.HostCredentialPaths(w.dir),
		DeniedWritePaths: guard.ProtectedWorkspaceWritePaths(w.dir),
	}

	eff, err := w.sandboxCfg.EffectiveFor(w.dir)
	if err != nil {
		return nil, fmt.Errorf("daemon: resolve filesystem policy for indexing: %w", err)
	}
	readPolicy := eff.Overlay(fsPolicy)
	fsPolicy.DeniedReadPaths = readPolicy.DeniedReadPaths

	fsPolicy.AllowReadPaths = readPolicy.AllowReadPaths
	if sess != nil && !sess.HasIndexPolicy(fsPolicy) {
		return sess.GetFileIndex()
	}

	sbx, err := w.sessionOwnerOrSelf().sandboxFactory(sandbox.Config{
		WorkDir:    w.dir,
		Mode:       sandbox.DefaultMode(),
		ReadOnly:   true,
		Filesystem: fsPolicy,
		Network:    sandbox.NetworkPolicy{Disabled: true},
	})
	if err != nil {
		return nil, fmt.Errorf("daemon: create workspace sandbox for indexing: %w", err)
	}

	stdInst, err := std.New(std.Config{
		Sandbox: sbx,
		Tracker: std.NewMemoryTracker(),
		Logger:  w.logger,
	})
	if err != nil {
		_ = sbx.Close()
		return nil, fmt.Errorf("daemon: create workspace std for indexing: %w", err)
	}

	idx, err := std.NewFileIndex(std.FileIndexOptions{
		Std:       stdInst,
		AllowExec: w.ws != nil && !w.ws.IsRestricted(),
		Lifecycle: w.sessionOwnerOrSelf().bgCtx,
	})
	if err != nil {
		_ = sbx.Close()
		return nil, fmt.Errorf("daemon: create workspace file index: %w", err)
	}

	w.indexPolicy = fsPolicy
	w.indexSbx = sbx
	w.fileIndex = idx

	return idx, nil
}

func (m *Manager) openWorkspace(ctx context.Context, cleanDir string) (*Workspace, error) {
	ws, err := workspace.Open(ctx, cleanDir, workspace.WithBuiltinFS(builtin.FS()), workspace.WithWorkspaceTrust())
	if err != nil {
		return nil, fmt.Errorf("daemon: open workspace %q: %w", cleanDir, err)
	}
	rootDir := ws.RootDir()
	m.mu.Lock()

	root := m.roots[rootDir]
	if root == nil {
		root = &workspaceRoot{}
		m.roots[rootDir] = root
	}
	m.mu.Unlock()
	root.mu.Lock()
	defer root.mu.Unlock()

	var db *sql.DB
	var permMgr permissions.Manager
	var sandboxMgr sandboxcfg.Manager
	owner := &Workspace{catalog: &catalogSlot{}, gw: &gatewaySlot{}}
	reloadMu := &sync.RWMutex{}

	if existing := root.owner; existing != nil {
		db = existing.db
		permMgr = existing.perms
		owner = existing
		reloadMu = existing.reloadMu
	}

	gwCfg := buildGatewayConfig(ws)

	gw, err := m.cfg.GatewayPool.Acquire(ctx, gwCfg)
	if err != nil {
		return nil, fmt.Errorf("daemon: acquire gateway for %q: %w", cleanDir, err)
	}

	leased := true
	defer func() {
		if leased {
			if err := m.cfg.GatewayPool.Release(gw); err != nil {
				slog.Warn("daemon: release gateway after failed open", "workspace", cleanDir, "error", err)
			}
		}
	}()

	gwSlot := owner.gw
	if owner.sessionStore != nil {
		gwSlot = &gatewaySlot{}
	}
	gwSlot.set(gw)

	catalog, err := models.BuildContext(ctx, ws.Catalog(), gwSlot.get())
	if err != nil {
		return nil, fmt.Errorf("daemon: build model catalog for %q: %w", cleanDir, err)
	}

	justStartedMCP := false

	if owner.sessionStore == nil {
		wsDataDir, err := xdg.WorkspaceDir(rootDir)
		if err != nil {
			return nil, fmt.Errorf("daemon: resolve workspace data dir for %q: %w", rootDir, err)
		}

		dbPath := filepath.Join(wsDataDir, "tasksmith.db")

		db, err = sqlite.Open(ctx, dbPath)
		if err != nil {
			return nil, fmt.Errorf("daemon: open sqlite db %q: %w", dbPath, err)
		}

		if err := session.Migrate(ctx, db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("daemon: migrate session schema for %q: %w", rootDir, err)
		}

		if err := timeline.Migrate(ctx, db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("daemon: migrate timeline schema for %q: %w", rootDir, err)
		}

		if err := journal.Migrate(ctx, db); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("daemon: migrate journal schema for %q: %w", rootDir, err)
		}

		permMgr, err = permissions.New(permissions.Config{Workspace: ws})
		if err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("daemon: initialize permissions manager for %q: %w", rootDir, err)
		}

		sandboxMgr, err = sandboxcfg.New(sandboxcfg.Config{
			WorkDir:    rootDir,
			Restricted: ws.IsRestricted(),
		})
		if err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("daemon: initialize sandbox settings manager for %q: %w", rootDir, err)
		}

		sessionStore, err := m.cfg.NewSessionStore(ctx, db)
		if err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("daemon: initialize session store for %q: %w", rootDir, err)
		}

		sessions := memdb.New(func(s *session.Session) string { return s.ID })
		bgCtx, bgCancel := context.WithCancel(context.Background())

		owner.db = db
		owner.sessionStore = sessionStore
		owner.sessions = sessions
		owner.bgCtx = bgCtx
		owner.bgCancel = bgCancel
		owner.perms = permMgr
		owner.sandboxCfg = sandboxMgr
		owner.reloadMu = reloadMu
		owner.sandboxFactory = m.tempScope.New
		owner.publisher = m.cfg.Publisher
		owner.logger = m.cfg.Logger
		owner.metrics = m.cfg.Metrics

		// The manager begins connecting in the background so opening a workspace is
		// never blocked by a slow or unreachable MCP server.
		mgr, err := mcp.New(mcp.Options{
			Definer:         ws,
			Syncer:          &multiWorkspaceSyncer{owner: owner},
			ReloadWorkspace: func(ctx context.Context) error { return owner.Reload(ctx) },
			Env:             ws.Env(),
			RenderOptions:   ws.RenderOptions(),
			AutoConnect:     !m.cfg.DisableMCPAutoConnect,
			// A server finishing its background connect makes new tools callable, while
			// open sessions hold a container built before that happened. Rebuilding them
			// here is what makes "the server is up" and "the agent can call it" the same
			// moment. The write lock mirrors what a workspace reload holds while
			// refreshing sessions, so a refresh never swaps a session's tooling out from
			// under a turn in flight.
			OnDiscover: func() {
				owner.reloadMu.Lock()
				defer owner.reloadMu.Unlock()
				owner.refreshSessions()
			},
		})
		if err != nil {
			bgCancel()
			_ = db.Close()

			return nil, fmt.Errorf("daemon: initialize MCP manager for %q: %w", rootDir, err)
		}
		owner.mcpManager = mgr
		owner.toolCaller = mcp.NewToolRuntime(mgr)
		ws.SetMCPService(mgr)
		justStartedMCP = true
	} else {
		sandboxMgr = owner.sandboxCfg.WithRestricted(ws.IsRestricted())
		if owner.mcpManager != nil {
			ws.SetMCPService(owner.mcpManager)
		}
	}

	rt := owner
	if owner.catalog.get() != nil {
		rt = &Workspace{
			catalog:          &catalogSlot{},
			dir:              cleanDir,
			ws:               ws,
			sessionOwner:     owner,
			reloadMu:         reloadMu,
			gw:               gwSlot,
			pool:             m.cfg.GatewayPool,
			metrics:          m.cfg.Metrics,
			perms:            permMgr,
			sandboxCfg:       sandboxMgr,
			publisher:        m.cfg.Publisher,
			logger:           m.cfg.Logger,
			db:               db,
			resolveWorkspace: m.Open,
		}
	} else {
		rt.dir = cleanDir
		rt.ws = ws
		rt.sessionOwner = owner
		rt.reloadMu = reloadMu
		rt.gw = gwSlot
		rt.pool = m.cfg.GatewayPool
		rt.metrics = m.cfg.Metrics
		rt.perms = permMgr
		rt.sandboxCfg = sandboxMgr
		rt.sessionStore = owner.sessionStore
		rt.sessions = owner.sessions
		rt.bgCtx = owner.bgCtx
		rt.bgCancel = owner.bgCancel
		rt.publisher = m.cfg.Publisher
		rt.logger = m.cfg.Logger
		rt.db = db
		rt.resolveWorkspace = m.Open
	}
	rt.catalog.set(catalog)
	owner.addSibling(rt)

	if !justStartedMCP && owner.mcpManager != nil {
		if err := owner.mcpManager.SyncTo(ws); err != nil {
			m.cfg.Logger.Warn("daemon: sync discovered MCP tools to sibling workspace",
				log.String("workspace", cleanDir),
				log.String("error", err.Error()),
			)
		}
	}
	root.owner = owner

	if justStartedMCP && owner.mcpManager != nil {
		owner.startIdleSweeper(m.cfg.IdleSessionTTL)
		owner.mcpManager.Sync(context.WithoutCancel(ctx))
	}

	leased = false

	return rt, nil
}

func buildGatewayConfig(ws *workspace.Workspace) gateway.Config {
	wsEnv := ws.Env()
	wsProviders := ws.Catalog().Providers()
	providers := make([]gateway.ProviderConfig, 0, len(wsProviders))

	seen := make(map[string]struct{}, len(wsProviders))
	for _, p := range wsProviders {
		if p == nil {
			continue
		}

		name := strings.TrimSpace(p.Metadata.Name)
		if name == "" {
			continue
		}

		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		providers = append(providers, toGatewayProvider(p))
	}

	return gateway.Config{
		Providers: providers,
		Env:       wsEnv,
	}
}

func toGatewayProvider(p *warp.ModelProvider) gateway.ProviderConfig {
	return gateway.ProviderConfig{
		Name:     p.Metadata.Name,
		Type:     p.Spec.Type,
		Endpoint: p.Spec.Endpoint,
		Auth:     GatewayAuth(p.Spec.Auth, p.GetDir()),
		Headers:  p.Spec.Headers,
		Config:   p.Spec.Config,
	}
}

func GatewayAuth(pa *warp.ProviderAuth, providerDir string) *providerauth.Config {
	if pa == nil {
		return nil
	}

	return &providerauth.Config{
		Type:     providerauth.Type(pa.Type),
		Header:   pa.Header,
		Token:    parseCredentialSource(pa.Token, providerDir),
		Username: strings.TrimSpace(pa.Username),
		Password: parseCredentialSource(pa.Password, providerDir),
	}
}

func parseCredentialSource(rawExpr, providerDir string) *providerauth.CredentialSource {
	expr, ok := warp.ParseExpression(strings.TrimSpace(rawExpr))
	if !ok {
		return nil
	}

	switch expr.Scheme {
	case "env":
		if envName := strings.TrimSpace(expr.Target); envName != "" {
			return &providerauth.CredentialSource{Env: envName}
		}
	case "file":
		if filePath := resolveCredentialFilePath(expr.Target, providerDir); filePath != "" {
			return &providerauth.CredentialSource{File: filePath}
		}
	}

	return nil
}

// resolveCredentialFilePath turns a manifest auth.file value into an absolute
// path: "~" expands to the home directory, and a relative path is resolved next
// to the directory the provider manifest lives in, so "file: ./token" reads the
// token shipped alongside that manifest.
func resolveCredentialFilePath(file, providerDir string) string {
	if strings.TrimSpace(file) == "" {
		return ""
	}

	return fsutils.ResolveConfigPath(file, providerDir)
}

func (w *Workspace) ListFiles(ctx context.Context, req api.ListFilesRequest) ([]api.WorkspaceFile, error) {
	var err error

	w.reloadMu.RLock()
	defer w.reloadMu.RUnlock()

	var idx *std.FileIndex
	var recentPaths []string
	var sessPerms permissions.SessionManager

	workDir := w.Dir()
	var checkWS workspace.View = w.Workspace()

	if strings.TrimSpace(req.SessionID) != "" {
		sess, err := w.getLiveSession(ctx, req.SessionID)
		if err != nil && !errors.Is(err, session.ErrSessionNotFound) {
			return nil, err
		}

		if err == nil {
			if sess.WorkDir == w.Dir() && sess.Workspace() == w.Workspace() {
				idx, err = w.getFileIndex(sess)
			} else {
				idx, err = sess.GetFileIndex()
			}

			if err != nil {
				return nil, err
			}
			recentPaths = sess.Journal.RecentPaths()

			sessPerms = sess.PermManager
			if sess.WorkDir != "" {
				workDir = sess.WorkDir
			}

			if sessWS := sess.Workspace(); sessWS != nil {
				checkWS = sessWS
			}
		}
	}

	if idx == nil {
		idx, err = w.getFileIndex(nil)
		if err != nil {
			return nil, err
		}
	}

	files, err := idx.Search(ctx, std.SearchOptions{
		Query:         req.Query,
		Limit:         req.Limit,
		RecentPaths:   recentPaths,
		IncludeHidden: req.IncludeHidden,
	})
	if err != nil {
		return nil, err
	}

	checker := permissions.NewFileAccessChecker(permissions.FileAccessConfig{
		WorkDir:   workDir,
		Workspace: checkWS,
		Manager:   w.perms,
		Session:   sessPerms,
	})
	for i := range files {
		files[i].Allowed = checker.Check(files[i].Path, files[i].Path, files[i].IsDir) == nil
	}

	return files, nil
}
