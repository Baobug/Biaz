package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"baiz/internal/agent"
	"baiz/internal/device"
)

func queuePlanTask(t *testing.T, s *Store, p Project, serial, module string) Task {
	t.Helper()
	task := testTask(t, s, p, module)
	task.DeviceSerial = serial
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "task", task.ID, task) }); err != nil {
		t.Fatal(err)
	}
	return task
}

func applyPlan(t *testing.T, s *Store, mode string, stages ...[]string) TaskQueueState {
	t.Helper()
	queue, err := s.TaskQueue()
	if err != nil {
		t.Fatal(err)
	}
	queue, err = s.ApplyQueuePlan(QueuePlanInput{Revision: queue.Revision, Mode: mode, Stages: stages})
	if err != nil {
		t.Fatal(err)
	}
	return queue
}

func TestQueuePlanParallelDevicesAndAtomicRejection(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	a, b := queuePlanTask(t, s, p, "device-a", "backend"), queuePlanTask(t, s, p, "device-a", "backend")
	q, _ := s.TaskQueue()
	if _, err := s.ApplyQueuePlan(QueuePlanInput{Revision: q.Revision, Mode: "parallel", Stages: [][]string{{a.ID, b.ID}}}); err == nil {
		t.Fatal("same-device parallel plan admitted")
	}
	current, _ := s.TaskQueue()
	if len(current.Running)+len(current.Waiting) != 0 || current.Revision != q.Revision {
		t.Fatal("rejected plan changed queue", current)
	}
	stored, _ := s.Task(a.ID)
	if stored.Scheduling != nil {
		t.Fatal("rejected plan changed task")
	}
	b.DeviceSerial = "device-b"
	_ = s.transaction(func(tx *sql.Tx) error { return save(tx, "task", b.ID, b) })
	current = applyPlan(t, s, "parallel", []string{a.ID, b.ID})
	if len(current.Running) != 2 || current.Running[0].DeviceSerial == current.Running[1].DeviceSerial {
		t.Fatal("distinct devices did not run together", current)
	}
	if _, err := s.ApplyQueuePlan(QueuePlanInput{Revision: q.Revision, Mode: "serial", Stages: [][]string{{a.ID}, {b.ID}}}); err == nil {
		t.Fatal("stale plan accepted")
	}
	if _, err := s.ApplyQueuePlan(QueuePlanInput{Revision: current.Revision, Mode: "serial", Stages: [][]string{{a.ID}, {b.ID}}}); err == nil {
		t.Fatal("running plan rewritten")
	}
}

func TestQueuePlanSerialReusesDeviceAndKeepsWholeTask(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	a, b := queuePlanTask(t, s, p, "same-device", "both"), queuePlanTask(t, s, p, "same-device", "backend")
	q := applyPlan(t, s, "serial", []string{a.ID}, []string{b.ID})
	if len(q.Running) != 1 || q.Running[0].TaskID != a.ID {
		t.Fatal(q)
	}
	advanceUntil(t, s, func() bool { q, _ = s.TaskQueue(); return len(q.Running) == 1 && q.Running[0].TaskID == b.ID })
	completed, _ := s.Task(a.ID)
	if !allModulesDone(completed) || completed.Status != "completed" {
		t.Fatal("next stage started before whole task ended", completed.Status)
	}
}

