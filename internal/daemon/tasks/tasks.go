package tasks

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/memdb"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
)

var (
	ErrTaskNotFound     = errs.E(errs.NotFound, "tasks: task not found")
	ErrNotRunning       = errs.E(errs.Conflict, "tasks: task is not running")
	ErrInputUnsupported = errs.E(errs.Invalid, "tasks: task does not read standard input")
)

const (
	MaxLogDiskBytes = 16 * 1024 * 1024 // 16 MB cap on task log file
	MaxLogMemBytes  = 64 * 1024        // 64 KB rolling window for in-memory buffer
)

// Func is the execution workload of a Task.
// ctx is the task's execution context; output receives combined stdout/stderr; stdin supplies input.
type Func func(ctx context.Context, output io.Writer, stdin io.Reader) (exitCode int, err error)

type Task struct {
	ID      string
	Kind    string
	Title   string
	Command string
	Wait    time.Duration
	Fn      Func
	// AcceptsInput declares that the task's workload consumes its stdin
	// reader interactively, so [Task.WriteInput] may feed it data. Tasks
	// that fix their standard input at launch (a payload, or nothing)
	// leave it false, and WriteInput rejects them instead of writing into
	// a pipe no one reads.
	AcceptsInput         bool
	RegisterOnBackground bool

	mu           sync.Mutex
	status       api.TaskStatus
	exitCode     int
	err          error
	startedAt    time.Time
	finishedAt   time.Time
	logPath      string
	logFile      *os.File
	writtenBytes int64
	logTruncated bool
	buf          bytes.Buffer
	stdinR       *os.File
	stdinW       *os.File
	cancel       context.CancelFunc
	done         chan struct{}
	backgrounded bool
	canceled     bool
	subscribers  map[chan string]struct{}

	owner      *store
	bgCtx      context.Context
	outputsDir string
	onUpdate   func(api.Task)
}

func (t *Task) Snapshot() api.Task {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.snapshotLocked()
}

func (t *Task) snapshotLocked() api.Task {
	var durMs int64

	if !t.startedAt.IsZero() {
		if !t.finishedAt.IsZero() {
			durMs = t.finishedAt.Sub(t.startedAt).Milliseconds()
		} else {
			durMs = time.Since(t.startedAt).Milliseconds()
		}
	}

	var errStr string
	if t.err != nil {
		errStr = t.err.Error()
	}

	status := t.status
	if status == "" {
		status = api.TaskStatusPending
	}

	return api.Task{
		ID:           t.ID,
		Kind:         t.Kind,
		Title:        t.Title,
		Command:      t.Command,
		Status:       status,
		ExitCode:     t.exitCode,
		Error:        errStr,
		LogPath:      t.logPath,
		StartedAt:    t.startedAt,
		FinishedAt:   t.finishedAt,
		DurationMs:   durMs,
		Backgrounded: t.backgrounded,
	}
}

func (t *Task) Status() api.TaskStatus {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.status == "" {
		return api.TaskStatusPending
	}

	return t.status
}

func (t *Task) ExitCode() int {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.exitCode
}

func (t *Task) Err() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.err
}

func (t *Task) Duration() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.startedAt.IsZero() {
		return 0
	}

	if !t.finishedAt.IsZero() {
		return t.finishedAt.Sub(t.startedAt)
	}

	return time.Since(t.startedAt)
}

func (t *Task) LogPath() string {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.logPath
}

func (t *Task) Backgrounded() bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.backgrounded
}

func (t *Task) Done() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.done == nil {
		t.done = make(chan struct{})
	}

	return t.done
}

func (t *Task) Cancel() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cancelLocked()
}

func (t *Task) cancelLocked() {
	switch t.status {
	case "", api.TaskStatusPending:
		t.canceled = true
		t.status = api.TaskStatusCanceled
		t.err = context.Canceled

		t.finishedAt = time.Now().UTC()
		if t.done == nil {
			t.done = make(chan struct{})
		}
		t.closeDoneLocked()
	case api.TaskStatusRunning:
		t.canceled = true
		if t.stdinW != nil {
			_ = t.stdinW.Close()
			t.stdinW = nil
		}
		t.cancel()
	}
}

func (t *Task) closeDoneLocked() {
	for ch := range t.subscribers {
		close(ch)
	}
	clear(t.subscribers)
	close(t.done)
}

func (t *Task) Kill() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.status != "" && t.status != api.TaskStatusPending && t.status != api.TaskStatusRunning {
		return ErrNotRunning
	}
	t.cancelLocked()

	return nil
}

