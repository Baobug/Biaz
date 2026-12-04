package platform

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type OperationAudit struct {
	ID          string         `json:"id"`
	Time        string         `json:"time"`
	FinishedAt  string         `json:"finished_at,omitempty"`
	Actor       string         `json:"actor"`
	Source      string         `json:"source"`
	Action      string         `json:"action"`
	Summary     string         `json:"summary"`
	Status      string         `json:"status"`
	ProjectID   string         `json:"project_id,omitempty"`
	ProjectName string         `json:"project_name,omitempty"`
	TaskID      string         `json:"task_id,omitempty"`
	TaskName    string         `json:"task_name,omitempty"`
	RunID       string         `json:"run_id,omitempty"`
	QueueID     string         `json:"queue_id,omitempty"`
	Module      string         `json:"module,omitempty"`
	Method      string         `json:"method,omitempty"`
	Path        string         `json:"path,omitempty"`
	StatusCode  int            `json:"status_code,omitempty"`
	DurationMS  int64          `json:"duration_ms"`
	Details     map[string]any `json:"details"`
}

type auditOption struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ProjectID string `json:"project_id,omitempty"`
}

type operationAuditQuery struct {
	Actor, Status, ProjectID, TaskID, Query string
	From, Until                             time.Time
	Limit, Offset                           int
}

type OperationAuditState struct {
	Entries  []OperationAudit `json:"entries"`
	Total    int              `json:"total"`
	Users    int              `json:"users"`
	AI       int              `json:"ai"`
	Failures int              `json:"failures"`
	Limit    int              `json:"limit"`
	Offset   int              `json:"offset"`
	Projects []auditOption    `json:"projects"`
	Tasks    []auditOption    `json:"tasks"`
}

func (s *Store) initOperationAudit() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS operation_audit (
	 seq INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, occurred_ns INTEGER NOT NULL,
	 actor TEXT NOT NULL, status TEXT NOT NULL, project_id TEXT NOT NULL, task_id TEXT NOT NULL,
	 project_name TEXT NOT NULL, task_name TEXT NOT NULL, search_text TEXT NOT NULL, body BLOB NOT NULL);
	 CREATE INDEX IF NOT EXISTS operation_audit_time ON operation_audit(occurred_ns DESC,seq DESC);
	 CREATE INDEX IF NOT EXISTS operation_audit_context ON operation_audit(project_id,task_id,occurred_ns DESC);
	 CREATE INDEX IF NOT EXISTS operation_audit_actor ON operation_audit(actor,status,occurred_ns DESC);
	 CREATE TABLE IF NOT EXISTS audit_migrations (id TEXT PRIMARY KEY);`)
	if err != nil {
		return err
	}
	return s.transaction(func(tx *sql.Tx) error {
		// An unfinished request survived a process interruption; its outcome is unknown.
		rows, err := tx.Query("SELECT body FROM operation_audit WHERE status='running'")
		if err != nil {
			return err
		}
		pending := []OperationAudit{}
		for rows.Next() {
			var raw []byte
			if err = rows.Scan(&raw); err != nil {
				break
			}
			var entry OperationAudit
			if err = json.Unmarshal(raw, &entry); err != nil {
				break
			}
			pending = append(pending, entry)
		}
		rowErr := rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if rowErr != nil {
			return rowErr
		}
		for _, entry := range pending {
			entry.Status, entry.FinishedAt = "interrupted", now()
			if entry.Details == nil {
				entry.Details = map[string]any{}
			}
			entry.Details["interruption"] = "服务中断，无法确认操作最终结果"
			if err = writeOperationAuditTx(tx, entry); err != nil {
				return err
			}
		}
		var marker string
		err = tx.QueryRow("SELECT id FROM audit_migrations WHERE id='task-history-v1'").Scan(&marker)
		if err == nil {
			return nil
		}
		if err != sql.ErrNoRows {
			return err
		}
		tasks, err := list[Task](tx, "task")
		if err != nil {
			return err
		}
		for _, task := range tasks {
			if err = taskOperationAuditTx(tx, task, true); err != nil {
				return err
			}
		}
		_, err = tx.Exec("INSERT INTO audit_migrations(id) VALUES('task-history-v1')")
		return err
	})
}

// Only the host writes this table. No update/delete endpoint is registered.
func writeOperationAuditTx(tx *sql.Tx, entry OperationAudit) error {
	if entry.ID == "" {
		entry.ID = id("audit")
	}
	if entry.Time == "" {
		entry.Time = now()
	}
	if entry.Details == nil {
		entry.Details = map[string]any{}
	}
	stamp, err := time.Parse(time.RFC3339Nano, entry.Time)
	if err != nil {
		return err
	}
	if entry.ProjectID != "" && entry.ProjectName == "" {
		if p, e := get[Project](tx, "project", entry.ProjectID); e == nil {
			entry.ProjectName = p.Name
		}
	}
	if entry.TaskID != "" {
		if task, e := get[Task](tx, "task", entry.TaskID); e == nil {
			entry.TaskName = task.Name
			if entry.ProjectID != task.ProjectID || entry.ProjectName == "" {
				entry.ProjectID = task.ProjectID
				if p, e := get[Project](tx, "project", task.ProjectID); e == nil {
					entry.ProjectName = p.Name
				}
			}
		}
	}
	entry.Summary = auditText(entry.Summary, 2000)
	entry.Details = auditSafe(entry.Details, 0).(map[string]any)
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO operation_audit(id,occurred_ns,actor,status,project_id,task_id,project_name,task_name,search_text,body)
	 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET occurred_ns=excluded.occurred_ns,actor=excluded.actor,status=excluded.status,project_id=excluded.project_id,task_id=excluded.task_id,project_name=excluded.project_name,task_name=excluded.task_name,search_text=excluded.search_text,body=excluded.body`,
		entry.ID, stamp.UnixNano(), entry.Actor, entry.Status, entry.ProjectID, entry.TaskID, entry.ProjectName, entry.TaskName, strings.ToLower(string(raw)), raw)
	return err
}

