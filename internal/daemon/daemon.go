package daemon

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/pwsh"
	"github.com/masterkeysrd/tasksmith/internal/core/sqlite"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/runtime"
	"github.com/masterkeysrd/tasksmith/internal/daemon/server"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/version"
)

// Sentinel errors returned by the daemon package.
var (
	ErrInvalidConfig  = errs.E(errs.Invalid, "daemon: invalid configuration")
	ErrAlreadyRunning = errs.E(errs.Conflict, "daemon: server is already running")
	ErrSessionRunning = session.ErrSessionRunning
	ErrEmptyWorkspace = runtime.ErrEmptyWorkspace
	ErrEmptyMessage   = session.ErrEmptyMessage
)

// DefaultSocketPath returns the default XDG runtime Unix domain socket path ("brain.sock").
func DefaultSocketPath() (string, error) {
	return xdg.DefaultSocketPath()
}

// DefaultLockPath returns the default XDG runtime lockfile path ("brain.lock").
func DefaultLockPath() (string, error) {
	return xdg.DefaultLockPath()
}

// LockPathForSocket returns the lockfile path paired with a socket path: the
// same directory and base name with a ".lock" extension. A socket that does not
// end in ".sock" gets ".lock" appended.
func LockPathForSocket(socketPath string) string {
	return xdg.LockPathForSocket(socketPath)
}

// Config holds the mandatory configuration parameters for starting a [Daemon].
type Config struct {
	EnablePprof    bool
	SocketPath     string
	LockPath       string
	AuthConfig     auth.ManagerConfig
	GatewayPool    gateway.Pool
	NewGatewayPool func(metrics.Recorder, *auth.Manager) gateway.Pool
	Logger         log.Interface
	// DisableMCPAutoConnect keeps a workspace's MCP servers disconnected until an
	// MCP operation asks for them. It exists for tests, which must not launch the
	// commands or reach the endpoints a workspace's manifests declare.
	DisableMCPAutoConnect bool
	IdleSessionTTL        time.Duration
	OnShutdownTimeout     func()
	LockRetryTimeout      time.Duration
	LockRetryInterval     time.Duration
}

func (c *Config) applyDefaults() {
	if c.LockRetryTimeout == 0 {
		c.LockRetryTimeout = defaultLockRetryTimeout
	}

	if c.LockRetryInterval == 0 {
		c.LockRetryInterval = defaultLockRetryInterval
	}
}

// Validate checks that all required fields in [Config] are provided with zero
// silent fallbacks.
func (c Config) Validate() error {
	if strings.TrimSpace(c.SocketPath) == "" {
		return fmt.Errorf("%w: socket path is required", ErrInvalidConfig)
	}

	if strings.TrimSpace(c.LockPath) == "" {
		return fmt.Errorf("%w: lock path is required", ErrInvalidConfig)
	}

	if c.LockRetryTimeout < 0 || c.LockRetryInterval < 0 {
		return fmt.Errorf("%w: lock retry durations cannot be negative", ErrInvalidConfig)
	}

	if c.Logger == nil {
		return fmt.Errorf("%w: logger is required", ErrInvalidConfig)
	}

	return nil
}

// Daemon is the single-instance TaskSmith Brain Daemon HTTP+SSE server.
type Daemon struct {
	cfg        Config
	logger     log.Interface
	startedAt  time.Time
	broker     *broker.Broker
	srv        *server.Server
	httpServer *http.Server

	mu           sync.Mutex
	lockFile     *os.File
	listener     net.Listener
	started      bool
	closed       atomic.Bool
	runtimes     *runtime.Manager
	db           *sql.DB
	metricsStore *metrics.Store
	usage        *metrics.Live
	shutdownCh   chan struct{}
	shutdownOnce sync.Once
	closeOnce    sync.Once
	closeErr     error
	serveErrCh   chan error

	providerInstallMu sync.Mutex
	auth              *auth.Manager
}

var _ server.Backend = (*Daemon)(nil)

