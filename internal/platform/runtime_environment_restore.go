package platform

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"baiz/internal/device"
)

func (rt *RuntimeIntegration) journalTask(j *deviceJournal) string {
	if j == nil {
		return ""
	}
	if j.TaskID != "" {
		return j.TaskID
	}
	var taskID string
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		run, err := get[RuntimeRun](tx, "runtime_run", j.RunID)
		if err == nil {
			taskID = run.TaskID
		}
		return err
	})
	return taskID
}

func (rt *RuntimeIntegration) recordEnvironmentRestore(j *deviceJournal, err error) {
	taskID := rt.journalTask(j)
	if taskID == "" {
		return
	}
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		t, readErr := get[Task](tx, "task", taskID)
		if readErr != nil {
			return readErr
		}
		if j.Serial != "" && t.DeviceSerial != j.Serial {
			return nil
		}
		if t.DeviceCapture == nil {
			return nil
		}
		if t.DeviceCapture.RunID != "" && j.RunID != "" && t.DeviceCapture.RunID != j.RunID {
			return nil
		}
		state := t.DeviceCapture
		before := *state
		if err != nil {
			state.Cleanup = "failed"
			state.Status = "cleanup_failed"
			state.Error = err.Error()
		} else {
			state.Status = "stopped"
			state.Preparation = "stopped"
			state.Cleanup = "restored"
			state.Error = ""
			state.VPN = "restored"
			state.DebuggerAddress = ""
			if state.Hook == "ready" || state.Hook == "starting" {
				state.Hook = "stopped"
			}
			if state.Debugger == "ready" || state.Debugger == "starting" {
				state.Debugger = "stopped"
			}
			if j.RootOriginal == "shell" {
				state.Root = "shell"
			}
			if state.HTTPS.Certificate == "device_managed" {
				state.HTTPS.Cleanup = "device_owned"
			} else if state.HTTPS.Cleanup == "pending" || state.HTTPS.Cleanup == "failed" {
				state.HTTPS.Cleanup = "restored"
			}
		}
		if before.Cleanup == state.Cleanup && before.Error == state.Error {
			return nil
		}
		state.UpdatedAt = now()
		event(&t, "device_capture", "任务环境恢复："+state.Cleanup+"。"+state.Error)
		return save(tx, "task", t.ID, t)
	})
}

func (rt *RuntimeIntegration) restoreWithLab(ctx context.Context, lab *device.Lab) error {
	j, err := rt.loadJournal(lab.Serial)
	if err != nil {
		return err
	}
	err = rt.restoreDevice(ctx, lab)
	if j != nil {
		rt.recordEnvironmentRestore(j, err)
	}
	return err
}

// Called by deletion before removing recovery evidence or task files. Device
// commands never run while holding the store transaction/export locks.
func (rt *RuntimeIntegration) restoreTaskEnvironment(ctx context.Context, taskID string) error {
	rt.stopDeviceSession(taskID)
	var task Task
	err := rt.store.transaction(func(tx *sql.Tx) error {
		var err error
		task, err = get[Task](tx, "task", taskID)
		if err != nil {
			return err
		}
		if task.Status == "running" || task.Status == "queued" {
			return &Error{409, "任务仍在执行，请先暂停或取消并等待环境恢复"}
		}
		var active int
		if err = tx.QueryRow(`SELECT count(*) FROM records WHERE json_extract(body,'$.task_id')=? AND json_extract(body,'$.status') IN ('running','queued','requested','downloading')`, taskID).Scan(&active); err != nil {
			return err
		}
		if active > 0 {
			return &Error{409, "任务执行进程或设备操作尚未退出，请稍后删除"}
		}
		return nil
	})
	if err != nil || task.DeviceSerial == "" {
		return err
	}
	j, err := rt.loadJournal(task.DeviceSerial)
	if err != nil || j == nil {
		return err
	}
	if rt.journalTask(j) != taskID {
		return nil
	}
	if rt.devices == nil {
		return &Error{503, "设备服务不可用，任务环境尚未恢复，已保留任务"}
	}
	lab, err := rt.devices.manager.AcquireLab(ctx, task.DeviceSerial)
	if err != nil {
		return &Error{409, "设备离线或正忙，无法恢复任务环境；已保留任务及恢复记录，请连接设备后重试删除"}
	}
	defer lab.Close()
	// Recheck ownership after waiting for the device lease.
	current, err := rt.loadJournal(task.DeviceSerial)
	if err != nil {
		return err
	}
	if current == nil {
		return nil
	}
	if current.RunID != j.RunID {
		return &Error{409, "设备会话已改变，未清理其他任务的配置"}
	}
	if err = rt.restoreWithLab(ctx, lab); err != nil {
		return &Error{409, fmt.Sprint("自动恢复任务环境失败，已保留任务及恢复记录：", err)}
	}
	return nil
}

func (rt *RuntimeIntegration) recoverDeviceEnvironment(ctx context.Context, serial string) {
	if rt.devices == nil {
		return
	}
	j, err := rt.loadJournal(serial)
	if err != nil || j == nil {
		return
	}
	// Active tasks keep the same device lease through setup, execution and
	// cleanup. A short lock timeout skips them instead of delaying scheduling.
	lockCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	lab, err := rt.devices.manager.AcquireLab(lockCtx, serial)
	cancel()
	if err != nil {
		return
	}
	defer lab.Close()
	job, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_ = rt.restoreWithLab(job, lab)
}
