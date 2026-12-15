package runtime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
)

var (
	ErrEmptyWorkspace = errs.E(errs.Invalid, "daemon: workspace parameter is required")
	ErrClosed         = errs.E(errs.Internal, "daemon: server is closed")
)

type SessionMetrics interface {
	metrics.Service
	Evict(string)
}

type ManagerConfig struct {
	NewSessionStore       func(context.Context, *sql.DB) (session.Store, error)
	GatewayPool           gateway.Pool
	Publisher             session.Publisher
	Logger                log.Interface
	Metrics               SessionMetrics
	DisableMCPAutoConnect bool
	IdleSessionTTL        time.Duration
}

type Manager struct {
	tempScope  *sandbox.TempScope
	cfg        ManagerConfig
	mu         sync.Mutex
	workspaces map[string]*Workspace
	opening    map[string]*workspaceOpen
	roots      map[string]*workspaceRoot
	openCtx    context.Context
	openCancel context.CancelFunc
	stopped    atomic.Bool
	closed     atomic.Bool
	names      atomic.Pointer[[]string]
	stop       func() error
	cleanup    func() error
}

func NewManager(cfg ManagerConfig) *Manager {
	if cfg.NewSessionStore == nil {
		cfg.NewSessionStore = session.NewStore
	}

	if cfg.IdleSessionTTL <= 0 {
		cfg.IdleSessionTTL = 15 * time.Minute
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		cfg:        cfg,
		tempScope:  sandbox.NewTempScope(),
		openCtx:    ctx,
		openCancel: cancel,
		workspaces: make(map[string]*Workspace),
		opening:    make(map[string]*workspaceOpen),
		roots:      make(map[string]*workspaceRoot),
	}
	m.publishWorkspacesLocked()
	m.stop = sync.OnceValue(m.closeWorkspaces)
	m.cleanup = sync.OnceValue(m.tempScope.Cleanup)

	return m
}

func (m *Manager) StopOpening() {
	m.closed.Store(true)
	m.openCancel()
}

func (m *Manager) Stop() error {
	m.tempScope.DeferRemoval()
	m.StopOpening()

	return m.stop()
}

func (m *Manager) Close() error {
	if m.stopped.Load() {
		return m.cleanup()
	}

	return errors.Join(m.Stop(), m.cleanup())
}

func (m *Manager) all() []*Workspace {
	m.mu.Lock()
	defer m.mu.Unlock()

	return slices.Collect(maps.Values(m.workspaces))
}

type workspaceOpen struct {
	done chan struct{}
	rt   *Workspace
	err  error
}

type workspaceRoot struct {
	mu    sync.Mutex
	owner *Workspace
}

func (m *Manager) Open(ctx context.Context, dir string) (*Workspace, error) {
	cleanDir, err := fsutils.CleanPath(dir)
	if err != nil {
		if errors.Is(err, fsutils.ErrEmptyPath) {
			return nil, ErrEmptyWorkspace
		}

		return nil, fmt.Errorf("daemon: resolve workspace path %q: %w", dir, err)
	}

	m.mu.Lock()
	if m.closed.Load() {
		m.mu.Unlock()
		return nil, ErrClosed
	}

	if rt, ok := m.workspaces[cleanDir]; ok {
		m.mu.Unlock()
		return rt, nil
	}

	op := m.opening[cleanDir]
	if op == nil {
		op = &workspaceOpen{done: make(chan struct{})}

		m.opening[cleanDir] = op
		go func() {
			rt, openErr := m.openWorkspace(m.openCtx, cleanDir)
			m.mu.Lock()

			closed := m.closed.Load()
			if openErr == nil {
				m.workspaces[cleanDir] = rt
				if !closed {
					m.publishWorkspacesLocked()
				}
			}

			if closed {
				rt = nil
				openErr = ErrClosed
			}
			op.rt, op.err = rt, openErr
			delete(m.opening, cleanDir)
			close(op.done)
			m.mu.Unlock()
		}()
	}
	m.mu.Unlock()

	select {
	case <-op.done:
		return op.rt, op.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Names returns sorted canonical root directories of all open workspace runtimes.
func (m *Manager) Names() []string {
	return slices.Clone(*m.names.Load())
}

func (m *Manager) publishWorkspacesLocked() {
	seen := make(map[string]struct{})

	roots := make([]string, 0, len(m.workspaces))
	for _, rt := range m.workspaces {
		root := rt.ws.RootDir()
		if _, ok := seen[root]; !ok {
			seen[root] = struct{}{}
			roots = append(roots, root)
		}
	}
	sort.Strings(roots)
	m.names.Store(&roots)
}

func (m *Manager) ForRoot(dir string) []*Workspace {
	m.mu.Lock()
	seen := make(map[*Workspace]struct{}, len(m.workspaces))

	owners := make([]*Workspace, 0, len(m.workspaces))
	for _, rt := range m.workspaces {
		if dir != "" && !fsutils.IsInsideDir(rt.dir, dir) && !fsutils.IsInsideDir(rt.ws.RootDir(), dir) {
			continue
		}

		owner := rt.sessionOwnerOrSelf()
		if _, ok := seen[owner]; !ok {
			seen[owner] = struct{}{}
			owners = append(owners, owner)
		}
	}
	m.mu.Unlock()

	return owners
}

func (m *Manager) closeWorkspaces() error {
	m.mu.Lock()
	for len(m.opening) > 0 {
		ops := slices.Collect(maps.Values(m.opening))
		m.mu.Unlock()

		for _, op := range ops {
			<-op.done
		}
		m.mu.Lock()
	}

	runtimes := make([]*Workspace, 0, len(m.workspaces))
	for _, rt := range m.workspaces {
		runtimes = append(runtimes, rt)
	}
	clear(m.workspaces)
	clear(m.roots)
	m.publishWorkspacesLocked()
	m.mu.Unlock()

	owners := make(map[*Workspace]struct{})
	for _, rt := range runtimes {
		owners[rt.sessionOwnerOrSelf()] = struct{}{}
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error

	for owner := range owners {
		wg.Go(func() {
			if err := owner.close(); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		})
	}

	wg.Wait()
	m.stopped.Store(true)

	return errors.Join(errs...)
}

func (m *Manager) RefreshSandbox(rt *Workspace, scope api.PermissionScope) {
	// A global-scope edit changes ~/.config/tasksmith/sandbox.json, which is
	// the base posture of every workspace the daemon hosts, so every open
	// runtime must re-resolve its live sessions' policies — not just the
	// caller's.
	if scope == api.ScopeGlobal {
		for _, wsRT := range m.all() {
			wsRT.invalidateFileIndex()
			wsRT.refreshSessions()
		}
	} else {
		for _, sib := range rt.snapshotSiblings() {
			sib.invalidateFileIndex()
		}
		rt.refreshSessions()
	}
}

// RefreshSettings updates cached attribution and prompt settings on affected
// workspaces and refreshes live session harnesses so changes take effect on the
// next turn.
func (m *Manager) RefreshSettings(rt *Workspace, scope api.PermissionScope) {
	if scope == api.ScopeGlobal {
		for _, wsRT := range m.all() {
			if ws := wsRT.Workspace(); ws != nil {
				ws.RefreshSettings()
			}

			wsRT.refreshSessions()
		}

		return
	}

	for _, sib := range rt.snapshotSiblings() {
		if ws := sib.Workspace(); ws != nil {
			ws.RefreshSettings()
		}
	}

	rt.refreshSessions()
}