// New validates cfg, initializes internal subsystems, creates the HTTP multiplexer,
// and constructs a new [Daemon].
func New(cfg Config) (*Daemon, error) {
	cfg.applyDefaults()

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	socketPath := strings.TrimSpace(cfg.SocketPath)
	if sys.IsWindowsPipePath(socketPath) {
		cfg.SocketPath = sys.WindowsPipeName(socketPath)
	} else {
		cfg.SocketPath = filepath.Clean(socketPath)
	}

	cfg.LockPath = filepath.Clean(strings.TrimSpace(cfg.LockPath))

	daemonLogger := cfg.Logger.ForComponent("daemon")
	serverLogger := cfg.Logger.ForComponent("server")

	b := broker.New(broker.WithTopicBufferSize(func(topic string) int {
		if topic == api.TopicSessions {
			return 128
		}

		if strings.HasSuffix(topic, ".stream") {
			return 1024
		}

		return 128
	}))

	root, err := cfg.AuthConfig.CredentialsDir.Path()
	if err != nil {
		return nil, fmt.Errorf("daemon: resolve credential root: %w", err)
	}
	cfg.AuthConfig.CredentialsDir = auth.CredentialsDir(root)

	dbPath, err := xdg.SubDataDir("daemon.db")
	if err != nil {
		return nil, fmt.Errorf("daemon: resolve database path: %w", err)
	}

	db, err := sqlite.Open(context.Background(), dbPath)
	if err != nil {
		return nil, fmt.Errorf("daemon: open database: %w", err)
	}

	store, err := metrics.NewStore(context.Background(), db, daemonLogger)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	usage := metrics.NewLive(store, func(sessionID string, u api.SessionUsage) {
		b.Publish(api.SessionStreamTopic(sessionID), api.UsageUpdatedEvent{SessionID: sessionID, Usage: u})
	})

	d := &Daemon{
		db:           db,
		metricsStore: store,
		usage:        usage,
		cfg:          cfg,
		logger:       daemonLogger,
		startedAt:    time.Now().UTC(),
		broker:       b,
		srv:          server.NewServer(serverLogger),
		shutdownCh:   make(chan struct{}),
		serveErrCh:   make(chan error, 1),
	}

	authConfig := d.cfg.AuthConfig
	authConfig.OnAuthenticated = d.reloadAllWorkspaces

	d.auth = providers.NewAuthManager(authConfig)
	if d.cfg.GatewayPool == nil {
		if d.cfg.NewGatewayPool != nil {
			d.cfg.GatewayPool = d.cfg.NewGatewayPool(usage, d.auth)
		} else {
			d.cfg.GatewayPool = gateway.NewPool(gateway.WithMetrics(usage), gateway.WithAuthManager(d.auth))
		}
	}

	d.runtimes = runtime.NewManager(runtime.ManagerConfig{
		GatewayPool:           d.cfg.GatewayPool,
		Logger:                daemonLogger,
		Metrics:               usage,
		Publisher:             b,
		DisableMCPAutoConnect: cfg.DisableMCPAutoConnect,
		IdleSessionTTL:        cfg.IdleSessionTTL,
	})

	routers := []server.Router{
		server.NewSystemRouter(d),
		server.NewEventRouter(d),
		server.NewWorkspaceRouter(d),
		server.NewMCPRouter(d),
		server.NewSessionRouter(d),
		server.NewMetricsRouter(d),
	}
	if cfg.EnablePprof {
		routers = append(routers, server.NewPprofRouter())
	}

	d.httpServer = &http.Server{
		Handler: d.srv.CreateMux(context.Background(), routers...),
	}

	return d, nil
}

// SocketPath returns the Unix domain socket path configured on the daemon.
func (d *Daemon) SocketPath() string {
	return d.cfg.SocketPath
}

// lockProbeTimeout bounds the liveness probe against an existing socket when
// the daemon lock is already held.
const lockProbeTimeout = 300 * time.Millisecond

const (
	defaultLockRetryTimeout  = 6 * time.Second
	defaultLockRetryInterval = 100 * time.Millisecond
)

// socketAlive reports whether a daemon is still accepting connections on the
// configured IPC endpoint.
func (d *Daemon) socketAlive() bool {
	ctx, cancel := context.WithTimeout(context.Background(), lockProbeTimeout)
	defer cancel()

	conn, err := sys.DialIPC(ctx, d.cfg.SocketPath)
	if err != nil {
		return false
	}
	_ = conn.Close()

	return true
}

