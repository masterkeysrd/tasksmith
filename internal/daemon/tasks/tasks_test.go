package tasks

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
)

func TestKillBeforeRun(t *testing.T) {
	mgr := New(Config{OutputsDir: t.TempDir()})
	defer checkClose(t, mgr)

	task := &Task{Fn: func(context.Context, io.Writer, io.Reader) (int, error) {
		t.Error("workload ran after kill")
		return 0, nil
	}}
	if err := mgr.Add(task); err != nil {
		t.Fatal(err)
	}
	done := task.Done()

	output, _, unsubscribe := task.SubscribeOutput()
	defer unsubscribe()

	if err := task.Kill(); err != nil {
		t.Fatal(err)
	}

	if err := task.Run(t.Context()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run: %v", err)
	}

	select {
	case <-done:
	default:
		t.Fatal("waiter still blocked")
	}

	if _, ok := <-output; ok {
		t.Fatal("output still open")
	}

	if task.Status() != api.TaskStatusCanceled || task.LogPath() != "" {
		t.Fatalf("unexpected snapshot: %+v", task.Snapshot())
	}
}

func TestFastSynchronousCompletion(t *testing.T) {
	var updateCalls []api.Task
	var mu sync.Mutex

	mgr := New(Config{
		OnUpdate: func(s api.Task) {
			mu.Lock()
			updateCalls = append(updateCalls, s)
			mu.Unlock()
		},
	})
	defer checkClose(t, mgr)

	task := &Task{
		Kind:                 "test",
		Title:                "fast task",
		RegisterOnBackground: true,
		Wait:                 time.Second,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			time.Sleep(10 * time.Millisecond)
			_, _ = output.Write([]byte("quick result\n"))

			return 0, nil
		},
	}

	if err := mgr.Add(task); err != nil {
		t.Fatalf("expected nil error on Add, got %v", err)
	}

	err := task.Run(context.Background())
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	if task.Backgrounded() {
		t.Fatalf("expected task not backgrounded")
	}

	if task.Status() != api.TaskStatusCompleted {
		t.Fatalf("expected status %v, got %v", api.TaskStatusCompleted, task.Status())
	}

	if task.ExitCode() != 0 {
		t.Fatalf("expected exit code 0, got %d", task.ExitCode())
	}

	mu.Lock()
	callCount := len(updateCalls)
	mu.Unlock()

	if callCount != 0 {
		t.Fatalf("expected OnUpdate not called for sync completion, got %d calls", callCount)
	}

	if _, ok := mgr.Get(task.ID); ok || task.LogPath() != "" {
		t.Fatal("synchronous foreground task was persisted")
	}

	// List should only return backgrounded tasks
	list := mgr.List()
	if len(list) != 0 {
		t.Fatalf("expected List() to be empty for non-backgrounded task, got %d", len(list))
	}
}

func TestCallerContextCancellationDuringWait(t *testing.T) {
	mgr := New(Config{})
	defer checkClose(t, mgr)

	started := make(chan struct{})
	task := &Task{
		Kind:  "test",
		Title: "hang task",
		Wait:  5 * time.Second,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			close(started)
			<-ctx.Done()

			return 130, ctx.Err()
		},
	}

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		<-started
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	if err := mgr.Add(task); err != nil {
		t.Fatalf("expected nil error on Add, got %v", err)
	}

	err := task.Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	if task.Backgrounded() {
		t.Fatalf("expected task not backgrounded")
	}

	if task.Status() != api.TaskStatusCanceled {
		t.Fatalf("expected status %v, got %v", api.TaskStatusCanceled, task.Status())
	}
}

