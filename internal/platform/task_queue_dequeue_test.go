package platform

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDequeuePreservesProgressPolicyAndFilesAndCollapsesGroup(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	a, b := queuePlanTask(t, s, p, "a", "both"), queuePlanTask(t, s, p, "b", "backend")
	mutateTask(t, s, a.ID, func(task *Task) { task.Evidence = []Evidence{{ID: "existing", Content: "keep fixture"}} })
	q := saveLayout(t, s, []string{a.ID, b.ID})
	before, _ := s.Task(a.ID)
	dir, err := s.taskDirectory(before)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "artifacts", "keep.txt")
	if err = os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	q, err = s.DequeueTasks([]string{a.ID}, q.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Waiting) != 1 || q.Waiting[0].TaskID != b.ID || len(q.Available) != 1 || q.Available[0].TaskID != a.ID || !q.DispatchPaused {
		t.Fatal(q)
	}
	after, _ := s.Task(a.ID)
	if after.Status != "paused" || after.Scheduling != nil || after.GuardPolicy.Digest != before.GuardPolicy.Digest || !reflect.DeepEqual(after.Nodes, before.Nodes) || !reflect.DeepEqual(after.Evidence, before.Evidence) {
		t.Fatal("dequeue reset task or its frozen settings", after.Status)
	}
	if body, err := os.ReadFile(path); err != nil || string(body) != "keep" {
		t.Fatal("dequeue removed task artifacts", err)
	}
	q, err = s.DequeueTasks([]string{b.ID}, q.Revision)
	if err != nil || len(q.Waiting) != 0 || len(q.Running) != 0 || len(q.Available) != 2 {
		t.Fatal(q, err)
	}
}

func TestDequeueBatchIsAtomicAndRejectsStaleActiveAndExitingTasks(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	a, b := queuePlanTask(t, s, p, "a", "backend"), queuePlanTask(t, s, p, "b", "backend")
	q := saveLayout(t, s, []string{a.ID}, []string{b.ID})
	for _, ids := range [][]string{{a.ID, a.ID}, {a.ID, "missing"}, {}} {
		if _, err := s.DequeueTasks(ids, q.Revision); err == nil {
			t.Fatal("invalid batch admitted", ids)
		}
		current, _ := s.TaskQueue()
		if current.Revision != q.Revision || len(current.Waiting) != 2 {
			t.Fatal("failed batch changed queue", current)
		}
	}
	if _, err := s.DequeueTasks([]string{a.ID}, q.Revision-1); err == nil {
		t.Fatal("stale dequeue admitted")
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		s.runtimeActive = map[string]runtimeReservation{"exiting": {TaskID: b.ID, DeviceSerial: b.DeviceSerial}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DequeueTasks([]string{a.ID, b.ID}, q.Revision); err == nil {
		t.Fatal("batch removed an exiting worker")
	}
	stored, _ := s.Task(a.ID)
	if stored.Status != "queued" || stored.Scheduling == nil {
		t.Fatal("part of rejected batch was removed")
	}
	_ = s.transaction(func(tx *sql.Tx) error { delete(s.runtimeActive, "exiting"); return nil })
	q, err := s.SetQueueDispatch(q.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.DequeueTasks([]string{a.ID}, q.Revision); err == nil {
		t.Fatal("running task was removed without pausing")
	}
	before, _ := s.Task(a.ID)
	q, err = s.DequeueTasks([]string{b.ID}, q.Revision)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := s.Task(a.ID)
	if len(q.Running) != 1 || after.Status != "running" || !reflect.DeepEqual(before.Scheduling, after.Scheduling) {
		t.Fatal("removing pending task interrupted active task", q)
	}
}

func TestDequeueHTTPReturnsGroupToShelfAndPersistsAcrossRestart(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	p := testProject(t, s)
	a, b := queuePlanTask(t, s, p, "a", "backend"), queuePlanTask(t, s, p, "b", "backend")
	q := saveLayout(t, s, []string{a.ID, b.ID})
	h := testHandler(t, s)
	body, _ := json.Marshal(map[string]any{"revision": q.Revision, "task_ids": []string{a.ID, b.ID}})
	w := call(h, "POST", "/api/queue/tasks/dequeue", string(body))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	s.Close()
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q, err = s.TaskQueue()
	if err != nil || len(q.Waiting) != 0 || len(q.Available) != 2 || len(q.Running) != 0 || !q.DispatchPaused {
		t.Fatal("restart restored removed work", q, err)
	}
	for _, id := range []string{a.ID, b.ID} {
		task, _ := s.Task(id)
		if task.Status == "cancelled" || task.Scheduling != nil {
			t.Fatal("dequeue was treated as cancellation", task)
		}
	}
}
