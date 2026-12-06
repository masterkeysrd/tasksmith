package session_test

import (
	"context"
	"errors"
	"iter"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/journal"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permreview"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandboxcfg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

// askingPermManager always returns a genuine ask so host approvals reach the
// interactive prompt path.
type askingPermManager struct {
	*stateSessionPermissions
	mu        sync.Mutex
	applied   []api.PermissionDecision
	requests  []*api.PermissionRequest
	approvals []permissions.ApprovalSource
}

func newAskingPermManager() *askingPermManager {
	return &askingPermManager{stateSessionPermissions: &stateSessionPermissions{}}
}

func (m *askingPermManager) ApplyDecision(req *api.PermissionRequest, decision api.PermissionDecision) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.applied = append(m.applied, decision)
	m.requests = append(m.requests, req)

	return nil
}

func (m *askingPermManager) RecordApproval(_ *api.PermissionRequest, source permissions.ApprovalSource) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.approvals = append(m.approvals, source)
}

func (m *askingPermManager) recordedApprovals() []permissions.ApprovalSource {
	m.mu.Lock()
	defer m.mu.Unlock()

	return slices.Clone(m.approvals)
}

func (m *askingPermManager) appliedDecisions() []api.PermissionDecision {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]api.PermissionDecision, len(m.applied))
	copy(out, m.applied)

	return out
}

func (m *askingPermManager) Evaluate(plan *tools.Plan) (tools.AccessDecision, *api.PermissionRequest, error) {
	return tools.AccessAsk, &api.PermissionRequest{
		ToolName:   plan.ToolName,
		ToolCallID: "call-" + plan.Target,
		Summary:    plan.Summary,
		Target:     plan.Target,
	}, nil
}

// denyingPermManager silently denies every plan.
type denyingPermManager struct {
	*askingPermManager
}

func newDenyingPermManager() *denyingPermManager {
	return &denyingPermManager{askingPermManager: newAskingPermManager()}
}

func (m *denyingPermManager) Evaluate(*tools.Plan) (tools.AccessDecision, *api.PermissionRequest, error) {
	return tools.AccessDeny, nil, nil
}

// failingApplyPermManager asks, then fails to persist the decision.
type failingApplyPermManager struct {
	*askingPermManager
}

func newFailingApplyPermManager() *failingApplyPermManager {
	return &failingApplyPermManager{askingPermManager: newAskingPermManager()}
}

func (m *failingApplyPermManager) ApplyDecision(*api.PermissionRequest, api.PermissionDecision) error {
	return errors.New("apply boom")
}

// autoAskingPermManager is askingPermManager in auto mode.
type autoAskingPermManager struct {
	*askingPermManager
}

func newAutoAskingPermManager() *autoAskingPermManager {
	return &autoAskingPermManager{askingPermManager: newAskingPermManager()}
}

func (m *autoAskingPermManager) Mode() api.PermissionMode { return api.ModeAuto }

type hostApprovalPerms struct {
	statePermissions
	session permissions.SessionManager
}

func (p hostApprovalPerms) Attach(
	api.PermissionMode,
	api.Permissions,
	func(api.Permissions) error,
) permissions.SessionManager {
	return p.session
}

// observingPublisher wraps testPublisher and controls subscriber presence so
// the interactive() gate can be exercised.
type observingPublisher struct {
	*testPublisher
	mu          sync.Mutex
	subscribers bool
}

func newObservingPublisher(subscribers bool) *observingPublisher {
	return &observingPublisher{
		testPublisher: &testPublisher{},
		subscribers:   subscribers,
	}
}

func (p *observingPublisher) HasSubscribers(string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.subscribers
}