func (s *Store) recordOperation(entry OperationAudit) error {
	return s.transaction(func(tx *sql.Tx) error { return writeOperationAuditTx(tx, entry) })
}

// All local audit values retain their originals. General preview limits apply
// uniformly; credential-like keys and Bearer strings are never substituted.
func auditText(value string, limit int) string { return truncateText(value, limit) }

func auditSafe(value any, depth int) any {
	if depth > 8 {
		return "[嵌套内容省略]"
	}
	switch item := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, value := range item {
			out[key] = auditSafe(value, depth+1)
		}
		return out
	case []any:
		out := []any{}
		for i, v := range item {
			if i == 100 {
				out = append(out, "[其余条目省略]")
				break
			}
			out = append(out, auditSafe(v, depth+1))
		}
		return out
	case string:
		return auditText(item, 16000)
	default:
		return value
	}
}

func auditStableID(parts ...string) string {
	return fmt.Sprintf("audit_%x", sha256.Sum256([]byte(strings.Join(parts, "\x00"))))
}

func taskOperationAuditTx(tx *sql.Tx, task Task, historical bool) error {
	project, _ := get[Project](tx, "project", task.ProjectID)
	base := OperationAudit{ProjectID: task.ProjectID, ProjectName: project.Name, TaskID: task.ID, TaskName: task.Name, Module: task.Module}
	for _, ev := range task.Events {
		key := auditStableID("event", task.ID, ev.ID, ev.CreatedAt)
		var exists int
		if err := tx.QueryRow("SELECT 1 FROM operation_audit WHERE id=?", key).Scan(&exists); err == nil {
			continue
		} else if err != sql.ErrNoRows {
			return err
		}
		entry := base
		entry.ID, entry.Time, entry.FinishedAt = key, ev.CreatedAt, ev.CreatedAt
		entry.Actor, entry.Source, entry.Action, entry.Status, entry.Summary = "system", "task", ev.Kind, "info", ev.Message
		if task.Mode == "native" && (strings.HasPrefix(ev.Kind, "native") || ev.Kind == "replan" || ev.Kind == "module_completed") {
			entry.Actor = "ai"
		}
		if ev.Kind == "error" {
			entry.Status = "failure"
		}
		entry.Details = map[string]any{"event_id": ev.ID, "task_mode": task.Mode, "historical": historical, "message": ev.Message}
		if err := writeOperationAuditTx(tx, entry); err != nil {
			return err
		}
	}
	for _, command := range task.Commands {
		key := auditStableID("command", task.ID, command.RunID, command.ThreadID, command.ItemID)
		if command.ItemID == "" {
			key = auditStableID("command", task.ID, command.ID)
		}
		var old OperationAudit
		var raw []byte
		err := tx.QueryRow("SELECT body FROM operation_audit WHERE id=?", key).Scan(&raw)
		if err == nil {
			if err := json.Unmarshal(raw, &old); err != nil {
				return err
			}
			if old.Status != "running" {
				continue
			}
		} else if err != sql.ErrNoRows {
			return err
		}
		entry := base
		entry.ID, entry.Time, entry.FinishedAt, entry.RunID = key, command.CreatedAt, command.CreatedAt, command.RunID
		entry.Actor, entry.Source, entry.Action, entry.Summary, entry.Status = "ai", "native", "command", "执行命令", "unknown"
		entry.Details = map[string]any{"command": command.Command, "output": command.Output, "exit_code": command.ExitCode, "cwd": command.CWD, "thread_id": command.ThreadID, "item_id": command.ItemID, "historical": historical, "start_time_unknown": old.ID == ""}
		if old.ID != "" {
			entry.Time = old.Time
			entry.Module = old.Module
			entry.QueueID = old.QueueID
			start, _ := time.Parse(time.RFC3339Nano, old.Time)
			end, _ := time.Parse(time.RFC3339Nano, command.CreatedAt)
			entry.DurationMS = max(0, end.Sub(start).Milliseconds())
		}
		if command.ExitCode != nil {
			entry.Status = "success"
			if *command.ExitCode != 0 {
				entry.Status = "failure"
			}
		}
		if err := writeOperationAuditTx(tx, entry); err != nil {
			return err
		}
	}
	return nil
}