func TestQueuePlanMixedBarrierRecoveryAndCancellation(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	p := testProject(t, s)
	a, b, c := queuePlanTask(t, s, p, "a", "both"), queuePlanTask(t, s, p, "b", "backend"), queuePlanTask(t, s, p, "a", "backend")
	applyPlan(t, s, "mixed", []string{a.ID, b.ID}, []string{c.ID})
	if _, err = s.Action(b.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	q, _ := s.TaskQueue()
	for _, run := range q.Running {
		if run.TaskID == c.ID {
			t.Fatal("advanced while first stage still running")
		}
	}
	s.Close()
	s, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q, _ = s.TaskQueue()
	if len(q.Running) != 1 || q.Running[0].TaskID != a.ID {
		t.Fatal("recovery changed stage", q)
	}
	advanceUntil(t, s, func() bool { q, _ = s.TaskQueue(); return len(q.Running) == 1 && q.Running[0].TaskID == c.ID })
	if q.Running[0].Scheduling == nil || q.Running[0].Scheduling.Stage != 2 {
		t.Fatal("lost durable plan", q)
	}
}

func TestQueuePlanCancelledWorkerHoldsDeviceUntilExit(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	a, b := queuePlanTask(t, s, p, "same", "backend"), queuePlanTask(t, s, p, "same", "backend")
	applyPlan(t, s, "serial", []string{a.ID}, []string{b.ID})
	_ = s.transaction(func(tx *sql.Tx) error {
		s.runtimeActive = map[string]runtimeReservation{"synthetic": {TaskID: a.ID, DeviceSerial: a.DeviceSerial, Scheduling: a.Scheduling}}
		return nil
	})
	if _, err := s.Action(a.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	q, _ := s.TaskQueue()
	if len(q.Running) != 0 {
		t.Fatal("cancel released still-active device", q)
	}
	_ = s.transaction(func(tx *sql.Tx) error { delete(s.runtimeActive, "synthetic"); return s.dispatchModuleQueue(tx) })
	q, _ = s.TaskQueue()
	if len(q.Running) != 1 || q.Running[0].TaskID != b.ID {
		t.Fatal("queue did not release after exit", q)
	}
}

func TestQueuePlanHTTPValidation(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	a := testTask(t, s, p, "backend")
	h := testHandler(t, s)
	q, _ := s.TaskQueue()
	for _, value := range []QueuePlanInput{{Revision: q.Revision, Mode: "unknown", Stages: [][]string{}}, {Revision: q.Revision, Mode: "mixed", Stages: [][]string{{}}}} {
		raw, _ := json.Marshal(value)
		body := string(raw)
		if response := call(h, "POST", "/api/queue/tasks/plan", body); response.Code != 400 {
			t.Fatal(response.Code, response.Body.String())
		}
	}
	body, _ := json.Marshal(QueuePlanInput{Revision: q.Revision, Mode: "serial", Stages: [][]string{{a.ID}, {a.ID}}})
	if response := call(h, "POST", "/api/queue/tasks/plan", string(body)); response.Code != 400 {
		t.Fatal(response.Code, response.Body.String())
	}
}

func TestQueuePlanNativeWorkersRunIndependently(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	a, b := runtimeTask(t, s, p), runtimeTask(t, s, p)
	b.DeviceSerial = "emulator-parallel"
	if err := s.transaction(func(tx *sql.Tx) error {
		if err := save(tx, "device", "android:"+b.DeviceSerial, device.Device{Serial: b.DeviceSerial, Platform: "android", State: "online", Registered: true, Emulator: true}); err != nil {
			return err
		}
		return save(tx, "task", b.ID, b)
	}); err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	started := make(chan string, 2)
	exited := make(chan string, 2)
	rt.run = func(ctx context.Context, spec agent.Spec, _ agent.Callbacks) (string, error) {
		started <- spec.TaskID
		<-ctx.Done()
		exited <- spec.TaskID
		return "", ctx.Err()
	}
	applyPlan(t, s, "parallel", []string{a.ID, b.ID})
	rt.tick(context.Background())
	for range 2 {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("parallel worker did not start")
		}
	}
	if _, err := s.Action(a.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	select {
	case id := <-exited:
		if id != a.ID {
			t.Fatal("wrong worker cancelled", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel not delivered")
	}
	select {
	case id := <-exited:
		t.Fatal("unrelated worker cancelled", id)
	default:
	}
	if _, err := s.Action(b.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	s.mu.Lock()
	active := len(s.runtimeActive)
	s.mu.Unlock()
	if active != 0 {
		t.Fatal("worker reservations leaked", active)
	}
}
