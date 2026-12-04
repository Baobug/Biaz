package platform

import (
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
)

// A durable outbox keeps filesystem failures from losing an already committed
// task result. Revisions prevent a slow export from acknowledging a newer one.
func queueTaskFileExportTx(tx *sql.Tx, kind string, raw []byte) error {
	if kind != "task" {
		return nil
	}
	var task Task
	if err := json.Unmarshal(raw, &task); err != nil {
		return err
	}
	if !(terminalTask(task.Status) || task.Status == "blocked" && task.EndedAt != "") || task.WorkDirectory == "" {
		return nil
	}
	_, err := tx.Exec("INSERT INTO task_file_exports(task_id,revision,body,last_error) VALUES(?,?,?,'') ON CONFLICT(task_id) DO UPDATE SET revision=excluded.revision,body=excluded.body,last_error=''", task.ID, task.UpdatedAt, raw)
	return err
}

func (s *Store) flushTaskFileExports() {
	if !s.exportMu.TryLock() {
		return
	}
	defer s.exportMu.Unlock()
	type pending struct {
		ID, Revision, LastError string
		Raw                     []byte
	}
	jobs := []pending{}
	err := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		rows, err := s.db.Query("SELECT task_id,revision,body,last_error FROM task_file_exports LIMIT 8")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var job pending
			if err := rows.Scan(&job.ID, &job.Revision, &job.Raw, &job.LastError); err != nil {
				return err
			}
			jobs = append(jobs, job)
		}
		return rows.Err()
	}()
	if err != nil {
		return
	}
	for _, job := range jobs {
		var task Task
		if err = json.Unmarshal(job.Raw, &task); err != nil {
			continue
		}
		err = s.exportTaskSnapshot(task)
		if err != nil {
			message := "任务产出暂时无法写入工作目录，目录恢复后自动重试"
			s.mu.Lock()
			_, _ = s.db.Exec("UPDATE task_file_exports SET last_error=? WHERE task_id=? AND revision=?", message, job.ID, job.Revision)
			s.mu.Unlock()
			if job.LastError == "" {
				log.Printf("任务文件同步失败 task=%s: %v", task.ID, err)
				_ = s.recordOperation(OperationAudit{ID: auditStableID("artifact-error", task.ID, job.Revision), Actor: "system", Source: "system", Action: "workspace_export", Summary: message, Status: "failure", ProjectID: task.ProjectID, TaskID: task.ID, Details: map[string]any{"directory": task.WorkDirectory}})
			}
			continue
		}
		s.mu.Lock()
		_, err = s.db.Exec("DELETE FROM task_file_exports WHERE task_id=? AND revision=?", job.ID, job.Revision)
		s.mu.Unlock()
		if err != nil {
			continue
		}
	}
}

func (s *Store) exportTaskSnapshot(task Task) error {
	if task.Status == "blocked" {
		current, err := s.Task(task.ID)
		if err != nil {
			return err
		}
		if current.Status != task.Status || current.EndedAt != task.EndedAt {
			return nil
		}
		task = current
	}
	dir, err := s.taskDirectory(task)
	if err != nil {
		return err
	}
	if _, err = workspaceDir(s.taskStorageRoot(task), filepath.Join("workspaces", task.ProjectID, task.ID, "artifacts")); err != nil {
		return err
	}
	if task.Status == "blocked" {
		raw, err := json.MarshalIndent(closureSnapshot(task), "", "  ")
		if err != nil {
			return err
		}
		return workspaceWrite(dir, filepath.Join("artifacts", "closure.json"), raw)
	}
	intel := []Intelligence{}
	err = s.transaction(func(tx *sql.Tx) error {
		// Do not recreate a deleted project's task material from a stale outbox.
		if _, err := get[Task](tx, "task", task.ID); err != nil {
			return err
		}
		rows, err := tx.Query("SELECT body,ciphertext FROM intelligence WHERE json_extract(body,'$.project_id')=? AND json_extract(body,'$.task_id')=?", task.ProjectID, task.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw, sealed []byte
			if err = rows.Scan(&raw, &sealed); err != nil {
				return err
			}
			item, err := s.decodeIntel(raw, sealed)
			if err != nil {
				return err
			}
			intel = append(intel, item)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for name, value := range map[string]any{"task.json": task, "closure.json": closureSnapshot(task), "evidence.json": task.Evidence, "findings.json": task.Findings, "commands.json": task.Commands, "intelligence.json": intel} {
		raw, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			return err
		}
		if err = workspaceWrite(dir, filepath.Join("artifacts", name), raw); err != nil {
			return err
		}
	}
	if task.Report != "" && task.ReportGeneration == nil {
		report, reportErr := s.reportWithTraffic(task)
		if reportErr != nil {
			return reportErr
		}
		if err = workspaceWrite(dir, filepath.Join("artifacts", "report.md"), []byte(report)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) exportTrafficFile(capture TrafficCapture, raw []byte, flowID string) error {
	if capture.RunID == "" {
		capture.RunID = capture.ID
	}
	if capture.RunID == "" {
		capture.RunID = "unassigned"
	}
	if !safeStorageID(flowID) || !safeStorageID(capture.RunID) {
		return bad("流量文件标识无效")
	}
	var task Task
	if err := s.transaction(func(tx *sql.Tx) error { var err error; task, err = get[Task](tx, "task", capture.TaskID); return err }); err != nil {
		return err
	}
	if task.ProjectID != capture.ProjectID {
		return bad("流量文件任务归属不一致")
	}
	dir, err := s.taskDirectory(task)
	if err != nil {
		return err
	}
	if _, err = workspaceDir(s.taskStorageRoot(task), filepath.Join("workspaces", task.ProjectID, task.ID)); err != nil {
		return err
	}
	return workspaceWrite(dir, filepath.Join("traffic", capture.RunID, flowID+".json"), raw)
}

// The copy is kept beside the task's generated material; the host audit source
// and encrypted platform database remain in the application data directory.
func appendRunOutputFile(dir, runID, output string) error {
	if !safeStorageID(runID) {
		return bad("执行记录标识无效")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return bad("任务产出目录不可用")
	}
	return workspaceWrite(dir, filepath.Join("artifacts", "runs", runID+".txt"), []byte(output))
}
