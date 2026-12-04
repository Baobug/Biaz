package platform

import (
	"database/sql"
	"strings"
	"time"
)

// Task times span modules and pauses. A resumed attempt keeps the first start
// and records a new end only when the whole task reaches a terminal state.
func setTaskStatus(task *Task, status string) {
	task.Status = status
	switch status {
	case "running":
		if task.StartedAt == "" {
			task.StartedAt = now()
		}
		task.EndedAt = ""
	case "queued", "paused", "waiting_user", "needs_evidence", "waiting_device":
		task.EndedAt = ""
	case "completed", "failed", "cancelled", "blocked":
		if task.EndedAt == "" {
			task.EndedAt = now()
		}
	}
}

func earlierExecutionTime(current, candidate string) string {
	parsed, err := time.Parse(time.RFC3339Nano, candidate)
	if err != nil {
		return current
	}
	before, err := time.Parse(time.RFC3339Nano, current)
	if err != nil || parsed.Before(before) {
		return candidate
	}
	return current
}

func laterExecutionTime(current, candidate string) string {
	parsed, err := time.Parse(time.RFC3339Nano, candidate)
	if err != nil {
		return current
	}
	before, err := time.Parse(time.RFC3339Nano, current)
	if err != nil || parsed.After(before) {
		return candidate
	}
	return current
}

// Backfill only timestamped lifecycle observations. updated_at is unsuitable:
// later knowledge/report edits can change it after execution has ended.
func (s *Store) recoverTaskExecutionTimes() error {
	return s.transaction(func(tx *sql.Tx) error {
		tasks, err := list[Task](tx, "task")
		if err != nil {
			return err
		}
		runs, err := list[RuntimeRun](tx, "runtime_run")
		if err != nil {
			return err
		}
		byTask := map[string][]RuntimeRun{}
		for _, run := range runs {
			byTask[run.TaskID] = append(byTask[run.TaskID], run)
		}
		for _, task := range tasks {
			if task.Status == "deleting" {
				continue
			}
			start, end := "", ""
			for _, ev := range task.Events {
				if ev.Kind == "scheduler" && (ev.DispatchModule != "" || strings.HasPrefix(ev.Message, "开始执行")) {
					start = earlierExecutionTime(start, ev.CreatedAt)
				}
				if task.Status == "completed" && (ev.Kind == "module_completed" || ev.Kind == "node_completed") ||
					task.Status == "failed" && ev.Kind == "error" ||
					task.Status == "cancelled" && ev.Kind == "scheduler" && strings.HasPrefix(ev.Message, "任务已取消") {
					end = laterExecutionTime(end, ev.CreatedAt)
				}
			}
			for _, run := range byTask[task.ID] {
				start = earlierExecutionTime(start, run.CreatedAt)
				if run.Status == task.Status && (task.Status == "completed" || task.Status == "failed" || task.Status == "cancelled") {
					end = laterExecutionTime(end, run.UpdatedAt)
				}
			}
			changed := false
			if task.StartedAt == "" && start != "" {
				task.StartedAt, changed = start, true
			}
			if task.EndedAt == "" && end != "" {
				task.EndedAt, changed = end, true
			}
			if changed {
				if err := save(tx, "task", task.ID, task); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// RFC3339Nano omits trailing fractional zeros; lexical ordering can therefore
// reject a later observation (e.g. .1Z versus .11Z). Compare actual instants.
func executionTimeAtOrAfter(value, lower string) bool {
	if lower == "" {
		return true
	}
	v, e := time.Parse(time.RFC3339Nano, value)
	if e != nil {
		return false
	}
	l, e := time.Parse(time.RFC3339Nano, lower)
	return e == nil && !v.Before(l)
}
