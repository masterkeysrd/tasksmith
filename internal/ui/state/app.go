package state

import (
	"context"
	"slices"
	"time"

	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/vcs"
)

var AppCtx = kites.NewContext(AppState{
	Hint:         DefaultHint,
	DaemonStatus: DaemonConnected,
	TipsEnabled:  true,
	CopyOnSelect: api.DefaultCopyOnSelect,
	IconMode:     api.DefaultIconsMode,
	BellMode:     api.DefaultBellMode,
})

func NewApp() *kites.Store[AppState] {
	return kites.Create(AppCtx.Default().Initial())
}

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
	UpdateNotice       string
	DaemonStatus       DaemonStatus
	DaemonStatusDetail string
	DaemonRetryAttempt int
	DaemonNextRetry    time.Time
	OnboardingSeq      uint64
	Onboarding         *OnboardingRequest
	RecalledDraftSeq   uint64
	RecalledDraft      *RecalledDraft
	TipsEnabled        bool
	CopyOnSelect       bool
	CopyNotice         string
	CopyNoticeSeq      uint64
	IconMode           string
	ResolvedIconMode   string
	BellMode           string
	UsingIconFallback  bool
}

// UseApp subscribes a component to a selection from AppState.
func UseApp[U any](selector func(AppState) U) U {
	return kites.UseContext(AppCtx, selector)
}

func (s *AppState) SetCtrlCPending(pending bool) {
	s.CtrlCPending = pending
}

func (s *AppState) RequestExit() {
	s.ExitRequested = true
}

func (s *AppState) SetHint(hint string) {
	s.Hint = hint
}

func (s *AppState) SetUpdateNotice(notice string) {
	s.UpdateNotice = notice
}

