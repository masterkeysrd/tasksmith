package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/loom/tool"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/ptr"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
	"github.com/masterkeysrd/tasksmith/internal/core/shellguard"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"

	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/journal"
	"github.com/masterkeysrd/tasksmith/internal/daemon/media"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permreview"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandboxcfg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tasks"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools/builtin"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

type WorkspaceView interface {
	Catalog() *workspace.Catalog
}

type Gateway interface {
	permreview.DecisionGateway
	LLM(ctx context.Context, model models.Model, cfg llm.ModelConfig) (*llm.Model, error)
	Quota(ctx context.Context, model models.Model) (*api.ModelQuota, error)
}

type ModelCatalog interface {
	permreview.DecisionCatalog
	Resolve(models.Role, ...string) (models.Model, bool)
	Get(models.ID) (models.Model, bool)
	List() []models.Model
}

type MediaStore interface {
	harness.AttachmentMedia
	harness.MediaReader
	LinkAllFrom(string) error
	Path(sha256 string) (string, bool)
	Lookup(sha256 string) (media.Entry, bool)
	List(media.ListOptions) (media.ListPage, error)
}

// Config holds runtime dependencies and parameters for initializing a [Session].
type Config struct {
	ID       string
	Title    string
	ParentID string
	WorkDir  string
	Root     string
	Parent   *Session
	// CommandDelegated marks a child session spawned for a user-invoked
	// delegated slash command rather than an autonomous invoke_agent subagent.
	CommandDelegated bool
	Session          api.SessionConfig
	// InitialPermissions optionally seeds a new session's session-scoped
	// permission grants. It is used when forking so the branch keeps the
	// approvals the source session already earned.
	InitialPermissions api.Permissions
	DB                 *sql.DB
	Timeline           timeline.Timeline
	Journal            journal.Journal
	Sandbox            sandbox.Sandbox
	SandboxFactory     func(sandbox.Config) (sandbox.Sandbox, error)
	Reviewer           permreview.Reviewer
	Tasks              tasks.Store
	Harness            harness.Harness
	MediaStore         MediaStore
	Workspace          workspace.View
	Gateway            func() Gateway
	Catalog            func() ModelCatalog
	Permissions        permissions.Manager
	// SandboxSettings optionally carries the workspace's sandbox.json manager
	// (nil keeps the built-in defaults: DefaultMode backend and the built-in
	// policy floor only). It supplies the effective default backend, the
	// failIfUnavailable lock, and user path overrides layered over the
	// built-in security floor.
	SandboxSettings sandboxcfg.Manager
	Publisher       Publisher
	Logger          log.Interface
	Metrics         metrics.Service
	ReloadLock      *sync.RWMutex
	Context         context.Context
	WaitGroup       *sync.WaitGroup
	OnDiscard       func(context.Context, string) error
	OnUpdate        func(ctx context.Context, s *Session) error
	// HydrateChild lazily opens and attaches a cold historical child session by
	// ID when an operation needs a live runtime (such as manage_agents send).
	HydrateChild func(ctx context.Context, id string) (*Session, error)
	// MCPCaller resolves the MCP runtime for this session's workspace, or nil when
	// no MCP manager is attached. It is a function rather than a value because a
	// workspace reload replaces the runtime's context while sessions stay alive, so
	// each rebuild of the session's tool container must resolve the current one.
	MCPCaller func() tools.MCPCaller
}

// Validate checks that all required configuration dependencies are non-nil.
func (c Config) Validate() error {
	needsDatabase := c.Timeline == nil ||
		c.Journal == nil ||
		c.Harness == nil
	if c.DB == nil && needsDatabase {
		return fmt.Errorf("%w: database is required", ErrInvalidConfig)
	}

	if c.DB == nil && c.OnUpdate != nil && c.OnDiscard == nil {
		return fmt.Errorf("%w: metadata updates without a database require a discard callback", ErrInvalidConfig)
	}

	if c.Workspace == nil {
		return fmt.Errorf("%w: workspace is required", ErrInvalidConfig)
	}

	if c.Gateway == nil {
		return fmt.Errorf("%w: gateway is required", ErrInvalidConfig)
	}

	if c.Publisher == nil {
		return fmt.Errorf("%w: publisher is required", ErrInvalidConfig)
	}

	if c.Logger == nil {
		return fmt.Errorf("%w: logger is required", ErrInvalidConfig)
	}

	if c.Permissions == nil {
		return fmt.Errorf("%w: permissions is required", ErrInvalidConfig)
	}

	return nil
}

func (c *Config) applyDefaults() error {
	if c.ReloadLock == nil {
		c.ReloadLock = &sync.RWMutex{}
	}

	if c.Catalog == nil {
		profiles, _ := c.Gateway().(profile.Provider)

		catalog, err := models.Build(c.Workspace.Catalog(), profiles)
		if err != nil {
			return fmt.Errorf("session: build model catalog: %w", err)
		}

		c.Catalog = func() ModelCatalog { return catalog }
	} else if c.Catalog() == nil {
		return fmt.Errorf("%w: catalog getter returned nil", ErrInvalidConfig)
	}

	if c.Context == nil {
		c.Context = context.Background()
	}

	if c.OnDiscard == nil && c.DB != nil {
		c.OnDiscard = (&sqliteStore{db: c.DB}).Delete
	}

	if c.WaitGroup == nil {
		c.WaitGroup = &sync.WaitGroup{}
	}

	return nil
}

func initSession(ctx context.Context, sess *Session, cfg Config) error {
	if cfg.Root == "" {
		dir, err := SessionDir(cfg.Workspace.RootDir(), sess.ID)
		if err != nil {
			return err
		}
		cfg.Root = dir
	}
	sess.State = NewState()
	sess.lastAccess = time.Now()
	sess.permRoot = cfg.Permissions
	sess.sandboxCfg = cfg.SandboxSettings
	sess.Root = cfg.Root
	sess.workspace = cfg.Workspace
	sess.gateway = cfg.Gateway
	sess.catalog = cfg.Catalog
	sess.metrics = cfg.Metrics
	sess.reloadLock = cfg.ReloadLock
	sess.sandboxFactory = cfg.SandboxFactory
	sess.publisher = cfg.Publisher
	sess.logger = cfg.Logger
	sess.bgCtx = cfg.Context
	sess.lifeCtx, sess.lifeCancel = context.WithCancel(cfg.Context)
	sess.wg = cfg.WaitGroup
	sess.onDiscard = cfg.OnDiscard
	sess.onUpdate = cfg.OnUpdate
	sess.hydrateChild = cfg.HydrateChild
	sess.mcpCaller = cfg.MCPCaller
	sess.db = cfg.DB

	sess.parent = cfg.Parent
	if sess.parent != nil {
		sess.ParentID = sess.parent.ID
	}

	sess.commandDelegated = cfg.CommandDelegated ||
		(sess.ParentID != "" && strings.HasPrefix(strings.TrimSpace(sess.Title), "/"))
	if strings.TrimSpace(sess.WorkDir) == "" {
		sess.WorkDir = cmp.Or(cfg.Workspace.CWD(), cfg.Workspace.RootDir())
	}

	sess.Diagnostics = sess.modelDiagnostics(sess.Config)
	if err := sess.initSubsystems(ctx, cfg); err != nil {
		return errors.Join(err, sess.Close())
	}

	return nil
}

