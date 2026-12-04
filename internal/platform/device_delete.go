package platform

import (
	"baiz/internal/device"
	"context"
	"database/sql"
)

// Detach fences task admission and parks affected work atomically. Existing
// leases still belong to their old workers until those workers actually exit.
func (r deviceRegistry) Detach(ctx context.Context, serial string) error {
	return r.Delete(ctx, serial)
}
func (r deviceRegistry) Delete(ctx context.Context, serial string) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	return r.store.transaction(func(tx *sql.Tx) error {
		if _, e := get[map[string]any](tx, "device", "android:"+serial); e != nil {
			return e
		}
		tasks, e := list[Task](tx, "task")
		if e != nil {
			return e
		}
		bound := map[string]bool{}
		for _, task := range tasks {
			if task.DeviceSerial != serial {
				continue
			}
			bound[task.ID] = true
			if task.Status == "running" || task.Status == "queued" || task.Status == "waiting_device" || task.Status == "waiting_user" {
				setTaskStatus(&task, "paused")
				task.QueuePosition = 0
				for i := range task.Nodes {
					if task.Nodes[i].Status == "running" || task.Nodes[i].Status == "queued" {
						task.Nodes[i].Status = "paused"
					}
				}
				for i := range task.ValidationAttempts {
					if task.ValidationAttempts[i].Status == "running" {
						task.ValidationAttempts[i].Status = "interrupted"
						task.ValidationAttempts[i].CompletedAt = now()
					}
				}
				if task.Validation != nil && task.Validation.Status != "completed" {
					task.Validation.Status = "paused"
				}
			}
			event(&task, "device_removed", "设备 "+serial+" 已移除注册；任务、证据、线程和文件保留。待原执行回合退出后，可更换已注册设备继续。原设备恢复记录按原序列号保留。")
			if e = save(tx, "task", task.ID, task); e != nil {
				return e
			}
		}
		rows, e := queueRows(tx)
		if e != nil {
			return e
		}
		for _, row := range rows {
			if bound[row.TaskID] && (row.Status == "running" || row.Status == "queued" || row.Status == "waiting_device" || row.Status == "waiting_user") {
				row.Status = "paused"
				row.UpdatedAt = now()
				if e = save(tx, moduleQueueKind, row.ID, row); e != nil {
					return e
				}
			}
		}
		anchor, e := get[activeQueuedTask](tx, "queue_active", "active-task")
		if e != nil && e != errNotFound {
			return e
		}
		if bound[anchor.TaskID] {
			if e = save(tx, "queue_active", "active-task", activeQueuedTask{}); e != nil {
				return e
			}
		}
		for _, kind := range []string{"resource_capture", "device_action"} {
			if _, e = tx.Exec(`UPDATE records SET body=json_set(body,'$.status','interrupted','$.error','设备已移除注册；保留已有材料与恢复记录','$.updated_at',?) WHERE kind=? AND json_extract(body,'$.serial')=? AND json_extract(body,'$.status') IN ('running','requested')`, now(), kind, serial); e != nil {
				return e
			}
		}
		state, e := get[DeviceEnvironment](tx, "device_environment", "environment:"+serial)
		if e != nil && e != errNotFound {
			return e
		}
		if e == errNotFound {
			state = defaultDeviceEnvironment(serial)
		}
		var pending int
		if e = tx.QueryRow(`SELECT count(*) FROM records WHERE (kind='device_journal' AND id=?) OR (kind='device_environment_lease' AND id=?)`, "capture:"+serial, "environment_lease:"+serial).Scan(&pending); e != nil {
			return e
		}
		state.Config.Enabled = false
		state.Status = "unregistered"
		state.RecoveryPending = pending > 0
		state.UpdatedAt = now()
		if state.RecoveryPending {
			state.Error = "原设备有待恢复配置，记录已保留；重新注册该序列号后再恢复，不影响任务更换其他设备。"
		} else {
			state.Error = ""
		}
		if e = save(tx, "device_environment", "environment:"+serial, state); e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if _, e = tx.Exec("DELETE FROM records WHERE kind='device' AND id=?", "android:"+serial); e != nil {
			return e
		}
		return bumpQueue(tx)
	})
}

// Probe/root completion may update a registration, but cannot recreate a row
// deleted while the physical operation was in flight.
func (r deviceRegistry) Update(ctx context.Context, d device.Device) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	return r.store.transaction(func(tx *sql.Tx) error {
		previous, e := get[device.Device](tx, "device", "android:"+d.Serial)
		if e == errNotFound {
			return &Error{409, "设备已移除注册，原设备操作结果不再更新注册库"}
		}
		if e != nil {
			return e
		}
		d.Name = previous.Name
		if d.AVDName == "" {
			d.AVDName = previous.AVDName
		}
		if d.DeviceName == "" {
			d.DeviceName = previous.DeviceName
		}
		d.Registered = true
		return save(tx, "device", "android:"+d.Serial, d)
	})
}
