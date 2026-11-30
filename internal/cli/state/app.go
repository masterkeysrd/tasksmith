package state

import (
	"context"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/vcs"
)

const (
	// DefaultHint is the standard shortcut hint shown on the status line.
	DefaultHint = "Shift+Tab mode · /help"
	// CtrlCHint is the exit confirmation hint shown when Ctrl+C is first pressed.
	CtrlCHint = "Press Ctrl+C again to exit"
)

// DaemonStatus represents the connection health state between the REPL and Brain Daemon.
type DaemonStatus string

const (
	DaemonConnected    DaemonStatus = "connected"
	DaemonDisconnected DaemonStatus = "disconnected"
	DaemonRestarting   DaemonStatus = "restarting"
)

// AppState holds application UI state for one REPL.
type AppState struct {
	CtrlCPending       bool
	ExitRequested      bool
	Hint               string
	Version            string
	Workspace          string
	Branch             string
	DaemonStatus       DaemonStatus
	DaemonStatusDetail string
	DaemonRetryAttempt int
	DaemonNextRetry    time.Time
	OnboardingSeq      uint64
	Onboarding         *OnboardingRequest
}

// UseApp subscribes a component to a selection from AppState.
func UseApp[U any](selector func(AppState) U) U {
	return kites.UseContext(AppCtx, selector)
}

// GetApp returns the current AppState snapshot.
func (s *Stores) GetApp() AppState {
	return s.App.Get()
}

// SetHeaderMeta updates the version and workspace metadata in AppState.
func (s *Stores) SetHeaderMeta(version, workspace string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var branch string
	if info, err := vcs.Inspect(ctx, workspace); err == nil && info.Type != vcs.RepoTypeNone {
		branch = info.Branch
		if info.Detached {
			branch = "HEAD@" + info.Commit[:7]
		}
	}

	s.App.Update(func(state *AppState) { state.SetHeaderMeta(version, workspace, branch) })
}

// SetCtrlCPending updates the Ctrl+C exit confirmation state.
func (s *Stores) SetCtrlCPending(pending bool) {
	s.App.Update(kites.Bind((*AppState).SetCtrlCPending, pending))
}

func (state *AppState) SetCtrlCPending(pending bool) {
	state.CtrlCPending = pending
}

// RequestExit requests the REPL application to terminate.
func (s *Stores) RequestExit() {
	s.App.Update((*AppState).RequestExit)
}

func (state *AppState) RequestExit() {
	state.ExitRequested = true
}

// SetHint updates the status line hint.
func (s *Stores) SetHint(hint string) {
	s.App.Update(kites.Bind((*AppState).SetHint, hint))
}

func (state *AppState) SetHint(hint string) {
	state.Hint = hint
}

// UseHint sets the status line hint while hint is non-empty and the calling
// component is mounted, restoring the previous hint when hint clears or the
// component unmounts.
func UseHint(hint string) {
	appStore := AppCtx.Store()
	kitex.UseLayoutEffectCleanup(func() func() {
		if hint == "" {
			return nil
		}

		prev := appStore.Get().Hint
		appStore.Update(kites.Bind((*AppState).SetHint, hint))

		return func() {
			if appStore.Get().Hint == hint {
				appStore.Update(kites.Bind((*AppState).SetHint, prev))
			}
		}
	}, appStore, hint)
}

// SetDaemonStatus updates the daemon connection status in AppState.
func (s *Stores) SetDaemonStatus(status DaemonStatus) {
	s.App.Update(kites.Bind((*AppState).SetDaemonStatus, status))
}

func (s *Stores) SetDaemonReconnectState(status DaemonStatus, detail string, attempt int, nextRetry time.Time) {
	s.App.Update(func(state *AppState) { state.SetDaemonReconnectState(status, detail, attempt, nextRetry) })
}

type DaemonConnectionState struct {
	Status    DaemonStatus
	Detail    string
	Attempt   int
	NextRetry time.Time
}

func UseDaemonConnection() DaemonConnectionState {
	return UseApp(AppState.DaemonConnection)
}

func (s AppState) DaemonConnection() DaemonConnectionState {
	return DaemonConnectionState{
		Status:    s.DaemonStatus,
		Detail:    s.DaemonStatusDetail,
		Attempt:   s.DaemonRetryAttempt,
		NextRetry: s.DaemonNextRetry,
	}
}

// UseDaemonStatus subscribes a component to AppState.DaemonStatus.
func UseDaemonStatus() DaemonStatus {
	return UseApp(AppState.SelectDaemonStatus)
}

// ResetApp resets AppState to its default values while preserving version, workspace, and branch.
func (s *Stores) ResetApp() {
	s.App.Update((*AppState).ResetApp)
}

func (state *AppState) ResetApp() {
	*state = AppState{
		Hint:          DefaultHint,
		Version:       state.Version,
		Workspace:     state.Workspace,
		Branch:        state.Branch,
		DaemonStatus:  DaemonConnected,
		OnboardingSeq: state.OnboardingSeq,
	}
}

type OnboardingRequest struct {
	ID         uint64
	Workspace  string
	Status     api.WorkspaceStatus
	IsSetupCmd bool
}

func (state *AppState) StartOnboarding(req OnboardingRequest) {
	state.OnboardingSeq++
	req.ID = state.OnboardingSeq
	state.Onboarding = &req
}

func (state *AppState) CloseOnboarding() {
	state.Onboarding = nil
}

func (s AppState) IsCtrlCPending() bool { return s.CtrlCPending }

func (s AppState) SelectDaemonStatus() DaemonStatus { return s.DaemonStatus }

func (state *AppState) SetHeaderMeta(version, workspace, branch string) {
	state.Version = version
	state.Workspace = workspace
	state.Branch = branch
}

func (state *AppState) SetDaemonReconnectState(status DaemonStatus, detail string, attempt int, nextRetry time.Time) {
	state.DaemonStatus = status
	state.DaemonStatusDetail = detail
	state.DaemonRetryAttempt = attempt
	state.DaemonNextRetry = nextRetry
}

func (s *AppState) SetDaemonStatus(status DaemonStatus) {
	s.SetDaemonReconnectState(status, "", 0, time.Time{})
}
