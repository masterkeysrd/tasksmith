package controller

import (
	"fmt"
	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func (s *Controller) StartOnboarding(wsPath string, status api.WorkspaceStatus, isSetupCmd bool) {
	s.Slot.Update((*uistate.SlotState).DismissWorkspaceTrust)
	s.App.Update(kites.Bind((*uistate.AppState).StartOnboarding, uistate.OnboardingRequest{
		Workspace:  wsPath,
		Status:     status,
		IsSetupCmd: isSetupCmd,
	}))
}

func (s *Controller) CurrentHeaderData() uistate.HeaderData {
	return uistate.BuildHeaderData(s.App.Get(), s.Workspace.Get(), s.Session.Get())
}

func (s *Controller) AppendTranscript(items ...uistate.TranscriptItem) {
	if len(items) == 0 {
		return
	}
	header := s.CurrentHeaderData()
	s.Transcript.Update(func(t *uistate.TranscriptState) { t.Append(header, items...) })
}

func (s *Controller) FreezeTranscript() {
	s.Transcript.Update(kites.Bind((*uistate.TranscriptState).Freeze, s.CurrentHeaderData()))
}

func (s *Controller) ResetForSessionSwitch() {
	s.Transcript.Update(kites.Bind((*uistate.TranscriptState).ResetForSessionSwitch, s.CurrentHeaderData()))
}

func (s *Controller) AppendHeader(d uistate.HeaderData) {
	s.AppendTranscript(uistate.TranscriptItem{
		ID:   "header",
		Kind: uistate.TranscriptKindHeader,
		Data: d,
	})
}

func (s *Controller) AppendTimelineEntry(e api.TimelineEntry) {
	s.AppendTranscript(uistate.TranscriptItem{
		ID:   e.ID,
		Kind: uistate.TranscriptKindTimeline,
		Data: e,
	})
}

func (s *Controller) AppendMessage(msg uistate.Message) {
	s.AppendTranscript(uistate.TranscriptItem{
		ID:   msg.ID,
		Kind: uistate.TranscriptKindMessage,
		Data: msg,
	})
}

func (s *Controller) AppendNotice(text string) {
	header := s.CurrentHeaderData()
	s.Transcript.Update(func(t *uistate.TranscriptState) { t.AppendNotice(header, text) })
}

func (s *Controller) AppendWarning(text string) {
	s.AppendTranscript(uistate.TranscriptItem{
		Kind: uistate.TranscriptKindNotice,
		Data: uistate.NoticeData{Text: text, Severity: uistate.NoticeSeverityWarning},
	})
}

func (s *Controller) AppendError(title, msg string) {
	header := s.CurrentHeaderData()
	s.Transcript.Update(func(t *uistate.TranscriptState) { t.AppendError(header, title, msg) })
}

func (s *Controller) AppendCommandOutput(cmd, out string) {
	header := s.CurrentHeaderData()
	s.Transcript.Update(func(t *uistate.TranscriptState) { t.AppendCommandOutput(header, cmd, out) })
}

func (s *Controller) AppendOutput(out string) {
	s.AppendTranscript(uistate.TranscriptItem{
		Kind: uistate.TranscriptKindNotice,
		Data: uistate.NoticeData{Text: out},
	})
}

func (s *Controller) AppendContextUsage(d uistate.ContextUsageData) {
	s.AppendTranscript(uistate.TranscriptItem{
		Kind: uistate.TranscriptKindContextUsage,
		Data: d,
	})
}

func (s *Controller) ClearScreen() {
	s.Transcript.Update(kites.Bind((*uistate.TranscriptState).Clear, s.CurrentHeaderData()))
}

func (s *Controller) AppendSkippedPresetAliasNotices(skipped []api.SkippedPresetAlias) {
	for _, alias := range skipped {
		message := fmt.Sprintf("Skipped preset alias %s for %s", alias.Alias, alias.ModelID)
		switch {
		case alias.WorkspaceOverride && alias.Owner != "":
			message += "; WORKSPACE.md already points it to " + alias.Owner +
				". Edit spec.modelAliases in WORKSPACE.md to change it."
		case alias.WorkspaceOverride:
			message += "; it is reserved in WORKSPACE.md. Edit spec.modelAliases there to change it."
		default:
			message += "; it already points to " + alias.Owner +
				". To move it, use the F2 alias editor in /model or /providers."
		}
		s.AppendWarning(message)
	}
}
