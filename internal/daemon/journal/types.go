package journal

import (
	"context"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
)

var (
	ErrInvalidConfig  = errs.E(errs.Invalid, "journal: invalid configuration")
	ErrNotFound       = errs.E(errs.NotFound, "journal: file change journal not found")
	ErrEntryNotFound  = errs.E(errs.NotFound, "journal: journal entry not found")
	ErrBlobNotFound   = errs.E(errs.NotFound, "journal: file snapshot blob not found")
	ErrRevertConflict = errs.E(errs.Conflict, "journal: revert conflict with external changes")
)

// Journal tracks per-session file reads (CAS) and persists file change metadata
// in SQLite paired with content-addressable snapshots in the session's blobsDir.
type Journal interface {
	std.FileTracker

	Changes(ctx context.Context) ([]api.FileChange, error)
	ChangesForPath(ctx context.Context, path string) ([]api.FileChange, error)
	DiffEntry(ctx context.Context, path, entryID string) (string, error)
	RecoverAt(ctx context.Context, fsys sandbox.FS, path, entryID string, before bool) error
	RevertToBaseline(ctx context.Context, fsys sandbox.FS, path string, force bool) error
	RevertSession(ctx context.Context, fsys sandbox.FS, force bool) error
	Delete(ctx context.Context) error
}
