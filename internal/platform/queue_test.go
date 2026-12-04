package platform

import (
	"database/sql"
	"encoding/json"
	"sync"
	"testing"
)

func advance(t *testing.T, s *Store, n int) {
	t.Helper()
	for range n {
		if err := s.Advance(); err != nil {
			t.Fatal(err)
		}
	}
}
func assertQueue(t *testing.T, s *Store, running string, waiting ...string) QueueState {
	t.Helper()
	q, e := s.Queue()
	if e != nil {
		t.Fatal(e)
	}
	if running == "" {
		if len(q.Running) != 0 {
			t.Fatal(q)
		}
	} else if len(q.Running) != 1 || q.Running[0].ID != running {
		t.Fatal("running", q)
	}
	if len(waiting) != len(q.Waiting) {
		t.Fatal("waiting length", q)
	}
	for i, id := range waiting {
		if q.Waiting[i].ID != id {
			t.Fatal("waiting order", q)
		}
	}
	return q
}
func advanceUntil(t *testing.T, s *Store, predicate func() bool) {
	t.Helper()
	for i := 0; i < 80; i++ {
		if predicate() {
			return
		}
		if e := s.Advance(); e != nil {
			t.Fatal(e)
		}
	}
	t.Fatal("queue failed to converge")
}

func TestModuleQueueCrossProjectReorderAndBothReport(t *testing.T) {
	s := testStore(t)
	a := testProject(t, s)
	b, e := s.CreateProject("项目B", "", nil)
	if e != nil {
		t.Fatal(e)
	}
	joint, e := s.CreateTask(a.ID, "联合", "both", "https://api.baiz.test/app", "按方法论验证")
	if e != nil {
		t.Fatal(e)
	}
	other, e := s.CreateTask(b.ID, "其他项目", "backend", "https://arbitrary.example.test/api", "最小验证")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Action(joint.ID, "start"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Action(other.ID, "start"); e != nil {
		t.Fatal(e)
	}
	q := assertQueue(t, s, joint.ID+"_backend", joint.ID+"_reverse", other.ID+"_backend")
	if e = s.ReorderQueue([]string{other.ID + "_backend", joint.ID + "_reverse"}, q.Revision); e != nil {
		t.Fatal(e)
	}
	if e = s.ReorderQueue([]string{joint.ID + "_reverse", other.ID + "_backend"}, q.Revision); e == nil {
		t.Fatal("stale reorder overwrote queue")
	}
	advanceUntil(t, s, func() bool { q, _ := s.Queue(); return len(q.Running) == 1 && q.Running[0].TaskID == other.ID })
	partial, _ := s.Task(joint.ID)
	if len(partial.Findings) != 2 || partial.Report == "" || !moduleDone(partial, "reverse") {
		t.Fatal("active task did not complete before next project", partial)
	}
	advanceUntil(t, s, func() bool { v, _ := s.Task(joint.ID); return v.Status == "completed" })
	final, _ := s.Task(joint.ID)
	if len(final.Findings) != 2 || len(final.Evidence) != 9 || final.Methodology == nil {
		t.Fatal("joint report incomplete", final)
	}
	if final.Findings[1].Gates[3].Status != "unverified" {
		t.Fatal("simulated chain promoted to real impact")
	}
}
func TestModuleQueueSingleDragCancelAndRecovery(t *testing.T) {
	root := t.TempDir()
	s, e := Open(root)
	if e != nil {
		t.Fatal(e)
	}
	p := testProject(t, s)
	task := testTask(t, s, p, "both")
	if e = s.EnqueueModule(task.ID, "reverse", ""); e != nil {
		t.Fatal(e)
	}
	if e = s.Advance(); e != nil {
		t.Fatal(e)
	}
	before, _ := s.Task(task.ID)
	s.Close()
	s, e = Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	q := assertQueue(t, s, task.ID+"_reverse")
	if len(q.Available) != 1 || q.Available[0].Module != "backend" {
		t.Fatal("restart auto-enqueued unselected work", q)
	}
	advanceUntil(t, s, func() bool { v, _ := s.Task(task.ID); return moduleDone(v, "reverse") })
	partial, _ := s.Task(task.ID)
	if partial.Status != "paused" || len(partial.Evidence) <= len(before.Evidence) {
		t.Fatal("single dragged module status", partial)
	}
	if e = s.EnqueueModule(task.ID, "backend", ""); e != nil {
		t.Fatal(e)
	}
	if e = s.CancelModule(task.ID + "_backend"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Action(task.ID, "resume"); e != nil {
		t.Fatal(e)
	}
	advanceUntil(t, s, func() bool { v, _ := s.Task(task.ID); return v.Status == "completed" })
	final, _ := s.Task(task.ID)
	ids := map[string]bool{}
	for _, ev := range final.Evidence {
		if ids[ev.ID] {
			t.Fatal("duplicate evidence")
		}
		ids[ev.ID] = true
	}
	if len(final.Findings) != 2 {
		t.Fatal("recovery lost finding")
	}
}
func TestConcurrentModuleQueueAdmissionAndProjectLifecycle(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	tasks := []Task{}
	for range 12 {
		tasks = append(tasks, testTask(t, s, p, "backend"))
	}
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for _, task := range tasks {
		wg.Add(1)
		go func(id string) { defer wg.Done(); _, e := s.Action(id, "start"); errs <- e }(task.ID)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	q, _ := s.Queue()
	if len(q.Running) != 1 || len(q.Waiting) != 11 {
		t.Fatal("module concurrency unbounded", q)
	}
	if e := s.DeleteProject(p.ID); e == nil {
		t.Fatal("deleted active project")
	}
	for _, task := range tasks {
		if _, e := s.Action(task.ID, "cancel"); e != nil {
			t.Fatal(e)
		}
	}
	p = executionProject(t, s, p)
	if _, e := s.UpdateProject(p.ID, "更新项目", "", p.DeviceSerial, nil); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Action(tasks[0].ID, "resume"); e != nil {
		t.Fatal(e)
	}
	if e := s.DeleteProject(p.ID); e == nil {
		t.Fatal("deleted resumed project")
	}
	if _, e := s.Action(tasks[0].ID, "cancel"); e != nil {
		t.Fatal(e)
	}
	if e := s.DeleteProject(p.ID); e != nil {
		t.Fatal(e)
	}
}
func TestLegacyRunningTaskMigrationAndQueueHTTP(t *testing.T) {
	root := t.TempDir()
	s, e := Open(root)
	if e != nil {
		t.Fatal(e)
	}
	p := testProject(t, s)
	old := testTask(t, s, p, "backend")
	old.Status = "running"
	old.QueueOrder = 1
	if e = s.transaction(func(tx *sql.Tx) error { return save(tx, "task", old.ID, old) }); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, e = Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	assertQueue(t, s, old.ID+"_backend")
	h := testHandler(t, s)
	response := call(h, "GET", "/api/queue", "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body)
	}
	var q QueueState
	if e = json.Unmarshal(response.Body.Bytes(), &q); e != nil {
		t.Fatal(e)
	}
	if response = call(h, "POST", "/api/queue/enqueue", `{"task_id":"missing","module":"backend"}`); response.Code != 404 {
		t.Fatal(response.Code, response.Body)
	}
	if response = call(h, "PUT", "/api/queue/order", `{"entry_ids":[],"revision":-1}`); response.Code != 409 {
		t.Fatal(response.Code, response.Body)
	}
}
func TestLegacyTimestampQueueOrder(t *testing.T) {
	early := Task{ID: "a", CreatedAt: "2026-10-19T12:00:00.12Z"}
	later := Task{ID: "b", CreatedAt: "2026-10-19T12:00:00.123Z"}
	if !queueLess(early, later) || queueLess(later, early) {
		t.Fatal("timestamp comparison")
	}
}
