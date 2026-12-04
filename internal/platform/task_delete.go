package platform

import (
	"baiz/internal/storage"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type taskDeletionPath struct{ Root, Relative, Trash string }
type taskDeletion struct {
	ID        string             `json:"id"`
	TaskID    string             `json:"task_id"`
	ProjectID string             `json:"project_id"`
	Paths     []taskDeletionPath `json:"paths"`
}
type ownedDeletionDir struct {
	parent      *os.Root
	name, trash string
}

// Open each parent without following executor-controlled symlinks. The Root
// descriptor stays anchored even if an ancestor is renamed concurrently.
func openDeletionDir(path taskDeletionPath) (*ownedDeletionDir, error) {
	if !filepath.IsAbs(path.Root) || filepath.Dir(path.Root) == path.Root || filepath.IsAbs(path.Relative) || !safeStorageID(filepath.Base(path.Relative)) || (!strings.HasPrefix(path.Trash, ".baiz-delete-") || !safeStorageID(strings.TrimPrefix(path.Trash, "."))) {
		return nil, bad("任务清理路径无效")
	}
	info, err := os.Lstat(path.Root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, bad("工作根目录不是普通目录，未执行删除")
	}
	parent, err := os.OpenRoot(path.Root)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(filepath.Dir(path.Relative), string(filepath.Separator)) {
		if !safeStorageID(part) {
			parent.Close()
			return nil, bad("任务清理路径不在托管目录")
		}
		before, e := parent.Lstat(part)
		if errors.Is(e, os.ErrNotExist) {
			parent.Close()
			return nil, nil
		}
		if e != nil {
			parent.Close()
			return nil, e
		}
		if !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
			parent.Close()
			return nil, &Error{409, "任务目录的父路径包含符号链接或非目录，未执行删除"}
		}
		next, e := parent.OpenRoot(part)
		if e != nil {
			parent.Close()
			return nil, e
		}
		after, e := next.Stat(".")
		parent.Close()
		if e != nil || !os.SameFile(before, after) {
			next.Close()
			return nil, &Error{409, "任务目录归属在检查中发生变化，未执行删除"}
		}
		parent = next
	}
	result := &ownedDeletionDir{parent: parent, name: filepath.Base(path.Relative), trash: path.Trash}
	for _, name := range []string{result.name, result.trash} {
		item, e := parent.Lstat(name)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			parent.Close()
			return nil, e
		}
		if !item.IsDir() || item.Mode()&os.ModeSymlink != 0 {
			parent.Close()
			return nil, &Error{409, "任务清理目标包含符号链接或非目录，未执行删除"}
		}
	}
	return result, nil
}
func (d *ownedDeletionDir) remove() error {
	before, err := d.parent.Lstat(d.name)
	_, trashErr := d.parent.Lstat(d.trash)
	if err == nil {
		if trashErr == nil {
			return &Error{409, "任务原目录与清理目录同时存在，保留现场，请核对后重试"}
		}
		if !errors.Is(trashErr, os.ErrNotExist) {
			return trashErr
		}
		if err = d.parent.Rename(d.name, d.trash); err != nil {
			return err
		}
		after, e := d.parent.Lstat(d.trash)
		if e != nil {
			return e
		}
		if !os.SameFile(before, after) {
			return &Error{409, "任务目录在清理前发生变化，保留现场"}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// RemoveAll unlinks nested symlinks; it never follows them to other data.
	return d.parent.RemoveAll(d.trash)
}

func (s *Store) taskDeleteBusy(tx *sql.Tx, task Task) error {
	if unpackActive(task) {
		return conflict("后台作业仍在清理，未删除任务，请稍后重试")
	}
	if task.ReportGeneration.active() {
		return conflict("报告正在生成，请先取消报告或等待作业结束后删除任务")
	}
	if task.Status == "running" || task.Status == "queued" || s.replayActive[task.ID] {
		return &Error{409, "任务正在执行、排队或重放流量，请先暂停或取消并等待退出"}
	}
	runIDs := map[string]bool{}
	for _, kind := range []string{moduleQueueKind, "runtime_run", "resource_capture", "device_action", "device_ui_action", "guard_review", "traffic_capture", "appstore_download"} {
		items, err := list[map[string]any](tx, kind)
		if err != nil {
			return err
		}
		for _, item := range items {
			if item["task_id"] != task.ID {
				continue
			}
			if kind == "runtime_run" {
				if ident, ok := item["id"].(string); ok {
					runIDs[ident] = true
				}
			}
			if _, active := s.runtimeActive[fmt.Sprint(item["id"])+":"+fmt.Sprint(item["created_at"])]; kind == moduleQueueKind && active {
				return &Error{409, "任务执行进程尚未退出，请稍后再删除"}
			}
			switch item["status"] {
			case "running", "queued", "requested", "downloading":
				return &Error{409, "任务仍有执行、排队、采集、审计或设备操作，请等待结束后删除"}
			}
		}
	}
	rows, err := tx.Query("SELECT id,body FROM records WHERE kind='device_journal'")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var raw []byte
		if err = rows.Scan(&key, &raw); err != nil {
			return err
		}
		var sealed sealedDeviceJournal
		if err = json.Unmarshal(raw, &sealed); err != nil {
			return err
		}
		n := s.aead.NonceSize()
		if len(sealed.Data) < n {
			return &Error{409, "设备恢复日志异常，请先核对设备状态"}
		}
		data, e := s.aead.Open(nil, sealed.Data[:n], sealed.Data[n:], []byte(key))
		if e != nil {
			return e
		}
		var journal deviceJournal
		if e = json.Unmarshal(data, &journal); e != nil {
			return e
		}
		if runIDs[journal.RunID] || journal.TaskID == task.ID {
			return &Error{409, "任务仍有设备采集配置待恢复，请先在设备页恢复采集环境"}
		}
	}
	return rows.Err()
}

func (s *Store) taskDeletionPaths(tx *sql.Tx, task Task, nonce string) ([]taskDeletionPath, error) {
	dir, err := s.taskDirectory(task)
	if err != nil {
		return nil, err
	}
	paths := []taskDeletionPath{{Root: s.taskStorageRoot(task), Relative: filepath.Join("workspaces", task.ProjectID, task.ID)}, {Root: s.Root, Relative: filepath.Join("guard", task.ProjectID, task.ID)}}
	jobs, err := list[ResourceCapture](tx, "resource_capture")
	if err != nil {
		return nil, err
	}
	for _, job := range jobs {
		if job.TaskID != task.ID {
			continue
		}
		if !safeStorageID(job.ID) {
			return nil, bad("采集目录标识无效")
		}
		if job.Directory != "" {
			if filepath.Clean(job.Directory) != filepath.Join(dir, "captures", job.ID) {
				return nil, bad("采集目录与任务托管位置不匹配")
			}
			continue
		}
		root := job.StorageRoot
		if root == "" {
			root = s.Root
		}
		paths = append(paths, taskDeletionPath{Root: root, Relative: filepath.Join("resources", job.ID)})
	}
	for i := range paths {
		paths[i].Trash = ".baiz-delete-" + task.ID + "-" + nonce + fmt.Sprint(i)
	}
	return paths, nil
}

// Persist intent before touching files. An interrupted deletion can be retried
// or continued at startup; it cannot be resumed as an analysis task.
func (s *Store) DeleteTask(taskID string) error {
	s.taskDeleteMu.Lock()
	defer s.taskDeleteMu.Unlock()
	if s.prepareTaskDelete != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		err := s.prepareTaskDelete(ctx, taskID)
		cancel()
		if err != nil {
			return err
		}
	}
	s.exportMu.Lock()
	defer s.exportMu.Unlock()
	var job taskDeletion
	err := s.transaction(func(tx *sql.Tx) error {
		task, err := get[Task](tx, "task", taskID)
		if err != nil {
			return err
		}
		if err = s.taskDeleteBusy(tx, task); err != nil {
			return err
		}
		job, err = get[taskDeletion](tx, "task_deletion", "task-delete:"+task.ID)
		if err != nil && err != errNotFound {
			return err
		}
		if err == nil {
			expected, e := s.taskDeletionPaths(tx, task, "validate")
			if e != nil {
				return e
			}
			if job.TaskID != task.ID || job.ProjectID != task.ProjectID || len(job.Paths) != len(expected) {
				return bad("删除记录与任务不匹配")
			}
			for i, path := range job.Paths {
				if path.Root != expected[i].Root || path.Relative != expected[i].Relative || !strings.HasPrefix(path.Trash, ".baiz-delete-"+task.ID+"-") {
					return bad("删除记录不在本任务托管位置")
				}
			}
		}
		if err == errNotFound {
			paths, e := s.taskDeletionPaths(tx, task, id("remove"))
			if e != nil {
				return e
			}
			// Validate every path before starting a permanent delete.
			for _, path := range paths {
				handle, e := openDeletionDir(path)
				if e != nil {
					return e
				}
				if handle != nil {
					handle.parent.Close()
				}
			}
			job = taskDeletion{ID: "task-delete:" + task.ID, TaskID: task.ID, ProjectID: task.ProjectID, Paths: paths}
			if err = save(tx, "task_deletion", job.ID, job); err != nil {
				return err
			}
		}
		task.Status = "deleting"
		task.UpdatedAt = now()
		if err = save(tx, "task", task.ID, task); err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM task_file_exports WHERE task_id=?", task.ID)
		return err
	})
	if err != nil {
		return err
	}
	for _, path := range job.Paths {
		handle, e := openDeletionDir(path)
		if e != nil {
			return &Error{503, "任务文件清理未完成，已保留删除记录；请恢复目录后继续删除"}
		}
		if handle == nil {
			continue
		}
		e = handle.remove()
		handle.parent.Close()
		if e != nil {
			log.Printf("任务文件清理失败 task=%s: %v", taskID, e)
			return &Error{503, "任务文件清理未完成，已保留删除记录；请检查目录权限后继续删除"}
		}
	}
	if _, err := os.Stat(filepath.Join(s.Root, "agent.sqlite")); err == nil {
		runtime, err := storage.Open(filepath.Join(s.Root, "agent.sqlite"))
		if err != nil {
			return err
		}
		err = runtime.DeleteTask(taskID)
		runtime.Close()
		if err != nil {
			return err
		}
	}
	return s.transaction(func(tx *sql.Tx) error {
		if err := deleteTaskIntelPayloads(tx, taskID); err != nil {
			return err
		}
		for _, kind := range []string{"task_device_change", "evidence_archive", "side_question", "finding_retest", "intel_submission", "task_https_preflight", "probe_reject", moduleQueueKind, "runtime_run", "resource_capture", "device_action", "device_ui_action", "device_ui_snapshot", "agent_assignment", "blackboard", "blackboard_revision", "blackboard_receipt", "probe_server", "probe_event", "device_binding", "guard_review", "task_guard_policy", "traffic_capture", "traffic_ca"} {
			if _, err := tx.Exec("DELETE FROM records WHERE kind=? AND json_extract(body,'$.task_id')=?", kind, taskID); err != nil {
				return err
			}
		}
		for _, query := range []string{"DELETE FROM intelligence WHERE json_extract(body,'$.task_id')=?", "DELETE FROM traffic WHERE task_id=?", "DELETE FROM task_file_exports WHERE task_id=?"} {
			if _, err := tx.Exec(query, taskID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("DELETE FROM records WHERE kind='queue_active' AND json_extract(body,'$.task_id')=?", taskID); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM records WHERE kind='task' AND id=?", taskID); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM records WHERE kind='task_deletion' AND id=?", job.ID); err != nil {
			return err
		}
		return bumpQueue(tx)
	})
}
func (s *Store) recoverTaskDeletions() {
	var jobs []taskDeletion
	if err := s.transaction(func(tx *sql.Tx) error { var err error; jobs, err = list[taskDeletion](tx, "task_deletion"); return err }); err != nil {
		return
	}
	for _, job := range jobs {
		if err := s.DeleteTask(job.TaskID); err != nil {
			log.Printf("任务删除尚未完成 task=%s，请在页面继续删除", job.TaskID)
		}
	}
}
func (s *Store) registerTaskDeletion(mux *http.ServeMux) {
	mux.HandleFunc("DELETE /api/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		err := s.DeleteTask(r.PathValue("id"))
		respond(w, 200, map[string]any{"deleted": err == nil, "files_deleted": err == nil}, err)
	})
}
