package platform

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
)

// Evidence is read through task-scoped host metadata. Files in the agent's
// workspace are checked against the original host hash before being displayed.
func (rt *RuntimeIntegration) handleUIEvidence(w http.ResponseWriter, r *http.Request) {
	task, err := rt.store.Task(r.PathValue("id"))
	if err != nil {
		respond(w, 404, nil, err)
		return
	}
	var observation uiObservation
	var operation *uiAction
	err = rt.store.transaction(func(tx *sql.Tx) error {
		value, e := get[uiObservation](tx, "device_ui_snapshot", r.PathValue("evidence"))
		if e == nil {
			observation = value
			if value.TaskID != task.ID || value.ProjectID != task.ProjectID {
				return errNotFound
			}
			return nil
		}
		if e != errNotFound {
			return e
		}
		action, e := get[uiAction](tx, "device_ui_action", r.PathValue("evidence"))
		if e != nil {
			return e
		}
		if action.TaskID != task.ID || action.ProjectID != task.ProjectID {
			return errNotFound
		}
		operation = &action
		if action.AfterID != "" {
			observation, e = get[uiObservation](tx, "device_ui_snapshot", action.AfterID)
			if e != nil {
				return e
			}
			if observation.TaskID != task.ID || observation.RunID != action.RunID {
				return errNotFound
			}
		}
		return nil
	})
	if err != nil {
		respond(w, 404, nil, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	path, digest, mime := "", "", "application/json"
	if r.URL.Query().Get("view") == "image" && observation.ImagePath != "" {
		path, digest, mime = observation.ImagePath, observation.ImageSHA256, "image/png"
	}
	if r.URL.Query().Get("view") == "data" && observation.JSONPath != "" {
		path, digest = observation.JSONPath, observation.JSONSHA256
	}
	if path == "" {
		var op any
		if operation != nil {
			op = map[string]any{"id": operation.ID, "action": operation.Action, "status": operation.Status, "created_at": operation.CreatedAt, "finished_at": operation.FinishedAt, "before_snapshot_id": operation.BeforeID, "after_snapshot_id": operation.AfterID, "error": operation.Error}
		}
		reply(w, 200, map[string]any{"operation": op, "observation": observation, "notice": "动作未确认或该观察没有截图时只展示元数据；使用 view=data 读取有校验的结构观察。"})
		return
	}
	workspace, err := rt.store.taskDirectory(task)
	if err != nil {
		respond(w, 500, nil, err)
		return
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		respond(w, 404, nil, err)
		return
	}
	defer root.Close()
	file, err := root.Open(path)
	if err != nil {
		respond(w, 404, nil, err)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
		respond(w, 409, nil, &Error{409, "界面证据文件无效或超过大小上限"})
		return
	}
	raw, err := io.ReadAll(io.LimitReader(file, (8<<20)+1))
	if err != nil || len(raw) > 8<<20 {
		respond(w, 409, nil, &Error{409, "界面证据读取失败或超过大小上限"})
		return
	}
	hash := sha256.Sum256(raw)
	if digest == "" || hex.EncodeToString(hash[:]) != digest {
		respond(w, 409, nil, &Error{409, "界面证据已改变或缺少原始指纹，无法作为原始观察展示"})
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", fmt.Sprint(len(raw)))
	_, _ = w.Write(raw)
}
