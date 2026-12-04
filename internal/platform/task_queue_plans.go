package platform

import (
	"database/sql"
	"fmt"
	"net/http"
)

type TaskSchedule struct {
	PlanID string `json:"plan_id"`
	Mode   string `json:"mode"`
	Stage  int    `json:"stage"`
}

type QueuePlanInput struct {
	Revision int64      `json:"revision"`
	Mode     string     `json:"mode"`
	Stages   [][]string `json:"stages"`
}

// Reservations survive queue cancellation until the actual worker has exited.
// All accesses are serialized by Store.transaction / Store.mu.
type runtimeReservation struct {
	TaskID       string
	DeviceSerial string
	Scheduling   *TaskSchedule
}

func (r runtimeReservation) cohort() string {
	if r.Scheduling != nil && r.Scheduling.PlanID != "" {
		return r.Scheduling.PlanID
	}
	return r.TaskID
}

func (r runtimeReservation) stage() int {
	if r.Scheduling != nil {
		return r.Scheduling.Stage
	}
	return 1
}

func queueCohort(t Task) string {
	if t.Scheduling != nil && t.Scheduling.PlanID != "" {
		return t.Scheduling.PlanID
	}
	return t.ID
}

func taskQueueStage(t Task) int {
	if t.Scheduling != nil {
		return t.Scheduling.Stage
	}
	return 1
}

func (s *Store) ApplyQueuePlan(in QueuePlanInput) (TaskQueueState, error) {
	return s.applyQueuePlan(in, false)
}

func (s *Store) applyQueuePlan(in QueuePlanInput, layout bool) (TaskQueueState, error) {
	checks := map[string]packingCheck{}
	for _, stage := range in.Stages {
		for _, taskID := range stage {
			if _, ok := checks[taskID]; ok {
				continue
			}
			check, err := s.samplePackingReview(taskID)
			if err != nil {
				return TaskQueueState{}, err
			}
			checks[taskID] = check
		}
	}
	var blocked bool
	err := s.transaction(func(tx *sql.Tx) error {
		revision, err := queueRevisionTx(tx)
		if err != nil {
			return err
		}
		if revision != in.Revision {
			return &Error{409, "队列已变化，请刷新后重新编排"}
		}
		if in.Mode != "serial" && in.Mode != "parallel" && in.Mode != "mixed" {
			return bad("请选择串行、并行或混合编排")
		}
		if len(in.Stages) == 0 || (in.Mode == "parallel" && len(in.Stages) != 1) {
			return bad("并行编排须为一个阶段，编排不能为空")
		}
		rows, err := queueRows(tx)
		if err != nil {
			return err
		}
		tasks, err := list[Task](tx, "task")
		if err != nil {
			return err
		}
		byID := map[string]Task{}
		activeCohorts := map[string]bool{}
		activeTasks := map[string]bool{}
		for _, task := range tasks {
			byID[task.ID] = task
		}
		for _, row := range rows {
			if row.Status == "running" {
				activeTasks[row.TaskID] = true
				activeCohorts[queueCohort(byID[row.TaskID])] = true
			}
		}
		for _, reservation := range s.runtimeActive {
			activeTasks[reservation.TaskID] = true
			activeCohorts[queueCohort(byID[reservation.TaskID])] = true
		}
		selected := map[string]bool{}
		flat := []string{}
		planID := id("queue_plan")
		schedules := map[string]*TaskSchedule{}
		for index, stage := range in.Stages {
			if len(stage) == 0 || (in.Mode == "serial" && len(stage) != 1) {
				return bad("串行每阶段只能有一个任务，阶段不能为空")
			}
			devices := map[string]string{}
			for _, taskID := range stage {
				if selected[taskID] {
					return bad("同一任务不能重复加入编排")
				}
				task, ok := byID[taskID]
				if !ok {
					return &Error{404, "任务不存在"}
				}
				if task.Status == "running" || task.Status == "completed" || task.Status == "deleting" || allModulesDone(task) {
					return &Error{409, "运行中或已完成的任务不能重新编排"}
				}
				if activeTasks[task.ID] || !layout && activeCohorts[queueCohort(task)] {
					return &Error{409, "该编排已有任务运行，请等待退出后再修改"}
				}
				if serial := task.DeviceSerial; serial != "" {
					if previous := devices[serial]; previous != "" {
						return bad(fmt.Sprintf("第 %d 阶段设备冲突：%s 与 %s 使用同一设备 %s，请分到不同阶段", index+1, previous, task.Name, serial))
					}
					devices[serial] = task.Name
				}
				selected[taskID] = true
				flat = append(flat, taskID)
				schedules[taskID] = &TaskSchedule{PlanID: planID, Mode: in.Mode, Stage: index + 1}
			}
		}
		for _, taskID := range flat {
			task := byID[taskID]
			checks[taskID].apply(&task)
			byID[taskID] = task
			if task.PackingReview != "" {
				blocked = true
				if err = save(tx, "task", taskID, task); err != nil {
					return err
				}
			}
		}
		if blocked {
			return nil
		}
		if layout {
			for _, row := range rows {
				if row.Status == "queued" && !activeTasks[row.TaskID] && !selected[row.TaskID] {
					return &Error{409, "队列已变化，拖动布局须包含全部等待任务，请刷新后重试"}
				}
			}
			if err = save(tx, "queue_meta", "dispatch-control", queueDispatchControl{true}); err != nil {
				return err
			}
		}
		for _, taskID := range flat {
			task := byID[taskID]
			task.Scheduling = schedules[taskID]
			for _, module := range queueModules(task) {
				if moduleDone(task, module) {
					continue
				}
				entry, err := get[QueueEntry](tx, moduleQueueKind, task.ID+"_"+module)
				if err != nil && err != errNotFound {
					return err
				}
				if entry.Status != "queued" && !(layout && (entry.Status == "waiting_device" || entry.Status == "waiting_user")) {
					if err = enqueueModuleTx(tx, &task, module); err != nil {
						return err
					}
				}
			}
			event(&task, "queue_plan", fmt.Sprintf("任务编排已保存：%s，第 %d 阶段；同阶段设备互斥。", in.Mode, task.Scheduling.Stage))
			if err = save(tx, "task", task.ID, task); err != nil {
				return err
			}
		}
		rows, err = queueRows(tx)
		if err != nil {
			return err
		}
		running := map[string]bool{}
		for _, row := range rows {
			if row.Status == "running" {
				running[row.TaskID] = true
			}
		}
		seen := map[string]bool{}
		ordered := []string{}
		inserted := false
		for _, row := range rows {
			if row.Status != "queued" || running[row.TaskID] || seen[row.TaskID] {
				continue
			}
			seen[row.TaskID] = true
			if selected[row.TaskID] {
				if !inserted {
					ordered = append(ordered, flat...)
					inserted = true
				}
			} else {
				ordered = append(ordered, row.TaskID)
			}
		}
		revision, err = queueRevisionTx(tx)
		if err != nil {
			return err
		}
		if err = orderTaskQueueTx(tx, ordered, revision); err != nil {
			return err
		}
		return s.dispatchModuleQueue(tx)
	})
	if err != nil {
		return TaskQueueState{}, err
	}
	if blocked {
		return TaskQueueState{}, conflict("编排未入队：请先在任务详情确认加固标记")
	}
	return s.TaskQueue()
}

func (s *Store) registerQueuePlanRoute(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/queue/tasks/plan", func(w http.ResponseWriter, r *http.Request) {
		var in QueuePlanInput
		if !jsonBody(w, r, &in) {
			return
		}
		state, err := s.ApplyQueuePlan(in)
		respond(w, 200, state, err)
	})
}