func TestBackgroundTransitionWhenWaitExpires(t *testing.T) {
	var updates []api.Task
	var mu sync.Mutex

	mgr := New(Config{
		OnUpdate: func(s api.Task) {
			mu.Lock()
			updates = append(updates, s)
			mu.Unlock()
		},
	})
	defer checkClose(t, mgr)

	unblock := make(chan struct{})
	task := &Task{
		Kind:                 "bash",
		Title:                "backgrounded task",
		RegisterOnBackground: true,
		Wait:                 25 * time.Millisecond,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			<-unblock
			_, _ = output.Write([]byte("done\n"))

			return 0, nil
		},
	}

	if err := mgr.Add(task); err != nil {
		t.Fatalf("expected nil error on Add, got %v", err)
	}

	err := task.Run(context.Background())
	if err != nil {
		t.Fatalf("expected nil error on background transition, got %v", err)
	}

	if !task.Backgrounded() {
		t.Fatalf("expected task to be backgrounded")
	}

	// Verify first update was StatusRunning
	mu.Lock()
	if len(updates) < 1 {
		mu.Unlock()
		t.Fatalf("expected at least 1 update, got %d", len(updates))
	}
	first := updates[0]
	mu.Unlock()

	if first.Status != api.TaskStatusRunning {
		t.Fatalf("expected first update status %v, got %v", api.TaskStatusRunning, first.Status)
	}

	if !first.Backgrounded {
		t.Fatalf("expected first update backgrounded true")
	}

	// Unblock task and let it complete
	close(unblock)
	<-task.Done()

	// Wait briefly for completion onUpdate callback
	var last api.Task

	for range 50 {
		mu.Lock()
		if len(updates) >= 2 {
			last = updates[len(updates)-1]
			mu.Unlock()

			break
		}
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}

	if last.Status != api.TaskStatusCompleted {
		t.Fatalf("expected second update status %v, got %v", api.TaskStatusCompleted, last.Status)
	}

	list := mgr.List()
	if len(list) != 1 {
		t.Fatalf("expected 1 task in List(), got %d", len(list))
	}

	if list[0].ID != task.ID {
		t.Fatalf("expected task ID %q, got %q", task.ID, list[0].ID)
	}
}

func TestWriteInputTailAndSubscribeOutput(t *testing.T) {
	tempDir := t.TempDir()

	mgr := New(Config{
		OutputsDir: tempDir,
	})
	defer checkClose(t, mgr)

	inputReceived := make(chan string, 1)
	task := &Task{
		Kind:         "custom",
		Title:        "interactive task",
		Wait:         0, // immediate background
		AcceptsInput: true,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			_, _ = output.Write([]byte("line 1\n"))
			_, _ = output.Write([]byte("line 2\n"))

			buf := make([]byte, 64)

			n, err := stdin.Read(buf)
			if err == nil {
				inputReceived <- string(buf[:n])
				_, _ = output.Write([]byte("received: " + string(buf[:n])))
			}
			_, _ = output.Write([]byte("\nline 3\n"))

			return 0, nil
		},
	}

	if err := mgr.Add(task); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	err := task.Run(context.Background())
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	// Subscribe to output
	chunks, _, unsub := task.SubscribeOutput()
	defer unsub()

	// Feed input directly on task
	if err := task.WriteInput("hello stdin"); err != nil {
		t.Fatalf("WriteInput failed: %v", err)
	}

	select {
	case in := <-inputReceived:
		if in != "hello stdin" {
			t.Fatalf("got stdin %q, want 'hello stdin'", in)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stdin")
	}

	<-task.Done()

	// Drain chunks or read tail
	tail, err := task.Tail(2)
	if err != nil {
		t.Fatalf("Tail failed: %v", err)
	}

	if !strings.Contains(tail, "line 3") {
		t.Fatalf("expected tail to contain 'line 3', got %q", tail)
	}

	// Verify file was written on disk
	logPath := task.LogPath()
	if logPath == "" {
		t.Fatal("expected non-empty logPath")
	}

	fileBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log file failed: %v", err)
	}

	if !strings.Contains(string(fileBytes), "received: hello stdin") {
		t.Fatalf("expected log file to contain input, got %q", string(fileBytes))
	}

	// Verify subscriber channel closes on task completion
	select {
	case <-chunks:
	case <-time.After(time.Second):
		t.Fatal("expected chunks channel to close")
	}
}

func TestWriteInputRejectsTasksWithoutAcceptsInput(t *testing.T) {
	mgr := New(Config{})
	defer func() { _ = mgr.Close() }()

	unblock := make(chan struct{})

	task := &Task{
		Kind:  "custom_tool",
		Title: "fixed stdin tool",
		Wait:  0,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			<-unblock
			return 0, nil
		},
	}
	if err := mgr.Add(task); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	if err := task.Run(context.Background()); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	err := task.WriteInput("ignored")
	if !errors.Is(err, ErrInputUnsupported) {
		t.Fatalf("expected ErrInputUnsupported, got %v", err)
	}
	close(unblock)
	<-task.Done()
}