// newHostApprovalSession constructs a Session via session.New with an optional
// custom permission session manager, publisher, and config overrides, returning
// the session alongside the sandbox.Config.OnUnlistedHost callback captured via
// SandboxFactory.
func newHostApprovalSession(
	t *testing.T,
	perm permissions.SessionManager,
	pub *observingPublisher,
	opts ...func(*session.Config),
) (*session.Session, sandbox.HostApprovalFunc) {
	t.Helper()

	if pub == nil {
		pub = newObservingPublisher(true)
	}

	if perm == nil {
		perm = newAskingPermManager()
	}

	ws := newStateWorkspace()
	gw := newFakeGateway()

	var onUnlisted sandbox.HostApprovalFunc

	cfg := session.Config{
		ID:        uuid.NewString(),
		Root:      "/session",
		WorkDir:   ws.RootDir(),
		Workspace: ws,
		Gateway:   func() session.Gateway { return gw },
		Catalog:   quotaTestCatalog(t, ws),
		Timeline:  &stateTimeline{},
		SandboxFactory: func(sbCfg sandbox.Config) (sandbox.Sandbox, error) {
			onUnlisted = sbCfg.OnUnlistedHost
			return stateSandbox{}, nil
		},
		Tasks:       stateTasks{},
		MediaStore:  struct{ session.MediaStore }{},
		Journal:     struct{ journal.Journal }{},
		Harness:     stateHarness{},
		Permissions: hostApprovalPerms{session: perm},
		Publisher:   pub,
		Logger:      log.Default(),
	}

	for _, opt := range opts {
		opt(&cfg)
	}

	userFactory := cfg.SandboxFactory
	cfg.SandboxFactory = func(sbCfg sandbox.Config) (sandbox.Sandbox, error) {
		onUnlisted = sbCfg.OnUnlistedHost
		return userFactory(sbCfg)
	}

	sess := openSession(t, cfg)
	if onUnlisted == nil {
		t.Fatal("SandboxFactory did not receive OnUnlistedHost callback")
	}

	return sess, onUnlisted
}

func permissionRequested(ev broker.Event) (*api.PermissionRequestedEvent, bool) {
	if e, ok := ev.(api.PermissionRequestedEvent); ok {
		return &e, true
	}

	return nil, false
}

func firstPermissionRequested(pub *observingPublisher) *api.PermissionRequestedEvent {
	for _, ev := range pub.recorded() {
		if e, ok := permissionRequested(ev); ok {
			return e
		}
	}

	return nil
}

func publishedRequestID(t *testing.T, pub *observingPublisher) string {
	t.Helper()

	var id string

	testutil.Eventually(t, 2*time.Second, "permission request", func() error {
		for _, ev := range pub.recorded() {
			if e, ok := permissionRequested(ev); ok && len(e.Permissions) > 0 && e.Permissions[0].ID != "" {
				id = e.Permissions[0].ID
				return nil
			}
		}

		return errors.New("no permission request published")
	})

	return id
}

func TestHostApprovalPromptAllowOnce(t *testing.T) {
	pub := newObservingPublisher(true)
	perm := newAskingPermManager()
	sess, onUnlisted := newHostApprovalSession(t, perm, pub)

	type verdict struct {
		allow bool
		err   error
	}

	result := make(chan verdict, 1)

	go func() {
		allow, err := onUnlisted(context.Background(), "api.example.com", 443)
		result <- verdict{allow: allow, err: err}
	}()

	reqID := publishedRequestID(t, pub)

	// While pending, the prompt must be visible to reconnecting clients.
	pending := sess.Clone().PendingPermissions
	if len(pending) != 1 || pending[0].ID != reqID {
		t.Fatalf("Clone PendingPermissions = %+v, want the host prompt", pending)
	}

	dec := api.PermissionDecision{
		RequestID: reqID,
		Kind:      api.DecisionAllowOnce,
	}
	if err := sess.Send(t.Context(), api.SendRequest{Decision: &dec}); err != nil {
		t.Fatalf("Send decision: %v", err)
	}

	select {
	case v := <-result:
		if v.err != nil || !v.allow {
			t.Fatalf("OnUnlistedHost = (%v, %v), want (true, nil)", v.allow, v.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnUnlistedHost did not return after decision")
	}

	applied := perm.appliedDecisions()
	if len(applied) != 1 || applied[0].Kind != api.DecisionAllowOnce {
		t.Fatalf("ApplyDecision calls = %+v, want one AllowOnce", applied)
	}

	if got := perm.recordedApprovals(); !slices.Equal(got, []permissions.ApprovalSource{permissions.ApprovedByUser}) {
		t.Fatalf("recorded approvals = %v, want one user approval", got)
	}

	state := sess.Clone()
	if len(state.PendingPermissions) != 0 {
		t.Fatalf("pending host approvals after resolve = %d, want 0", len(state.PendingPermissions))
	}

	if state.Status != api.StatusIdle {
		t.Fatalf("status after resolve = %s, want idle", state.Status)
	}
}

func TestHostApprovalSingleFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pub := newObservingPublisher(true)
		sess, onUnlisted := newHostApprovalSession(t, newAskingPermManager(), pub)

		const racers = 4

		results := make(chan bool, racers)

		for range racers {
			go func() {
				allow, err := onUnlisted(context.Background(), "shared.example.com", 443)
				if err != nil {
					results <- false
					return
				}

				results <- allow
			}()
		}

		// Wait until every racer is durably blocked: one owner waiting for the
		// user decision and the remaining racers coalesced on flight.done.
		synctest.Wait()

		var reqID string

		prompts := 0

		for _, ev := range pub.recorded() {
			if e, ok := permissionRequested(ev); ok {
				prompts++
				reqID = e.Permissions[0].ID
			}
		}

		if prompts != 1 || reqID == "" {
			t.Fatalf("expected exactly 1 prompt before resolution, got prompts=%d reqID=%q", prompts, reqID)
		}

		dec := api.PermissionDecision{
			RequestID: reqID,
			Kind:      api.DecisionAllowSession,
		}
		if err := sess.Send(t.Context(), api.SendRequest{Decision: &dec}); err != nil {
			t.Fatalf("Send decision: %v", err)
		}

		synctest.Wait()

		for range racers {
			select {
			case ok := <-results:
				if !ok {
					t.Fatal("racer refused despite approval")
				}
			default:
				t.Fatal("racer did not resolve")
			}
		}

		prompts = 0

		for _, ev := range pub.recorded() {
			if _, ok := permissionRequested(ev); ok {
				prompts++
			}
		}

		if prompts != 1 {
			t.Fatalf("single-flight violated: %d prompts for one host", prompts)
		}
	})
}

