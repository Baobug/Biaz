package platform

import "database/sql"

func (d *DeviceIntegration) cancelDetachedCaptures(serial string) {
	ids := []string{}
	_ = d.store.transaction(func(tx *sql.Tx) error {
		captures, e := list[ResourceCapture](tx, "resource_capture")
		if e != nil {
			return e
		}
		for _, capture := range captures {
			if capture.Serial == serial {
				ids = append(ids, capture.ID)
			}
		}
		return nil
	})
	d.captureMu.Lock()
	defer d.captureMu.Unlock()
	for _, id := range ids {
		if cancel := d.captures[id]; cancel != nil {
			cancel()
		}
	}
}

// Cancellation is non-blocking. Workers keep runtime/device reservations through
// their ordinary cleanup; task rebinding rejects an exiting worker.
func (rt *RuntimeIntegration) onDeviceUnregistered(serial string) {
	tasks := map[string]bool{}
	generations := []string{}
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		all, e := list[Task](tx, "task")
		if e != nil {
			return e
		}
		for _, t := range all {
			if t.DeviceSerial == serial {
				tasks[t.ID] = true
			}
		}
		for key, reservation := range rt.store.runtimeActive {
			if reservation.DeviceSerial == serial || tasks[reservation.TaskID] {
				generations = append(generations, key)
			}
		}
		return nil
	})
	rt.mu.Lock()
	for _, generation := range generations {
		if worker, ok := rt.workers[generation]; ok {
			worker.cancel()
		}
	}
	rt.mu.Unlock()
	rt.deviceSessionMu.Lock()
	for id, session := range rt.deviceSessions {
		if tasks[id] || session.task.DeviceSerial == serial {
			session.cancel()
		}
	}
	rt.deviceSessionMu.Unlock()
	rt.environmentMu.Lock()
	if job := rt.environments[serial]; job != nil {
		job.cancel()
	}
	rt.environmentMu.Unlock()
}