// New constructs and initializes a new [Session].
func New(ctx context.Context, cfg Config) (*Session, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	id := strings.TrimSpace(cfg.ID)
	if id != "" {
		if !uuid.Validate(id) {
			return nil, fmt.Errorf("%w: invalid session id %q", ErrInvalidSessionID, id)
		}
	} else {
		id = uuid.NewString()
	}

	if err := cfg.applyDefaults(); err != nil {
		return nil, err
	}

	if cfg.Session.Mode == "" {
		if eff, err := cfg.Permissions.Effective(); err == nil && eff.DefaultMode != "" {
			cfg.Session.Mode = eff.DefaultMode
		}
	}

	if cfg.Session.Sandbox == "" && cfg.SandboxSettings != nil {
		// A session that does not request a backend inherits the workspace's
		// configured default from sandbox.json (global then project scope).
		if eff, err := cfg.SandboxSettings.Effective(); err == nil && eff.Mode != "" {
			cfg.Session.Sandbox = eff.Mode
		}
	}

	resolvedConfig, err := resolveConfig(cfg.Workspace, cfg.Catalog(), cfg.Session)
	if err != nil {
		return nil, err
	}

	// A top-level human session (no parent) may only select agents that allow the
	// "human" trigger. Subagent sessions inherit the caller's context and are
	// exempt from this restriction.
	if cfg.Parent == nil && strings.TrimSpace(cfg.ParentID) == "" {
		if err := validateHumanAgentTrigger(cfg.Workspace, resolvedConfig.Agent); err != nil {
			return nil, err
		}
	}

	now := time.Now().UTC()
	sess := &Session{
		ID:          id,
		Title:       strings.TrimSpace(cfg.Title),
		Config:      resolvedConfig,
		ParentID:    cfg.ParentID,
		WorkDir:     cfg.WorkDir,
		Permissions: cfg.InitialPermissions.Clone(),
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	if err := initSession(ctx, sess, cfg); err != nil {
		return nil, err
	}

	return sess.finishOpen(ctx)
}

// Open restores and initializes an existing [Session] from persisted state.
func Open(ctx context.Context, dbSess *Session, cfg Config) (*Session, error) {
	if dbSess == nil {
		return nil, fmt.Errorf("%w: session is nil", ErrInvalidConfig)
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	if err := cfg.applyDefaults(); err != nil {
		return nil, err
	}

	if !models.ID(dbSess.Config.Model).Valid() {
		if model, ok := cfg.Catalog().Resolve(models.RoleCompletion, dbSess.Config.Model); ok {
			dbSess.Config.Model = string(model.ID)
			if cfg.OnUpdate != nil {
				if err := cfg.OnUpdate(ctx, dbSess); err != nil {
					return nil, err
				}
			}
		}
	}

	sess := &Session{
		ID:          dbSess.ID,
		Title:       dbSess.Title,
		Config:      dbSess.Config,
		ParentID:    dbSess.ParentID,
		ForkedFrom:  dbSess.ForkedFrom,
		WorkDir:     dbSess.WorkDir,
		CreatedAt:   dbSess.CreatedAt,
		UpdatedAt:   dbSess.UpdatedAt,
		Permissions: dbSess.Permissions.Clone(),
	}

	if err := initSession(ctx, sess, cfg); err != nil {
		return nil, err
	}

	if st, err := sess.Harness.LoadState(ctx); err == nil {
		sess.Lock()

		sess.Context = st.Context
		if len(st.Todos) > 0 {
			sess.Todos = slices.Clone(st.Todos)
		}

		if len(st.PendingPermissions) > 0 && sess.Status == api.StatusIdle {
			sess.Status = api.StatusWaitingPermission

			perms := make([]api.PermissionRequest, len(st.PendingPermissions))
			for i, p := range st.PendingPermissions {
				perms[i] = p.Clone()
			}
			sess.PendingPermissions = perms
		}

		if len(st.PendingQuestions) > 0 && sess.Status != api.StatusThinking {
			sess.PendingQuestions = make([]api.QuestionRequest, len(st.PendingQuestions))
			for i := range st.PendingQuestions {
				sess.PendingQuestions[i] = *st.PendingQuestions[i].Clone()
			}

			if len(st.PendingPermissions) == 0 {
				sess.Status = api.StatusWaitingQuestion
			}
		}

		if len(st.PendingPlanReviews) > 0 && sess.Status != api.StatusThinking {
			sess.PendingPlanReviews = make([]api.PlanReviewRequest, len(st.PendingPlanReviews))
			for i := range st.PendingPlanReviews {
				sess.PendingPlanReviews[i] = *st.PendingPlanReviews[i].Clone()
			}

			if len(st.PendingPermissions) == 0 && len(st.PendingQuestions) == 0 {
				sess.Status = api.StatusWaitingPlanReview
			}
		}
		sess.Unlock()
	}

	return sess.finishOpen(ctx)
}

func (s *Session) finishOpen(ctx context.Context) (*Session, error) {
	if s.externallyManagedHarness {
		return s, nil
	}

	if err := s.configureHarness(ctx); err != nil && s.Tools == nil {
		return nil, errors.Join(err, s.Close())
	}

	return s, nil
}

// Session represents a persistent user-facing chat thread and its runtime state.
type Session struct {
	// We embed [State] here so that Session supports state fields and locking
	// directly, but marshal it as a struct in JSON.
	//
	// State also provides a [sync.Mutex] which is used as lock for both
	// the Session and State.
	*State `json:"state"`

	ID          string                  `json:"id"`
	Title       string                  `json:"title"`
	Config      api.SessionConfig       `json:"config"`
	Diagnostics []api.SessionDiagnostic `json:"diagnostics,omitempty"`
	ParentID    string                  `json:"parent_id,omitempty"`
	// ForkedFrom records the session ID this thread was forked from. It is
	// provenance only: unlike ParentID it does not attach the fork to the
	// parent/child delegation tree, so forks stay top-level human threads.
	ForkedFrom string    `json:"forked_from,omitempty"`
	WorkDir    string    `json:"work_dir,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`

	parent           *Session   `json:"-"`
	children         []*Session `json:"-"`
	commandDelegated bool
	db               *sql.DB `json:"-"`

	Permissions api.Permissions            `json:"-"`
	PermManager permissions.SessionManager `json:"-"`
	permRoot    permissions.Manager        `json:"-"`

	lastAccess    time.Time
	forkMu        sync.RWMutex
	localWG       sync.WaitGroup
	turnOverride  string
	reconfigureMu sync.Mutex
	sandboxCfg    sandboxcfg.Manager `json:"-"`

	// sandboxNative records whether the active backend enforces the kernel
	// sandbox; allowUnsandboxed, autoAllowBash, and excludedCommands snapshot
	// the live sandbox posture for the permission engine and direct `!`
	// commands. Guarded by the session lock.
	sandboxDiagnostics []api.SessionDiagnostic
	sandboxNative      bool
	allowUnsandboxed   bool
	autoAllowBash      bool
	excludedCommands   []string

	Root                     string          `json:"-"` // Path to <WorkspaceDir>/sessions/<id>
	Sandbox                  sandbox.Sandbox `json:"-"`
	sandboxFloor             func() sandbox.FilesystemPolicy
	sbxPolicy                sandbox.FilesystemPolicy
	sbxNetwork               sandbox.NetworkPolicy
	Timeline                 timeline.Timeline `json:"-"`
	Journal                  journal.Journal   `json:"-"`
	Tools                    tools.Container   `json:"-"`
	Tasks                    tasks.Store       `json:"-"`
	Harness                  harness.Harness   `json:"-"`
	Std                      *std.Std          `json:"-"`
	FileIndex                *std.FileIndex    `json:"-"`
	mediaStore               MediaStore
	attachments              *harness.AttachmentResolver
	spiller                  tools.Spiller `json:"-"`
	externallyManagedHarness bool
	harnessErr               error

	// turnIDs and turnStart track the turn in progress: the user messages that
	// started it and when the first of them was recorded. Guarded by the
	// session lock.
	turnIDs   []string
	turnStart time.Time

	// subagentRunStart tracks when a child subagent's current turn cycle began
	// (surviving permission pauses and background waits) so parent completion
	// timeline entries report the full elapsed duration. Guarded by the session lock.
	subagentRunStart time.Time

	// quotaInFlight keeps at most one quota read running so the post-turn
	// refresh and the rate-limit refresh cannot publish duplicate events.
	quotaInFlight atomic.Bool

	workspace workspace.View      `json:"-"`
	gateway   func() Gateway      `json:"-"`
	catalog   func() ModelCatalog `json:"-"`
	metrics   metrics.Service     `json:"-"`
	// permReviewer evaluates risky auto-mode permission cards once before
	// interrupting the human (harness tool calls and sandbox net approvals).
	permReviewer   permreview.Reviewer    `json:"-"`
	mcpCaller      func() tools.MCPCaller `json:"-"`
	reloadLock     *sync.RWMutex          `json:"-"`
	sandboxFactory func(sandbox.Config) (sandbox.Sandbox, error)
	publisher      Publisher          `json:"-"`
	logger         log.Interface      `json:"-"`
	bgCtx          context.Context    `json:"-"`
	lifeCtx        context.Context    `json:"-"`
	lifeCancel     context.CancelFunc `json:"-"`
	wg             *sync.WaitGroup    `json:"-"`

	interactionMu sync.Mutex
	modeUpdateMu  sync.Mutex
	onDiscard     func(context.Context, string) error
	metadataStore Store
	onUpdate      func(ctx context.Context, s *Session) error
	hydrateChild  func(ctx context.Context, id string) (*Session, error)
}

// IsHydrated reports whether this session has an initialized live runtime
// (workspace, sandbox, harness) rather than being a cold SQLite metadata
// snapshot attached for listing.
func (s *Session) IsHydrated() bool {
	return s != nil && s.workspace != nil
}

// Clone returns a deep copy of the session and its exported execution state,
// synchronizing on the session's embedded mutex.
func (s *Session) Clone() *Session {
	if s == nil {
		return nil
	}

	if s.State != nil {
		s.Lock()
		defer s.Unlock()
	}
	cpConfig := s.Config
	cpConfig.Thinking = ptr.Clone(s.Config.Thinking)

	cp := &Session{
		ID:                       s.ID,
		Title:                    s.Title,
		Config:                   cpConfig,
		ParentID:                 s.ParentID,
		ForkedFrom:               s.ForkedFrom,
		WorkDir:                  s.WorkDir,
		parent:                   s.parent,
		children:                 slices.Clone(s.children),
		commandDelegated:         s.commandDelegated,
		db:                       s.db,
		Diagnostics:              slices.Clone(s.Diagnostics),
		sandboxDiagnostics:       slices.Clone(s.sandboxDiagnostics),
		CreatedAt:                s.CreatedAt,
		UpdatedAt:                s.UpdatedAt,
		Permissions:              s.Permissions.Clone(),
		PermManager:              s.PermManager,
		permRoot:                 s.permRoot,
		sandboxCfg:               s.sandboxCfg,
		Root:                     s.Root,
		Sandbox:                  s.Sandbox,
		sandboxFloor:             s.sandboxFloor,
		externallyManagedHarness: s.externallyManagedHarness,
		sbxPolicy:                s.sbxPolicy,
		sbxNetwork:               s.sbxNetwork,
		Timeline:                 s.Timeline,
		Journal:                  s.Journal,
		Tools:                    s.Tools,
		Tasks:                    s.Tasks,
		Harness:                  s.Harness,
		Std:                      s.Std,
		mediaStore:               s.mediaStore,
		spiller:                  s.spiller,
		workspace:                s.workspace,
		gateway:                  s.gateway,
		catalog:                  s.catalog,
		metrics:                  s.metrics,
		reloadLock:               s.reloadLock,
		publisher:                s.publisher,
		sandboxFactory:           s.sandboxFactory,
		logger:                   s.logger,
		bgCtx:                    s.bgCtx,
		wg:                       s.wg,
		onUpdate:                 s.onUpdate,
	}
	if s.State != nil {
		cp.State = s.State.Clone()
	} else {
		cp.State = NewState()
	}

	return cp
}

func (s *Session) GetTitle() string {
	s.Lock()
	defer s.Unlock()

	return s.Title
}

// IsClosing reports whether Close has been called on the session.
func (s *Session) IsClosing() bool {
	s.Lock()
	defer s.Unlock()

	return s.closing
}

// CheckpointTo persists a snapshot of the session to store.
func (s *Session) CheckpointTo(ctx context.Context, store Store) error {
	if s.IsClosing() {
		return nil
	}

	if err := store.Save(ctx, s); err != nil {
		return err
	}
	s.Lock()
	s.metadataStore = store
	s.Unlock()

	return nil
}

func (s *Session) checkpoint(ctx context.Context) error {
	if s.IsClosing() || s.onUpdate == nil {
		return nil
	}

	return s.onUpdate(ctx, s)
}

func (s *Session) setStatus(next api.SessionStatus) {
	s.Lock()
	if s.Status == next {
		s.Unlock()
		return
	}
	s.lastAccess = time.Now()
	s.Status = next

	s.Running = (next == api.StatusThinking ||
		next == api.StatusGenerating ||
		next == api.StatusExecuting ||
		next == api.StatusCompacting)
	switch next {
	case api.StatusIdle:
		s.Activity = ""
	case api.StatusGenerating:
		s.Activity = "Generating"
	case api.StatusWaitingPermission:
		s.Activity = "Waiting for permission"
	case api.StatusWaitingQuestion:
		s.Activity = "Waiting for answer"
	case api.StatusWaitingPlanReview:
		s.Activity = "Waiting for plan review"
	case api.StatusThinking:
		if s.Activity == "" {
			s.Activity = "Thinking..."
		}
	}
	s.publisher.Publish(api.SessionStreamTopic(s.ID), api.StatusChangedEvent{
		SessionID: s.ID,
		Status:    next,
	})
	s.Unlock()
	s.notifyParentUpdate()
}

func (s *Session) ResolvedModel() (models.Model, *api.ThinkingSetting, bool) {
	if s.catalog == nil {
		return models.Model{}, nil, false
	}
	config := s.effectiveConfig()

	modelID := models.ID(config.Model)
	if !modelID.Valid() {
		return models.Model{}, nil, false
	}

	m, ok := s.catalog().Get(modelID)
	if !ok {
		return models.Model{}, nil, false
	}

	var agentThinking *api.ThinkingSetting
	if agent, found := s.workspace.Catalog().GetAgent(config.Agent); found {
		agentThinking = agent.Thinking
	}

	return m, m.EffectiveThinking(config.Thinking, agentThinking), true
}

func isReadOnlyPolicy(p *warp.Policies) bool {
	return p != nil && p.Tools != nil && p.Tools.ReadOnly
}

func (s *Session) sandboxSnapshot() sandbox.Sandbox {
	s.Lock()
	defer s.Unlock()

	return s.Sandbox
}

// effectiveReadOnlyPolicy reports whether the workspace, the session's
// effective agent policies, or the parent session demand a read-only tool
// sandbox (policies.tools.readOnly). It is deliberately decoupled from the
// session's permission mode: an untrusted (restricted) workspace or a
// readOnly policy blocks all side effects while the session still runs in
// `default` mode.
func (s *Session) effectiveReadOnlyPolicy(parentReadOnly bool) bool {
	if s.workspace.IsRestricted() {
		return true
	}
	// A subagent inherits its parent's kernel read-only ceiling: a child
	// spawned under a readOnly agent must not regain write access just
	// because its own manifest omits the policy.
	if parentReadOnly {
		return true
	}

	cat := s.workspace.Catalog()
	if cat == nil {
		return false
	}

	if isReadOnlyPolicy(cat.Policies()) {
		return true
	}

	if agentName := strings.TrimSpace(s.Config.Agent); agentName != "" {
		// Evaluate the *resolved* agent so policies inherited through skills
		// and agent resolution (the same view the permission ceiling uses)
		// also gate the kernel sandbox.
		if resolved, err := cat.ResolveAgent(agentName); err == nil && resolved != nil {
			if resolved.WorkspacePolicy != nil && resolved.WorkspacePolicy.ReadOnly {
				return true
			}

			if resolved.Agent != nil && isReadOnlyPolicy(resolved.Agent.Spec.Policies) {
				return true
			}
		}
	}

	return false
}

// applyReadOnlyPolicy syncs the sandbox's read-only enforcement with the
// effective workspace/agent policy. Callers must not hold the session lock.
func (s *Session) applyReadOnlyPolicy() {
	var parentReadOnly bool

	if parent := s.Parent(); parent != nil {
		if ps := parent.sandboxSnapshot(); ps != nil && ps.ReadOnly() {
			parentReadOnly = true
		}
	}
	s.Lock()
	defer s.Unlock()

	sbx := s.Sandbox
	if s.closing || sbx == nil {
		return
	}
	sbx.SetReadOnly(s.effectiveReadOnlyPolicy(parentReadOnly))

	s.sandboxDiagnostics = nil
	for _, rule := range sbx.UnenforceablePaths() {
		s.sandboxDiagnostics = append(s.sandboxDiagnostics, api.SessionDiagnostic{
			Code:    "sandbox_unenforceable_path",
			Setting: "sandbox",
			Message: fmt.Sprintf("Bubblewrap cannot enforce %s for %q: %s", rule.Kind, rule.Path, rule.Reason),
		})
	}
}

// publishSandboxPosture snapshots the resolved isolation backend and the
// effective sandbox.json posture (unsandboxed execution, auto-allow, and
// command exclusions) on the session so the permission engine and direct `!`
// commands can consult it without re-reading sandbox.json. Callers must not
// hold the session lock.
func (s *Session) publishSandboxPosture(mode sandbox.Mode, eff *sandboxcfg.Effective) {
	s.Lock()
	defer s.Unlock()

	s.sandboxNative = mode == sandbox.ModeNative
	if eff != nil {
		s.allowUnsandboxed = eff.AllowUnsandboxed
		s.autoAllowBash = eff.AutoAllowBash
		s.excludedCommands = eff.ExcludedCommands
	} else {
		s.allowUnsandboxed = false
		s.autoAllowBash = false
		s.excludedCommands = nil
	}
}

// pushRuntimePolicy forwards the live sandbox posture snapshot to the
// permission engine so mode-based decisions (autoAllowBash) reflect the
// current sandbox.json settings and enforced backend.
func (s *Session) pushRuntimePolicy() {
	if s.PermManager == nil {
		return
	}
	s.Lock()
	policy := &permissions.RuntimePolicy{
		AutoAllowBash: s.autoAllowBash,
		SandboxNative: s.sandboxNative,
	}
	s.Unlock()
	s.PermManager.SetRuntimePolicy(policy)
}

// allowUnsandboxedCommands reports whether commands may currently bypass the
// kernel sandbox: the workspace settings must explicitly permit it, the
// session must not be in read-only posture, and the backend must be native
// (where bypass is a meaningful distinction).
func (s *Session) allowUnsandboxedCommands() bool {
	s.Lock()
	defer s.Unlock()

	if !s.allowUnsandboxed || !s.sandboxNative {
		return false
	}

	if s.Sandbox == nil || s.Sandbox.ReadOnly() {
		return false
	}

	return true
}

// commandBashRunner adapts the session's std tools for the harness command
// node, stamping direct `!` commands as unsandboxed when the live sandbox
// posture allows it (sandbox.md §2.5).
type commandBashRunner struct {
	session *Session
}

func (r commandBashRunner) Bash(ctx context.Context, req std.BashRequest) (*std.BashResult, error) {
	req.Unsandboxed = r.session.allowUnsandboxedCommands()
	return r.session.Std.Bash(ctx, req)
}

func (s *Session) initSubsystems(ctx context.Context, cfg Config) error {
	s.Timeline = cfg.Timeline
	if s.Timeline == nil {
		tl, err := timeline.New(ctx, cfg.DB, s.ID)
		if err != nil {
			return fmt.Errorf("session: initialize timeline: %w", err)
		}
		s.Timeline = tl
	}

	s.Journal = cfg.Journal
	if s.Journal == nil {
		blobsDir := filepath.Join(s.Root, "blobs")

		jr, err := journal.New(ctx, cfg.DB, s.ID, blobsDir, journal.WithMetrics(s.metrics))
		if err != nil {
			return fmt.Errorf("session: initialize journal: %w", err)
		}
		s.Journal = jr
	}

	s.mediaStore = cfg.MediaStore
	if s.mediaStore == nil {
		ms, err := media.NewStore(s.mediaDir())
		if err != nil {
			return fmt.Errorf("session: initialize media store: %w", err)
		}
		s.mediaStore = ms
	}

	// The effective posture resolves project-relative rules and the built-in
	// floor against this session's own work directory (a subagent's worktree
	// root, not just the main checkout), and is computed once for both the
	// backend resolution and the path overlay.
	var sandboxEff *sandboxcfg.Effective

	if s.sandboxCfg != nil {
		eff, err := s.sandboxCfg.EffectiveFor(s.WorkDir)
		if err != nil {
			return fmt.Errorf("session: resolve effective sandbox settings: %w", err)
		}
		sandboxEff = &eff
	}

	s.sandboxFloor = func() sandbox.FilesystemPolicy { return sandboxFilesystemPolicy(s.WorkDir) }

	if cfg.Sandbox != nil && cfg.Harness != nil {
		floor := cfg.Sandbox.Filesystem()
		s.sandboxFloor = floor.Clone
	}
	sbPolicy := s.sandboxFloor()

	if sandboxEff != nil {
		sbPolicy = sandboxEff.Overlay(sbPolicy)
	}

	s.Sandbox = cfg.Sandbox
	if s.Sandbox == nil {
		mode := sandbox.ResolveMode(s.Config.Sandbox)

		var parentSandbox sandbox.Sandbox
		if s.parent != nil {
			parentSandbox = s.parent.sandboxSnapshot()
		}

		if parentSandbox != nil {
			// A subagent inherits its parent's enforced isolation backend.
			mode = parentSandbox.Mode()
		} else if sandboxEff != nil {
			// A top-level session resolves its backend through the workspace's
			// sandbox.json settings: the request still wins, then the configured
			// default, and failIfUnavailable turns native-unavailable into a hard
			// session-creation error instead of a silent local fallback.
			resolved, err := sandboxEff.ResolveMode(s.Config.Sandbox)
			if err != nil {
				return err
			}
			mode = resolved
		}

		factory := cfg.SandboxFactory
		if factory == nil {
			factory = sandbox.New
		}

		// Session-private directories. The top-level session treats its plans and
		// scratchpad as writable; a subagent only writes its own scratchpad and
		// reads the parent's plans and scratchpad read-only.
		var sessionWriteDirs, sessionReadDirs []string

		if s.parent != nil {
			sessionWriteDirs = []string{s.scratchpadDir()}
			sessionReadDirs = []string{s.parent.scratchpadDir(), s.parent.plansDir()}
		} else {
			sessionWriteDirs = []string{s.plansDir(), s.scratchpadDir()}
		}

		sandboxEnv := s.sandboxEnv()

		sb, err := factory(sandbox.Config{
			ID:               s.ID,
			WorkDir:          s.WorkDir,
			Mode:             mode,
			Env:              sandboxEnv,
			Filesystem:       sbPolicy,
			SessionWriteDirs: sessionWriteDirs,
			SessionReadDirs:  sessionReadDirs,
			Network:          sandboxNetworkPolicy(sandboxEff),
			OnUnlistedHost: func(ctx context.Context, host string, port int) (bool, error) {
				return s.requestHostApproval(ctx, host, port)
			},
		})
		if err != nil {
			return fmt.Errorf("session: initialize sandbox: %w", err)
		}
		s.Sandbox = sb
	}
	s.sbxPolicy = sbPolicy
	s.sbxNetwork = sandboxNetworkPolicy(sandboxEff)
	s.publishSandboxPosture(s.Sandbox.Mode(), sandboxEff)
	s.applyReadOnlyPolicy()

	s.Tasks = cfg.Tasks
	if s.Tasks == nil {
		s.Tasks = tasks.New(tasks.Config{
			Context:    s.bgCtx,
			OutputsDir: s.outputsDir(),
			OnUpdate:   s.onTaskUpdate,
		})
	}

	// Safe session directories are per-session, not shared through the
	// subagent permission view: a child registers only its own scratchpad as
	// writable and the parent's plans and scratchpad as read-only.
	if s.parent != nil {
		s.PermManager = s.parent.PermManager.ForSubagent()
		s.PermManager.SetSafeWriteDirs(s.scratchpadDir())
		s.PermManager.SetSafeReadDirs(s.parent.scratchpadDir(), s.parent.plansDir())
	} else {
		s.PermManager = s.permRoot.Attach(s.Config.Mode, s.Permissions, func(p api.Permissions) error {
			s.Lock()
			s.Permissions = p.Clone()
			s.Unlock()

			return s.checkpoint(s.bgCtx)
		})
		s.PermManager.SetWorkspace(s.workspace)
		s.PermManager.SetSafeWriteDirs(s.plansDir(), s.scratchpadDir())
	}
	s.pushRuntimePolicy()

	s.permReviewer = cfg.Reviewer
	if s.permReviewer == nil {
		s.permReviewer = permreview.New(permreview.Deps{
			Permissions: s.PermManager,
			Workspace:   s.workspace,
			Sandbox:     s.Sandbox,
			Catalog:     func() permreview.DecisionCatalog { return s.catalog() },
			Gateway:     func() permreview.DecisionGateway { return s.gateway() },
			Metrics:     s.metrics,
			Logger:      s.logger,
		})
	}

	if cfg.Harness != nil {
		s.externallyManagedHarness = true
		s.Harness = cfg.Harness

		return nil
	}

	stdInst, err := std.New(std.Config{
		Sandbox: s.Sandbox,
		Tracker: s.Journal,
		Logger:  s.logger,
		Shell:   s.workspace.ResolveShell,
	})
	if err != nil {
		return fmt.Errorf("session: initialize std tools: %w", err)
	}
	s.Std = stdInst

	sp, err := tools.NewSpiller(tools.SpillerConfig{Workspace: s.workspace})
	if err != nil {
		return fmt.Errorf("session: initialize spiller: %w", err)
	}
	s.spiller = sp

	h, err := harness.New(harness.Config{
		ID:          s.ID,
		DB:          cfg.DB,
		Bash:        commandBashRunner{session: s},
		Spiller:     s.spiller,
		Permissions: s.PermManager,
		Queue:       s,
		Logger:      s.logger,
		Metrics:     s.metrics,
		Reviewer:    s.permReviewer,
	})
	if err != nil {
		return fmt.Errorf("session: initialize harness: %w", err)
	}
	s.Harness = h

	return nil
}

// Matches returns nil if the session matches the parameters of req,
// or ErrSessionConflict if any parameter conflicts.
func (s *Session) Matches(req api.CreateSessionRequest) error {
	s.Lock()
	defer s.Unlock()

	wantTitle := strings.TrimSpace(req.Title)
	if wantTitle != "" && s.Title != wantTitle {
		return ErrSessionConflict
	}

	wantAgent, wantModel := resolveAgentModel(s.workspace, s.catalog(), req.Config.Agent, models.ID(req.Config.Model))
	if wantAgent != "" && s.Config.Agent != wantAgent {
		return ErrSessionConflict
	}

	if wantModel != "" && s.Config.Model != string(wantModel) {
		return ErrSessionConflict
	}

	if req.Config.Thinking != nil && !reflect.DeepEqual(s.Config.Thinking, req.Config.Thinking) {
		return ErrSessionConflict
	}

	wantMode := req.Config.Mode
	if wantMode != "" && s.Config.Mode != wantMode {
		return ErrSessionConflict
	}

	if wantSandbox := api.SandboxMode(
		strings.ToLower(strings.TrimSpace(string(req.Config.Sandbox))),
	); wantSandbox != "" &&
		s.Config.Sandbox != wantSandbox {
		return ErrSessionConflict
	}

	return nil
}

// Refresh recalculates session diagnostics and reconfigures the harness
// (e.g. after a workspace reload), publishing a SessionUpdatedEvent.
func (s *Session) Refresh(ctx context.Context) {
	s.reconfigureMu.Lock()
	defer s.reconfigureMu.Unlock()
	s.Lock()
	if s.closing {
		s.Unlock()
		return
	}
	s.Diagnostics = s.modelDiagnostics(s.Config)
	s.Unlock()

	if s.FileIndex != nil {
		_ = s.FileIndex.Close()
		s.FileIndex = nil
	}
	s.refreshSandboxPolicy(ctx)
	_ = s.configureHarnessLocked(ctx)
	s.publisher.Publish(api.TopicSessions, api.SessionUpdatedEvent{
		Workspace: s.workspace.RootDir(),
		Session:   ToAPISession(s),
	})
}

// refreshSandboxPolicy recomputes the kernel path policy (built-in floor plus
// the current sandbox.json overlay) and live-swaps it into the session's
// sandbox, so edits to sandbox.json apply to running sessions on the next
// workspace reload without recreating the sandbox. The backend itself is
// chosen at creation and never changes here.
func (s *Session) refreshSandboxPolicy(_ context.Context) {
	s.Lock()
	sbx := s.Sandbox
	cfgMgr := s.sandboxCfg
	workDir := s.WorkDir
	s.Unlock()

	if sbx == nil {
		return
	}
	policy := s.sandboxFloor()
	var eff *sandboxcfg.Effective

	if cfgMgr != nil {
		if e, err := cfgMgr.EffectiveFor(workDir); err == nil {
			policy = e.Overlay(policy)
			eff = &e
		} else {
			s.logger.Warn("session: refresh effective sandbox settings failed",
				log.String("session", s.ID), log.String("error", err.Error()))
		}
	}
	s.Lock()

	s.sbxPolicy = policy
	if eff != nil {
		s.sbxNetwork = sandboxNetworkPolicy(eff)
	}
	s.Unlock()
	sbx.SetFilesystemPolicy(policy)

	if eff != nil {
		if err := sbx.SetNetworkPolicy(sandboxNetworkPolicy(eff)); err != nil {
			s.logger.Warn("session: apply live network policy failed",
				log.String("session", s.ID), log.String("error", err.Error()))
		}
	}
	s.publishSandboxPosture(sbx.Mode(), eff)
	s.pushRuntimePolicy()
}

func (s *Session) modeOwner() *Session {
	for parent := s.Parent(); parent != nil; parent = s.Parent() {
		s = parent
	}

	return s
}

// Update updates the session title or configuration, persisting changes and reconfiguring runtime harnesses.
func (s *Session) Update(ctx context.Context, req api.UpdateSessionRequest) error {
	s.reloadLock.RLock()
	defer s.reloadLock.RUnlock()
	owner := s.modeOwner()
	owner.modeUpdateMu.Lock()
	defer owner.modeUpdateMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}

	if req.Config.Mode != "" && !req.Config.Mode.IsValid() {
		return fmt.Errorf("%w: unsupported permission mode %q", ErrInvalidConfig, req.Config.Mode)
	}

	s.Lock()
	// The sandbox backend is chosen at session creation; swapping it would
	// mean replacing the live sandbox under std, tools, and running children.
	// A request that matches the effective backend (or the persisted request)
	// is an idempotent no-op, not a change.
	if wantSandbox := api.SandboxMode(
		strings.ToLower(strings.TrimSpace(string(req.Config.Sandbox))),
	); wantSandbox != "" {
		if !wantSandbox.IsValid() {
			s.Unlock()
			return fmt.Errorf("%w: unsupported sandbox backend %q", ErrInvalidConfig, req.Config.Sandbox)
		}

		var activeMode api.SandboxMode
		if s.Sandbox != nil {
			activeMode = s.Sandbox.Mode()
		}

		if wantSandbox != s.Config.Sandbox && wantSandbox != activeMode {
			s.Unlock()
			return fmt.Errorf("%w: a session's sandbox backend cannot be changed after creation", ErrInvalidConfig)
		}
	}
	oldConfig := s.Config
	oldMode := s.PermManager.Mode()
	newConfig := s.Config
	newTitle := s.Title
	thinkingCleared := false

	if title := strings.TrimSpace(req.Title); title != "" {
		newTitle = title
	}

	if agent := strings.TrimSpace(req.Config.Agent); agent != "" {
		newConfig.Agent = agent
		if s.ParentID == "" {
			if err := validateHumanAgentTrigger(s.workspace, agent); err != nil {
				s.Unlock()
				return err
			}
		}
	}

	cat := s.catalog()
	if model := models.ID(strings.TrimSpace(req.Config.Model)); model != "" {
		if isRequestedInherit(string(model)) {
			s.Unlock()
			return fmt.Errorf("%w: model %q is only valid for subagent delegation", ErrInvalidConfig, model)
		}

		_, resolved := resolveAgentModel(s.workspace, cat, newConfig.Agent, model)
		if err := validateCompletionModel(cat, resolved); err != nil {
			s.Unlock()
			return err
		}
		newConfig.Model = string(resolved)
	} else if strings.TrimSpace(req.Config.Agent) != "" && s.Config.Model == "" {
		_, resolved := resolveAgentModel(s.workspace, cat, newConfig.Agent, "")
		if err := validateCompletionModel(cat, resolved); err != nil {
			s.Unlock()
			return err
		}
		newConfig.Model = string(resolved)
	}

	if (oldConfig.Model != newConfig.Model || oldConfig.Agent != newConfig.Agent) && newConfig.Thinking != nil {
		if err := validateThinking(
			cat,
			models.ID(newConfig.Model),
			newConfig.Thinking,
		); errors.Is(
			err,
			models.ErrInvalidConfig,
		) {
			newConfig.Thinking = nil
			thinkingCleared = true
		}
	}

	if newConfig.Model != "" && newConfig.Model != oldConfig.Model && !req.Force && cat != nil {
		if targetModel, ok := cat.Get(models.ID(newConfig.Model)); ok {
			if st, err := s.Harness.LoadState(ctx); err == nil {
				var missing []string

				for _, mod := range st.ActiveModalities() {
					if !targetModel.SupportsInputModality(string(mod)) {
						missing = append(missing, string(mod))
					}
				}

				if len(missing) > 0 {
					s.Unlock()

					return errs.E(
						errs.Conflict,
						api.ErrCodeCapabilityMismatch,
						ErrCapabilityMismatch,
						errs.Details{"model": newConfig.Model, "missing_modalities": slices.Clone(missing)},
						fmt.Sprintf(
							"model %q does not support %s used in this session",
							newConfig.Model,
							strings.Join(missing, ", "),
						),
					)
				}
			}
		}
	}

	if req.Config.Thinking != nil {
		thinkingCleared = false

		if err := validateThinking(cat, models.ID(newConfig.Model), req.Config.Thinking); err != nil {
			s.Unlock()
			return fmt.Errorf("%w: %v", ErrInvalidConfig, err)
		}

		if req.Config.Thinking.Type == "default" {
			newConfig.Thinking = nil
		} else {
			value := *req.Config.Thinking
			newConfig.Thinking = &value
		}
	}

	if req.Config.Mode != "" {
		newConfig.Mode = req.Config.Mode
	}

	updatedAt := time.Now().UTC()
	prevTitle := s.Title
	prevConfig := s.Config
	prevDiagnostics := s.Diagnostics
	prevUpdatedAt := s.UpdatedAt

	s.Title = newTitle
	s.Config = newConfig

	configChanged := oldConfig.Agent != newConfig.Agent || oldConfig.Model != newConfig.Model ||
		!reflect.DeepEqual(oldConfig.Thinking, newConfig.Thinking)
	if configChanged {
		s.Diagnostics = s.modelDiagnostics(newConfig)
		if thinkingCleared {
			s.Diagnostics = append(
				s.Diagnostics,
				api.SessionDiagnostic{
					Code:    "thinking_override_cleared",
					Setting: "thinking",
					Message: fmt.Sprintf(
						"The thinking override was cleared because it is unsupported by model %q.",
						newConfig.Model,
					),
				},
			)
		}
	}

	s.UpdatedAt = updatedAt
	if oldConfig.Mode != newConfig.Mode {
		s.PermManager.SetMode(newConfig.Mode)
	}
	s.Unlock()

	if err := s.checkpoint(ctx); err != nil {
		s.Lock()
		s.Title = prevTitle
		s.Config = prevConfig
		s.Diagnostics = prevDiagnostics

		s.UpdatedAt = prevUpdatedAt
		if oldConfig.Mode != newConfig.Mode {
			s.PermManager.SetMode(oldMode)
		}
		s.Unlock()

		return err
	}

	if configChanged {
		_ = s.configureHarness(ctx)
	}

	var entries []*timeline.Entry
	if oldConfig.Agent != newConfig.Agent {
		entries = append(entries, timeline.NewAgentEntry(api.AgentChange{From: oldConfig.Agent, To: newConfig.Agent}))
	}

	if oldConfig.Model != newConfig.Model {
		entries = append(entries, timeline.NewModelEntry(api.ModelChange{From: oldConfig.Model, To: newConfig.Model}))
	}

	if !reflect.DeepEqual(oldConfig.Thinking, newConfig.Thinking) {
		entries = append(
			entries,
			timeline.NewThinkingEntry(api.ThinkingChange{From: oldConfig.Thinking, To: newConfig.Thinking}),
		)
	}

	if oldConfig.Mode != newConfig.Mode {
		entries = append(entries, timeline.NewModeEntry(api.ModeChange{From: oldConfig.Mode, To: newConfig.Mode}))
	}

	for _, entry := range entries {
		if err := s.Timeline.Append(ctx, entry); err != nil {
			return err
		}
		publishEntryAdded(s.publisher, s.ID, entry, s.MediaPaths())
	}

	if oldConfig.Model != newConfig.Model || oldConfig.Agent != newConfig.Agent {
		s.Lock()
		ctxState := s.Context
		s.Unlock()
		s.publisher.Publish(api.SessionStreamTopic(s.ID), api.ContextUpdatedEvent{
			SessionID: s.ID,
			Context:   ctxState,
		})
	}

	var approvalErr error

	if oldConfig.Mode != newConfig.Mode && oldMode != newConfig.Mode {
		widened := newConfig.Mode == api.ModeAuto ||
			(newConfig.Mode == api.ModeAcceptEdits && oldMode != api.ModeAuto) ||
			(newConfig.Mode == api.ModeDefault && (oldMode == api.ModePlan || oldMode == api.ModeAsk))
		if widened {
			approvalErr = owner.reevaluatePermissionTree(ctx, newConfig.Mode)
		}
	}

	s.publisher.Publish(api.TopicSessions, api.SessionUpdatedEvent{
		Workspace: s.workspace.RootDir(),
		Session:   ToAPISession(s),
	})

	return approvalErr
}

// IsCommandDelegated reports whether this child session was spawned for a
// user-invoked delegated slash command rather than invoke_agent.
func (s *Session) IsCommandDelegated() bool {
	if s == nil {
		return false
	}

	return s.commandDelegated
}

// Workspace returns the workspace configuration snapshot bound to this session.
func (s *Session) Workspace() workspace.View {
	return s.workspace
}

func (s *Session) Touch() bool {
	s.Lock()
	defer s.Unlock()

	if s.closing {
		return false
	}
	s.lastAccess = time.Now()

	return true
}

func (s *Session) idleLocked(cutoff time.Time) bool {
	if s.closing || s.Running || s.done != nil || s.titleGenerating ||
		s.waitingForInteractionLocked() || s.waitingForBackground || s.pendingDeliveries > 0 ||
		len(s.queue) != 0 || !s.lastAccess.Before(cutoff) || !s.UpdatedAt.Before(cutoff) {
		return false
	}

	if observer, ok := s.publisher.(topicObserver); ok &&
		observer.HasSubscribers(api.SessionStreamTopic(s.ID)) {
		s.lastAccess = time.Now()
		return false
	}

	for _, task := range s.State.Tasks {
		if task.Status == api.TaskStatusPending || task.Status == api.TaskStatusRunning {
			return false
		}
	}

	return true
}

func (s *Session) ReclaimIdleSubagents(cutoff time.Time) {
	if !s.TryLock() {
		return
	}
	if s.ParentID != "" || s.closing {
		s.Unlock()
		return
	}
	children := slices.Clone(s.children)
	s.Unlock()

	for _, child := range children {
		child.reclaimIdleSubtree(cutoff)
	}
}

func (s *Session) reclaimIdleSubtree(cutoff time.Time) {
	if !s.IsHydrated() {
		return
	}

	if !s.reconfigureMu.TryLock() {
		return
	}

	if !s.TryLock() {
		s.reconfigureMu.Unlock()
		return
	}

	if s.ParentID == "" || s.closing {
		s.Unlock()
		s.reconfigureMu.Unlock()

		return
	}

	children := slices.Clone(s.children)
	var idx *std.FileIndex
	var sbx sandbox.Sandbox

	if s.idleLocked(cutoff) {
		idx = s.FileIndex
		s.FileIndex = nil
		sbx = s.Sandbox
	}
	s.Unlock()
	s.reconfigureMu.Unlock()

	if idx != nil {
		_ = idx.Close()
	}

	if sbx != nil {
		if err := sbx.ReleaseIdle(); err != nil {
			s.logger.Warn("sandbox: release idle resources", log.String("error", err.Error()))
		}
	}

	for _, child := range children {
		child.reclaimIdleSubtree(cutoff)
	}
}

func (s *Session) ClaimIdleTree(cutoff time.Time) []*Session {
	var locked []*Session
	defer func() {
		for _, sess := range locked {
			sess.Unlock()
		}
	}()
	var claim func(*Session) bool

	claim = func(node *Session) bool {
		if !node.IsHydrated() {
			return true
		}

		if !node.TryLock() {
			return false
		}

		locked = append(locked, node)
		if !node.idleLocked(cutoff) {
			return false
		}

		for _, child := range node.children {
			if !claim(child) {
				return false
			}
		}

		return true
	}
	if !claim(s) || s.ParentID != "" {
		return nil
	}

	for _, sess := range locked {
		sess.closing = true
	}

	return locked
}

// Close closes session-scoped runtime resources like the Sandbox.
func (s *Session) Close() error {
	if !s.IsHydrated() {
		return nil
	}

	s.Lock()
	s.closing = true
	cancel := s.cancel
	lifeCancel := s.lifeCancel
	s.lifeCancel = nil
	taskStore := s.Tasks
	s.Unlock()

	if lifeCancel != nil {
		lifeCancel()
	}

	if cancel != nil {
		cancel()
	}
	s.cancelHostApprovals(errors.New("session: closed"))

	if taskStore != nil {
		_ = taskStore.Close()
	}
	s.localWG.Wait()

	for _, ch := range s.Children() {
		_ = ch.Close()
	}
	s.reconfigureMu.Lock()
	defer s.reconfigureMu.Unlock()
	s.Lock()
	defer s.Unlock()

	if s.FileIndex != nil {
		_ = s.FileIndex.Close()
		s.FileIndex = nil
	}

	if s.Sandbox != nil {
		err := s.Sandbox.Close()
		s.Sandbox = nil

		return err
	}

	return nil
}

func (s *Session) HasIndexPolicy(policy sandbox.FilesystemPolicy) bool {
	s.Lock()
	defer s.Unlock()

	return slices.Equal(s.sbxPolicy.AllowReadPaths, policy.AllowReadPaths) &&
		slices.Equal(s.sbxPolicy.DeniedReadPaths, policy.DeniedReadPaths)
}

// GetFileIndex returns the session's FileIndex, creating it lazily if needed.
func (s *Session) GetFileIndex() (*std.FileIndex, error) {
	s.reconfigureMu.Lock()
	defer s.reconfigureMu.Unlock()

	if s.IsClosing() {
		return nil, context.Canceled
	}

	if s.FileIndex != nil {
		s.FileIndex.SetAllowExec(!s.workspace.IsRestricted())
		return s.FileIndex, nil
	}

	idx, err := std.NewFileIndex(std.FileIndexOptions{
		Std:       s.Std,
		AllowExec: !s.workspace.IsRestricted(),
		Lifecycle: s.bgCtx,
	})
	if err != nil {
		return nil, err
	}
	s.FileIndex = idx

	return idx, nil
}

func (s *Session) updateContextLimits(agentName, modelName string) (models.Limits, harness.StaticContext) {
	var limits models.Limits
	if model, ok := s.catalog().Get(models.ID(modelName)); ok {
		limits = model.Limits
	}
	breakdown := s.workspace.Catalog().AgentContext(agentName)
	staticCtx := harness.StaticContextFromBreakdown(breakdown)

	s.Lock()
	res, trig := harness.CompactionTriggerTokens(limits)
	s.Context.MaxTokens = limits.Context
	s.Context.OutputLimit = limits.Output
	s.Context.ReserveTokens = res
	s.Context.TriggerTokens = trig
	s.Context.FreeTokens = max(0, trig-s.Context.UsedTokens)
	s.Context.Breakdown.SystemPrompt = staticCtx.SystemPrompt
	s.Context.Breakdown.ContextFiles = staticCtx.ContextFiles
	s.Context.Breakdown.SystemTools = staticCtx.SystemTools
	s.Context.Breakdown.CustomTools = staticCtx.CustomTools
	s.Context.Breakdown.MCPTools = staticCtx.MCPTools
	s.Context.Breakdown.Skills = staticCtx.Skills
	s.Context.Breakdown.Subagents = staticCtx.Subagents
	s.Context.Breakdown.Rules = staticCtx.Rules
	s.Unlock()

	return limits, staticCtx
}

func (s *Session) configureHarness(ctx context.Context) error {
	s.reconfigureMu.Lock()
	defer s.reconfigureMu.Unlock()

	if s.IsClosing() {
		return context.Canceled
	}

	return s.configureHarnessLocked(ctx)
}

func (s *Session) configureHarnessLocked(ctx context.Context) error {
	s.Lock()
	sbx, policy, network := s.Sandbox, s.sbxPolicy, s.sbxNetwork
	config := s.Config
	config.Model = cmp.Or(s.turnOverride, config.Model)
	s.Unlock()

	sbx.SetEnv(s.sandboxEnv())
	sbx.SetFilesystemPolicy(policy)

	if err := sbx.SetNetworkPolicy(network); err != nil {
		s.logger.Warn("session: re-apply network policy failed",
			log.String("session", s.ID), log.String("error", err.Error()))
	}
	s.applyReadOnlyPolicy()

	if s.externallyManagedHarness {
		return nil
	}

	agentName := config.Agent
	modelName := config.Model

	limits, staticCtx := s.updateContextLimits(agentName, modelName)

	baseGlobals := s.baseRenderGlobals()

	systemPrompt := s.renderSystemPrompt(agentName, baseGlobals)

	container, err := s.buildToolsForAgent(agentName, baseGlobals)
	if err != nil {
		err = fmt.Errorf("session: build tools for agent %q: %w", agentName, err)
		s.Lock()
		s.harnessErr = err
		s.Unlock()

		return err
	}

	// Resolve the active agent once so both the permission ceiling and the rule
	// matcher can share it.
	cat := s.workspace.Catalog()

	var resolved *warp.ResolvedAgent
	if r, rerr := cat.ResolveAgent(agentName); rerr == nil && r != nil && r.Agent != nil {
		resolved = r
	}

	// Build the smart rule matcher for the active agent. A nil matcher (rule-free
	// agent) disables rule matching without a separate guard.
	var ruleMatcher *harness.RuleMatcher

	var renderGlobals map[string]any
	if resolved != nil {
		renderGlobals = workspace.MergeGlobals(cat.AgentRenderGlobals(resolved), baseGlobals)
		ruleMatcher = harness.NewRuleMatcher(resolved, cat.WorkspaceSpec(), cat.Project(), renderGlobals)
	}

	// Propagate the active agent's tool policy ceiling to the permission gate so
	// that agent-level restrictions narrow the workspace ceiling. Reset the
	// ceiling unconditionally so that stale policies from a previously active
	// agent cannot leak across agent changes when ResolveAgent fails or returns
	// no agent.
	var agentPolicies *warp.Policies
	var hasDeferred bool
	var hasConditionalRules bool
	var hasMCPResources bool

	if resolved != nil {
		agentPolicies = resolved.Agent.Spec.Policies
		if partition := cat.PartitionAgentTools(resolved); len(partition.Deferred) > 0 {
			hasDeferred = true
		}
		hasConditionalRules = cat.HasConditionalRules(resolved)
		hasMCPResources = cat.HasAllowedMCPResources()
	}
	// When deferred tools exist, tool_search is auto-activated as an eager
	// tool, and when conditional rules exist, load_rule is auto-activated as
	// an eager tool. Ensure the agent's policy ceiling permits each so the
	// permission gate allows them when the agent restricts tools via include.
	if agentPolicies != nil && agentPolicies.Tools != nil && len(agentPolicies.Tools.Include) > 0 {
		var sysTools []string
		if hasDeferred {
			sysTools = append(sysTools, builtin.ToolToolSearch)
		}

		if hasConditionalRules {
			sysTools = append(sysTools, builtin.ToolLoadRule)
		}
		// read_mcp_resource is likewise activated by the catalog once a server
		// offers a readable resource, which no agent author anticipated.
		if hasMCPResources {
			sysTools = append(sysTools, builtin.ToolReadMCPResource)
		}

		if len(sysTools) > 0 {
			agentPolicies = ensureSystemToolsAllowed(agentPolicies, sysTools...)
		}
	}
	s.PermManager.SetAgentPolicies(agentPolicies)

	attachmentResolver, err := harness.NewAttachmentResolver(harness.AttachmentResolverConfig{
		AgentName:        agentName,
		Workspace:        s.workspace,
		Tools:            container,
		Rules:            ruleMatcher,
		Std:              s.Std,
		Sandbox:          s.Sandbox,
		Permissions:      s.PermManager,
		WorkDir:          s.WorkDir,
		MCPCaller:        s.mcpCaller,
		MediaStore:       s.mediaStore,
		SupportsModality: s.supportsMediaModality,
		RenderGlobals:    baseGlobals,
		Logger:           s.logger,
	})
	if err != nil {
		s.Lock()
		s.harnessErr = err
		s.Unlock()

		return err
	}

	s.Lock()
	s.Tools = container
	s.attachments = attachmentResolver
	s.Unlock()

	model, found := s.catalog().Get(models.ID(modelName))
	if !found {
		err := fmt.Errorf("session: model %q unavailable", modelName)
		s.Lock()
		s.harnessErr = err
		s.Unlock()

		return err
	}
	settings := s.modelSettings(config)

	cfg, _, err := model.Configure(settings)
	if err != nil {
		err = fmt.Errorf("session: configure model %q: %w", modelName, err)
		s.Lock()
		s.harnessErr = err
		s.Unlock()

		return err
	}

	llmModel, err := s.gateway().LLM(ctx, model, cfg)
	if err != nil {
		err = fmt.Errorf("session: resolve model %q: %w", modelName, err)
		s.Lock()
		s.harnessErr = err
		s.Unlock()

		return err
	}

	opts := harness.NodeOptions{
		Model:        llmModel,
		ModelInfo:    model,
		Tools:        container,
		SystemPrompt: systemPrompt,
		PlansDir:     s.plansDir(),
		IsSubagent:   s.ParentID != "",
		Limits:       limits,
		Static:       staticCtx,
		Rules:        ruleMatcher,
		Attachments:  attachmentResolver,
		Media:        s.mediaStore,
	}
	err = s.Harness.Configure(opts)

	s.Lock()
	s.harnessErr = err
	s.Unlock()

	return err
}

func (s *Session) outputsDir() string {
	return filepath.Join(s.Root, "outputs")
}

func (s *Session) plansDir() string {
	return filepath.Join(s.Root, "plans")
}

func (s *Session) scratchpadDir() string {
	return filepath.Join(s.Root, "scratchpad")
}

// sandboxEnv returns the workspace subprocess environment with the session's
// scratchpad directory exported as TASKSMITH_SCRATCHPAD.
func (s *Session) sandboxEnv() map[string]string {
	base := s.workspace.SubprocessEnv()
	env := make(map[string]string, len(base)+1)
	maps.Copy(env, base)
	env[envScratchpad] = s.scratchpadDir()

	return env
}

func (s *Session) mediaDir() string {
	return filepath.Join(s.Root, "media")
}

func (s *Session) supportsMediaModality(mod media.Modality) (string, bool) {
	model, _, ok := s.ResolvedModel()
	if !ok {
		s.Lock()
		id := s.Config.Model
		s.Unlock()

		return id, true
	}

	return string(model.ID), model.SupportsInputModality(string(mod))
}

// UploadMedia validates and stores raw media bytes into <session-dir>/media/<sha256>
// and returns the lightweight descriptor for subsequent Send requests.
func (s *Session) UploadMedia(ctx context.Context, mimeType, filename string, data []byte) (*api.Media, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: media payload must not be empty", ErrInvalidConfig)
	}

	info, ok := media.Detect(filename, data)
	if !ok {
		if mod, mok := media.ModalityForMIME(mimeType); mok {
			info = media.Info{Modality: mod, MIMEType: media.CanonicalMIMEWithParams(mimeType)}
			ok = true
		}
	}

	if !ok {
		return nil, fmt.Errorf("%w: unsupported media format", ErrInvalidConfig)
	}

	if err := media.CheckSize(info.Modality, int64(len(data))); err != nil {
		return nil, err
	}

	sha, size, err := s.mediaStore.Put(ctx, data)
	if err != nil {
		return nil, err
	}

	displayName := filepath.Base(strings.TrimSpace(filename))
	if displayName == "" || displayName == "." || displayName == string(filepath.Separator) {
		displayName = "attachment"
	}

	return &api.Media{
		SHA256:      sha,
		MIMEType:    info.MIMEType,
		ByteSize:    size,
		DisplayName: displayName,
	}, nil
}