func TestHostApprovalNonInteractiveRefuses(t *testing.T) {
	pub := newObservingPublisher(false)
	sess, onUnlisted := newHostApprovalSession(t, newAskingPermManager(), pub)

	allow, err := onUnlisted(context.Background(), "quiet.example.com", 443)
	if allow || err == nil {
		t.Fatalf("OnUnlistedHost = (%v, %v), want refusal with error", allow, err)
	}

	if !strings.Contains(err.Error(), "no client is attached") {
		t.Fatalf("error = %v, want no-client-attached refusal", err)
	}

	if pending := len(sess.Clone().PendingPermissions); pending != 0 {
		t.Fatalf("pending approvals = %d, want 0", pending)
	}
}

func TestHostApprovalSilentDeny(t *testing.T) {
	_, onUnlisted := newHostApprovalSession(t, newDenyingPermManager(), nil)

	allow, err := onUnlisted(context.Background(), "blocked.example.com", 443)
	if allow || err != nil {
		t.Fatalf("OnUnlistedHost = (%v, %v), want (false, nil) silent deny", allow, err)
	}
}

func startExecutingTurn(
	t *testing.T,
	perm permissions.SessionManager,
	pub *observingPublisher,
) (*session.Session, sandbox.HostApprovalFunc, func()) {
	t.Helper()

	executing := make(chan struct{})
	release := make(chan struct{})

	sess, onUnlisted := newHostApprovalSession(t, perm, pub, func(cfg *session.Config) {
		cfg.Harness = scriptedHarness{
			stream: func(ctx context.Context, _ harness.Input) iter.Seq2[any, error] {
				return func(yield func(any, error) bool) {
					if !yield(api.CommandStartedEvent{}, nil) {
						return
					}

					close(executing)

					select {
					case <-release:
					case <-ctx.Done():
						yield(nil, ctx.Err())
						return
					}

					yield(harness.Completed{}, nil)
				}
			},
		}
	})

	if err := sess.Send(t.Context(), api.SendRequest{Content: "Start turn"}); err != nil {
		t.Fatalf("Send start: %v", err)
	}

	select {
	case <-executing:
	case <-time.After(2 * time.Second):
		t.Fatal("turn did not enter executing state")
	}

	var releaseOnce sync.Once

	return sess, onUnlisted, func() { releaseOnce.Do(func() { close(release) }) }
}

