package platform

import "net/http"

func (rt *RuntimeIntegration) registerDiscoveryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/tasks/{id}/discovery/start", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		task, err := rt.startAPIDiscovery(r.PathValue("id"))
		respond(w, 202, task, err)
	})
	mux.HandleFunc("POST /api/tasks/{id}/discovery/stop", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		taskID := r.PathValue("id")
		session := rt.deviceSession(taskID)
		if session == nil || session.task.Discovery == nil {
			respond(w, 409, nil, conflict("采集已结束或不可用，请重新开始"))
			return
		}
		_, err := rt.store.updateDiscovery(taskID, func(task *Task, discovery *APIDiscovery) error {
			if discovery.RunID != session.run.ID || (discovery.Status != discoveryPreparing && discovery.Status != discoveryObserving) {
				return conflict("采集会话已改变或正在结束")
			}
			discovery.Status = discoveryStopping
			return nil
		})
		if err != nil {
			respond(w, 409, nil, err)
			return
		}
		session.cancel()
		<-session.done
		task, err := rt.store.updateDiscovery(taskID, func(task *Task, discovery *APIDiscovery) error {
			if discovery.RunID != session.run.ID || discovery.Status != discoveryStopping {
				return conflict("采集会话已改变")
			}
			discovery.Status = discoveryCompleted
			event(task, "discovery", "已结束采集；候选入口仅供核对，不代表测试授权。")
			return nil
		})
		if err == nil {
			task, err = rt.store.suggestAPIOrigin(r.Context(), task)
		}
		respond(w, 200, task, err)
	})
	mux.HandleFunc("POST /api/tasks/{id}/discovery/select", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Origin string `json:"origin"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		task, err := rt.store.updateDiscovery(r.PathValue("id"), func(task *Task, discovery *APIDiscovery) error {
			for _, candidate := range discovery.Candidates {
				if candidate.Origin == body.Origin {
					discovery.Selected = body.Origin
					event(task, "discovery", "已标记业务入口："+body.Origin+"；未启动测试。")
					return nil
				}
			}
			return bad("只能标记本任务实际观察到的入口")
		})
		respond(w, 200, task, err)
	})
}

func (rt *RuntimeIntegration) startAPIDiscovery(taskID string) (Task, error) {
	return rt.startDeviceSession(taskID, "discovery", func(task *Task, runID string) error {
		normalizeDiscovery(task)
		discovery := task.Discovery
		if discovery == nil {
			return conflict("该任务未启用接口采集")
		}
		if discovery.active() {
			return conflict("采集尚未结束")
		}
		discovery.Status, discovery.RunID, discovery.Error, discovery.Suggested = discoveryPreparing, runID, "", ""
		event(task, "discovery", "正在准备设备并打开 APK，只记录流量元数据。")
		return nil
	}, func(runID, pkg string) error {
		_, err := rt.store.updateDiscovery(taskID, func(task *Task, discovery *APIDiscovery) error {
			if discovery.RunID != runID || discovery.Status != discoveryPreparing {
				return conflict("采集会话已改变")
			}
			discovery.Status = discoveryObserving
			event(task, "discovery", "App 已打开；操作业务页面即可采集。TLS 密文只记录目的地址。")
			return nil
		})
		return err
	}, func(runID, status, detail string) {
		_, _ = rt.store.updateDiscovery(taskID, func(task *Task, discovery *APIDiscovery) error {
			if discovery.RunID == runID && (discovery.Status == discoveryPreparing || discovery.Status == discoveryObserving) {
				discovery.Status, discovery.Error = status, detail
				event(task, "discovery", detail)
			}
			return nil
		})
	})
}

func (rt *RuntimeIntegration) recoverAPIDiscoveries() {
	_ = rt.store.recoverDeviceSessionTasks(`SELECT body FROM records WHERE kind='task' AND json_extract(body,'$.api_discovery') IS NOT NULL AND (json_extract(body,'$.login_preparation.mode')='discovery' OR json_extract(body,'$.api_discovery.status') IN ('preparing','observing','stopping'))`, func(task *Task) {
		normalizeDiscovery(task)
		if task.Discovery.active() {
			task.Discovery.Status = "interrupted"
			task.Discovery.Error = "服务重启中断了接口采集；已观察到的入口已保留。"
			task.UpdatedAt = now()
			event(task, "discovery", task.Discovery.Error)
		}
	})
}
