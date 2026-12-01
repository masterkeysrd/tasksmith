package driver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
)

type Sessions struct{ d *Driver }

type SessionOption func(*api.CreateSessionRequest)

func WithTitle(title string) SessionOption {
	return func(r *api.CreateSessionRequest) { r.Title = title }
}

func (s Sessions) Create(t testing.TB, dir string, opts ...SessionOption) (*api.Session, error) {
	var req api.CreateSessionRequest
	for _, opt := range opts {
		opt(&req)
	}

	sess, err := s.d.daemon.cli.WithCWD(dir).CreateSession(t.Context(), req)

	return s.remember(sess, err)
}

func (s Sessions) remember(sess *api.Session, err error) (*api.Session, error) {
	if err == nil {
		s.d.sessionDirs.Store(sess.ID, sess.WorkDir)
	}

	return sess, err
}

func (s Sessions) client(id string) *client.Client {
	if dir, ok := s.d.sessionDirs.Load(id); ok {
		return s.d.daemon.cli.WithCWD(dir.(string))
	}

	return s.d.daemon.cli
}

func (s Sessions) Get(t testing.TB, id string) (*api.Session, error) {
	return s.client(id).GetSession(t.Context(), id)
}

func (s Sessions) List(t testing.TB, dir string) ([]api.Session, error) {
	sessions, err := s.d.daemon.cli.WithCWD(dir).ListSessions(t.Context())
	for _, sess := range sessions {
		s.d.sessionDirs.Store(sess.ID, sess.WorkDir)
	}

	return sessions, err
}

func (s Sessions) Send(t testing.TB, id, prompt string) error {
	return s.client(id).Send(t.Context(), id, api.SendRequest{Content: prompt})
}

func (s Sessions) RespondPermission(t testing.TB, id, requestID string, kind api.DecisionKind) error {
	return s.client(id).Send(t.Context(), id, api.SendRequest{
		Decision: &api.PermissionDecision{RequestID: requestID, Kind: kind},
	})
}

func (s Sessions) Cancel(t testing.TB, id string) error {
	return s.client(id).Cancel(t.Context(), id)
}

func (s Sessions) Fork(t testing.TB, id string, req api.ForkSessionRequest) (*api.Session, error) {
	return s.remember(s.client(id).ForkSession(t.Context(), id, req))
}

type Stream struct {
	events []api.Event
	mu     sync.Mutex
	next   int
	err    error
	notify chan struct{}
	done   chan struct{}
}

func (s Sessions) Watch(t testing.TB, id string) (*Stream, error) {
	ctx, cancel := context.WithCancel(t.Context())
	stream := &Stream{notify: make(chan struct{}, 1), done: make(chan struct{})}
	ready := make(chan struct{})

	go func() {
		defer close(stream.done)

		events := s.client(id).EventsWithReady(ctx, "", "", func(string) { close(ready) }, api.SessionStreamTopic(id))

		for ev, err := range events {
			if err != nil {
				stream.err = err
				return
			}
			s.d.diagnostics.record(ev)
			stream.mu.Lock()
			stream.events = append(stream.events, ev)
			stream.mu.Unlock()

			select {
			case stream.notify <- struct{}{}:
			default:
			}
		}
	}()
	t.Cleanup(func() { cancel(); <-stream.done })

	select {
	case <-ready:
		return stream, nil
	case <-stream.done:
		return nil, errors.Join(io.EOF, stream.err)
	case <-time.After(5 * time.Second):
		return nil, errors.New("SSE subscription timed out")
	}
}

func (s *Stream) Events() []api.Event {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.events)
}

func (s *Stream) NextEvent(t testing.TB) (api.Event, error) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		s.mu.Lock()
		if s.next < len(s.events) {
			ev := s.events[s.next]
			s.next++
			s.mu.Unlock()

			return ev, nil
		}
		s.mu.Unlock()

		select {
		case <-s.notify:
		case <-s.done:
			select {
			case <-s.notify:
				continue
			default:
				return api.Event{}, errors.Join(io.EOF, s.err)
			}
		case <-ctx.Done():
			return api.Event{}, ctx.Err()
		}
	}
}

func (s *Stream) wait(t testing.TB, kind api.EventType) (api.Event, error) {
	for {
		ev, err := s.NextEvent(t)
		if err != nil {
			return ev, err
		}

		if ev.Type == kind {
			return ev, nil
		}

		if ev.Type == api.EventError {
			return ev, fmt.Errorf("session error: %+v", ev.Payload)
		}
	}
}

func (s *Stream) WaitCompleted(t testing.TB) error {
	_, err := s.wait(t, api.EventCompleted)
	return err
}

func (s *Stream) WaitPermission(t testing.TB) (api.PermissionRequestedEvent, error) {
	ev, err := s.wait(t, api.EventPermissionRequested)
	if err != nil {
		return api.PermissionRequestedEvent{}, err
	}

	return ev.Payload.(api.PermissionRequestedEvent), nil
}

func (s *Stream) WaitQuestion(t testing.TB) (api.QuestionRequestedEvent, error) {
	ev, err := s.wait(t, api.EventQuestionRequested)
	if err != nil {
		return api.QuestionRequestedEvent{}, err
	}

	return ev.Payload.(api.QuestionRequestedEvent), nil
}