// TestHostApprovalKeepsTurnRunning proves the mid-turn prompt never clears
// Running, blocks starting a second turn, and restores the executing posture
// once answered.
func TestHostApprovalKeepsTurnRunning(t *testing.T) {
	pub := newObservingPublisher(true)

	sess, onUnlisted, releaseTurn := startExecutingTurn(t, newAskingPermManager(), pub)
	defer releaseTurn()

	result := make(chan error, 1)

	go func() {
		_, err := onUnlisted(context.Background(), "turn.example.com", 443)
		result <- err
	}()

	reqID := publishedRequestID(t, pub)

	state := sess.Clone()
	if !state.Running {
		t.Fatal("Running cleared while host approval pending mid-turn")
	}

	if state.Status != api.StatusWaitingPermission {
		t.Fatalf("status during prompt = %s, want waiting_permission", state.Status)
	}

	if len(state.PendingPermissions) != 1 || state.PendingPermissions[0].ID != reqID {
		t.Fatalf("PendingPermissions = %+v, want host prompt %q", state.PendingPermissions, reqID)
	}

	// A new turn must not start on top of the pending approval.
	if err := sess.Send(t.Context(), api.SendRequest{Compact: &api.CompactRequest{}}); !errors.Is(
		err,
		session.ErrSessionRunning,
	) {
		t.Fatalf("Send compact during mid-turn host approval = %v, want ErrSessionRunning", err)
	}

	dec := api.PermissionDecision{
		RequestID: reqID,
		Kind:      api.DecisionAllowOnce,
	}
	if err := sess.Send(t.Context(), api.SendRequest{Decision: &dec}); err != nil {
		t.Fatalf("Send decision: %v", err)
	}

	if err := <-result; err != nil {
		t.Fatalf("OnUnlistedHost: %v", err)
	}

	state = sess.Clone()
	if !state.Running {
		t.Fatal("Running cleared after resolving a mid-turn approval")
	}

	if state.Status != api.StatusExecuting {
		t.Fatalf("status after resolve = %s, want executing (prompting turn still live)", state.Status)
	}

	releaseTurn()

	if err := sess.Wait(t.Context()); err != nil {
		t.Fatalf("Wait: %v", err)
	}

	if final := sess.Clone(); final.Running || final.Status != api.StatusIdle {
		t.Fatalf("final state = (running=%v, status=%s), want (false, idle)", final.Running, final.Status)
	}
}

// TestHostApprovalSettlesIdleWhenTurnEnded covers the interleaving where the
// prompting turn ends before the user answers: teardown keeps the waiting
// status, and the last approval must settle the session to idle.
func TestHostApprovalSettlesIdleWhenTurnEnded(t *testing.T) {
	pub := newObservingPublisher(true)

	sess, onUnlisted, releaseTurn := startExecutingTurn(t, newAskingPermManager(), pub)
	defer releaseTurn()

	result := make(chan error, 1)

	go func() {
		_, err := onUnlisted(context.Background(), "ended.example.com", 443)
		result <- err
	}()

	reqID := publishedRequestID(t, pub)

	// End the turn before the user answers: teardown preserves waiting status.
	releaseTurn()

	if err := sess.Wait(t.Context()); err != nil {
		t.Fatalf("Wait: %v", err)
	}

	if mid := sess.Clone(); mid.Running || mid.Status != api.StatusWaitingPermission {
		t.Fatalf("mid state = (running=%v, status=%s), want (false, waiting_permission)", mid.Running, mid.Status)
	}

	dec := api.PermissionDecision{
		RequestID: reqID,
		Kind:      api.DecisionReject,
	}
	if err := sess.Send(t.Context(), api.SendRequest{Decision: &dec}); err != nil {
		t.Fatalf("Send decision: %v", err)
	}

	if err := <-result; err != nil {
		t.Fatalf("OnUnlistedHost: %v", err)
	}

	testutil.Eventually(t, time.Second, "approval settles idle", func() error {
		if status := sess.Clone().Status; status != api.StatusIdle {
			return errors.New("status = " + string(status))
		}

		return nil
	})
}

func TestHostApprovalCloseReleasesWaiters(t *testing.T) {
	pub := newObservingPublisher(true)
	sess, onUnlisted := newHostApprovalSession(t, newAskingPermManager(), pub)

	result := make(chan error, 1)

	go func() {
		_, err := onUnlisted(context.Background(), "closing.example.com", 443)
		result <- err
	}()

	publishedRequestID(t, pub)

	_ = sess.Close()

	select {
	case err := <-result:
		if err == nil {
			t.Fatal("OnUnlistedHost returned success after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not release the pending host approval")
	}
}

type grantSettings struct {
	sandboxcfg.Manager
	mu     sync.Mutex
	scopes map[api.PermissionScope]api.SandboxSettings
}

func (s *grantSettings) Get(scope api.PermissionScope) (api.SandboxSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.scopes[scope], nil
}

func (s *grantSettings) Set(scope api.PermissionScope, v api.SandboxSettings) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.scopes[scope] = v

	return nil
}