func auditCondition(query operationAuditQuery) (string, []any) {
	where, args := []string{"1=1"}, []any{}
	for _, pair := range [][2]string{{"actor", query.Actor}, {"status", query.Status}, {"project_id", query.ProjectID}, {"task_id", query.TaskID}} {
		if pair[1] != "" {
			where = append(where, pair[0]+"=?")
			args = append(args, pair[1])
		}
	}
	if query.Query != "" {
		where = append(where, "instr(search_text,?)>0")
		args = append(args, strings.ToLower(query.Query))
	}
	if !query.From.IsZero() {
		where = append(where, "occurred_ns>=?")
		args = append(args, query.From.UnixNano())
	}
	if !query.Until.IsZero() {
		where = append(where, "occurred_ns<=?")
		args = append(args, query.Until.UnixNano())
	}
	return strings.Join(where, " AND "), args
}

func (s *Store) operationAudits(query operationAuditQuery) (OperationAuditState, error) {
	out := OperationAuditState{Entries: []OperationAudit{}, Projects: []auditOption{}, Tasks: []auditOption{}, Limit: query.Limit, Offset: query.Offset}
	condition, args := auditCondition(query)
	err := s.transaction(func(tx *sql.Tx) error {
		if err := tx.QueryRow("SELECT count(*),coalesce(sum(actor='user'),0),coalesce(sum(actor='ai'),0),coalesce(sum(status IN ('failure','interrupted')),0) FROM operation_audit WHERE "+condition, args...).Scan(&out.Total, &out.Users, &out.AI, &out.Failures); err != nil {
			return err
		}
		rows, err := tx.Query("SELECT body FROM operation_audit WHERE "+condition+" ORDER BY occurred_ns DESC,seq DESC LIMIT ? OFFSET ?", append(append([]any{}, args...), query.Limit, query.Offset)...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var raw []byte
			var entry OperationAudit
			if err = rows.Scan(&raw); err != nil {
				break
			}
			if err = json.Unmarshal(raw, &entry); err != nil {
				break
			}
			out.Entries = append(out.Entries, entry)
		}
		rowErr := rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if rowErr != nil {
			return rowErr
		}
		for _, kind := range []string{"project", "task"} {
			column := kind + "_id"
			statement := "SELECT a." + column + ",a." + kind + "_name,a.project_id FROM operation_audit a JOIN (SELECT " + column + ",max(seq) AS seq FROM operation_audit WHERE " + column + "<>'' GROUP BY " + column + ") b ON a.seq=b.seq ORDER BY a." + kind + "_name LIMIT 500"
			rows, err := tx.Query(statement)
			if err != nil {
				return err
			}
			for rows.Next() {
				var option auditOption
				if err = rows.Scan(&option.ID, &option.Name, &option.ProjectID); err != nil {
					break
				}
				if option.Name == "" {
					option.Name = option.ID
				}
				if kind == "project" {
					out.Projects = append(out.Projects, option)
				} else {
					out.Tasks = append(out.Tasks, option)
				}
			}
			rowErr := rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
			if rowErr != nil {
				return rowErr
			}
		}
		return nil
	})
	return out, err
}

