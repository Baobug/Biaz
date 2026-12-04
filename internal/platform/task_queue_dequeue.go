package platform

import (
	"database/sql"
	"net/http"
)

// Dequeue removes only pending work, never cancels an executing turn and never
// resets progress, evidence, timestamps or the task's frozen execution settings.
func (s *Store) DequeueTasks(taskIDs []string, revision int64) (TaskQueueState, error) {
	if len(taskIDs) == 0 {
		return TaskQueueState{}, bad("请选择要移回未排队的任务")
	}
	err := s.transaction(func(tx *sql.Tx) error {
		current, err := queueRevisionTx(tx)
		if err != nil {
			return err
		}
		if current != revision {
			return &Error{409, "队列已变化，请刷新后重试"}
		}
		rows, err := queueRows(tx)
		if err != nil {
			return err
		}
		active, pending := map[string]bool{}, map[string]bool{}
		for _, row := range rows {
			if row.Status == "running" {
				active[row.TaskID] = true
			}
			if row.Status == "queued" {
				pending[row.TaskID] = true
			}
		}
		for _, reservation := range s.runtimeActive {
			active[reservation.TaskID] = true
		}
		selected := map[string]Task{}
		for _, taskID := range taskIDs {
			if _, duplicate := selected[taskID]; duplicate {
				return bad("移回任务不能重复")
			}
			if active[taskID] {
				return &Error{409, "任务仍在执行或收尾，请先暂停并等待退出"}
			}
			if !pending[taskID] {
				return &Error{409, "任务已离开等待队列，请刷新后重试"}
			}
			task, err := get[Task](tx, "task", taskID)
			if err != nil {
				return err
			}
			if task.Status == "running" || task.Status == "completed" || task.Status == "deleting" {
				return &Error{409, "当前任务状态不可移回未排队"}
			}
			selected[taskID] = task
		}
		// Queue editing holds future admission; existing executing turns continue.
		if err = save(tx, "queue_meta", "dispatch-control", queueDispatchControl{true}); err != nil {
			return err
		}
		for _, row := range rows {
			if _, ok := selected[row.TaskID]; !ok {
				continue
			}
			if row.Status == "queued" || row.Status == "waiting_device" || row.Status == "waiting_user" {
				row.Status, row.UpdatedAt = "paused", now()
				if err = save(tx, moduleQueueKind, row.ID, row); err != nil {
					return err
				}
			}
		}
		for _, id := range taskIDs {
			task := selected[id]
			if task.Status == "queued" || task.Status == "waiting_device" || task.Status == "waiting_user" {
				setTaskStatus(&task, "paused")
			}
			task.Scheduling = nil
			task.QueuePosition = 0
			if task.Validation != nil && (task.Validation.Status == "queued" || task.Validation.Status == "waiting_device" || task.Validation.Status == "waiting_user") {
				task.Validation.Status = "paused"
			}
			event(&task, "queue_removed", "已移回未排队，进度、证据和原有执行设置保留；可重新拖入队列。")
			if err = save(tx, "task", task.ID, task); err != nil {
				return err
			}
		}
		anchor, err := get[activeQueuedTask](tx, "queue_active", "active-task")
		if err != nil && err != errNotFound {
			return err
		}
		if _, removed := selected[anchor.TaskID]; removed {
			if err = save(tx, "queue_active", "active-task", activeQueuedTask{}); err != nil {
				return err
			}
		}
		return bumpQueue(tx)
	})
	if err != nil {
		return TaskQueueState{}, err
	}
	return s.TaskQueue()
}

func (s *Store) registerTaskQueueDequeue(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/queue/tasks/dequeue", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Revision int64    `json:"revision"`
			TaskIDs  []string `json:"task_ids"`
		}
		if !jsonBody(w, r, &input) {
			return
		}
		state, err := s.DequeueTasks(input.TaskIDs, input.Revision)
		respond(w, 200, state, err)
	})
}
