package platform

import (
	"fmt"
	"net/http"
)

type TaskLoginPreparation struct {
	Mode          string   `json:"mode"`
	Status        string   `json:"status"`
	SessionState  string   `json:"session_state"`
	RunID         string   `json:"run_id,omitempty"`
	Package       string   `json:"package,omitempty"`
	Error         string   `json:"error,omitempty"`
	CredentialIDs []string `json:"credential_ids"`
	ConfirmedAt   string   `json:"confirmed_at,omitempty"`
}

func loginInProgress(login *TaskLoginPreparation) bool {
	return login != nil && (login.Status == "preparing" || login.Status == "awaiting_login" || login.Status == "confirming")
}

func (s *Store) setTaskLogin(taskID string, update func(*Task) error) (Task, error) {
	return s.updateDeviceSessionTask(taskID, func(task *Task) error {
		if task.Discovery != nil {
			return conflict("接口采集任务不支持登录准备")
		}
		return update(task)
	})
}

func (rt *RuntimeIntegration) registerLoginRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/tasks/{id}/login", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Mode string `json:"mode"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		if body.Mode != "skip" && body.Mode != "install" {
			respond(w, 400, nil, bad("mode 必须为 skip 或 install"))
			return
		}
		current, err := rt.store.Task(r.PathValue("id"))
		if err != nil || current.Discovery != nil {
			if err == nil {
				err = conflict("接口采集任务不支持更改登录模式")
			}
			respond(w, 409, nil, err)
			return
		}
		rt.stopDeviceSession(r.PathValue("id"))
		task, err := rt.store.setTaskLogin(r.PathValue("id"), func(t *Task) error {
			t.Login = &TaskLoginPreparation{Mode: body.Mode, Status: "not_requested", SessionState: "not_provided", CredentialIDs: []string{}}
			return nil
		})
		respond(w, 200, task, err)
	})
	mux.HandleFunc("POST /api/tasks/{id}/login/prepare", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		task, err := rt.startTaskLogin(r.PathValue("id"))
		respond(w, 202, task, err)
	})

	mux.HandleFunc("POST /api/tasks/{id}/login/confirm", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		taskID := r.PathValue("id")
		session := rt.deviceSession(taskID)
		if session == nil || session.task.Discovery != nil {
			respond(w, 409, nil, conflict("登录准备已结束或不可用，请重新准备"))
			return
		}
		_, err := rt.store.setTaskLogin(taskID, func(task *Task) error {
			if task.Login == nil || task.Login.RunID != session.run.ID || task.Login.Status != "awaiting_login" {
				return conflict("先等待 App 打开，再确认人工登录")
			}
			task.Login.Status = "confirming"
			return nil
		})
		if err != nil {
			respond(w, 409, nil, err)
			return
		}
		session.cancel()
		<-session.done
		task, err := rt.store.setTaskLogin(taskID, func(task *Task) error {
			if task.Login == nil || task.Login.RunID != session.run.ID || task.Login.Status != "confirming" {
				return conflict("登录准备已改变")
			}
			task.Login.Status = "ready"
			task.Login.SessionState = "user_confirmed"
			task.Login.ConfirmedAt = now()
			event(task, "login", "用户已确认人工登录；是否可用以只读验证为准，已观察会话保存在加密情报中。")
			return nil
		})
		respond(w, 200, task, err)
	})
}

func (rt *RuntimeIntegration) startTaskLogin(taskID string) (Task, error) {
	return rt.startDeviceSession(taskID, "login", func(t *Task, runID string) error {
		if t.Discovery != nil {
			return conflict("接口采集任务不支持登录准备")
		}
		if loginInProgress(t.Login) {
			return conflict("登录准备尚未结束")
		}
		if t.Login == nil || t.Login.Mode != "install" {
			return bad("请先选择安装并人工登录")
		}
		if len(taskSampleIDs(*t)) == 0 {
			return bad("人工登录需要先选择 APK 样本")
		}
		module := t.Module
		if module == "both" {
			module = "reverse"
		}
		bundle := runtimeForModule(*t, module)
		if bundle == nil || !bundle.Selection.Network {
			return bad("人工登录需要启用本任务网络访问，请在任务配置中开启后创建")
		}
		t.Login = &TaskLoginPreparation{Mode: "install", Status: "preparing", SessionState: "not_provided", RunID: runID, CredentialIDs: []string{}}
		event(t, "login", "安装并打开选定 APK，等待用户人工登录；不启动 AI 分析。")
		return nil
	}, func(runID, pkg string) error {
		_, err := rt.store.setTaskLogin(taskID, func(task *Task) error {
			if task.Login == nil || task.Login.RunID != runID || task.Login.Status != "preparing" {
				return conflict("登录准备已改变")
			}
			task.Login.Package = pkg
			task.Login.Status = "awaiting_login"
			event(task, "login", "App 已打开，请自行登录，完成后点击确认；不能自动将 App 已打开视为已登录。")
			return nil
		})
		return err
	}, func(runID, status, detail string) {
		_, _ = rt.store.setTaskLogin(taskID, func(task *Task) error {
			if task.Login != nil && task.Login.RunID == runID && (task.Login.Status == "preparing" || task.Login.Status == "awaiting_login") {
				task.Login.Status = status
				task.Login.Error = detail
			}
			return nil
		})
	})
}

func requireTaskLoginReady(task Task) error {
	if task.Login != nil && task.Login.Mode == "install" && task.Login.Status != "ready" {
		return &Error{409, fmt.Sprintf("请先安装并打开 App，完成人工登录并确认后启动任务（当前：%s）", task.Login.Status)}
	}
	return nil
}

func (rt *RuntimeIntegration) recoverLoginPreparations() {
	_ = rt.store.recoverDeviceSessionTasks(`SELECT body FROM records WHERE kind='task' AND json_extract(body,'$.api_discovery') IS NULL AND json_extract(body,'$.login_preparation.status') IN ('preparing','awaiting_login','confirming')`, func(task *Task) {
		task.Login.Status = "interrupted"
		task.Login.Error = "服务重启，登录准备尚未人工确认；请重新准备。临时设备环境由恢复流程处理。"
	})
}
