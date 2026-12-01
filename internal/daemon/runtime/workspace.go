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
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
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
	authObserver gateway.AuthObserver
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
	indexSbx         sandbox.Sandbox
	indexPolicy      sandbox.FilesystemPolicy
}

func (r *Workspace) Dir() string                       { return r.dir }
func (r *Workspace) Workspace() *workspace.Workspace   { return r.ws }
func (r *Workspace) Gateway() gateway.Gateway          { return r.gw.get() }
func (r *Workspace) Catalog() *models.Catalog          { return r.catalog.get() }
func (r *Workspace) Permissions() permissions.Manager  { return r.perms }
func (r *Workspace) SandboxConfig() sandboxcfg.Manager { return r.sandboxCfg }
func (r *Workspace) SessionRuntime() *Workspace        { return r.sessionOwner }

// MCPRuntime returns the MCP runtime connected to this workspace's root, or nil
// when the root declares no MCP servers. Sibling worktrees share the root's
// manager because agent tools are registered against the root's tool registry.
func (r *Workspace) MCPRuntime() workspace.MCPService {
	if root := r.RootWorkspace(); root != nil {
		return root.MCP()
	}

	return nil
}

// mcpCaller returns this workspace's MCP manager as the narrow contract a session's
// tool container needs to invoke MCP tools and read resources, or nil when no
// manager is attached.
func (r *Workspace) mcpCaller() tools.MCPCaller {
	if r == nil {
		return nil
	}

	owner := r.sessionOwner
	if owner == nil {
		owner = r
	}

	return owner.toolCaller
}

// RootWorkspace returns the workspace at the repository root. Requests that
// concern MCP servers resolve definitions and manifest paths there, since that is
// where the MCP manager registers the tools it discovers.
func (r *Workspace) RootWorkspace() *workspace.Workspace {
	if r == nil {
		return nil
	}

	owner := r.sessionOwner
	if owner == nil {
		owner = r
	}

	return owner.ws
}

func (r *Workspace) addSibling(rt *Workspace) {
	owner := r.sessionOwnerOrSelf()
	owner.siblingsMu.Lock()
	defer owner.siblingsMu.Unlock()

	if !slices.Contains(owner.siblings, rt) {
		owner.siblings = append(owner.siblings, rt)
	}
}

