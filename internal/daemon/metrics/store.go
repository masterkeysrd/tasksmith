package metrics

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/sqlite"
)

// MigrationScope is the [sqlite.Migrate] scope of the metrics tables.
const MigrationScope = "metrics"

// TimeLayout is the fixed-width UTC layout used for created_at so that text
// ordering is chronological.
const TimeLayout = "2006-01-02T15:04:05.000000000Z"

const (
	queueSize = 4096
	batchSize = 128
)

// ErrClosed is returned by [Store.Record] after [Store.Close].
var ErrClosed = errors.New("metrics: store is closed")

var migrations = []string{`
CREATE TABLE IF NOT EXISTS metrics_records (
    id                TEXT PRIMARY KEY,
    created_at        TEXT NOT NULL,
    kind              TEXT NOT NULL,
    status            TEXT NOT NULL,
    workspace_root    TEXT NOT NULL DEFAULT '',
    session_id        TEXT NOT NULL DEFAULT '',
    parent_session_id TEXT NOT NULL DEFAULT '',
    turn_id           TEXT NOT NULL DEFAULT '',
    message_id        TEXT NOT NULL DEFAULT '',
    agent             TEXT NOT NULL DEFAULT '',
    attrs             TEXT NOT NULL DEFAULT '{}'
);

CREATE INDEX IF NOT EXISTS metrics_records_session   ON metrics_records (session_id, created_at);
CREATE INDEX IF NOT EXISTS metrics_records_parent    ON metrics_records (parent_session_id) ` +
	`WHERE parent_session_id != '';
CREATE INDEX IF NOT EXISTS metrics_records_workspace ON metrics_records (workspace_root, created_at);
CREATE INDEX IF NOT EXISTS metrics_records_kind_time ON metrics_records (kind, created_at);

CREATE TABLE IF NOT EXISTS metrics_measurements (
    record_id TEXT    NOT NULL REFERENCES metrics_records(id) ON DELETE CASCADE,
    metric    TEXT    NOT NULL,
    value     INTEGER NOT NULL,
    PRIMARY KEY (record_id, metric)
);

CREATE INDEX IF NOT EXISTS metrics_measurements_metric ON metrics_measurements (metric);
`, `
CREATE INDEX metrics_records_turn ON metrics_records (turn_id, kind);
DROP INDEX metrics_records_parent;
CREATE INDEX metrics_records_parent ON metrics_records (parent_session_id);
`}

type flushReq struct {
	ack  chan error
	done <-chan struct{}
}

type item struct {
	entry Entry
	flush *flushReq
}

// Store is the asynchronous SQLite [Recorder]. Records are queued in memory
// and written in batched transactions by a background goroutine.
type Store struct {
	db     *sql.DB
	logger log.Interface

	mu     sync.RWMutex
	closed bool
	queue  chan item
	done   chan struct{}
}

var _ Recorder = (*Store)(nil)

// NewStore migrates the metrics schema on db and starts the background writer.
// The caller keeps ownership of db and must call [Store.Close] before closing it.
func NewStore(ctx context.Context, db *sql.DB, logger log.Interface) (*Store, error) {
	if db == nil {
		return nil, sqlite.ErrNilDB
	}

	if err := sqlite.Migrate(ctx, db, MigrationScope, migrations); err != nil {
		return nil, fmt.Errorf("metrics: migrate: %w", err)
	}

	s := &Store{
		db:     db,
		logger: logger.ForComponent("metrics"),
		queue:  make(chan item, queueSize),
		done:   make(chan struct{}),
	}
	go s.run()

	return s, nil
}

// DB returns the underlying database handle.
func (s *Store) DB() *sql.DB { return s.db }

// Record attributes r from the scope in ctx and queues it for writing. It
// never blocks: when the queue is full the record is dropped with a warning.
func (s *Store) Record(ctx context.Context, r Record) error {
	return s.Write(NewEntry(ctx, r))
}

