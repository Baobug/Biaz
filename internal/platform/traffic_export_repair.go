package platform

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

// Restore missing workspace copies from authenticated database originals.
// Historical failures remain in the audit; this never sends target requests.
func (s *Store) RepairTrafficExports(taskID, runID string) (int, error) {
	var task Task
	var capture TrafficCapture
	var ids []string
	err := s.transaction(func(tx *sql.Tx) error {
		var e error
		task, e = get[Task](tx, "task", taskID)
		if e != nil {
			return e
		}
		if task.Status == "running" || task.Status == "queued" || task.Status == "deleting" {
			return &Error{409, "请先暂停任务再恢复流量导出副本"}
		}
		if _, _, e = contextInTx(tx, task.ProjectID, task.ID, true); e != nil {
			return e
		}
		cs, e := list[TrafficCapture](tx, "traffic_capture")
		if e != nil {
			return e
		}
		for _, c := range cs {
			if c.TaskID == task.ID && c.ProjectID == task.ProjectID && c.RunID == runID {
				capture = c
				break
			}
		}
		if capture.ID == "" || !safeStorageID(runID) {
			return errNotFound
		}
		rows, e := tx.Query("SELECT id FROM traffic WHERE task_id=? AND project_id=? AND run_id=?", task.ID, task.ProjectID, runID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if e = rows.Scan(&id); e != nil {
				return e
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, err
	}
	root, err := s.taskDirectory(task)
	if err != nil {
		return 0, err
	}
	if _, err = workspaceDir(root, filepath.Join("traffic", runID)); err != nil {
		return 0, err
	}
	restored := 0
	for _, id := range ids {
		path := filepath.Join(root, "traffic", runID, id+".json")
		if !safeStorageID(id) {
			return restored, bad("无效流量标识")
		}
		if info, e := os.Lstat(path); e == nil {
			if !info.Mode().IsRegular() {
				return restored, bad("流量副本不是普通文件")
			}
			continue
		} else if !os.IsNotExist(e) {
			return restored, e
		}
		var raw []byte
		err = s.transaction(func(tx *sql.Tx) error {
			var sealed []byte
			if e := tx.QueryRow("SELECT sealed FROM traffic WHERE id=? AND project_id=? AND task_id=? AND run_id=?", id, task.ProjectID, task.ID, runID).Scan(&sealed); e != nil {
				return e
			}
			n := s.aead.NonceSize()
			if len(sealed) < n {
				return fmt.Errorf("流量原始记录损坏：%s", id)
			}
			var e error
			raw, e = s.aead.Open(nil, sealed[:n], sealed[n:], []byte(id+":"+task.ProjectID+":"+task.ID+":"+runID))
			return e
		})
		if err != nil {
			return restored, err
		}
		if !json.Valid(raw) {
			return restored, fmt.Errorf("流量原始记录不是有效JSON：%s", id)
		}
		if err = s.exportTrafficFile(capture, raw, id); err != nil {
			return restored, err
		}
		restored++
	}
	if restored > 0 {
		err = s.transaction(func(tx *sql.Tx) error {
			current, e := get[Task](tx, "task", task.ID)
			if e != nil {
				return e
			}
			current.UpdatedAt = now()
			event(&current, "traffic_export_recovered", fmt.Sprintf("从加密原始流量恢复 %d 个缺失的工作目录副本（运行 %s）；原失败记录保留，未重新请求目标。", restored, runID))
			return save(tx, "task", current.ID, current)
		})
	}
	return restored, err
}

func (s *Store) registerTrafficExportRepair(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/tasks/{id}/traffic/repair-exports", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			RunID string `json:"run_id"`
		}
		if !jsonBody(w, r, &in) {
			return
		}
		n, err := s.RepairTrafficExports(r.PathValue("id"), in.RunID)
		respond(w, 200, map[string]any{"restored": n, "run_id": in.RunID, "target_requests": 0}, err)
	})
}
