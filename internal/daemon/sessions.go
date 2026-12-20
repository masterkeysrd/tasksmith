package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tasks"
)

// SessionBackend implementation

func (d *Daemon) CreateSession(
	ctx context.Context,
	rawWS string,
	req api.CreateSessionRequest,
) (*api.Session, bool, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, false, err
	}

	sess, created, err := rt.CreateSession(ctx, req)
	if err != nil {
		return nil, false, err
	}

	out := session.ToAPISession(sess)

	return &out, created, nil
}

func (d *Daemon) PreviewSession(
	ctx context.Context,
	rawWS string,
	req api.PreviewSessionRequest,
) (*api.SessionPreview, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	cfg, model, diags, hasModel, err := rt.PreviewSession(ctx, req.Config)
	if err != nil {
		return nil, err
	}

	var resolvedModel *api.Model

	if hasModel {
		converted := model.ToAPI()

		var agentThinking *api.ThinkingSetting
		if ag, ok := rt.Workspace().Catalog().GetAgent(cfg.Agent); ok {
			agentThinking = ag.Thinking
		}
		converted.ThinkingDefault = model.EffectiveThinking(cfg.Thinking, agentThinking)
		resolvedModel = &converted
	}

	return &api.SessionPreview{
		Config:      cfg,
		Model:       resolvedModel,
		Diagnostics: diags,
	}, nil
}

func (d *Daemon) ListSessions(ctx context.Context, rawWS string) ([]api.Session, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	return rt.ListSessions(ctx)
}

// LatestSession returns metadata for the workspace's most recently updated
// top-level session without hydrating session runtimes. It returns a nil
// session when the workspace has no sessions.
func (d *Daemon) LatestSession(ctx context.Context, rawWS string) (*api.Session, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	meta, err := rt.LatestSessionMeta(ctx)
	if errors.Is(err, session.ErrSessionNotFound) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	return &meta, nil
}

func (d *Daemon) GetSession(ctx context.Context, rawWS, id string) (*api.Session, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}

	out := session.ToAPISession(sess)

	return &out, nil
}

func (d *Daemon) UpdateSession(
	ctx context.Context,
	rawWS, id string,
	req api.UpdateSessionRequest,
) (*api.Session, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	sess, err := rt.UpdateSession(ctx, id, req)
	if err != nil {
		return nil, err
	}

	out := session.ToAPISession(sess)

	return &out, nil
}

// ForkSession branches a session into a new top-level session seeded with the
// source's conversation.
func (d *Daemon) ForkSession(ctx context.Context, rawWS, id string, req api.ForkSessionRequest) (*api.Session, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	sess, err := rt.ForkSession(ctx, id, req)
	if err != nil {
		return nil, err
	}

	out := session.ToAPISession(sess)

	return &out, nil
}

func (d *Daemon) DeleteSession(ctx context.Context, rawWS, id string) error {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return err
	}

	return rt.DeleteSession(ctx, id)
}

func (d *Daemon) Timeline(ctx context.Context, rawWS, id string) ([]api.TimelineEntry, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}

	entries, err := sess.Timeline.List(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]api.TimelineEntry, len(entries))
	for i, e := range entries {
		apiEntry, err := session.ToAPITimelineEntry(e, sess.MediaPaths())
		if err != nil {
			return nil, err
		}
		out[i] = apiEntry
	}

	return out, nil
}

func (d *Daemon) Send(ctx context.Context, rawWS, id string, req api.SendRequest) error {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return err
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return err
	}

	return sess.Send(ctx, req)
}

func (d *Daemon) UploadMedia(
	ctx context.Context,
	rawWS, id, mimeType, filename string,
	data []byte,
) (*api.Media, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}

	return sess.UploadMedia(ctx, mimeType, filename, data)
}

func (d *Daemon) ListMedia(ctx context.Context, rawWS, id string, opts api.MediaListOptions) (api.MediaList, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return api.MediaList{}, err
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return api.MediaList{}, err
	}

	return sess.ListMedia(opts)
}

func (d *Daemon) ReadMedia(ctx context.Context, rawWS, id, sha256 string) ([]byte, api.MediaItem, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, api.MediaItem{}, err
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return nil, api.MediaItem{}, err
	}

	return sess.ReadMedia(sha256)
}

func (d *Daemon) Cancel(ctx context.Context, rawWS, id string) error {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return err
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return err
	}

	return sess.Cancel(ctx)
}

func (d *Daemon) PopQueue(ctx context.Context, rawWS, id string) ([]api.QueueItem, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	return rt.PopQueue(ctx, id)
}

func (d *Daemon) Changes(ctx context.Context, rawWS, id string) ([]api.FileChange, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}

	return sess.Journal.Changes(ctx)
}

func (d *Daemon) Diff(ctx context.Context, rawWS, id, path, entryID string) (*api.DiffResponse, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	path = strings.TrimSpace(path)
	entryID = strings.TrimSpace(entryID)

	if path == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "path query parameter is required")
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}

	diffText, err := sess.Journal.DiffEntry(ctx, path, entryID)
	if err != nil {
		return nil, err
	}

	return &api.DiffResponse{
		Path:    path,
		EntryID: entryID,
		Diff:    diffText,
	}, nil
}

func (d *Daemon) Revert(ctx context.Context, rawWS, id string, req api.RevertRequest) error {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return err
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return err
	}

	path := strings.TrimSpace(req.Path)
	entryID := strings.TrimSpace(req.EntryID)

	if path != "" && entryID != "" {
		return sess.Journal.RecoverAt(ctx, sess.Sandbox.FS(), path, entryID, req.Before)
	}

	if path != "" {
		return sess.Journal.RevertToBaseline(ctx, sess.Sandbox.FS(), path, req.Force)
	}

	return sess.Journal.RevertSession(ctx, sess.Sandbox.FS(), req.Force)
}

func (d *Daemon) Tasks(ctx context.Context, rawWS, id string) ([]api.Task, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}

	return sess.Tasks.List(), nil
}

func (d *Daemon) KillTask(ctx context.Context, rawWS, id, taskID string) error {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return err
	}

	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return errs.E(errs.Invalid, api.ErrCodeBadRequest, "task ID must not be empty")
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return err
	}

	t, ok := sess.Tasks.Get(taskID)
	if !ok {
		return errs.E(errs.NotFound, api.ErrCodeNotFound, fmt.Sprintf("task %q not found", taskID))
	}

	if err := t.Kill(); err != nil {
		if errors.Is(err, tasks.ErrNotRunning) {
			return errs.E(errs.Conflict, api.ErrCodeConflict, err)
		}

		return err
	}

	return nil
}

func (d *Daemon) StreamTaskOutput(
	ctx context.Context,
	rawWS, id, taskID string,
) (<-chan string, string, func(), error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, "", nil, err
	}

	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, "", nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "task ID must not be empty")
	}

	sess, err := rt.GetSession(ctx, id)
	if err != nil {
		return nil, "", nil, err
	}

	t, ok := sess.Tasks.Get(taskID)
	if !ok {
		return nil, "", nil, errs.E(errs.NotFound, api.ErrCodeNotFound, fmt.Sprintf("task %q not found", taskID))
	}

	ch, initial, cancel := t.SubscribeOutput()

	return ch, initial, cancel, nil
}