func (s *grantSettings) Effective() (sandboxcfg.Effective, error) {
	return s.EffectiveFor("")
}

func (s *grantSettings) EffectiveFor(string) (sandboxcfg.Effective, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var eff sandboxcfg.Effective

	proj := s.scopes[api.ScopeProject]
	eff.Network = proj.Network

	if len(eff.Network.AllowedDomains) > 0 && eff.Network.Mode == "" {
		eff.Network.Mode = api.SandboxNetworkAllowlist
	}

	return eff, nil
}

// TestHostApprovalWorkspaceGrantPersists verifies the "Allow for workspace"
// path: the host lands in the project sandbox.json allowedDomains and the
// session policy refresh picks the entry up.
func TestHostApprovalWorkspaceGrantPersists(t *testing.T) {
	mgr := &grantSettings{scopes: make(map[api.PermissionScope]api.SandboxSettings)}
	sb := &recordingSandbox{Sandbox: stateSandbox{}}
	pub := newObservingPublisher(true)
	perm := newAskingPermManager()

	sess, onUnlisted := newHostApprovalSession(t, perm, pub, func(cfg *session.Config) {
		cfg.SandboxSettings = mgr
		cfg.SandboxFactory = func(sandbox.Config) (sandbox.Sandbox, error) {
			return sb, nil
		}
	})

	result := make(chan error, 1)

	go func() {
		_, err := onUnlisted(context.Background(), "grant.example.com", 443)
		result <- err
	}()

	reqID := publishedRequestID(t, pub)

	dec := api.PermissionDecision{
		RequestID: reqID,
		Kind:      api.DecisionAllowSession,
		Scope:     api.ScopeProject,
	}
	if err := sess.Send(t.Context(), api.SendRequest{Decision: &dec}); err != nil {
		t.Fatalf("Send decision: %v", err)
	}

	if err := <-result; err != nil {
		t.Fatalf("OnUnlistedHost: %v", err)
	}

	got, err := mgr.Get(api.ScopeProject)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(got.Network.AllowedDomains, "grant.example.com") {
		t.Fatalf("project sandbox.json allowedDomains = %v, want grant.example.com", got.Network.AllowedDomains)
	}

	if !slices.Contains(sb.policy.AllowedHosts, "grant.example.com") {
		t.Fatalf("refreshed sandbox allowedHosts = %v, want grant.example.com", sb.policy.AllowedHosts)
	}

	// The permission engine must NOT receive the workspace grant (it went to
	// sandbox.json instead), keeping the two stores consistent.
	if applied := perm.appliedDecisions(); len(applied) != 0 {
		t.Fatalf("ApplyDecision calls = %+v, want none for workspace-scope grant", applied)
	}
}

func TestHostApprovalInvalidDecisionSurfaces(t *testing.T) {
	pub := newObservingPublisher(true)
	perm := newFailingApplyPermManager()
	sess, onUnlisted := newHostApprovalSession(t, perm, pub)

	result := make(chan error, 1)

	go func() {
		_, err := onUnlisted(context.Background(), "fail.example.com", 443)
		result <- err
	}()

	reqID := publishedRequestID(t, pub)

	dec := api.PermissionDecision{
		RequestID: reqID,
		Kind:      api.DecisionAllowSession,
	}

	err := sess.Send(t.Context(), api.SendRequest{Decision: &dec})
	if err == nil || !strings.Contains(err.Error(), "apply boom") {
		t.Fatalf("Send decision error = %v, want wrapped ApplyDecision failure", err)
	}

	if proxyErr := <-result; proxyErr == nil || !strings.Contains(proxyErr.Error(), "apply boom") {
		t.Fatalf("proxy callback error = %v, want wrapped ApplyDecision failure", proxyErr)
	}
}

// scriptedReviewer answers every review with a fixed verdict.
type scriptedReviewer struct {
	mu      sync.Mutex
	calls   int
	request []permreview.ReviewRequest
	approve bool
	// gate, when non-nil, blocks the first Review until closed.
	gate     chan struct{}
	gateOnce sync.Once
}