// acquireLock acquires the daemon lock with a graceful handoff window. When the
// lock is held but no daemon answers on the socket, the previous instance is most
// likely still finishing teardown (which releases the lock last), so acquisition
// is retried briefly before failing with ErrAlreadyRunning including the holder pid.
func (d *Daemon) acquireLock(ctx context.Context) (*os.File, error) {
	lockFile, err := sys.AcquireLock(d.cfg.LockPath)
	if err == nil {
		return lockFile, nil
	}

	if !errors.Is(err, sys.ErrLocked) {
		return nil, fmt.Errorf("%w: %v", ErrAlreadyRunning, err)
	}

	if d.socketAlive() {
		return nil, alreadyRunningErr(d.cfg.LockPath)
	}

	d.logger.Warn("daemon lock held by a process that is not serving; retrying briefly",
		log.String("lock", d.cfg.LockPath),
		log.String("socket", d.cfg.SocketPath))

	lockFile, err = sys.AcquireLockWithRetry(ctx, d.cfg.LockPath, d.cfg.LockRetryTimeout, d.cfg.LockRetryInterval)
	if err != nil {
		if errors.Is(err, sys.ErrLocked) {
			hint := sys.LockRecoveryHint(d.cfg.LockPath)
			return nil, fmt.Errorf("%w: lock %q: %s", ErrAlreadyRunning, d.cfg.LockPath, hint)
		}

		return nil, err
	}

	return lockFile, nil
}

// alreadyRunningErr builds ErrAlreadyRunning annotated with the recorded holder pid.
func alreadyRunningErr(lockPath string) error {
	if pid, ok := sys.LockHolderPID(lockPath); ok {
		return fmt.Errorf("%w (held by pid=%d)", ErrAlreadyRunning, pid)
	}

	return ErrAlreadyRunning
}

// Start acquires the non-blocking exclusive flock on [Config.LockPath], binds
// the Unix domain socket at [Config.SocketPath], and begins serving HTTP+SSE
// requests in a background goroutine.
func (d *Daemon) Start(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}

	if d.closed.Load() {
		return errors.New("daemon: server is closed")
	}

	if d.started {
		return nil
	}

	lockFile, err := d.acquireLock(ctx)
	if err != nil {
		return err
	}

	ln, err := sys.ListenIPC(ctx, d.cfg.SocketPath)
	if err != nil {
		_ = sys.ReleaseLock(lockFile)
		return err
	}

	d.lockFile = lockFile
	d.listener = ln
	d.started = true

	go func() {
		err := d.httpServer.Serve(ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			d.serveErrCh <- err
			return
		}
		d.serveErrCh <- nil
	}()

	return nil
}

// Serve starts the daemon (if not already started) and blocks until ctx is
// canceled or a shutdown is requested via `/v1/shutdown` or [Daemon.Close].
func (d *Daemon) Serve(ctx context.Context) error {
	if err := d.Start(ctx); err != nil {
		return err
	}

	select {
	case <-ctx.Done():
		return d.Close(context.Background())
	case <-d.shutdownCh:
		return d.Close(context.Background())
	case err := <-d.serveErrCh:
		_ = d.Close(context.Background())
		return err
	}
}

func (d *Daemon) signalShutdown() {
	d.shutdownOnce.Do(func() {
		close(d.shutdownCh)
	})
}

// Close gracefully shuts down the HTTP server, waits for any in-flight
// background turns to abort, closes all workspace runtimes, the gateway pool,
// and browser OAuth drivers, removes the Unix socket, and releases the lockfile.
// Concurrent calls to Close block until teardown completes and return the same result.
func (d *Daemon) Close(ctx context.Context) error {
	d.signalShutdown()
	d.closeOnce.Do(func() {
		var watchdog *time.Timer
		if d.cfg.OnShutdownTimeout != nil {
			watchdog = time.AfterFunc(8*time.Second, d.cfg.OnShutdownTimeout)
		}

		start := time.Now()

		d.mu.Lock()
		d.closed.Store(true)
		d.runtimes.StopOpening()

		ln := d.listener
		lockFile := d.lockFile
		d.listener = nil
		d.lockFile = nil
		d.mu.Unlock()

		var errs []error

		if ln != nil {
			shutCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			if err := d.httpServer.Shutdown(shutCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errs = append(errs, err, d.httpServer.Close())
			}
			cancel()
			_ = sys.CleanupIPC(d.cfg.SocketPath)
		}

		httpElapsed := time.Since(start)
		subsystemsStart := time.Now()
		closers := [...]func() error{d.runtimes.Stop, d.cfg.GatewayPool.Close, d.auth.Close}
		results := make([]error, len(closers))

		var wg sync.WaitGroup
		for i, closeSubsystem := range closers {
			wg.Go(func() { results[i] = closeSubsystem() })
		}

		wg.Wait()
		errs = append(errs, results...)
		subsystemsElapsed := time.Since(subsystemsStart)
		metricsStart := time.Now()

		// Flush queued metrics before the database is closed.
		if err := d.metricsStore.Close(); err != nil {
			errs = append(errs, err)
		}

		metricsElapsed := time.Since(metricsStart)
		dbStart := time.Now()

		if err := d.db.Close(); err != nil {
			errs = append(errs, err)
		}

		dbElapsed := time.Since(dbStart)

		if lockFile != nil {
			if err := sys.ReleaseLock(lockFile); err != nil {
				errs = append(errs, err)
			}
		}

		if watchdog != nil {
			watchdog.Stop()
		}

		cleanupStart := time.Now()
		errs = append(errs, d.runtimes.Close(), pwsh.CloseWorkers())
		cleanupElapsed := time.Since(cleanupStart)
		d.closeErr = errors.Join(errs...)

		if total := time.Since(start); total > time.Second {
			d.logger.Warn("daemon: slow shutdown",
				log.Duration("http", httpElapsed),
				log.Duration("subsystems", subsystemsElapsed),
				log.Duration("metrics", metricsElapsed),
				log.Duration("db", dbElapsed),
				log.Duration("cleanup", cleanupElapsed),
				log.Duration("total", total),
			)
		}
	})

	return d.closeErr
}

