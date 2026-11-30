package store

import (
	"context"
	"fmt"

	"github.com/masterkeysrd/tasksmith/api"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func (s *Store) CurrentThinkingModel(ctx context.Context) (*api.Model, error) {
	c := s.Client()

	state := s.GetSession()
	if state.Session != nil {
		if state.Session.Model != nil {
			return state.Session.Model, nil
		}

		return nil, fmt.Errorf("model capabilities are unavailable")
	}

	preview, err := c.PreviewSession(ctx, api.PreviewSessionRequest{Config: state.Config})
	if err != nil {
		return nil, err
	}

	if preview == nil || preview.Model == nil {
		return nil, fmt.Errorf("model capabilities are unavailable")
	}

	return preview.Model, nil
}

func (s *Store) ApplyThinkingChange(setting *api.ThinkingSetting) {
	s.Stores.Session.Set(func(snapshot uistate.SessionState) uistate.SessionState {
		snapshot.Config.Thinking = setting
		if snapshot.Session != nil {
			updated := *snapshot.Session
			updated.Config = snapshot.Config
			snapshot.Session = &updated
		}
		snapshot.Thinking = uistate.ThinkingDisplay(setting)

		return snapshot
	})

	if setting == nil {
		state := s.GetSession()
		if state.Session != nil {
			s.SetSessionModelInfo(state.Session.Model, nil)
		} else {
			s.updateDraftModel(context.Background(), s.Client(), state.Config)
		}
	}
}

func (s *Store) SetThinking(setting api.ThinkingSetting, command, description string) {
	state := s.GetSession()
	if state.Session != nil && state.Session.ID != "" {
		s.sessMu.Lock()
		c := s.activeClient
		lc := s.ensureLifecycleLocked()
		s.sessMu.Unlock()

		if c == nil {
			return
		}
		lc.goRun(func(ctx context.Context) {
			updated, err := c.UpdateSession(
				ctx,
				state.Session.ID,
				api.UpdateSessionRequest{Config: api.SessionConfig{Thinking: &setting}},
			)
			if err != nil {
				if ctx.Err() == nil {
					s.AppendError("Error", err.Error())
				}

				return
			}

			if ctx.Err() != nil || !s.isActiveLifecycle(lc) {
				return
			}
			s.SetSession(updated)
			s.showSessionDiagnostics(updated, false)
		})

		return
	}
	s.Stores.Session.Set(func(snapshot uistate.SessionState) uistate.SessionState {
		if setting.Type == "default" {
			snapshot.Config.Thinking = nil
		} else {
			value := setting
			snapshot.Config.Thinking = &value
		}

		return snapshot
	})
	s.updateDraftModel(context.Background(), s.Client(), s.GetSession().Config)
	s.AppendCommandOutput(command, description)
}