func (t *Task) WriteInput(data string) error {
	t.mu.Lock()
	if t.status != api.TaskStatusRunning || t.stdinW == nil {
		t.mu.Unlock()
		return ErrNotRunning
	}

	if !t.AcceptsInput {
		t.mu.Unlock()
		return fmt.Errorf("%w: task %s (%s)", ErrInputUnsupported, t.ID, t.Kind)
	}
	w := t.stdinW
	t.mu.Unlock()

	_, err := io.WriteString(w, data)

	return err
}

func (t *Task) Tail(maxLines int) (string, error) {
	if maxLines <= 0 {
		maxLines = 100
	}
	t.mu.Lock()
	suffix := t.buf.String()
	path := t.logPath
	useBuffer := path == "" || t.logTruncated || t.writtenBytes <= int64(len(suffix))
	t.mu.Unlock()

	if useBuffer || strings.Count(strings.TrimSuffix(suffix, "\n"), "\n") >= maxLines {
		return tailString(suffix, maxLines), nil
	}

	f, err := os.Open(path)
	if err != nil {
		return tailString(suffix, maxLines), nil
	}
	defer func() { _ = f.Close() }()

	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return "", err
	}
	const window = 4 * MaxLogMemBytes
	n := min(end, window)

	data, err := io.ReadAll(io.NewSectionReader(f, end-n, n))
	if err != nil {
		return "", err
	}

	if end > n {
		if idx := bytes.IndexByte(bytes.TrimSuffix(data, []byte("\n")), '\n'); idx >= 0 {
			data = data[idx+1:]
		} else {
			for len(data) > 0 && !utf8.RuneStart(data[0]) {
				data = data[1:]
			}
		}
	}

	return tailString(string(data), maxLines), nil
}

func tailString(s string, maxLines int) string {
	if s == "" || maxLines <= 0 {
		return s
	}
	hasTrailingNewline := strings.HasSuffix(s, "\n")
	trimmed := strings.TrimSuffix(s, "\n")

	lines := strings.Split(trimmed, "\n")
	if len(lines) <= maxLines {
		return s
	}
	selected := lines[len(lines)-maxLines:]

	res := strings.Join(selected, "\n")
	if hasTrailingNewline {
		res += "\n"
	}

	return res
}

func (t *Task) SubscribeOutput() (<-chan string, string, func()) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.subscribers == nil {
		t.subscribers = make(map[chan string]struct{})
	}

	initial := t.buf.String()

	ch := make(chan string, 100)

	if t.done != nil {
		select {
		case <-t.done:
			close(ch)
			return ch, initial, func() {}
		default:
		}
	}

	t.subscribers[ch] = struct{}{}

	var unsubOnce sync.Once
	unsubscribe := func() {
		unsubOnce.Do(func() {
			t.mu.Lock()
			delete(t.subscribers, ch)
			t.mu.Unlock()
		})
	}

	return ch, initial, unsubscribe
}

func (t *Task) Write(p []byte) (n int, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(p) == 0 {
		return 0, nil
	}

	// Spill to disk before the rolling buffer evicts bytes so a foreground
	// command that later transitions to background never loses its prefix.
	if t.logFile == nil && t.RegisterOnBackground && t.outputsDir != "" && t.buf.Len()+len(p) > MaxLogMemBytes {
		_ = t.openLogLocked()
	}

	// 1. In-memory rolling buffer capped at MaxLogMemBytes (64 KB)
	if len(p) >= MaxLogMemBytes {
		t.buf.Reset()
		t.buf.Write(p[len(p)-MaxLogMemBytes:])
	} else {
		t.buf.Write(p)

		if t.buf.Len() > MaxLogMemBytes {
			overflow := t.buf.Len() - MaxLogMemBytes
			b := t.buf.Bytes()[overflow:]
			trimmed := make([]byte, len(b))
			copy(trimmed, b)
			t.buf.Reset()
			t.buf.Write(trimmed)
		}
	}

	// 2. Disk logging capped at MaxLogDiskBytes (16 MB)
	if t.logFile != nil {
		if t.writtenBytes < MaxLogDiskBytes {
			toWrite := p

			rem := MaxLogDiskBytes - t.writtenBytes
			if int64(len(toWrite)) > rem {
				toWrite = toWrite[:rem]
			}

			if len(toWrite) > 0 {
				nw, _ := t.logFile.Write(toWrite)
				t.writtenBytes += int64(nw)
			}

			if t.writtenBytes >= MaxLogDiskBytes {
				t.logTruncated = true
				_, _ = t.logFile.WriteString("\n[output truncated: exceeded 16MB cap]\n")
			}
		}
	}

	chunk := string(p)

	for ch := range t.subscribers {
		select {
		case ch <- chunk:
		default:
		}
	}

	return len(p), nil
}