// Write queues an already attributed entry.
func (s *Store) Write(e Entry) error {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.closed {
		return ErrClosed
	}

	select {
	case s.queue <- item{entry: e}:
	default:
		s.logger.Warn("metrics queue full; dropping record", log.String("kind", string(e.Kind)))
	}

	return nil
}

// Flush blocks until every record queued before the call is written.
func (s *Store) Flush(ctx context.Context) error {
	req := &flushReq{
		ack:  make(chan error),
		done: ctx.Done(),
	}
	s.mu.RLock()

	if s.closed {
		s.mu.RUnlock()
		return ErrClosed
	}

	select {
	case s.queue <- item{flush: req}:
		s.mu.RUnlock()
	case <-ctx.Done():
		s.mu.RUnlock()
		return ctx.Err()
	}

	select {
	case err := <-req.ack:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close flushes the queue and stops the writer. It does not close the database.
func (s *Store) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.queue)
	s.mu.Unlock()
	<-s.done

	return nil
}

func (s *Store) run() {
	defer close(s.done)

	var pendingErr error
	var carry *item

	for {
		var first item
		if carry != nil {
			first = *carry
			carry = nil
		} else {
			var ok bool

			first, ok = <-s.queue
			if !ok {
				return
			}
		}

		var batch []Entry

		var flushers []*flushReq
		if first.flush != nil {
			flushers = append(flushers, first.flush)
		} else {
			batch = append(batch, first.entry)
		}

	drain:
		for len(batch) < batchSize {
			select {
			case it, ok := <-s.queue:
				if !ok {
					break drain
				}

				if it.flush != nil {
					flushers = append(flushers, it.flush)
					continue
				}

				if len(flushers) > 0 {
					carry = &it
					break drain
				}
				batch = append(batch, it.entry)
			default:
				break drain
			}
		}

		if err := s.insert(batch); err != nil {
			if pendingErr == nil {
				pendingErr = err
			}
			s.logger.Warn("metrics write failed", log.String("error", err.Error()), log.Int("records", len(batch)))
		}

		if len(flushers) > 0 {
			delivered := false

			for _, f := range flushers {
				select {
				case f.ack <- pendingErr:
					delivered = true
				case <-f.done:
				}
			}

			if delivered {
				pendingErr = nil
			}
		}
	}
}

func (s *Store) insert(batch []Entry) error {
	if len(batch) == 0 {
		return nil
	}
	ctx := context.Background()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	defer func() { _ = tx.Rollback() }()

	recStmt, err := tx.PrepareContext(ctx, `INSERT INTO metrics_records
(id, created_at, kind, status, workspace_root, session_id, parent_session_id, turn_id, message_id, agent, attrs)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}

	mStmt, err := tx.PrepareContext(
		ctx,
		`INSERT OR REPLACE INTO metrics_measurements (record_id, metric, value) VALUES (?, ?, ?)`,
	)
	if err != nil {
		return err
	}

	for _, e := range batch {
		attrs := make(map[string]string, len(e.Attrs))
		for _, a := range e.Attrs {
			attrs[a.Key] = a.Value
		}

		raw, err := json.Marshal(attrs)
		if err != nil {
			return err
		}

		if _, err := recStmt.ExecContext(
			ctx,
			e.ID,
			e.CreatedAt.UTC().Format(TimeLayout),
			string(e.Kind),
			string(e.Status),
			e.WorkspaceRoot,
			e.SessionID,
			e.ParentSessionID,
			e.TurnID,
			e.MessageID,
			e.Agent,
			string(raw),
		); err != nil {
			return err
		}

		for _, m := range e.Measurements {
			if _, err := mStmt.ExecContext(ctx, e.ID, string(m.Metric), m.Value); err != nil {
				return err
			}
		}
	}

	return tx.Commit()
}

func decodeAttrs(raw string) ([]Attr, error) {
	var m map[string]string
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, fmt.Errorf("metrics: decode attrs: %w", err)
	}

	out := make([]Attr, 0, len(m))
	for k, v := range m {
		out = append(out, Attr{Key: k, Value: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })

	return out, nil
}
