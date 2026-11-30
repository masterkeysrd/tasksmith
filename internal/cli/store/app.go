package store

import (
	"context"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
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
	s := Use()
	return kites.Use(s.app, selector)
}

// GetApp returns the current AppState snapshot.
func (s *Store) GetApp() AppState {
	return s.app.Get()
}

// SetHeaderMeta updates the version and workspace metadata in AppState.
func (s *Store) SetHeaderMeta(version, workspace string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var branch string
	if info, err := vcs.Inspect(ctx, workspace); err == nil && info.Type != vcs.RepoTypeNone {
		branch = info.Branch
		if info.Detached {
			branch = "HEAD@" + info.Commit[:7]
		}
	}

	s.app.Update(func(state *AppState) {
		state.Version = version
		state.Workspace = workspace
		state.Branch = branch
	})
}

// SetCtrlCPending updates the Ctrl+C exit confirmation state.
func (s *Store) SetCtrlCPending(pending bool) {
	s.app.Update(kites.Bind((*AppState).SetCtrlCPending, pending))
}

func (state *AppState) SetCtrlCPending(pending bool) {
	state.CtrlCPending = pending
}

// RequestExit requests the REPL application to terminate.
func (s *Store) RequestExit() {
	s.app.Update((*AppState).RequestExit)
}

func (state *AppState) RequestExit() {
	state.ExitRequested = true
}

// SetHint updates the status line hint.
func (s *Store) SetHint(hint string) {
	s.app.Update(kites.Bind((*AppState).SetHint, hint))
}

func (state *AppState) SetHint(hint string) {
	state.Hint = hint
}

// UseHint sets the status line hint while hint is non-empty and the calling
// component is mounted, restoring the previous hint when hint clears or the
// component unmounts.
func UseHint(hint string) {
	s := Use()
	kitex.UseLayoutEffectCleanup(func() func() {
		if hint == "" {
			return nil
		}

		prev := s.GetApp().Hint
		s.SetHint(hint)

		return func() {
			if s.GetApp().Hint == hint {
				s.SetHint(prev)
			}
		}
	}, s, hint)
}

// SetDaemonStatus updates the daemon connection status in AppState.
func (s *Store) SetDaemonStatus(status DaemonStatus) {
	s.SetDaemonReconnectState(status, "", 0, time.Time{})
}

func (s *Store) SetDaemonReconnectState(status DaemonStatus, detail string, attempt int, nextRetry time.Time) {
	s.app.Update(func(state *AppState) {
		state.DaemonStatus = status
		state.DaemonStatusDetail = detail
		state.DaemonRetryAttempt = attempt
		state.DaemonNextRetry = nextRetry
	})
}

type DaemonConnectionState struct {
	Status    DaemonStatus
	Detail    string
	Attempt   int
	NextRetry time.Time
}

func UseDaemonConnection() DaemonConnectionState {
	return UseApp(func(s AppState) DaemonConnectionState {
		return DaemonConnectionState{
			Status:    s.DaemonStatus,
			Detail:    s.DaemonStatusDetail,
			Attempt:   s.DaemonRetryAttempt,
			NextRetry: s.DaemonNextRetry,
		}
	})
}

// UseDaemonStatus subscribes a component to AppState.DaemonStatus.
func UseDaemonStatus() DaemonStatus {
	return UseApp(func(s AppState) DaemonStatus {
		return s.DaemonStatus
	})
}

// ResetApp resets AppState to its default values while preserving version, workspace, and branch.
func (s *Store) ResetApp() {
	s.app.Update((*AppState).ResetApp)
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