func (t *Task) openLogLocked() error {
	if t.outputsDir == "" {
		return nil
	}

	if err := os.MkdirAll(t.outputsDir, 0o755); err != nil {
		return fmt.Errorf("tasks: create outputs dir: %w", err)
	}

	path := filepath.Join(t.outputsDir, t.ID+".log")

	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("tasks: open log file: %w", err)
	}

	n, err := f.Write(t.buf.Bytes())
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("tasks: seed task log: %w", err)
	}

	t.logPath = path
	t.logFile = f
	t.writtenBytes = int64(n)

	return nil
}

func (t *Task) Run(ctx context.Context) error {
	if t == nil || t.Fn == nil {
		return fmt.Errorf("tasks: task and task.Fn must not be nil")
	}
	t.mu.Lock()
	if t.status != "" && t.status != api.TaskStatusPending {
		err := t.err
		t.mu.Unlock()

		if err != nil {
			return err
		}

		return errors.New("tasks: task already started")
	}

	if err := ctx.Err(); err != nil {
		t.mu.Unlock()
		return err
	}

	owner := t.owner
	if owner != nil {
		owner.mu.Lock()
		if owner.closed {
			owner.mu.Unlock()
			t.mu.Unlock()

			return errors.New("tasks: store is closed")
		}

		if t.RegisterOnBackground && t.Wait > 0 {
			owner.foreground[t] = struct{}{}
			defer func() {
				owner.mu.Lock()
				delete(owner.foreground, t)
				owner.mu.Unlock()
			}()
		}
		owner.wg.Add(1)

		owner.mu.Unlock()
		defer owner.wg.Done()
	}

	if t.ID == "" {
		t.ID = uuid.NewString()
	}

	if t.startedAt.IsZero() {
		t.startedAt = time.Now().UTC()
	}

	if t.done == nil {
		t.done = make(chan struct{})
	}
	bgCtx := t.bgCtx

	if !t.RegisterOnBackground || t.Wait <= 0 {
		if err := t.openLogLocked(); err != nil {
			t.mu.Unlock()
			return err
		}
	}

	stdinR, stdinW, pipeErr := os.Pipe()
	if pipeErr != nil {
		if t.logFile != nil {
			_ = t.logFile.Close()
		}
		t.mu.Unlock()

		return fmt.Errorf("tasks: create stdin pipe: %w", pipeErr)
	}

	if bgCtx == nil {
		bgCtx = context.Background()
	}
	taskCtx, taskCancel := context.WithCancel(bgCtx)

	t.stdinR = stdinR
	t.stdinW = stdinW
	t.cancel = taskCancel
	t.status = api.TaskStatusRunning

	if owner != nil {
		owner.wg.Add(1)
	}
	t.mu.Unlock()

	go func() {
		if owner != nil {
			defer owner.wg.Done()
		}

		defer taskCancel()
		exitCode, fnErr := t.Fn(taskCtx, t, stdinR)

		t.mu.Lock()
		if t.stdinW != nil {
			_ = t.stdinW.Close()
			t.stdinW = nil
		}

		if t.stdinR != nil {
			_ = t.stdinR.Close()
			t.stdinR = nil
		}

		if t.logFile != nil {
			_ = t.logFile.Sync()
			_ = t.logFile.Close()
			t.logFile = nil
		}

		if !t.backgrounded && t.RegisterOnBackground && t.logPath != "" {
			_ = os.Remove(t.logPath)
			t.logPath = ""
		}
		t.finishedAt = time.Now().UTC()
		t.exitCode = exitCode
		t.err = fnErr

		switch {
		case t.canceled || (taskCtx.Err() != nil && errors.Is(fnErr, context.Canceled)):
			t.status = api.TaskStatusCanceled
			if t.err == nil {
				t.err = context.Canceled
			}
		case fnErr != nil || exitCode != 0:
			t.status = api.TaskStatusFailed
		default:
			t.status = api.TaskStatusCompleted
		}

		t.closeDoneLocked()
		bg := t.backgrounded
		snap := t.snapshotLocked()
		onUpdate := t.onUpdate
		t.mu.Unlock()

		if bg && onUpdate != nil {
			onUpdate(snap)
		}
	}()

	if t.Wait <= 0 {
		t.mu.Lock()
		t.backgrounded = true
		snap := t.snapshotLocked()
		onUpdate := t.onUpdate
		t.mu.Unlock()

		if onUpdate != nil {
			onUpdate(snap)
		}

		return nil
	}

	timer := time.NewTimer(t.Wait)
	defer timer.Stop()

	select {
	case <-t.Done():
		return t.Err()
	case <-ctx.Done():
		t.Cancel()
		<-t.Done()

		return ctx.Err()
	case <-timer.C:
		var snap api.Task
		shouldUpdate := false

		t.mu.Lock()
		select {
		case <-t.done:
			// Task completed before/when timer fired
		default:
			if t.RegisterOnBackground && owner != nil {
				if t.logFile == nil {
					if err := t.openLogLocked(); err != nil {
						t.cancelLocked()
						t.mu.Unlock()
						<-t.Done()

						return err
					}
				}
				owner.db.Save(t)
			}
			t.backgrounded = true
			snap = t.snapshotLocked()
			shouldUpdate = true
		}
		onUpdate := t.onUpdate
		t.mu.Unlock()

		if shouldUpdate && onUpdate != nil {
			onUpdate(snap)
			return nil
		}

		return t.Err()
	}
}

