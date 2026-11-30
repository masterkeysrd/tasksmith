package store

import (
	"github.com/masterkeysrd/tasksmith/api"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func (s *Store) CurrentHeaderData() uistate.HeaderData {
	return s.Stores.CurrentHeaderData()
}

func (s *Store) GetTranscript() uistate.TranscriptState {
	return s.Stores.GetTranscript()
}

func (s *Store) AppendTranscript(items ...uistate.TranscriptItem) {
	s.Stores.AppendTranscript(items...)
}

func (s *Store) FreezeTranscript() {
	s.Stores.FreezeTranscript()
}

func (s *Store) ResetToDraft() {
	s.Stores.ResetToDraft()
}

func (s *Store) ResetForSessionSwitch() {
	s.Stores.ResetForSessionSwitch()
}

func (s *Store) AppendHeader(d uistate.HeaderData) {
	s.Stores.AppendHeader(d)
}

func (s *Store) AppendTimelineEntry(e api.TimelineEntry) {
	s.Stores.AppendTimelineEntry(e)
}

func (s *Store) AppendMessage(msg uistate.Message) {
	s.Stores.AppendMessage(msg)
}

func (s *Store) AppendNotice(text string) {
	s.Stores.AppendNotice(text)
}

func (s *Store) AppendWarning(text string) {
	s.Stores.AppendWarning(text)
}

func (s *Store) AppendError(title, msg string) {
	s.Stores.AppendError(title, msg)
}

func (s *Store) AppendCommandOutput(cmd, out string) {
	s.Stores.AppendCommandOutput(cmd, out)
}

func (s *Store) AppendOutput(out string) {
	s.Stores.AppendOutput(out)
}

func (s *Store) AppendContextUsage(d uistate.ContextUsageData) {
	s.Stores.AppendContextUsage(d)
}

func (s *Store) ResetTranscript(initial ...uistate.TranscriptItem) {
	s.Stores.ResetTranscript(initial...)
}

func (s *Store) ClearScreen() {
	s.Stores.ClearScreen()
}

func (s *Store) ClearTranscript() {
	s.Stores.ClearTranscript()
}
