package platform

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
)

func contextInTx(tx *sql.Tx, projectID, taskID string, write bool) (Project, Task, error) {
	var task Task
	if write && projectID == "" {
		return Project{}, task, bad("请明确选择所属项目")
	}
	if taskID != "" {
		var err error
		task, err = get[Task](tx, "task", taskID)
		if err != nil {
			return Project{}, task, err
		}
		if projectID == "" {
			projectID = task.ProjectID
		}
		if write && task.Status == "deleting" {
			return Project{}, task, &Error{409, "任务正在删除，不能继续操作"}
		}
		if task.ProjectID != projectID {
			return Project{}, task, &Error{403, "任务不属于当前项目"}
		}
	}
	if projectID == "" {
		return Project{}, task, bad("请先选择所属项目")
	}
	project, err := get[Project](tx, "project", projectID)
	return project, task, err
}

func (s *Store) ValidateContext(projectID, taskID string, write bool) error {
	return s.transaction(func(tx *sql.Tx) error { _, _, err := contextInTx(tx, projectID, taskID, write); return err })
}

func (s *Store) projectBusy(tx *sql.Tx, projectID string) error {
	tasks, err := list[Task](tx, "task")
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if task.ProjectID == projectID && s.replayActive[task.ID] {
			return &Error{409, "项目有流量正在重放，请等待完成"}
		}
	}
	for _, kind := range []string{"task", "appstore_download", "device_action", "resource_capture", "runtime_run"} {
		records, err := list[map[string]any](tx, kind)
		if err != nil {
			return err
		}
		for _, item := range records {
			if item["project_id"] != projectID {
				continue
			}
			switch item["status"] {
			case "running", "queued", "downloading", "requested", "deleting":
				return &Error{409, "项目仍有执行、排队、下载或设备操作，请先结束这些工作"}
			}
		}
	}
	return nil
}

func (s *Store) UpdateProject(projectID, name, description, deviceSerial string, scope []string) (Project, error) {
	var out Project
	name = strings.TrimSpace(name)
	deviceSerial = strings.TrimSpace(deviceSerial)
	if name == "" || len(name) > 200 || len(description) > 8000 || len(scope) > 100 || len(deviceSerial) > 128 {
		return out, bad("项目名称必填且内容不能超过长度限制")
	}
	clean := []string{}
	for _, value := range scope {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, err := parseTarget(value, true); err != nil {
			return out, bad(err.Error())
		}
		clean = append(clean, value)
	}
	err := s.transaction(func(tx *sql.Tx) error {
		var err error
		out, err = get[Project](tx, "project", projectID)
		if err != nil {
			return err
		}
		for taskID := range s.replayActive {
			task, e := get[Task](tx, "task", taskID)
			if e == nil && task.ProjectID == projectID {
				return &Error{409, "项目有流量正在重放，请等待完成后修改配置"}
			}
		}
		if err = requireDeviceTx(tx, deviceSerial); err != nil {
			return err
		}
		out.Name = name
		out.Description = description
		out.Scope = clean
		out.DeviceSerial = deviceSerial
		out.UpdatedAt = now()
		return save(tx, "project", out.ID, out)
	})
	return out, err
}

func (s *Store) DeleteProject(projectID string) error {
	return s.transaction(func(tx *sql.Tx) error {
		if _, err := get[Project](tx, "project", projectID); err != nil {
			return err
		}
		if err := s.projectBusy(tx, projectID); err != nil {
			return err
		}
		for _, kind := range []string{"task", "module_queue", "device_binding", "runtime_run", "traffic_capture", "traffic_ca"} {
			records, err := list[map[string]any](tx, kind)
			if err != nil {
				return err
			}
			for _, item := range records {
				if item["project_id"] == projectID {
					if kind == "task" {
						if _, err = tx.Exec("DELETE FROM task_file_exports WHERE task_id=?", item["id"]); err != nil {
							return err
						}
					}
					if _, err = tx.Exec("DELETE FROM records WHERE id=? AND kind=?", item["id"], kind); err != nil {
						return err
					}
				}
			}
		}
		rows, err := tx.Query("SELECT id,body FROM intelligence")
		if err != nil {
			return err
		}
		ids := []string{}
		for rows.Next() {
			var id string
			var body []byte
			if err = rows.Scan(&id, &body); err != nil {
				rows.Close()
				return err
			}
			var value Intelligence
			if err = json.Unmarshal(body, &value); err != nil {
				rows.Close()
				return err
			}
			if value.ProjectID == projectID {
				ids = append(ids, id)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err = tx.Exec("DELETE FROM intelligence WHERE id=?", id); err != nil {
				return err
			}
		}
		for _, query := range []string{"DELETE FROM endpoint_checks WHERE project_id=?", "DELETE FROM endpoint_aliases WHERE project_id=?", "DELETE FROM endpoints WHERE project_id=?"} {
			if _, err = tx.Exec(query, projectID); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("DELETE FROM traffic WHERE project_id=?", projectID); err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM records WHERE id=? AND kind='project'", projectID)
		return err
	})
}

func (s *Store) StateFor(projectID, taskID string) (State, error) {
	return s.scopedState(projectID, taskID)
}

// Shared resources retain optional provenance; there is no per-project copy migration.
func (s *Store) migrateOwnership() error { return nil }

// Retire the legacy flag without changing project metadata or task history.
func (s *Store) removeLegacyProjectArchive() error {
	return s.transaction(func(tx *sql.Tx) error {
		projects, err := list[map[string]json.RawMessage](tx, "project")
		if err != nil {
			return err
		}
		for _, project := range projects {
			if _, exists := project["archived"]; !exists {
				continue
			}
			var projectID string
			if err := json.Unmarshal(project["id"], &projectID); err != nil {
				return err
			}
			delete(project, "archived")
			if err := save(tx, "project", projectID, project); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) registerProjectRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/projects", func(w http.ResponseWriter, r *http.Request) {
		state, err := s.State()
		respond(w, 200, map[string]any{"projects": state.Projects}, err)
	})
	mux.HandleFunc("PUT /api/projects/{id}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name         string   `json:"name"`
			Description  string   `json:"description"`
			Scope        []string `json:"scope"`
			DeviceSerial string   `json:"device_serial"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		value, err := s.UpdateProject(r.PathValue("id"), body.Name, body.Description, body.DeviceSerial, body.Scope)
		respond(w, 200, value, err)
	})
	mux.HandleFunc("DELETE /api/projects/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		err := s.DeleteProject(r.PathValue("id"))
		respond(w, 200, map[string]bool{"deleted": err == nil}, err)
	})
}