type Config struct {
	Context    context.Context
	OutputsDir string
	OnUpdate   func(api.Task)
}

// Store manages the background task registry for a session.
type Store interface {
	Add(task *Task) error
	Get(id string) (*Task, bool)
	List() []api.Task
	Close() error
}

type store struct {
	foreground map[*Task]struct{}
	db         *memdb.DB[*Task]
	bgCtx      context.Context
	outputsDir string
	onUpdate   func(api.Task)
	mu         sync.Mutex
	closed     bool
	wg         sync.WaitGroup
}

var _ Store = (*store)(nil)

func New(cfg Config) Store {
	bgCtx := cfg.Context
	if bgCtx == nil {
		bgCtx = context.Background()
	}
	db := memdb.New(func(t *Task) string { return t.ID })

	return &store{
		foreground: make(map[*Task]struct{}),
		db:         db,
		bgCtx:      bgCtx,
		outputsDir: strings.TrimSpace(cfg.OutputsDir),
		onUpdate:   cfg.OnUpdate,
	}
}

func (s *store) Add(task *Task) error {
	if task == nil || task.Fn == nil {
		return errors.New("tasks: task and task.Fn must not be nil")
	}

	task.mu.Lock()
	defer task.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return errors.New("tasks: store is closed")
	}

	if task.owner != nil || task.status != "" {
		return errors.New("tasks: task already registered or started")
	}

	task.owner = s
	if task.ID == "" {
		task.ID = uuid.NewString()
	}

	if task.startedAt.IsZero() {
		task.startedAt = time.Now().UTC()
	}

	if task.done == nil {
		task.done = make(chan struct{})
	}
	task.bgCtx = s.bgCtx
	task.outputsDir = s.outputsDir
	task.onUpdate = s.onUpdate

	if !task.RegisterOnBackground || task.Wait <= 0 {
		s.db.Save(task)
	}

	return nil
}

func (s *store) Get(id string) (*Task, bool) {
	if s == nil || s.db == nil {
		return nil, false
	}

	return s.db.Snapshot().Get(id)
}

func (s *store) List() []api.Task {
	if s == nil || s.db == nil {
		return nil
	}
	all := s.db.Snapshot().All()
	var result []api.Task

	for _, t := range all {
		if t.Backgrounded() {
			result = append(result, t.Snapshot())
		}
	}
	hasNonUUID := false

	for _, t := range result {
		if !uuid.Validate(t.ID) {
			hasNonUUID = true
			break
		}
	}

	if hasNonUUID {
		slices.SortFunc(result, func(a, b api.Task) int {
			if a.StartedAt.Before(b.StartedAt) {
				return -1
			}

			if a.StartedAt.After(b.StartedAt) {
				return 1
			}

			return cmp.Compare(a.ID, b.ID)
		})
	}

	return result
}

func (s *store) Close() error {
	s.mu.Lock()
	s.closed = true

	foreground := make([]*Task, 0, len(s.foreground))
	for t := range s.foreground {
		foreground = append(foreground, t)
	}
	s.mu.Unlock()

	for _, t := range foreground {
		t.Cancel()
	}

	for _, t := range s.db.Snapshot().All() {
		t.Cancel()
	}
	s.wg.Wait()

	return nil
}
