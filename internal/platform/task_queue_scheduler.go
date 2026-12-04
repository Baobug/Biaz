package platform

import (
	"database/sql"
	"strings"
)

func loadDispatchRound(tx *sql.Tx, task *Task) error {
	if task.DispatchRound != 0 {
		return nil
	}
	var historical int
	if task.Mode == "native" {
		if err := tx.QueryRow(`SELECT count(*) FROM records WHERE kind='runtime_run' AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.module') IN ('reverse','backend','validation')`, task.ID).Scan(&historical); err != nil {
			return err
		}
	}
	for _, item := range task.Events {
		if item.Kind == "scheduler" && (item.DispatchModule != "" || strings.HasPrefix(item.Message, "开始执行") && strings.Contains(item.Message, "方向")) {
			task.DispatchRound++
		}
	}
	task.DispatchRound = max(task.DispatchRound, historical)
	return nil
}

func queuePending(status string) bool {
	return status == "queued" || status == "running" || status == "waiting_device" || status == "waiting_user"
}

func (s *Store) dispatchPlannedQueue(tx *sql.Tx) error {
	paused, err := queueDispatchPausedTx(tx)
	if err != nil {
		return err
	}
	if paused {
		return nil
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
	for _, task := range tasks {
		byID[task.ID] = task
	}
	active, err := get[activeQueuedTask](tx, "queue_active", "active-task")
	if err != nil && err != errNotFound {
		return err
	}
	cohort := ""
	// A cancelled worker still owns its stage and device until cleanup ends.
	for _, reservation := range s.runtimeActive {
		cohort = reservation.cohort()
		break
	}
	if cohort == "" {
		for _, row := range rows {
			if row.Status == "running" {
				cohort = queueCohort(byID[row.TaskID])
				break
			}
		}
	}
	if cohort == "" && active.TaskID != "" {
		key := queueCohort(byID[active.TaskID])
		for _, row := range rows {
			task := byID[row.TaskID]
			if queueCohort(task) == key && (row.Status == "queued" || task.Scheduling != nil && queuePending(row.Status)) {
				cohort = key
				break
			}
		}
	}
	if cohort == "" {
		for _, row := range rows {
			if row.Status == "queued" {
				cohort = queueCohort(byID[row.TaskID])
				active.TaskID = row.TaskID
				break
			}
		}
	}
	if cohort == "" {
		return nil
	}
	stage := int(^uint(0) >> 1)
	busyTasks, busyDevices := map[string]bool{}, map[string]bool{}
	for _, reservation := range s.runtimeActive {
		busyTasks[reservation.TaskID] = true
		if reservation.DeviceSerial != "" {
			busyDevices[reservation.DeviceSerial] = true
		}
		if reservation.cohort() == cohort {
			stage = min(stage, reservation.stage())
		}
	}
	for _, row := range rows {
		task := byID[row.TaskID]
		if row.Status == "running" {
			busyTasks[task.ID] = true
			if task.DeviceSerial != "" {
				busyDevices[task.DeviceSerial] = true
			}
		}
		if queueCohort(task) == cohort && queuePending(row.Status) {
			stage = min(stage, taskQueueStage(task))
		}
	}
	for _, entry := range rows {
		task := byID[entry.TaskID]
		if entry.Status != "queued" || queueCohort(task) != cohort || taskQueueStage(task) != stage || busyTasks[task.ID] || task.DeviceSerial != "" && busyDevices[task.DeviceSerial] {
			continue
		}
		if task.Status == "cancelled" || task.Status == "failed" || task.Status == "completed" {
			entry.Status = "cancelled"
			if err = save(tx, moduleQueueKind, entry.ID, entry); err != nil {
				return err
			}
			if err = bumpQueue(tx); err != nil {
				return err
			}
			continue
		}
		if _, err = get[Project](tx, "project", entry.ProjectID); err != nil {
			return err
		}
		if task.Mode == "native" && len(taskSampleIDs(task)) > 0 {
			if environment, e := get[DeviceEnvironment](tx, "device_environment", "environment:"+task.DeviceSerial); e == nil && environment.Config.Enabled && environment.Status != "ready" {
				entry.Status, entry.UpdatedAt = "waiting_device", now()
				setTaskStatus(&task, "waiting_device")
				event(&task, "waiting_device", "等待设备管理中的采集基础环境就绪："+environment.Status)
				if err = save(tx, moduleQueueKind, entry.ID, entry); err != nil {
					return err
				}
				if err = save(tx, "task", task.ID, task); err != nil {
					return err
				}
				if err = bumpQueue(tx); err != nil {
					return err
				}
				busyTasks[task.ID] = true
				continue
			}
		}
		if wait, e := applyLoginGateTx(tx, &task, &entry); e != nil {
			return e
		} else if wait {
			busyTasks[task.ID] = true
			continue
		}
		entry.Status, entry.UpdatedAt = "running", now()
		setTaskStatus(&task, "running")
		task.QueuePosition, task.executionModule = 0, entry.Module
		if entry.Module == validationModule && task.Validation != nil {
			task.Validation.Status, task.Validation.StartedAt = "running", now()
		}
		for index := range task.Nodes {
			if task.Nodes[index].Status == "running" {
				task.Nodes[index].Status = "pending"
			}
		}
		markNextRunning(&task)
		if err = loadDispatchRound(tx, &task); err != nil {
			return err
		}
		task.DispatchRound++
		reason := entry.DispatchReason
		if reason == "" {
			reason = "队列就绪"
		}
		event(&task, "scheduler", "已派发"+moduleName(entry.Module)+"模块 · "+reason)
		entry.DispatchReason = ""
		task.Events[len(task.Events)-1].DispatchModule = entry.Module
		if err = save(tx, moduleQueueKind, entry.ID, entry); err != nil {
			return err
		}
		if err = save(tx, "task", task.ID, task); err != nil {
			return err
		}
		byID[task.ID] = task
		busyTasks[task.ID] = true
		if task.DeviceSerial != "" {
			busyDevices[task.DeviceSerial] = true
		}
		active.TaskID = task.ID
		if err = bumpQueue(tx); err != nil {
			return err
		}
	}
	return save(tx, "queue_active", "active-task", active)
}