// SystemBackend implementation

func (d *Daemon) Health(_ context.Context) (*api.HealthResponse, error) {
	return &api.HealthResponse{
		PID:        os.Getpid(),
		Version:    version.Get(),
		StartedAt:  d.startedAt,
		Workspaces: d.Workspaces(),
	}, nil
}

func (d *Daemon) Shutdown(_ context.Context) error {
	d.signalShutdown()
	return nil
}

func (d *Daemon) Done() <-chan struct{} {
	return d.shutdownCh
}

// EventBackend implementation

func (d *Daemon) AddSubscriber(
	_ context.Context,
	subscriberID, since string,
	topics ...string,
) (*broker.Subscriber, []string, error) {
	subID := strings.TrimSpace(subscriberID)
	if subID == "" {
		subID = uuid.NewString()
	}

	var cleanTopics []string

	for _, t := range topics {
		t = strings.TrimSpace(t)
		if t != "" {
			cleanTopics = append(cleanTopics, t)
		}
	}

	sub := broker.NewSubscriber(subID)
	if err := d.broker.Add(sub); err != nil {
		return nil, nil, err
	}

	if len(cleanTopics) > 0 {
		if _, err := sub.SubscribeSince(since, cleanTopics...); err != nil {
			d.broker.Remove(sub)
			return nil, nil, err
		}
	}

	return sub, sub.Topics(), nil
}

func (d *Daemon) RemoveSubscriber(sub *broker.Subscriber) {
	if sub != nil {
		d.broker.Remove(sub)
	}
}

func (d *Daemon) Subscribe(_ context.Context, subscriberID, since string, topics ...string) ([]string, error) {
	subID := strings.TrimSpace(subscriberID)
	if subID == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "subscriber ID must not be empty")
	}

	sub, ok := d.broker.Get(subID)
	if !ok {
		return nil, errs.E(errs.NotFound, api.ErrCodeNotFound, "subscriber not found")
	}

	if _, err := sub.SubscribeSince(since, topics...); err != nil {
		return nil, err
	}

	return sub.Topics(), nil
}

func (d *Daemon) Unsubscribe(_ context.Context, subscriberID string, topics ...string) ([]string, error) {
	subID := strings.TrimSpace(subscriberID)
	if subID == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "subscriber ID must not be empty")
	}

	sub, ok := d.broker.Get(subID)
	if !ok {
		return nil, errs.E(errs.NotFound, api.ErrCodeNotFound, "subscriber not found")
	}
	sub.Unsubscribe(topics...)

	return sub.Topics(), nil
}

// FormatEvent converts an internal broker message into a public API event.
// Sessions publish [api.EventPayload] values directly, so this only needs to
// wrap the payload with the message envelope.
func (d *Daemon) FormatEvent(msg broker.Message) (api.Event, error) {
	switch ev := msg.Event.(type) {
	case api.EventPayload:
		return api.Event{
			ID:      msg.ID,
			Type:    api.EventType(ev.EventType()),
			Topic:   msg.Topic,
			Payload: ev,
		}, nil

	default:
		return api.Event{ID: msg.ID}, fmt.Errorf("daemon: unknown broker event type %T", msg.Event)
	}
}
