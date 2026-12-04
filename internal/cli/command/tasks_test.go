package command

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/backend"
	"github.com/masterkeysrd/kite/backend/mock"
	"github.com/masterkeysrd/kite/extras/kites"
	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func renderNode(t *testing.T, st *controller.Controller, node kx.Node) string {
	t.Helper()
	return testutils.Render(t, controller.Provider(st, node), 100, 24)
}

func TestTasksBrowserEmptyAndToggle(t *testing.T) {
	st := testStore(t)

	// 1. When no tasks at all
	got := renderNode(t, st, TasksBrowser.Props(SlotProps{SlotID: "slot-1"}))
	if !strings.Contains(got, "Background Tasks") || !strings.Contains(got, "No background tasks.") {
		t.Fatalf("expected empty background tasks message, got %q", got)
	}

	// 2. When only completed tasks exist (none running)
	st.Session.Update(kites.Bind((*uistate.SessionState).UpsertTask, api.Task{
		ID:         "t-1",
		Command:    "make build",
		Status:     api.TaskStatusCompleted,
		StartedAt:  time.Now(),
		FinishedAt: time.Now(),
	}))

	got = renderNode(t, st, TasksBrowser.Props(SlotProps{SlotID: "slot-1"}))
	if !strings.Contains(got, "No running background tasks.") {
		t.Fatalf("expected 'No running background tasks.' message, got %q", got)
	}

	// 3. When running task exists
	st.Session.Update(kites.Bind((*uistate.SessionState).UpsertTask, api.Task{
		ID:        "t-2",
		Title:     "Dev Server",
		Command:   "go run main.go",
		Status:    api.TaskStatusRunning,
		StartedAt: time.Now(),
	}))

	got = renderNode(t, st, TasksBrowser.Props(SlotProps{SlotID: "slot-1"}))
	if !strings.Contains(got, "Dev Server") || !strings.Contains(got, "go run main.go") {
		t.Fatalf("expected running task in picker, got %q", got)
	}
}

func TestTasksBrowserKillCompletedTaskNotice(t *testing.T) {
	st := testStore(t)

	st.Session.Update(kites.Bind((*uistate.SessionState).UpsertTask, api.Task{
		ID:         "t-1",
		Command:    "make build",
		Status:     api.TaskStatusCompleted,
		StartedAt:  time.Now(),
		FinishedAt: time.Now(),
	}))
	st.Session.Update(kites.Bind((*uistate.SessionState).UpsertTask, api.Task{
		ID:        "t-2",
		Command:   "npm run dev",
		Status:    api.TaskStatusRunning,
		StartedAt: time.Now(),
	}))

	b := mock.New(100, 24)
	app := TasksBrowser.Props(SlotProps{SlotID: "slot-1"})

	inst, err := trail.New(controller.Provider(st, app), trail.WithBackend(b))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	defer inst.Unmount()
	inst.Frame()

	out := testutils.SurfaceTextKeepBlanks(b)
	if !strings.Contains(out, "npm run dev") {
		t.Fatalf("expected running task t-2: %s", out)
	}

	// Press 'a' to toggle show all (to see completed tasks)
	inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Code: 'a', Text: "a"})
	inst.Frame()

	out = testutils.SurfaceTextKeepBlanks(b)
	if !strings.Contains(out, "make build") {
		t.Fatalf("expected make build in all tasks: %s", out)
	}

	// Selected task is t-1 (first item: make build, completed).
	// Press 'x' on completed task.
	inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Code: 'x', Text: "x"})
	inst.Frame()

	out = testutils.SurfaceTextKeepBlanks(b)
	if !strings.Contains(out, "Task is already completed.") {
		t.Fatalf("expected 'Task is already completed.' notice: %s", out)
	}

	// Press down to clear notice
	inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyDown})
	inst.Frame()

	out = testutils.SurfaceTextKeepBlanks(b)
	if strings.Contains(out, "Task is already completed.") {
		t.Fatalf("expected notice to be cleared after down: %s", out)
	}

	// Now on t-2 (running task), press 'x'
	inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Code: 'x', Text: "x"})
	inst.Frame()

	out = testutils.SurfaceTextKeepBlanks(b)
	if !strings.Contains(out, "Kill background task") {
		t.Fatalf("expected confirm prompt for running task: %s", out)
	}
}