func TestKillRunningBackgroundTask(t *testing.T) {
	mgr := New(Config{})
	defer checkClose(t, mgr)

	task := &Task{
		Kind:  "bash",
		Title: "infinite task",
		Wait:  10 * time.Millisecond,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			<-ctx.Done()
			return 1, ctx.Err()
		},
	}

	if err := mgr.Add(task); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	if err := task.Run(context.Background()); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	if err := task.Kill(); err != nil {
		t.Fatalf("Kill failed: %v", err)
	}

	<-task.Done()

	if task.Status() != api.TaskStatusCanceled {
		t.Fatalf("expected status %v, got %v", api.TaskStatusCanceled, task.Status())
	}
}

func TestListSorting(t *testing.T) {
	mgr := New(Config{})
	defer checkClose(t, mgr)

	t1 := &Task{
		ID:    "task-b",
		Title: "task B",
		Wait:  0,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			time.Sleep(50 * time.Millisecond)
			return 0, nil
		},
	}
	t2 := &Task{
		ID:    "task-a",
		Title: "task A",
		Wait:  0,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			time.Sleep(50 * time.Millisecond)
			return 0, nil
		},
	}

	if err := mgr.Add(t1); err != nil {
		t.Fatalf("Add t1: %v", err)
	}
	_ = t1.Run(context.Background())
	time.Sleep(5 * time.Millisecond)

	if err := mgr.Add(t2); err != nil {
		t.Fatalf("Add t2: %v", err)
	}
	_ = t2.Run(context.Background())

	list := mgr.List()
	if len(list) != 2 {
		t.Fatalf("expected 2 tasks, got %d", len(list))
	}

	if list[0].ID != "task-b" || list[1].ID != "task-a" {
		t.Fatalf("expected order [task-b, task-a], got [%s, %s]", list[0].ID, list[1].ID)
	}
}

func TestBoundedMemoryAndDiskWrites(t *testing.T) {
	tempDir := t.TempDir()

	mgr := New(Config{
		OutputsDir: tempDir,
	})
	defer checkClose(t, mgr)

	task := &Task{
		Kind:  "test",
		Title: "heavy output",
		Wait:  time.Second,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			// Write 100 KB total in small chunks
			chunk := strings.Repeat("A", 1024) + "\n"
			for range 100 {
				_, _ = output.Write([]byte(chunk))
			}
			_, _ = output.Write([]byte("FINAL_LINE\n"))

			return 0, nil
		},
	}

	if err := mgr.Add(task); err != nil {
		t.Fatalf("Add failed: %v", err)
	}

	if err := task.Run(context.Background()); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	task.mu.Lock()
	bufLen := task.buf.Len()
	task.mu.Unlock()

	if bufLen > MaxLogMemBytes {
		t.Fatalf("task.buf len %d exceeds MaxLogMemBytes %d", bufLen, MaxLogMemBytes)
	}

	tail, err := task.Tail(1)
	if err != nil {
		t.Fatalf("Tail failed: %v", err)
	}

	if !strings.Contains(tail, "FINAL_LINE") {
		t.Fatalf("Tail expected to contain FINAL_LINE, got %q", tail)
	}

	// Verify disk file has all 100 KB since 100 KB < 16 MB
	info, err := os.Stat(task.LogPath())
	if err != nil {
		t.Fatalf("os.Stat: %v", err)
	}

	if info.Size() < 100*1024 {
		t.Fatalf("disk file size %d smaller than expected 100KB", info.Size())
	}
}

func TestBoundedTailWindow(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "log")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	task := &Task{logFile: f, logPath: f.Name()}

	chunk := strings.Repeat("x", MaxLogMemBytes)
	for range 8 {
		if _, err := io.WriteString(task, chunk); err != nil {
			t.Fatal(err)
		}
	}

	done := make(chan struct{})
	go func() {
		defer close(done)

		for range 32 {
			_, _ = task.Write([]byte("x"))
		}
	}()
	tail, err := task.Tail(2)
	<-done

	if err != nil || len(tail) <= MaxLogMemBytes || len(tail) > 4*MaxLogMemBytes {
		t.Fatalf("disk tail size = %d, %v", len(tail), err)
	}
}

func TestTailAfterDiskCap(t *testing.T) {
	store := New(Config{OutputsDir: t.TempDir()})
	defer checkClose(t, store)

	task := &Task{
		Wait: time.Second,
		Fn: func(_ context.Context, output io.Writer, _ io.Reader) (int, error) {
			chunk := []byte(strings.Repeat("a", MaxLogMemBytes))
			for range MaxLogDiskBytes / len(chunk) {
				if _, err := output.Write(chunk); err != nil {
					return 1, err
				}
			}
			_, err := io.WriteString(output, "\nlive suffix\n")

			return 0, err
		},
	}
	if err := store.Add(task); err != nil {
		t.Fatal(err)
	}

	if err := task.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-task.Done()

	tail, err := task.Tail(1)
	if err != nil || tail != "live suffix\n" {
		t.Fatalf("Tail = %q, %v", tail, err)
	}

	_, initial, unsub := task.SubscribeOutput()
	defer unsub()

	if len(initial) > MaxLogMemBytes || !strings.HasSuffix(initial, tail) {
		t.Fatal("subscription did not start with the current rolling window")
	}
}