func (r *Workspace) snapshotSiblings() []*Workspace {
	owner := r.sessionOwnerOrSelf()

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

func (r *Workspace) Reload(ctx context.Context) error {
	return r.ApplyReload(ctx, func(reload func() error) error { return reload() })
}

func (r *Workspace) ApplyReload(ctx context.Context, edit func(reload func() error) error) error {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()

	return edit(func() error { return r.reloadLocked(ctx) })
}

func (r *Workspace) reloadLocked(ctx context.Context) error {
	owner := r.sessionOwnerOrSelf()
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

func (r *Workspace) prepareReload(ctx context.Context) (commit, release func(), err error) {
	next, publish, err := r.ws.PrepareReload(ctx)
	if err != nil {
		return nil, nil, err
	}

	gw, err := r.pool.Acquire(ctx, buildGatewayConfig(next, recorderOf(r.metrics), r.authObserver))
	if err != nil {
		return nil, nil, err
	}

	catalog, err := models.BuildContext(ctx, next.Catalog(), gw)
	if err != nil {
		r.releaseGateway(gw)
		return nil, nil, fmt.Errorf("daemon: build model catalog: %w", err)
	}
	var once sync.Once
	commit = func() {
		once.Do(func() {
			publish()
			r.releaseGateway(r.gw.set(gw))
			r.catalog.set(catalog)
			r.sandboxCfg.SetRestricted(next.IsRestricted())
			r.invalidateFileIndex()
		})
	}
	release = func() { once.Do(func() { r.releaseGateway(gw) }) }

	return commit, release, nil
}

// reloadMCP reconfigures the root workspace's MCP manager with the reloaded
// environment and render context, then reconciles connections with the manifests
// now on disk. Reloading replaces the tool registry, so the reconciliation also
// re-registers the tools of servers that stayed connected.
func (r *Workspace) reloadMCP(ctx context.Context, rootWorkspace *workspace.Workspace) {
	owner := r.sessionOwnerOrSelf()
	if owner.mcpManager == nil {
		return
	}
	owner.mcpManager.SetRuntimeContext(rootWorkspace.Env(), rootWorkspace.RenderOptions())
	owner.mcpManager.Sync(ctx)
}

func (r *Workspace) sweepIdle(cutoff time.Time) {
	owner := r.sessionOwnerOrSelf()
	var roots []*session.Session
	owner.createMu.Lock()
	for _, sess := range owner.sessions.Snapshot().All() {
		tree := sess.ClaimIdleTree(cutoff)
		if len(tree) == 0 {
			continue
		}

		for _, node := range tree {
			owner.sessions.Delete(node.ID)
			owner.metrics.Evict(node.ID)
		}
		roots = append(roots, sess)
	}
	owner.createMu.Unlock()

	for _, sess := range roots {
		_ = sess.Close()
	}
}

func (r *Workspace) startIdleSweeper(ttl time.Duration) {
	r.wg.Go(func() {
		ticker := time.NewTicker(max(ttl/2, time.Nanosecond))
		defer ticker.Stop()
		for {
			select {
			case <-r.bgCtx.Done():
				return
			case now := <-ticker.C:
				r.sweepIdle(now.Add(-ttl))
			}
		}
	})
}

func (r *Workspace) invalidateFileIndex() {
	r.fileIndexMu.Lock()
	if r.fileIndex != nil {
		_ = r.fileIndex.Close()
		r.fileIndex = nil
	}

	if r.indexSbx != nil {
		_ = r.indexSbx.Close()
		r.indexSbx = nil
	}
	r.fileIndexMu.Unlock()
}

func (r *Workspace) releaseGateway(gw gateway.Gateway) {
	if err := r.pool.Release(gw); err != nil {
		slog.Warn("daemon: release gateway", "workspace", r.dir, "error", err)
	}
}

func (r *Workspace) close() error {
	if r.sessionOwner != nil && r.sessionOwner != r {
		r.invalidateFileIndex()
		return r.sessionOwner.close()
	}

	if r.bgCancel != nil {
		r.bgCancel()
	}

	var closing sync.WaitGroup
	if r.mcpManager != nil {
		closing.Go(func() {
			if err := r.mcpManager.Close(); err != nil {
				slog.Warn("daemon: close MCP manager", "workspace", r.dir, "error", err)
			}
		})
	}

	if r.sessions != nil {
		r.reloadMu.Lock()
		r.createMu.Lock()
		sessions := r.sessions.Snapshot().All()
		r.sessions.Replace()
		r.createMu.Unlock()
		r.reloadMu.Unlock()

		for _, sess := range sessions {
			closing.Go(func() { _ = sess.Close() })
		}
	}

	closing.Wait()
	r.wg.Wait()

	for _, sib := range r.snapshotSiblings() {
		if sib.gw != nil {
			if gw := sib.gw.set(nil); gw != nil {
				sib.releaseGateway(gw)
			}
		}

		if sib.ws != nil {
			sib.ws.SetMCPService(nil)
		}

		sib.invalidateFileIndex()
	}

	var dbErr error
	if r.db != nil {
		dbErr = r.db.Close()
	}

	return dbErr
}

func (r *Workspace) getFileIndex(sess *session.Session) (*std.FileIndex, error) {
	r.fileIndexMu.Lock()
	defer r.fileIndexMu.Unlock()

	if r.fileIndex != nil {
		if sess != nil && !sess.HasIndexPolicy(r.indexPolicy) {
			return sess.GetFileIndex()
		}
		r.fileIndex.SetAllowExec(r.ws != nil && !r.ws.IsRestricted())

		return r.fileIndex, nil
	}

	// The indexer executes git/rg inside the repository, so it gets the same
	// kernel backend, credential masking, and protected-path rules as sessions,
	// plus the user's configured read posture so rg/git indexing never reads
	// what a session is forbidden to read. Write lists are skipped: the indexer
	// runs read-only.
	fsPolicy := sandbox.FilesystemPolicy{
		DeniedReadPaths:  guard.HostCredentialPaths(r.dir),
		DeniedWritePaths: guard.ProtectedWorkspaceWritePaths(r.dir),
	}

	eff, err := r.sandboxCfg.EffectiveFor(r.dir)
	if err != nil {
		return nil, fmt.Errorf("daemon: resolve filesystem policy for indexing: %w", err)
	}
	readPolicy := eff.Overlay(fsPolicy)
	fsPolicy.DeniedReadPaths = readPolicy.DeniedReadPaths

	fsPolicy.AllowReadPaths = readPolicy.AllowReadPaths
	if sess != nil && !sess.HasIndexPolicy(fsPolicy) {
		return sess.GetFileIndex()
	}

	sbx, err := sandbox.New(sandbox.Config{
		WorkDir:    r.dir,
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
		Logger:  r.logger,
	})
	if err != nil {
		_ = sbx.Close()
		return nil, fmt.Errorf("daemon: create workspace std for indexing: %w", err)
	}

	idx, err := std.NewFileIndex(std.FileIndexOptions{
		Std:       stdInst,
		AllowExec: r.ws != nil && !r.ws.IsRestricted(),
		Lifecycle: r.sessionOwnerOrSelf().bgCtx,
	})
	if err != nil {
		_ = sbx.Close()
		return nil, fmt.Errorf("daemon: create workspace file index: %w", err)
	}

	r.indexPolicy = fsPolicy
	r.indexSbx = sbx
	r.fileIndex = idx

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

	gwCfg := buildGatewayConfig(ws, recorderOf(m.cfg.Metrics), m.cfg.AuthObserver)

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
		owner.publisher = m.cfg.Publisher
		owner.logger = m.cfg.Logger
		owner.metrics = m.cfg.Metrics
		owner.authObserver = m.cfg.AuthObserver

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
			authObserver:     m.cfg.AuthObserver,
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
		rt.authObserver = m.cfg.AuthObserver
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

func buildGatewayConfig(
	ws *workspace.Workspace,
	rec metrics.Recorder,
	authObserver gateway.AuthObserver,
) gateway.Config {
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
		Providers:    providers,
		Env:          wsEnv,
		Metrics:      rec,
		AuthObserver: authObserver,
	}
}

func toGatewayProvider(p *warp.ModelProvider) gateway.ProviderConfig {
	var auth *providerauth.Config
	if p.Spec.Auth != nil {
		auth = GatewayAuth(p.Spec.Auth, p.GetDir())
	}

	return gateway.ProviderConfig{
		Name:     p.Metadata.Name,
		Type:     p.Spec.Type,
		Endpoint: p.Spec.Endpoint,
		Auth:     auth,
		Headers:  p.Spec.Headers,
		Config:   p.Spec.Config,
	}
}

func GatewayAuth(pa *warp.ProviderAuth, providerDir string) *providerauth.Config {
	auth := &providerauth.Config{
		Type:   providerauth.Type(pa.Type),
		Header: pa.Header,
		Token:  parseCredentialSource(pa.Token, providerDir),
	}
	if strings.EqualFold(strings.TrimSpace(pa.Type), warp.AuthTypeBasic) && pa.Token == "" {
		auth.Username = strings.TrimSpace(pa.Username)
		auth.Password = parseCredentialSource(pa.Password, providerDir)
	}

	return auth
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

func recorderOf(s metrics.Service) metrics.Recorder {
	if s == nil {
		return nil
	}

	return s
}

func (rt *Workspace) ListFiles(ctx context.Context, req api.ListFilesRequest) ([]api.WorkspaceFile, error) {
	var err error

	rt.reloadMu.RLock()
	defer rt.reloadMu.RUnlock()

	var idx *std.FileIndex
	var recentPaths []string
	var sessPerms permissions.SessionManager

	workDir := rt.Dir()
	var checkWS workspace.View = rt.Workspace()

	if strings.TrimSpace(req.SessionID) != "" {
		sess, err := rt.getLiveSession(ctx, req.SessionID)
		if err != nil && !errors.Is(err, session.ErrSessionNotFound) {
			return nil, err
		}

		if err == nil {
			if sess.WorkDir == rt.Dir() && sess.Workspace() == rt.Workspace() {
				idx, err = rt.getFileIndex(sess)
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
		idx, err = rt.getFileIndex(nil)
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
		Manager:   rt.perms,
		Session:   sessPerms,
	})
	for i := range files {
		files[i].Allowed = checker.Check(files[i].Path, files[i].Path, files[i].IsDir) == nil
	}

	return files, nil
}