func TestTaskOutputViewerKillCompletedNotice(t *testing.T) {
	st := testStore(t)

	task := api.Task{
		ID:         "t-finished",
		Command:    "echo done",
		Status:     api.TaskStatusCompleted,
		StartedAt:  time.Now(),
		FinishedAt: time.Now(),
	}

	viewer := TaskOutputViewer.Props(TaskOutputViewerProps{Task: task})
	inst := testutils.NewApp(t, controller.Provider(st, viewer), 100, 24)
	b := inst.Backend

	out := testutils.SurfaceTextKeepBlanks(b)
	if strings.Contains(out, "Task is already completed.") {
		t.Fatalf("notice should not be visible initially")
	}

	// Press 'x'
	inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Code: 'x', Text: "x"})
	inst.Frame()

	out = testutils.SurfaceTextKeepBlanks(b)
	if !strings.Contains(out, "Task is already completed.") {
		t.Fatalf("expected notice after pressing x: %s", out)
	}

	// Press any key (e.g. space) to clear
	inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeySpace, Text: " "})
	inst.Frame()

	out = testutils.SurfaceTextKeepBlanks(b)
	if strings.Contains(out, "Task is already completed.") {
		t.Fatalf("expected notice cleared: %s", out)
	}
}

func TestTaskOutputViewerEmptyStream(t *testing.T) {
	finish := make(chan struct{})
	transport := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-finish:
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
	})

	c, err := client.New("test.sock",
		client.WithCWD(t.TempDir()),
		client.WithHTTPClient(&http.Client{Transport: transport}),
	)
	if err != nil {
		t.Fatal(err)
	}

	st := controller.New()
	t.Cleanup(st.Close)
	st.SetClient(c)
	st.SetSession(&api.Session{ID: "session"})
	viewer := TaskOutputViewer.Props(TaskOutputViewerProps{Task: api.Task{ID: "empty"}})
	app := testutils.NewApp(t, controller.Provider(st, viewer), 100, 24)

	if out := app.Text(); !strings.Contains(out, "Waiting for output...") {
		t.Fatalf("expected waiting for output before EOF: %s", out)
	}

	close(finish)
	app.WaitFor(func(text string) bool { return strings.Contains(text, "(no output)") })
}

func TestTasksBrowserViewerStaysOpenWhenTaskCompletes(t *testing.T) {
	st := testStore(t)

	task := api.Task{
		ID:        "t-live",
		Title:     "Build Job",
		Command:   "go build .",
		Status:    api.TaskStatusRunning,
		StartedAt: time.Now(),
	}
	st.Session.Update(kites.Bind((*uistate.SessionState).UpsertTask, task))

	inst := testutils.NewApp(t, controller.Provider(st, TasksBrowser.Props(SlotProps{SlotID: "slot-1"})), 100, 24)
	b := inst.Backend

	press := func(k key.Key) string {
		t.Helper()
		inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: k})
		inst.Frame()

		return testutils.SurfaceTextKeepBlanks(b)
	}

	out := testutils.SurfaceTextKeepBlanks(b)
	if !strings.Contains(out, "Build Job") {
		t.Fatalf("expected running task in list: %s", out)
	}

	// Press enter to view output
	out = press(key.Key{Code: key.KeyEnter})
	if !strings.Contains(out, "Build Job (running):") {
		t.Fatalf("expected TaskOutputViewer to open: %s", out)
	}

	// Task completes in the background (visibleTasks becomes empty since showAll is false)
	task.Status = api.TaskStatusCompleted
	task.FinishedAt = time.Now()
	st.Session.Update(kites.Bind((*uistate.SessionState).UpsertTask, task))
	inst.Frame()

	out = testutils.SurfaceTextKeepBlanks(b)
	if !strings.Contains(out, "Build Job (completed):") {
		t.Fatalf("expected TaskOutputViewer to stay open when task finishes: %s", out)
	}

	if strings.Contains(out, "No running background tasks.") {
		t.Fatalf("expected empty tasks view not to preempt viewer: %s", out)
	}

	// Press esc to return to tasks list
	out = press(key.Key{Code: key.KeyEscape})
	if !strings.Contains(out, "No running background tasks.") {
		t.Fatalf("expected empty view after esc: %s", out)
	}
}
