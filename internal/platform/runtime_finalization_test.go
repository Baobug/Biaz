package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"syscall"
	"testing"

	"baiz/internal/agent"
	agentcontext "baiz/internal/agent/context"
	"baiz/internal/modelapi"
)

func TestFinalizationErrorDoesNotLeaveTaskOrRoleFalselyRunning(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	mutateTask(t, s, task.ID, func(t *Task) {
		t.Runtime.Agent = RuntimeItem{ID: "lead", Name: "主线程", Content: "synthetic local role"}
	})
	if _, err := s.db.Exec(`CREATE TRIGGER reject_synthetic_completion BEFORE UPDATE ON records WHEN NEW.kind='runtime_run' AND json_extract(NEW.body,'$.status')='completed' BEGIN SELECT RAISE(FAIL,'synthetic finalization failure'); END`); err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	calls := 0
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		calls++
		return `{"summary":"已保存原始结果","steps":[],"dynamic_validation":{"status":"blocked","detail":"未发起目标请求"},"findings":[]}`, nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	after, _ := s.Task(task.ID)
	if after.Status != "failed" || calls != 1 {
		t.Fatal("finalization silently lost", after.Status, calls)
	}
	for _, u := range after.CapabilityUses {
		if u.Source == "runtime" && u.Status != "failed" {
			t.Fatal("root role contradicts task", u)
		}
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		q, e := get[QueueEntry](tx, moduleQueueKind, task.ID+"_backend")
		if e != nil {
			return e
		}
		if q.Status != "failed" {
			t.Fatal(q)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeOutcomeDoesNotOverwriteNewerTaskState(t *testing.T) {
	for _, scenario := range []struct{ name, taskStatus, queueStatus, wantRun string }{
		{"paused", "paused", "paused", "paused"},
		{"cancelled", "cancelled", "cancelled", "cancelled"},
		{"new queue generation", "running", "running", "cancelled"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			store := testStore(t)
			task := runtimeTask(t, store, testProject(t, store))
			mutateTask(t, store, task.ID, func(task *Task) { setTaskStatus(task, scenario.taskStatus) })
			original := QueueEntry{ID: task.ID + "_backend", TaskID: task.ID, Module: "backend", Status: "running", CreatedAt: "original"}
			current := original
			current.Status = scenario.queueStatus
			if scenario.queueStatus == "running" {
				current.CreatedAt = "replacement"
			}
			run := RuntimeRun{ID: "late-run", TaskID: task.ID, QueueID: original.ID, Status: "running"}
			if err := store.transaction(func(tx *sql.Tx) error { return save(tx, moduleQueueKind, current.ID, current) }); err != nil {
				t.Fatal(err)
			}
			rt := NewRuntimeIntegration(store)
			defer rt.Close()
			resumed, err := rt.persistRuntimeOutcome(task.ID, original, run, agentResult{}, syscall.ENOSPC, false, nil)
			if resumed || err != nil {
				t.Fatalf("stale outcome: resumed=%v, err=%v", resumed, err)
			}
			if err := store.transaction(func(tx *sql.Tx) error {
				storedTask, err := get[Task](tx, "task", task.ID)
				if err != nil {
					return err
				}
				storedQueue, err := get[QueueEntry](tx, moduleQueueKind, current.ID)
				if err != nil {
					return err
				}
				storedRun, err := get[RuntimeRun](tx, "runtime_run", run.ID)
				if err != nil {
					return err
				}
				if storedTask.Status != scenario.taskStatus || storedQueue.Status != current.Status || storedQueue.CreatedAt != current.CreatedAt || storedRun.Status != scenario.wantRun {
					return fmt.Errorf("unexpected states: task=%s queue=%s/%s run=%s", storedTask.Status, storedQueue.Status, storedQueue.CreatedAt, storedRun.Status)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMalformedToolBatchParksTaskAndKeepsMaterials(t *testing.T) {
	assertInputErrorParksTask(t, modelapi.ToolCallError("invalid_tool_arguments", 1, 0, 9))
}

func TestRecentContextBudgetParksTaskAndKeepsMaterials(t *testing.T) {
	assertInputErrorParksTask(t, fmt.Errorf("prepare model input: %w", &agentcontext.RecentContextBudgetError{}))
}

func assertInputErrorParksTask(t *testing.T, cause error) {
	t.Helper()
	store := testStore(t)
	task := runtimeTask(t, store, testProject(t, store))
	if _, err := store.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	queue, err := store.Queue()
	if err != nil || len(queue.Running) != 1 {
		t.Fatal(queue, err)
	}
	entry := queue.Running[0]
	run := RuntimeRun{ID: "interrupted-run", TaskID: task.ID, QueueID: entry.ID, Output: "partial output"}
	mutateTask(t, store, task.ID, func(task *Task) {
		task.Evidence = []Evidence{{ID: "prior", Content: "synthetic evidence"}}
		task.Nodes[0].Status = "running"
		task.CapabilityUses = []CapabilityUse{{ID: "role_" + run.ID, Status: "running"}}
	})
	sibling := entry
	sibling.ID, sibling.Module, sibling.Status = task.ID+"_reverse", "reverse", "queued"
	if err := store.transaction(func(tx *sql.Tx) error { return save(tx, moduleQueueKind, sibling.ID, sibling) }); err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeIntegration(store)
	defer rt.Close()
	resumed, err := rt.persistRuntimeOutcome(task.ID, entry, run, agentResult{}, cause, false, nil)
	if resumed || err != nil {
		t.Fatal(resumed, err)
	}
	if err := store.Advance(); err != nil {
		t.Fatal(err)
	}
	after, err := store.Task(task.ID)
	if err != nil || after.Status != "paused" || after.Nodes[0].Status != "paused" || len(after.Evidence) != 1 || after.Evidence[0].ID != "prior" {
		t.Fatal(after, err)
	}
	if len(after.CapabilityUses) != 1 || after.CapabilityUses[0].Status != "interrupted" {
		t.Fatal("unexpected root role status", after.CapabilityUses)
	}
	last := after.Events[len(after.Events)-1]
	if last.Kind != "paused" || !strings.Contains(last.Message, cause.Error()) {
		t.Fatal("missing pause reason", last)
	}
	if err := store.transaction(func(tx *sql.Tx) error {
		stored, err := get[RuntimeRun](tx, "runtime_run", run.ID)
		if err != nil {
			return err
		}
		if stored.Status != "interrupted" || stored.Output != run.Output || stored.Error != cause.Error() {
			return fmt.Errorf("unexpected stored run: %+v", stored)
		}
		for _, key := range []string{entry.ID, sibling.ID} {
			row, err := get[QueueEntry](tx, moduleQueueKind, key)
			if err != nil {
				return err
			}
			if row.Status != "paused" {
				return fmt.Errorf("%s: %s", key, row.Status)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeOutcomeExposesChineseStopReasonAndReleasesQueue(t *testing.T) {
	for _, scenario := range []struct {
		name  string
		cause error
		want  string
	}{
		{"disk full", fmt.Errorf("保存结果: %w", syscall.ENOSPC), "存储空间或可用配额不足"},
		{"model timeout", &modelapi.APIError{Code: "request_timeout", Message: "synthetic timeout"}, "模型未在时限内响应"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			store := testStore(t)
			project := testProject(t, store)
			task := runtimeTask(t, store, project)
			next, err := store.CreateTask(project.ID, "队列后续任务", "backend", "https://api.baiz.test/orders", "合成队列检查")
			if err != nil {
				t.Fatal(err)
			}
			rt := NewRuntimeIntegration(store)
			defer rt.Close()
			rt.run = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
				return "", scenario.cause
			}
			handler := testHandler(t, store)
			for _, taskID := range []string{task.ID, next.ID} {
				response := call(handler, http.MethodPost, "/api/tasks/"+taskID+"/start", "{}")
				if response.Code != http.StatusOK {
					t.Fatalf("start %s: %d %s", taskID, response.Code, response.Body)
				}
			}
			assertQueue(t, store, task.ID+"_backend", next.ID+"_backend")
			rt.tick(context.Background())
			waitRuntime(t, rt)
			response := call(handler, http.MethodGet, "/api/tasks/"+task.ID, "")
			if response.Code != http.StatusOK {
				t.Fatalf("task: %d %s", response.Code, response.Body)
			}
			var loaded Task
			if err := json.Unmarshal(response.Body.Bytes(), &loaded); err != nil {
				t.Fatal(err)
			}
			if loaded.Status == "running" {
				t.Fatal("task still running")
			}
			found := false
			for _, item := range loaded.Events {
				if strings.Contains(item.Message, "任务自动停止：") && strings.Contains(item.Message, scenario.want) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("missing Chinese stop reason: %s; events: %+v", scenario.want, loaded.Events)
			}
			if err := store.Advance(); err != nil {
				t.Fatal(err)
			}
			assertQueue(t, store, next.ID+"_backend")
		})
	}
}

func TestDispatchedWorkerMissingConfigStopsOnce(t *testing.T) {
	store := testStore(t)
	task := runtimeTask(t, store, testProject(t, store))
	if _, err := store.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	mutateTask(t, store, task.ID, func(current *Task) { current.Runtime = nil; event(current, "note", "派发后保存的记录") })
	runtime := NewRuntimeIntegration(store)
	defer runtime.Close()
	for range 2 {
		runtime.tick(context.Background())
	}
	got, err := store.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, item := range got.Events {
		counts[item.Kind]++
		if item.Kind == "worker_start_failed" && !strings.Contains(item.Message, "缺少模块运行配置") {
			t.Fatal(item)
		}
	}
	if got.Status != "failed" || counts["worker_started"] != 0 || counts["worker_start_failed"] != 1 || counts["note"] != 1 {
		t.Fatal(got.Status, counts)
	}
	if err := store.transaction(func(tx *sql.Tx) error {
		var count int
		err := tx.QueryRow(`SELECT count(*) FROM records WHERE kind='runtime_run' AND json_extract(body,'$.task_id')=?`, task.ID).Scan(&count)
		if count != 0 {
			t.Fatal("unexpected worker runs", count)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