func (s *Store) registerOperationAudit(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/audit/logs", func(w http.ResponseWriter, r *http.Request) {
		values := r.URL.Query()
		q := operationAuditQuery{Actor: values.Get("actor"), Status: values.Get("status"), ProjectID: values.Get("project_id"), TaskID: values.Get("task_id"), Query: values.Get("q"), Limit: 50}
		for key, target := range map[string]*int{"limit": &q.Limit, "offset": &q.Offset} {
			if values.Has(key) {
				n, err := strconv.Atoi(values.Get(key))
				if err != nil {
					respond(w, 400, nil, bad("分页参数无效"))
					return
				}
				*target = n
			}
		}
		validActor := q.Actor == "" || q.Actor == "user" || q.Actor == "ai" || q.Actor == "system"
		validStatus := q.Status == "" || q.Status == "success" || q.Status == "failure" || q.Status == "running" || q.Status == "interrupted" || q.Status == "info" || q.Status == "unknown"
		if !validActor || !validStatus || q.Limit < 1 || q.Limit > 200 || q.Offset < 0 || len(q.Query) > 500 || len(q.ProjectID) > 200 || len(q.TaskID) > 200 {
			respond(w, 400, nil, bad("审计筛选或分页参数无效"))
			return
		}
		for key, target := range map[string]*time.Time{"from": &q.From, "until": &q.Until} {
			if values.Has(key) {
				stamp, err := time.Parse(time.RFC3339Nano, values.Get(key))
				if err != nil || !time.Unix(0, stamp.UnixNano()).Equal(stamp) {
					respond(w, 400, nil, bad("时间格式或范围无效"))
					return
				}
				*target = stamp
			}
		}
		if !q.From.IsZero() && !q.Until.IsZero() && q.From.After(q.Until) {
			respond(w, 400, nil, bad("开始时间不能晚于结束时间"))
			return
		}
		if values.Get("export") == "jsonl" {
			condition, args := auditCondition(q)
			s.downloadRows(w, r, "audit.jsonl", "application/x-ndjson", "SELECT body FROM operation_audit WHERE "+condition+" ORDER BY occurred_ns,seq", args, writeJSONRows)
			return
		}
		out, err := s.operationAudits(q)
		respond(w, 200, out, err)
	})
	s.registerAuditClient(mux)
}