// ensureSystemToolsAllowed returns a deep copy of policies with the given system
// tool names added to the tool include ceiling (when the ceiling restricts tools
// via include), so that auto-activated system tools (tool_search, load_rule) are
// permitted by the permission gate.
func ensureSystemToolsAllowed(policies *warp.Policies, names ...string) *warp.Policies {
	clone := policies.DeepCopy()
	if clone.Tools == nil {
		clone.Tools = &warp.ToolPolicies{}
	}

	for _, want := range names {
		found := false

		for _, name := range clone.Tools.Include {
			if strings.EqualFold(name, want) {
				found = true
				break
			}
		}

		if !found {
			clone.Tools.Include = append(clone.Tools.Include, want)
		}
	}

	return clone
}

func (s *Session) buildToolsForAgent(agentName string, renderGlobals map[string]any) (tools.Container, error) {
	cat := s.workspace.Catalog()
	if agentName == "" {
		agentName = cat.DefaultAgentName()
	}

	var allowedToolNames []string
	var deferredToolNames []string
	var skills []warp.Skill
	var rules []warp.Rule
	var subagents []*warp.Agent
	var activeAgent *warp.Agent

	if agentName != "" {
		if resolved, err := cat.ResolveAgent(agentName); err == nil && resolved != nil {
			// An agent's resolved tool list is an explicit allowlist. A nil or
			// empty list (e.g. policies.tools deny ["*"] or allow ["nonexistent"])
			// grants zero tools rather than all tools.
			partition := cat.PartitionAgentTools(resolved)
			allowedToolNames = make([]string, 0, len(partition.Eager)+len(partition.Deferred))
			allowedToolNames = append(allowedToolNames, partition.Eager...)
			allowedToolNames = append(allowedToolNames, partition.Deferred...)
			deferredToolNames = partition.Deferred
			skills = resolved.Skills
			rules = resolved.Rules
			subagents = resolved.Subagents
			activeAgent = resolved.Agent
		} else {
			// No agent resolved (agentless workspace or unknown agent): fall back
			// to every effective workspace tool.
			for _, t := range cat.Tools() {
				allowedToolNames = append(allowedToolNames, t.Metadata.Name)
			}
		}
	}

	var readDirs []string
	if outputsDir := s.outputsDir(); outputsDir != "" {
		readDirs = append(readDirs, outputsDir)
	}

	if builtinDir, err := xdg.BuiltinDir(); err == nil && builtinDir != "" {
		readDirs = append(readDirs, builtinDir)
	}

	// Shell guard mirrors the sandbox session-directory posture: the top-level
	// session writes its plans and scratchpad; a subagent writes only its own
	// scratchpad and reads the parent's plans and scratchpad.
	var writeDirs []string

	if s.parent != nil {
		readDirs = append(readDirs, s.parent.scratchpadDir(), s.parent.plansDir())
		writeDirs = append(writeDirs, s.scratchpadDir())
	} else {
		writeDirs = append(writeDirs, s.plansDir(), s.scratchpadDir())
	}

	var (
		shellFlavor shell.ShellFlavor
		shellPath   string
	)

	if s.workspace != nil {
		if resolved, rerr := s.workspace.ResolveShell(); rerr == nil {
			shellFlavor = resolved.Flavor
			shellPath = resolved.Executable()
		} else if s.workspace.Catalog() != nil {
			shellFlavor = shell.ShellFlavor(s.workspace.Catalog().RuntimeEnv().ShellFlavor)
		}
	}

	guardInst := shellguard.New(shellguard.Config{
		WorkspaceDir:   s.WorkDir,
		ReadDirs:       readDirs,
		WriteDirs:      writeDirs,
		PrivateTempDir: s.Sandbox != nil && s.Sandbox.Mode() == sandbox.ModeNative,
		ShellFlavor:    shellFlavor,
		ShellPath:      shellPath,
	})

	// The MCP runtime is resolved per build so a reload that replaced the manager is
	// picked up by the next container instead of leaving a session calling through a
	// closed one.
	var mcpCaller tools.MCPCaller
	if s.mcpCaller != nil {
		mcpCaller = s.mcpCaller()
	}

	var planCtrl builtin.PlanController
	if s.ParentID == "" {
		planCtrl = s
	}

	builtinTools, err := builtin.New(builtin.Config{
		Std:              s.Std,
		Sandbox:          s.Sandbox,
		SandboxSettings:  s.sandboxCfg,
		Guard:            guardInst,
		Tasks:            s.Tasks,
		Workspace:        s.workspace,
		AllowedTools:     allowedToolNames,
		DeferredTools:    deferredToolNames,
		Skills:           skills,
		Rules:            rules,
		Subagents:        subagents,
		Agents:           s,
		Plans:            planCtrl,
		AgentName:        agentName,
		Agent:            activeAgent,
		MCPCaller:        mcpCaller,
		MediaStore:       s.mediaStore,
		SupportsModality: s.supportsMediaModality,
		RenderGlobals:    renderGlobals,
	})
	if err != nil {
		return nil, fmt.Errorf("session: initialize builtin tools: %w", err)
	}

	container, err := tools.NewContainer(tools.Config{
		Tools:         builtinTools,
		Sandbox:       s.Sandbox,
		Workspace:     s.workspace,
		Agent:         activeAgent,
		Logger:        s.logger,
		Spiller:       s.spiller,
		AllowedTools:  allowedToolNames,
		DeferredTools: deferredToolNames,
		MCPCaller:     mcpCaller,
		CommandRunner: s.Std,
		Tasks:         s.Tasks,
		RenderGlobals: renderGlobals,
		ToolSearchFactory: func(defs []tool.Definition) tools.Tool {
			return builtin.NewToolSearch(defs, s.workspace)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("session: initialize tools container: %w", err)
	}

	return container, nil
}