// UseHint sets the status line hint while hint is non-empty and the calling
// component is mounted, restoring the previous hint when hint clears or the
// component unmounts.
func UseHint(hint string) {
	appStore := AppCtx.Store()
	kx.UseLayoutEffectCleanup(func() func() {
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

func (s *AppState) ResetApp() {
	*s = AppState{
		Hint:              DefaultHint,
		Version:           s.Version,
		Workspace:         s.Workspace,
		Branch:            s.Branch,
		UpdateNotice:      s.UpdateNotice,
		DaemonStatus:      DaemonConnected,
		OnboardingSeq:     s.OnboardingSeq,
		RecalledDraftSeq:  s.RecalledDraftSeq,
		TipsEnabled:       s.TipsEnabled,
		CopyOnSelect:      s.CopyOnSelect,
		CopyNoticeSeq:     s.CopyNoticeSeq,
		IconMode:          s.IconMode,
		ResolvedIconMode:  s.ResolvedIconMode,
		BellMode:          s.BellMode,
		UsingIconFallback: s.UsingIconFallback,
	}
}

// RecalledDraft holds a queued message or command popped back into the
// composer for editing. Seq makes consecutive recalls of identical content
// distinct so Composer applies each recall once.
type RecalledDraft struct {
	Seq         uint64
	Text        string
	Attachments []api.Attachment
}

func (s *AppState) SetRecalledDraft(text string, attachments []api.Attachment) {
	s.RecalledDraftSeq++
	s.RecalledDraft = &RecalledDraft{
		Seq:         s.RecalledDraftSeq,
		Text:        text,
		Attachments: slices.Clone(attachments),
	}
}

func (s *AppState) ClearRecalledDraft(seq uint64) {
	if s.RecalledDraft != nil && (seq == 0 || s.RecalledDraft.Seq == seq) {
		s.RecalledDraft = nil
	}
}

func (s AppState) SelectRecalledDraft() *RecalledDraft {
	return s.RecalledDraft
}

type OnboardingRequest struct {
	ID         uint64
	Workspace  string
	Status     api.WorkspaceStatus
	IsSetupCmd bool
}

func (s *AppState) StartOnboarding(req OnboardingRequest) {
	s.OnboardingSeq++
	req.ID = s.OnboardingSeq
	s.Onboarding = &req
}

func (s *AppState) CloseOnboarding() {
	s.Onboarding = nil
}

func (s AppState) IsCtrlCPending() bool { return s.CtrlCPending }

func (s AppState) SelectDaemonStatus() DaemonStatus { return s.DaemonStatus }

func (s AppState) SelectTipsEnabled() bool { return s.TipsEnabled }

func (s *AppState) SetTipsEnabled(enabled bool) {
	s.TipsEnabled = enabled
}

// UseTipsEnabled subscribes a component to whether interactive CLI tips are enabled.
func UseTipsEnabled() bool {
	return UseApp(AppState.SelectTipsEnabled)
}

func (s AppState) SelectCopyOnSelect() bool { return s.CopyOnSelect }

func (s *AppState) SetCopyOnSelect(enabled bool) {
	s.CopyOnSelect = enabled
}

// UseCopyOnSelect subscribes a component to whether drag selection copies to the clipboard.
func UseCopyOnSelect() bool {
	return UseApp(AppState.SelectCopyOnSelect)
}

// CopyNoticeState holds a transient clipboard copy confirmation and its
// monotonic sequence number so repeated identical notices re-arm auto-clear.
type CopyNoticeState struct {
	Text string
	Seq  uint64
}

func (s AppState) SelectCopyNotice() CopyNoticeState {
	return CopyNoticeState{
		Text: s.CopyNotice,
		Seq:  s.CopyNoticeSeq,
	}
}

func (s *AppState) SetCopyNotice(text string) {
	s.CopyNoticeSeq++
	s.CopyNotice = text
}

func (s *AppState) ClearCopyNotice(seq uint64) {
	if s.CopyNoticeSeq == seq {
		s.CopyNotice = ""
	}
}

// UseCopyNotice subscribes a component to the transient clipboard copy notice.
func UseCopyNotice() CopyNoticeState {
	return UseApp(AppState.SelectCopyNotice)
}

func (s *AppState) SetIconState(configured, resolved string, usingFallback bool) {
	s.IconMode = configured
	s.ResolvedIconMode = resolved
	s.UsingIconFallback = usingFallback
}

func (s AppState) SelectUsingIconFallback() bool { return s.UsingIconFallback }

// UseUsingIconFallback subscribes a component to whether auto icon detection fell back to unicode.
func UseUsingIconFallback() bool {
	return UseApp(AppState.SelectUsingIconFallback)
}

func (s *AppState) SetBellMode(mode string) {
	if !api.BellMode(mode).Valid() {
		mode = api.DefaultBellMode
	}

	s.BellMode = mode
}

func (s AppState) SelectBellMode() string {
	if api.BellMode(s.BellMode).Valid() {
		return s.BellMode
	}

	return api.DefaultBellMode
}

// UseBellMode subscribes a component to the configured terminal bell mode.
func UseBellMode() string {
	return UseApp(AppState.SelectBellMode)
}

func (s *AppState) SetHeaderMeta(version, workspace, branch string) {
	s.Version = version
	s.Workspace = workspace
	s.Branch = branch
}

func (s *AppState) SetDaemonReconnectState(conn DaemonConnectionState) {
	s.DaemonStatus = conn.Status
	s.DaemonStatusDetail = conn.Detail
	s.DaemonRetryAttempt = conn.Attempt
	s.DaemonNextRetry = conn.NextRetry
}

func (s *AppState) SetDaemonStatus(status DaemonStatus) {
	s.SetDaemonReconnectState(DaemonConnectionState{Status: status})
}

// SetHeaderMeta updates the version and workspace metadata in AppState.
func SetHeaderMeta(store *kites.Store[AppState], version, workspace string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var branch string
	if info, err := vcs.Inspect(ctx, workspace); err == nil && info.Type != vcs.RepoTypeNone {
		branch = info.Branch
		if info.Detached {
			branch = "HEAD@" + info.Commit[:7]
		}
	}

	store.Update(func(state *AppState) { state.SetHeaderMeta(version, workspace, branch) })
}