func (r *scriptedReviewer) Review(_ context.Context, req permreview.ReviewRequest) permreview.Result {
	r.mu.Lock()
	r.calls++
	first := r.calls == 1
	r.request = append(r.request, req)
	gate := r.gate
	r.mu.Unlock()

	if first && gate != nil {
		r.gateOnce.Do(func() { <-gate })
	}

	if !r.approve {
		return permreview.Result{
			Verdict:    permreview.VerdictDefer,
			ReasonCode: permreview.ReasonDeferred,
		}
	}

	return permreview.Result{
		Verdict:    permreview.VerdictApproveOnce,
		ReasonCode: permreview.ReasonApproved,
		Receipt: &api.PermissionReview{
			RequestID: req.Request.ID,
			Source:    permreview.DecisionReviewSource,
			Verdict:   string(permreview.VerdictApproveOnce),
			Model:     "fake/decider",
			Threshold: 0.9,
		},
	}
}

func (r *scriptedReviewer) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.calls
}

func TestHostApprovalAutoReviewerApproves(t *testing.T) {
	pub := newObservingPublisher(true)
	perm := newAutoAskingPermManager()
	rev := &scriptedReviewer{approve: true}
	sess, onUnlisted := newHostApprovalSession(t, perm, pub, func(cfg *session.Config) {
		cfg.Reviewer = rev
	})

	allow, err := onUnlisted(context.Background(), "registry.example.com", 443)
	if err != nil || !allow {
		t.Fatalf("OnUnlistedHost = (%v, %v), want (true, nil)", allow, err)
	}

	if rev.count() != 1 {
		t.Fatalf("reviewer calls = %d, want 1", rev.count())
	}

	if ev := firstPermissionRequested(pub); ev != nil {
		t.Fatalf("reviewer approval must not publish PermissionRequestedEvent: %+v", ev)
	}

	state := sess.Clone()
	if len(state.PendingPermissions) != 0 {
		t.Fatalf("pending host approvals after auto-approve = %d, want 0", len(state.PendingPermissions))
	}

	if state.Status == api.StatusWaitingPermission {
		t.Fatal("auto-approve must never flip status to waiting-permission")
	}

	applied := perm.appliedDecisions()
	if len(applied) != 1 || applied[0].Kind != api.DecisionAllowOnce {
		t.Fatalf("ApplyDecision calls = %+v, want one AllowOnce (no rule persisted)", applied)
	}

	wantApprovals := []permissions.ApprovalSource{permissions.ApprovedByReviewer}
	if got := perm.recordedApprovals(); !slices.Equal(got, wantApprovals) {
		t.Fatalf("recorded approvals = %v, want one reviewer approval", got)
	}
}

func TestHostApprovalAutoReviewerDefersPromptsHuman(t *testing.T) {
	pub := newObservingPublisher(true)
	perm := newAutoAskingPermManager()
	sess, onUnlisted := newHostApprovalSession(t, perm, pub, func(cfg *session.Config) {
		cfg.Reviewer = &scriptedReviewer{approve: false}
	})

	type verdict struct {
		allow bool
		err   error
	}

	result := make(chan verdict, 1)

	go func() {
		allow, err := onUnlisted(context.Background(), "exfil.example.com", 443)
		result <- verdict{allow: allow, err: err}
	}()

	reqID := publishedRequestID(t, pub)

	dec := api.PermissionDecision{
		RequestID: reqID,
		Kind:      api.DecisionAllowOnce,
	}
	if err := sess.Send(t.Context(), api.SendRequest{Decision: &dec}); err != nil {
		t.Fatalf("Send decision: %v", err)
	}

	select {
	case v := <-result:
		if v.err != nil || !v.allow {
			t.Fatalf("OnUnlistedHost = (%v, %v), want (true, nil)", v.allow, v.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnUnlistedHost did not return after human decision")
	}
}

func TestHostApprovalAutoBurstSingleFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pub := newObservingPublisher(true)
		perm := newAutoAskingPermManager()
		rev := &scriptedReviewer{
			approve: true,
			gate:    make(chan struct{}),
		}
		sess, onUnlisted := newHostApprovalSession(t, perm, pub, func(cfg *session.Config) {
			cfg.Reviewer = rev
		})

		const burst = 5

		type hostVerdict struct {
			allow bool
			err   error
		}

		results := make(chan hostVerdict, burst)

		for range burst {
			go func() {
				allow, err := onUnlisted(context.Background(), "burst.example.com", 443)
				results <- hostVerdict{allow: allow, err: err}
			}()
		}

		// Wait until the owner is blocked on rev.gate and all burst connections
		// have coalesced onto the shared waiter, and verify State.Clone hides silent reviews.
		synctest.Wait()

		if cloned := sess.Clone().PendingPermissions; len(cloned) != 0 {
			t.Fatalf("State.Clone leaked silent Phase-1 host review into PendingPermissions: %+v", cloned)
		}

		close(rev.gate)
		synctest.Wait()

		for range burst {
			select {
			case v := <-results:
				if v.err != nil || !v.allow {
					t.Fatalf("burst OnUnlistedHost = (%v, %v), want (true, nil)", v.allow, v.err)
				}
			default:
				t.Fatal("burst request did not finish")
			}
		}

		if got := rev.count(); got != 1 {
			t.Fatalf("reviewer calls = %d, want single-flight 1", got)
		}

		if pending := len(sess.Clone().PendingPermissions); pending != 0 {
			t.Fatalf("pending host approvals after burst = %d, want 0", pending)
		}
	})
}

