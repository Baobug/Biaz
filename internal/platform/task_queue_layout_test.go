package platform

import (
	"database/sql"
	"encoding/json"
	"testing"
)

func saveLayout(t *testing.T, s *Store, stages ...[]string) TaskQueueState {
	t.Helper()
	h := testHandler(t, s)
	q, err := s.TaskQueue()
	if err != nil {
		t.Fatal(err)
	}
	input, _ := json.Marshal(map[string]any{"revision": q.Revision, "stages": stages})
	w := call(h, "PUT", "/api/queue/tasks/layout", string(input))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if err = json.Unmarshal(w.Body.Bytes(), &q); err != nil {
		t.Fatal(err)
	}
	return q
}

func TestQueueLayoutMergeExtractAndExplicitDispatchPersist(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	p := testProject(t, s)
	a, b, c := queuePlanTask(t, s, p, "a", "backend"), queuePlanTask(t, s, p, "b", "backend"), queuePlanTask(t, s, p, "a", "backend")
	q := saveLayout(t, s, []string{a.ID, b.ID}, []string{c.ID})
	if !q.DispatchPaused || !q.LayoutSupported || len(q.Running) != 0 || len(q.Waiting) != 3 {
		t.Fatal("editing started tasks", q)
	}
	if q.Waiting[0].TaskSummary == nil || q.Waiting[0].TaskSummary.Goal != a.Goal {
		t.Fatal("task summary missing", q.Waiting)
	}
	q = saveLayout(t, s, []string{b.ID}, []string{a.ID}, []string{c.ID})
	s.Close()
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q, _ = s.TaskQueue()
	if !q.DispatchPaused || len(q.Running) != 0 {
		t.Fatal("restart dispatched held queue", q)
	}
	q, err = s.SetQueueDispatch(q.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Running) != 1 || q.Running[0].TaskID != b.ID {
		t.Fatal("extracted order not applied", q)
	}
}

func TestQueueLayoutCanRearrangePendingStageWithoutMutatingRunningGroup(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	a, b, c, d := queuePlanTask(t, s, p, "a", "backend"), queuePlanTask(t, s, p, "b", "backend"), queuePlanTask(t, s, p, "c", "backend"), queuePlanTask(t, s, p, "d", "backend")
	applyPlan(t, s, "mixed", []string{a.ID, b.ID}, []string{c.ID, d.ID})
	before, _ := s.Task(a.ID)
	q := saveLayout(t, s, []string{d.ID}, []string{c.ID})
	if len(q.Running) != 2 || !q.DispatchPaused {
		t.Fatal("editing interrupted active tasks", q)
	}
	after, _ := s.Task(a.ID)
	if *before.Scheduling != *after.Scheduling || after.Status != "running" {
		t.Fatal("active plan was rewritten")
	}
	if q.Waiting[0].TaskID != d.ID || q.Waiting[1].TaskID != c.ID {
		t.Fatal(q.Waiting)
	}
}

func TestQueueLayoutRejectsConflictMissingTasksAndStaleRevisionAtomically(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	a, b := queuePlanTask(t, s, p, "same", "backend"), queuePlanTask(t, s, p, "same", "backend")
	q := saveLayout(t, s, []string{a.ID}, []string{b.ID})
	h := testHandler(t, s)
	for _, stages := range [][][]string{{{a.ID, b.ID}}, {{a.ID}}} {
		body, _ := json.Marshal(map[string]any{"revision": q.Revision, "stages": stages})
		w := call(h, "PUT", "/api/queue/tasks/layout", string(body))
		if w.Code < 400 {
			t.Fatal("invalid layout accepted", w.Body.String())
		}
		current, _ := s.TaskQueue()
		if current.Revision != q.Revision || len(current.Waiting) != 2 {
			t.Fatal("rejected layout changed queue", current)
		}
	}
	if _, err := s.SetQueueDispatch(q.Revision-1, false); err == nil {
		t.Fatal("stale dispatch admitted")
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		s.runtimeActive = map[string]runtimeReservation{"exiting": {TaskID: a.ID, DeviceSerial: a.DeviceSerial}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	current, _ := s.TaskQueue()
	if len(current.Running) != 1 || current.Running[0].TaskID != a.ID {
		t.Fatal("exiting worker exposed as movable", current)
	}
}

func TestQueueLayoutHTTPStartAndHoldDoNotCancelRunningTasks(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	a, b := queuePlanTask(t, s, p, "a", "backend"), queuePlanTask(t, s, p, "b", "backend")
	q := saveLayout(t, s, []string{a.ID, b.ID})
	h := testHandler(t, s)
	for _, action := range []string{"hold", "start", "hold"} {
		body, _ := json.Marshal(map[string]any{"revision": q.Revision})
		response := call(h, "POST", "/api/queue/tasks/"+action, string(body))
		if response.Code != 200 {
			t.Fatal(action, response.Code, response.Body.String())
		}
		if err := json.Unmarshal(response.Body.Bytes(), &q); err != nil {
			t.Fatal(err)
		}
		if q.DispatchPaused != (action == "hold") {
			t.Fatal("wrong dispatch control", action, q)
		}
		if action == "start" && len(q.Running) != 2 {
			t.Fatal("parallel tasks not dispatched", q)
		}
	}
	if len(q.Running) != 2 {
		t.Fatal("holding dispatch cancelled active tasks", q)
	}
	for _, id := range []string{a.ID, b.ID} {
		task, err := s.Task(id)
		if err != nil || task.Status != "running" {
			t.Fatal("active task changed", task.Status, err)
		}
	}
}
