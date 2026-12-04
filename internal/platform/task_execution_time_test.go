package platform

import (
	"database/sql"
	"testing"
	"time"
)

func TestEvidenceTimeUsesChronologyWithVariableFractionalPrecision(t *testing.T) {
	for _, v := range []struct {
		value, lower string
		want         bool
	}{
		{"2026-10-25T00:00:00.11Z", "2026-10-25T00:00:00.1Z", true},
		{"2026-10-25T00:00:00.001Z", "2026-10-25T00:00:00Z", true},
		{"2026-10-25T08:00:00+08:00", "2026-10-25T00:00:00Z", true},
		{"2026-10-25T00:00:00.1Z", "2026-10-25T00:00:00.11Z", false},
		{"invalid", "2026-10-25T00:00:00Z", false},
	} {
		if got := executionTimeAtOrAfter(v.value, v.lower); got != v.want {
			t.Fatal(v, got)
		}
	}
}

func TestTaskExecutionTimesFollowWholeTaskLifecycle(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	first := testTask(t, s, p, "both")
	waiting := testTask(t, s, p, "backend")
	if first.StartedAt != "" || first.EndedAt != "" {
		t.Fatal("draft has execution times", first)
	}
	started, err := s.Action(first.ID, "start")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := time.Parse(time.RFC3339Nano, started.StartedAt); err != nil || started.EndedAt != "" {
		t.Fatal("dispatch did not record a start", started.StartedAt, started.EndedAt)
	}
	queued, err := s.Action(waiting.ID, "start")
	if err != nil {
		t.Fatal(err)
	}
	if queued.Status != "queued" || queued.StartedAt != "" {
		t.Fatal("queue time used as execution start", queued.Status, queued.StartedAt)
	}
	paused, err := s.Action(first.ID, "pause")
	if err != nil {
		t.Fatal(err)
	}
	if paused.StartedAt != started.StartedAt || paused.EndedAt != "" {
		t.Fatal("pause ended the task", paused.StartedAt, paused.EndedAt)
	}
	cancelled, err := s.Action(waiting.ID, "cancel")
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.EndedAt == "" {
		t.Fatal("cancellation has no end time")
	}
	resumed, err := s.Action(first.ID, "resume")
	if err != nil {
		t.Fatal(err)
	}
	if resumed.StartedAt != started.StartedAt || resumed.EndedAt != "" {
		t.Fatal("resume reset the first start", resumed.StartedAt, resumed.EndedAt)
	}
	advanceUntil(t, s, func() bool { task, _ := s.Task(first.ID); return task.Status == "completed" })
	completed, _ := s.Task(first.ID)
	if completed.StartedAt != started.StartedAt || completed.EndedAt == "" {
		t.Fatal("joint completion time missing", completed.StartedAt, completed.EndedAt)
	}
	end := completed.EndedAt
	if _, err := s.FollowUp(first.ID, "复核证据"); err != nil {
		t.Fatal(err)
	}
	updated, _ := s.Task(first.ID)
	if updated.EndedAt != end {
		t.Fatal("follow-up changed execution end", updated.EndedAt, end)
	}
}

func TestTaskExecutionRetryKeepsStartAndClearsPreviousEnd(t *testing.T) {
	task := Task{StartedAt: "2026-10-20T01:00:00Z"}
	setTaskStatus(&task, "failed")
	if task.EndedAt == "" {
		t.Fatal("failure has no end time")
	}
	setTaskStatus(&task, "queued")
	if task.EndedAt != "" {
		t.Fatal("retry kept stale end")
	}
	setTaskStatus(&task, "running")
	if task.StartedAt != "2026-10-20T01:00:00Z" {
		t.Fatal("retry reset first start")
	}
	setTaskStatus(&task, "completed")
	if task.EndedAt == "" {
		t.Fatal("retry completion has no end")
	}
}

func TestTaskExecutionHistoryUsesActualEventsAndDoesNotInventMissingTimes(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	history := testTask(t, s, p, "backend")
	unknown := testTask(t, s, p, "backend")
	start, end := "2026-10-20T01:00:00Z", "2026-10-20T02:00:00Z"
	mutateTask(t, s, history.ID, func(task *Task) {
		task.Status = "completed"
		task.CreatedAt, task.UpdatedAt = "2026-10-19T00:00:00Z", "2026-10-23T00:00:00Z"
		task.Events = []Event{{Kind: "scheduler", Message: "开始执行服务端方向，其余任务等待。", CreatedAt: start}, {Kind: "module_completed", CreatedAt: end}, {Kind: "capability", CreatedAt: task.UpdatedAt}}
	})
	mutateTask(t, s, unknown.ID, func(task *Task) { task.Status = "completed"; task.Events = nil })
	if err := s.recoverTaskExecutionTimes(); err != nil {
		t.Fatal(err)
	}
	if err := s.recoverTaskExecutionTimes(); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Task(history.ID)
	if after.StartedAt != start || after.EndedAt != end || after.UpdatedAt != "2026-10-23T00:00:00Z" {
		t.Fatal("history used edit/creation time", after.StartedAt, after.EndedAt, after.UpdatedAt)
	}
	missing, _ := s.Task(unknown.ID)
	if missing.StartedAt != "" || missing.EndedAt != "" {
		t.Fatal("invented historical times", missing.StartedAt, missing.EndedAt)
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		return save(tx, "runtime_run", "historical-run", RuntimeRun{ID: "historical-run", TaskID: unknown.ID, Status: "completed", CreatedAt: start, UpdatedAt: end})
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.recoverTaskExecutionTimes(); err != nil {
		t.Fatal(err)
	}
	fromRun, _ := s.Task(unknown.ID)
	if fromRun.StartedAt != start || fromRun.EndedAt != end {
		t.Fatal("stored run history not recovered", fromRun.StartedAt, fromRun.EndedAt)
	}
}