func TestHostApprovalAutoDeferHeadlessRefuses(t *testing.T) {
	pub := newObservingPublisher(false)
	perm := newAutoAskingPermManager()
	sess, onUnlisted := newHostApprovalSession(t, perm, pub, func(cfg *session.Config) {
		cfg.Reviewer = &scriptedReviewer{approve: false}
	})

	allow, err := onUnlisted(context.Background(), "headless.example.com", 443)
	if allow || err == nil {
		t.Fatalf("OnUnlistedHost = (%v, %v), want refusal with error", allow, err)
	}

	if !strings.Contains(err.Error(), "no client is attached") {
		t.Fatalf("error = %v, want no-client refusal", err)
	}

	if pending := len(sess.Clone().PendingPermissions); pending != 0 {
		t.Fatalf("pending host approvals after headless refusal = %d, want 0", pending)
	}
}

func TestHostApprovalAutoCancelDuringReviewNoLatePrompt(t *testing.T) {
	pub := newObservingPublisher(true)
	perm := newAutoAskingPermManager()
	rev := &scriptedReviewer{
		approve: true,
		gate:    make(chan struct{}),
	}
	_, onUnlisted := newHostApprovalSession(t, perm, pub, func(cfg *session.Config) {
		cfg.Reviewer = rev
	})

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)

	go func() {
		_, err := onUnlisted(ctx, "cancel.example.com", 443)
		result <- err
	}()

	testutil.Eventually(t, time.Second, "review started", func() error {
		if rev.count() == 0 {
			return errors.New("no review calls")
		}

		return nil
	})

	cancel()
	close(rev.gate)

	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("OnUnlistedHost err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnUnlistedHost did not exit on cancel")
	}

	if ev := firstPermissionRequested(pub); ev != nil {
		t.Fatalf("canceled review must not publish a late PermissionRequestedEvent: %+v", ev)
	}
}

type metricsRecordingReviewer struct {
	scope scope.Scope
}

func (r *metricsRecordingReviewer) Review(ctx context.Context, req permreview.ReviewRequest) permreview.Result {
	r.scope, _ = scope.From(ctx)

	return permreview.Result{
		Verdict:    permreview.VerdictApproveOnce,
		ReasonCode: permreview.ReasonApproved,
		Receipt: &api.PermissionReview{
			RequestID:     req.Request.ID,
			Source:        permreview.DecisionReviewSource,
			Verdict:       string(permreview.VerdictApproveOnce),
			Model:         "fake/decider",
			DecisionScope: "system",
			Probability:   0.98,
			Threshold:     0.90,
			LatencyMs:     15,
		},
	}
}

func TestHostApprovalAutoReviewScopesMetricsToSession(t *testing.T) {
	pub := newObservingPublisher(true)
	reviewer := &metricsRecordingReviewer{}
	sess, onUnlisted := newHostApprovalSession(t, newAutoAskingPermManager(), pub, func(cfg *session.Config) {
		cfg.Reviewer = reviewer
	})

	// Pass a bare listener context without scope.Scope (matching proxy OnUnlistedHost).
	allow, err := onUnlisted(context.Background(), "registry.npmjs.org", 443)
	if err != nil || !allow {
		t.Fatalf("OnUnlistedHost = (%v, %v), want (true, nil)", allow, err)
	}

	if reviewer.scope.SessionID != sess.ID {
		t.Fatalf("review scope = %+v, want session %q", reviewer.scope, sess.ID)
	}
}
