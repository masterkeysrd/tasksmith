package queries

import (
	"context"
	"iter"
	"strings"

	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
)

type sessionsKey struct{}

func UseSessions() wind.Result[[]api.Session] {
	c := controller.Use().Client()
	return useClientQuery(c, sessionsKey{}, true, c.ListSessions)
}

type RenameSession struct{ ID, Title string }

func UseRenameSession() wind.MutationResult[RenameSession] {
	st := controller.Use()
	c := st.Client()

	return useMutation(c, func(ctx context.Context, p RenameSession) (*api.Session, error) {
		return c.UpdateSession(ctx, p.ID, api.UpdateSessionRequest{Title: p.Title})
	}, wind.MutationOptions[RenameSession, *api.Session]{
		OnSuccess: func(s *api.Session, v RenameSession, mc wind.MutationContext) {
			mc.Client.InvalidateQueries(sessionsKey{})

			if active := st.Session.Get().Session; active != nil && active.ID == v.ID {
				st.SetSession(s)
			}
		},
		OnError: func(err error, _ RenameSession, _ wind.MutationContext) {
			st.AppendError("Error renaming session", err.Error())
		},
	})
}

func UseDeleteSession() wind.MutationResult[string] {
	st := controller.Use()
	c := st.Client()

	return useMutation(
		c,
		func(ctx context.Context, id string) (any, error) { return nil, c.DeleteSession(ctx, id) },
		wind.MutationOptions[string, any]{
			OnSuccess: func(_ any, id string, mc wind.MutationContext) {
				mc.Client.InvalidateQueries(sessionsKey{})

				if active := st.Session.Get().Session; active != nil && active.ID == id {
					st.NewDraftSession("")
				}
			},
			OnError: func(err error, _ string, _ wind.MutationContext) {
				st.AppendError("Error deleting session", err.Error())
			},
		},
	)
}

type subagentTimelineKey struct{ sessionID string }

type SubagentDetail struct {
	Session     *api.Session
	Entries     []api.TimelineEntry
	HasTimeline bool
}

func UseSubagentDetail(id string) wind.Result[SubagentDetail] {
	c := controller.Use().Client()

	return useClientQuery(c, subagentTimelineKey{id}, id != "", func(ctx context.Context) (SubagentDetail, error) {
		loaded, err := c.GetSession(ctx, id)
		if err != nil || loaded == nil {
			return SubagentDetail{}, err
		}

		entries, err := c.Timeline(ctx, id)

		return SubagentDetail{
			Session:     loaded,
			Entries:     entries,
			HasTimeline: err == nil,
		}, nil
	})
}

type changeDiffKey struct{ sessionID, path string }

type changesListKey struct{ sessionID string }

func UseChangeDiff(id, path string) wind.Result[string] {
	c := controller.Use().Client()

	return useClientQuery(
		c,
		changeDiffKey{id, path},
		id != "" && path != "",
		func(ctx context.Context) (string, error) { return c.DiffChange(ctx, id, path, "") },
	)
}

func UseChanges(id string) wind.Result[[]api.FileChange] {
	c := controller.Use().Client()

	return useClientQuery(
		c,
		changesListKey{id},
		id != "",
		func(ctx context.Context) ([]api.FileChange, error) { return c.Changes(ctx, id) },
	)
}

func UseRevertChange(id string, done func(error)) wind.MutationResult[string] {
	c := controller.Use().Client()

	return useMutation(c, func(ctx context.Context, path string) (struct{}, error) {
		return struct{}{}, c.Revert(ctx, id, api.RevertRequest{Path: path})
	}, invalidateOnSuccess[string](changesListKey{id}, done))
}

type taskOutputKey struct{ taskID string }

func UseTaskOutput(id string) wind.StreamResult[string] {
	st := controller.Use()

	return wind.UseStream(taskOutputKey{id}, wind.Stream[string, string]{
		Enabled: wind.Some(st.Client() != nil && id != ""),
		Fetch:   func(context.Context) (string, error) { return "", nil },
		Source: func(ctx context.Context, _ string) iter.Seq2[string, error] {
			return st.StreamTaskOutput(ctx, id)
		},
		Reduce: func(output, chunk string) string {
			lines := strings.Split(output+chunk, "\n")
			return strings.Join(lines[max(0, len(lines)-50):], "\n")
		},
		RefetchMode: wind.RefetchReset,
	})
}
