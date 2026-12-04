package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"baiz/internal/agent"
)

func TestNewRuntimeSnapshotsOmitRetiredTimeout(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	saveProvider(t, s)
	for _, seconds := range []int{0, 30, 1800, 7200, -1} {
		task, err := s.CreateTaskWithOptions(p.ID, "无任务时限", "both", "https://api.baiz.test/x", "只读验证", TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test", TimeoutSeconds: seconds}})
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range []*RuntimeBundle{task.Runtime, task.ClientRuntime} {
			if b == nil {
				continue
			}
			raw, err := json.Marshal(b.Selection)
			var body map[string]any
			if err != nil || json.Unmarshal(raw, &body) != nil {
				t.Fatal(err)
			}
			if b.Selection.TimeoutSeconds != 0 || body["timeout_seconds"] != nil {
				t.Fatal("retired timeout survived into new snapshot", string(raw))
			}
		}
	}
}

func TestRunRecordsInitialBudgetFromTaskSnapshot(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	mutateTask(t, s, task.ID, func(v *Task) {
		v.Runtime.Provider.Model = "synthetic-budget"
		v.Runtime.Provider.ContextWindow = 64000
		v.Runtime.Provider.MaxOutputTokens = 0
	})
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	rt.run = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		return "", context.Canceled
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	var runs []RuntimeRun
	if err := s.transaction(func(tx *sql.Tx) error {
		var err error
		runs, err = list[RuntimeRun](tx, "runtime_run")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want := agent.InitialBudget{ContextWindow: 64000, OutputReserve: 8192, DefaultOutputReserve: true}
	if len(runs) != 1 || runs[0].InitialBudget == nil || *runs[0].InitialBudget != want || runs[0].Model != "synthetic-budget" {
		t.Fatalf("unexpected run snapshot: %+v", runs)
	}
}

func TestHistoricalTimeoutDoesNotSetDeadlineAndCancellationStillReleasesQueue(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := runtimeTask(t, s, p)
	// Keep a real legacy field in the stored snapshot; execution must ignore it.
	if err := s.transaction(func(tx *sql.Tx) error {
		v, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		v.Runtime.Selection.TimeoutSeconds = 1800
		return save(tx, "task", task.ID, v)
	}); err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	started := make(chan bool, 1)
	rt.run = func(ctx context.Context, _ agent.Spec, _ agent.Callbacks) (string, error) {
		_, deadline := ctx.Deadline()
		started <- deadline
		<-ctx.Done()
		return "", ctx.Err()
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	select {
	case deadline := <-started:
		if deadline {
			t.Fatal("legacy wall clock deadline still active")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("executor not started")
	}
	if _, err := s.Action(task.ID, "cancel"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	updated, err := s.Task(task.ID)
	if err != nil || updated.Status != "cancelled" || updated.Runtime.Selection.TimeoutSeconds != 1800 {
		t.Fatal("cancellation or frozen history broken", updated.Status, err)
	}
	s.mu.Lock()
	active := len(s.runtimeActive)
	s.mu.Unlock()
	if active != 0 {
		t.Fatal("cancelled run holds execution slot")
	}
}