func TestKillTaskLifecycle(t *testing.T) {
	mgr := New(Config{})
	defer checkClose(t, mgr)

	// 1. Lookup unknown task -> not found
	if _, ok := mgr.Get("missing"); ok {
		t.Fatalf("expected missing task to not be found")
	}

	task := &Task{
		ID:    "t-kill",
		Title: "killable",
		Wait:  0,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			<-ctx.Done()
			return 130, ctx.Err()
		},
	}

	if err := mgr.Add(task); err != nil {
		t.Fatalf("Add: %v", err)
	}

	if err := task.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// 2. Kill running task -> nil
	kTask, ok := mgr.Get("t-kill")
	if !ok {
		t.Fatalf("expected task to be found")
	}

	if err := kTask.Kill(); err != nil {
		t.Fatalf("Kill running task: %v", err)
	}

	<-task.Done()

	if task.Status() != api.TaskStatusCanceled {
		t.Fatalf("expected status %v, got %v", api.TaskStatusCanceled, task.Status())
	}

	// 3. Kill already canceled task -> ErrNotRunning
	if err := kTask.Kill(); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("expected ErrNotRunning on finished task, got %v", err)
	}
}

func TestStandaloneTaskExecution(t *testing.T) {
	// A Task should be runnable directly without Store
	task := &Task{
		Title: "standalone",
		Wait:  time.Second,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			_, err := io.WriteString(output, "standalone output\n")
			return 0, err
		},
	}

	if err := task.Run(context.Background()); err != nil {
		t.Fatalf("standalone Run failed: %v", err)
	}

	if task.ID == "" {
		t.Fatal("expected UUID to be assigned")
	}

	if task.Status() != api.TaskStatusCompleted {
		t.Fatalf("expected status completed, got %v", task.Status())
	}

	tail, err := task.Tail(1)
	if err != nil {
		t.Fatalf("Tail failed: %v", err)
	}

	if !strings.Contains(tail, "standalone output") {
		t.Fatalf("expected output, got %q", tail)
	}
}

func checkClose(t *testing.T, closer io.Closer) {
	t.Helper()

	if err := closer.Close(); err != nil {
		t.Errorf("close %T: %v", closer, err)
	}
}

func TestCloseWaitsForTaskCallback(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})

	mgr := New(Config{
		OnUpdate: func(task api.Task) {
			if task.Status == api.TaskStatusCanceled {
				close(entered)
				<-release
			}
		},
	})

	task := &Task{
		Fn: func(ctx context.Context, _ io.Writer, _ io.Reader) (int, error) {
			<-ctx.Done()
			return -1, ctx.Err()
		},
	}
	if err := mgr.Add(task); err != nil {
		t.Fatal(err)
	}

	if err := task.Run(t.Context()); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- mgr.Close() }()

	<-entered

	select {
	case err := <-done:
		close(release)
		t.Fatalf("close returned before callback finished: %v", err)
	default:
	}

	close(release)

	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestForegroundToBackgroundPreservesFullLogPrefix(t *testing.T) {
	outputsDir := t.TempDir()

	mgr := New(Config{OutputsDir: outputsDir})
	defer checkClose(t, mgr)

	wrote := make(chan struct{})
	release := make(chan struct{})
	prefix := "FIRST-LINE-MARKER\n"
	filler := strings.Repeat("a", MaxLogMemBytes+4096) + "\n"

	task := &Task{
		Wait:                 40 * time.Millisecond,
		RegisterOnBackground: true,
		Fn: func(ctx context.Context, out io.Writer, _ io.Reader) (int, error) {
			_, _ = io.WriteString(out, prefix)
			_, _ = io.WriteString(out, filler)
			close(wrote)

			select {
			case <-release:
			case <-ctx.Done():
				return -1, ctx.Err()
			}
			_, _ = io.WriteString(out, "LAST-LINE-MARKER\n")

			return 0, nil
		},
	}
	if err := mgr.Add(task); err != nil {
		t.Fatal(err)
	}

	if err := task.Run(t.Context()); err != nil {
		t.Fatal(err)
	}

	<-wrote
	close(release)
	<-task.Done()

	snap := task.Snapshot()
	if snap.LogPath == "" {
		t.Fatal("backgrounded task missing log path")
	}

	raw, err := os.ReadFile(snap.LogPath)
	if err != nil {
		t.Fatalf("read background log: %v", err)
	}

	if !strings.HasPrefix(string(raw), prefix) || !strings.HasSuffix(string(raw), "LAST-LINE-MARKER\n") {
		t.Fatalf("background log lost prefix or suffix: len=%d", len(raw))
	}

	// Fast synchronous foreground task exceeding 64 KiB must remove its temporary log on completion.
	fast := &Task{
		Wait:                 time.Second,
		RegisterOnBackground: true,
		Fn: func(_ context.Context, out io.Writer, _ io.Reader) (int, error) {
			_, _ = io.WriteString(out, filler)
			return 0, nil
		},
	}
	if err := mgr.Add(fast); err != nil {
		t.Fatal(err)
	}

	if err := fast.Run(t.Context()); err != nil {
		t.Fatal(err)
	}

	if fast.Snapshot().LogPath != "" {
		t.Fatalf("fast foreground task retained log path %q", fast.Snapshot().LogPath)
	}
}

