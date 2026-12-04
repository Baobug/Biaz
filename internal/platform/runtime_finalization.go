package platform

import (
	"context"
	"database/sql"
	"log"

	"baiz/internal/agent"
)

func (rt *RuntimeIntegration) recordWorkerStartFailure(q QueueEntry, cause error) {
	log.Printf("执行器启动失败 queue=%s: %v", q.ID, cause)
	if err := rt.store.transaction(func(tx *sql.Tx) error {
		entry, err := get[QueueEntry](tx, moduleQueueKind, q.ID)
		if err != nil {
			return err
		}
		if entry.Status != "running" || entry.CreatedAt != q.CreatedAt || entry.UpdatedAt != q.UpdatedAt {
			return nil
		}
		task, err := get[Task](tx, "task", entry.TaskID)
		if err != nil {
			return err
		}
		if task.Status != "running" {
			return nil
		}
		reason := "启动事务失败：" + stopReason(cause)
		if runtimeForModule(task, entry.Module) == nil {
			reason = "缺少模块运行配置"
		}
		event(&task, "worker_start_failed", "已派发但执行器未启动："+reason+"。未执行本轮任务。")
		setTaskStatus(&task, "failed")
		entry.Status, entry.UpdatedAt = "failed", now()
		if entry.Module == validationModule && task.Validation != nil {
			task.Validation.Status, task.Validation.Summary = "failed", reason
		}
		if err = save(tx, "task", task.ID, task); err != nil {
			return err
		}
		if err = save(tx, moduleQueueKind, entry.ID, entry); err != nil {
			return err
		}
		return bumpQueue(tx)
	}); err != nil {
		log.Printf("无法登记启动失败 queue=%s: %v", q.ID, err)
	}
}

// 状态提交失败不能被当成模型仍在运行。原始产出已在工作区保留，
// 只失败当前队列代次，不覆盖用户后续的暂停、取消或新一轮恢复。
func (rt *RuntimeIntegration) failRunFinalization(q QueueEntry, run RuntimeRun, cause error, secrets *secretSet) {
	message := "运行产出已保存，但状态提交失败：" + cause.Error()
	log.Printf("运行结果提交失败 task=%s run=%s: %s", run.TaskID, run.ID, message)
	err := rt.store.transaction(func(tx *sql.Tx) error {
		entry, err := get[QueueEntry](tx, moduleQueueKind, q.ID)
		if err != nil {
			return err
		}
		if entry.Status != "running" || entry.CreatedAt != q.CreatedAt {
			return nil
		}
		task, err := get[Task](tx, "task", run.TaskID)
		if err != nil {
			return err
		}
		if task.Status == "deleting" {
			return nil
		}
		run.Status = "failed"
		run.Error = message
		run.UpdatedAt = now()
		entry.Status = "failed"
		entry.UpdatedAt = now()
		setTaskStatus(&task, "failed")
		for i := range task.CapabilityUses {
			if task.CapabilityUses[i].ID == "role_"+run.ID {
				task.CapabilityUses[i].Status = "failed"
			}
		}
		if q.Module == validationModule && task.Validation != nil {
			task.Validation.Status = "failed"
			task.Validation.Summary = message
		}
		event(&task, "error", "任务自动停止：提交运行状态失败。"+stopReason(cause))
		if err = save(tx, "runtime_run", run.ID, run); err != nil {
			return err
		}
		if err = save(tx, moduleQueueKind, q.ID, entry); err != nil {
			return err
		}
		if err = save(tx, "task", task.ID, task); err != nil {
			return err
		}
		return bumpQueue(tx)
	})
	if err != nil {
		log.Printf("运行失败状态暂时无法写入 task=%s run=%s: %s", run.TaskID, run.ID, err.Error())
	}
}

func (rt *RuntimeIntegration) finalizeRuntime(ctx context.Context, taskID string, q QueueEntry, run RuntimeRun, result agentResult, runErr error, platformValidation bool, audit *taskGuard, secrets *secretSet, spec agent.Spec) {
	autoResumed, commitErr := rt.persistRuntimeOutcome(taskID, q, run, result, runErr, platformValidation, audit)
	if commitErr != nil {
		rt.failRunFinalization(q, run, commitErr, secrets)
		return
	}
	finished, reportTaskErr := rt.store.Task(taskID)
	if reportTaskErr == nil && finished.Mode == "native" && finished.Status == "completed" && !closedWithoutAcceptance(finished) {
		// The task turn is over. Report writing has its own lifetime so the
		// scheduler can release this turn and continue other tasks immediately.
		rt.startFinalReport(taskID, run.ID, secrets, spec)
	} else if e := rt.assembleHostReportContext(ctx, taskID, run.ID, secrets, spec); e != nil {
		_ = rt.store.transaction(func(tx *sql.Tx) error {
			current, err := get[Task](tx, "task", taskID)
			if err != nil {
				return err
			}
			event(&current, "report_error", "报告交付未完成，已保留原始材料："+e.Error())
			return save(tx, "task", current.ID, current)
		})
	}
	if autoResumed {
		// The reservation remains owned until execute and cleanup have returned.
		_ = rt.store.Advance()
	}
}