func TestTailAvoidsTruncatedLeadingLineAndSplitUTF8(t *testing.T) {
	outputsDir := t.TempDir()

	mgr := New(Config{OutputsDir: outputsDir})
	defer checkClose(t, mgr)

	longLine := "START-" + strings.Repeat("x", MaxLogMemBytes+1024) + "-END\n"

	task := &Task{
		Fn: func(_ context.Context, out io.Writer, _ io.Reader) (int, error) {
			_, _ = io.WriteString(out, longLine)
			return 0, nil
		},
	}
	if err := mgr.Add(task); err != nil {
		t.Fatal(err)
	}

	if err := task.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-task.Done()

	got, err := task.Tail(1)
	if err != nil {
		t.Fatal(err)
	}

	if got != longLine {
		t.Fatalf("Tail(1) truncated >64KiB line: got len=%d prefix=%q", len(got), got[:min(len(got), 20)])
	}

	// Exceed the 256 KiB disk seek window with multi-byte UTF-8 characters.
	utf8Task := &Task{
		Fn: func(_ context.Context, out io.Writer, _ io.Reader) (int, error) {
			_, _ = io.WriteString(out, strings.Repeat("✓", 150000)+"\n")
			return 0, nil
		},
	}
	if err := mgr.Add(utf8Task); err != nil {
		t.Fatal(err)
	}

	if err := utf8Task.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-utf8Task.Done()

	utf8Tail, err := utf8Task.Tail(1)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(utf8Tail, "✓") {
		t.Fatalf("Tail split UTF-8 rune at seek boundary: prefix bytes=%x", utf8Tail[:min(len(utf8Tail), 8)])
	}
}

func TestTaskWriteRollingBufferWrapAndZeroSteadyStateAllocs(t *testing.T) {
	task := &Task{ID: "ring-test"}

	var expected bytes.Buffer

	// Write varied chunk sizes crossing the 64 KiB boundary multiple times.
	chunk := make([]byte, 4096)
	for i := range 40 {
		for j := range chunk {
			chunk[j] = byte('a' + (i+j)%26)
		}

		if _, err := task.Write(chunk); err != nil {
			t.Fatalf("Write(%d): %v", i, err)
		}

		expected.Write(chunk)
	}

	wantTail := expected.Bytes()[expected.Len()-MaxLogMemBytes:]
	if got := task.buf.String(); got != string(wantTail) {
		t.Fatalf("rolling buffer mismatch after wrap: len=%d want=%d", len(got), len(wantTail))
	}

	// Verify WriteTo preserves exact chronological order across the wrap boundary.
	var written bytes.Buffer
	if n, err := task.buf.WriteTo(&written); err != nil || n != MaxLogMemBytes {
		t.Fatalf("WriteTo: n=%d err=%v", n, err)
	}

	if !bytes.Equal(written.Bytes(), wantTail) {
		t.Fatal("WriteTo bytes mismatch after wrap")
	}

	// Steady-state writes without subscribers must perform zero heap allocations.
	allocs := testing.AllocsPerRun(50, func() {
		_, _ = task.Write(chunk)
	})
	if allocs != 0 {
		t.Fatalf("steady-state Task.Write allocs = %.1f, want 0", allocs)
	}
}
