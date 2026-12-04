package platform

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"baiz/internal/localtime"
)

type auditHTTPContext struct{ session *intelSession }
type auditHTTPContextKey struct{}

type auditBodyCapture struct {
	io.ReadCloser
	prefix bytes.Buffer
	count  int64
}

func (b *auditBodyCapture) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.count += int64(n)
	if left := 65536 - b.prefix.Len(); left > 0 {
		b.prefix.Write(p[:min(n, left)])
	}
	return n, err
}

type auditResponseCapture struct {
	http.ResponseWriter
	status     int
	prefix     bytes.Buffer
	bytes      int64
	writeError bool
}

func (w *auditResponseCapture) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *auditResponseCapture) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
		w.ResponseWriter.WriteHeader(status)
	}
}
func (w *auditResponseCapture) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if left := 32768 - w.prefix.Len(); left > 0 {
		w.prefix.Write(p[:min(len(p), left)])
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	if err != nil {
		w.writeError = true
	}
	return n, err
}

func shouldAuditHTTP(r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api/audit/client" || (r.URL.Path == "/api/audit/logs" && (r.Method == "GET" || r.Method == "HEAD")) {
		return false
	}
	if r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS" {
		return true
	}
	path := r.URL.Path
	return strings.HasSuffix(path, "/report") || strings.Contains(path, "/report-files/") || strings.Contains(path, "/ui-evidence/") || strings.Contains(path, "/files/") || strings.Contains(path, "/wandoujia/search") || strings.Contains(path, "/wandoujia/lookup") || strings.Contains(path, "/download") && !strings.HasSuffix(path, "/downloads")
}

func operationLabel(path, method string) string {
	if strings.HasPrefix(path, "/api/internal/") {
		return "调用任务工具 · " + strings.TrimPrefix(path, "/api/internal/")
	}
	for _, item := range [][2]string{{"/api/settings/work-directory", "工作目录"}, {"/api/projects", "项目"}, {"/api/tasks", "任务"}, {"/api/queue", "执行队列"}, {"/api/intelligence", "情报"}, {"/api/knowledge", "知识库"}, {"/api/samples", "样本"}, {"/api/devices", "设备与模拟器"}, {"/api/resources", "资源采集"}, {"/api/appstore", "应用商店"}, {"/api/runtime", "运行配置"}} {
		if strings.HasPrefix(path, item[0]) {
			verb := map[string]string{"POST": "操作", "PUT": "更新", "PATCH": "更新", "DELETE": "删除", "GET": "读取"}[method]
			parts := strings.Split(strings.Trim(path, "/"), "/")
			if len(parts) >= 3 {
				tail := parts[len(parts)-1]
				if name := map[string]string{"select": "选择文件夹", "start": "启动", "resume": "恢复", "cancel": "取消", "follow-ups": "追问", "knowledge": "沉淀知识", "guard": "设置护栏", "device": "设置执行设备", "register": "注册", "name": "重命名", "export": "导出", "import": "导入", "preview": "预览导入", "order": "调整顺序", "enqueue": "加入队列", "install": "安装", "detect": "检测", "models": "获取模型列表", "report": "导出报告", "search": "搜索应用", "lookup": "解析应用", "download": "下载应用", "root": "Root 操作"}[tail]; name != "" {
					verb = name
				}
			}
			if path == item[0] && method == "POST" && (item[1] == "项目" || item[1] == "任务") {
				verb = "创建"
			}
			return verb + item[1]
		}
	}
	return "接口操作"
}

func auditRequestFields(raw []byte) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 {
		return out
	}
	if json.Unmarshal(raw, &out) != nil {
		return map[string]any{"body_note": "正文非完整 JSON 或超过 64 KiB，仅保留请求元数据"}
	}
	return auditSafe(out, 0).(map[string]any)
}

// Wrap only validated local requests. Internal identity comes from the bearer
// verifier, never a client-supplied actor or project header.
func (s *Store) auditHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !shouldAuditHTTP(r) {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		entry := OperationAudit{ID: id("audit"), Time: localtime.StampAt(start), Actor: "user", Source: "http", Action: r.Method + " " + r.URL.Path, Summary: operationLabel(r.URL.Path, r.Method), Status: "running", Method: r.Method, Path: r.URL.Path, Details: map[string]any{}}
		if strings.HasPrefix(r.URL.Path, "/api/internal/") {
			entry.Actor = "system"
			entry.Details["identity"] = "内部接口，尚未通过运行会话认证"
		}
		entry.ProjectID, entry.TaskID = r.URL.Query().Get("project_id"), r.URL.Query().Get("task_id")
		// Snapshot names before a DELETE removes its target.
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) >= 3 && parts[1] == "projects" {
			entry.ProjectID = parts[2]
		}
		if len(parts) >= 3 && parts[1] == "tasks" {
			entry.TaskID = parts[2]
		}
		ctx := &auditHTTPContext{}
		r = r.WithContext(context.WithValue(r.Context(), auditHTTPContextKey{}, ctx))
		capture := &auditBodyCapture{ReadCloser: r.Body}
		if r.Body != nil {
			r.Body = capture
		}
		if err := s.recordOperation(entry); err != nil {
			log.Printf("操作审计初始化失败 id=%s", entry.ID)
			respond(w, 503, nil, &Error{503, "操作审计暂不可写，请稍后重试"})
			return
		}
		w.Header().Set("X-Baiz-Audit-ID", entry.ID)
		response := &auditResponseCapture{ResponseWriter: w}
		defer func() {
			panicked := recover()
			entry.FinishedAt = now()
			entry.DurationMS = time.Since(start).Milliseconds()
			entry.StatusCode = response.status
			if entry.StatusCode == 0 {
				entry.StatusCode = 200
			}
			entry.Status = "success"
			if entry.StatusCode >= 400 || response.writeError {
				entry.Status = "failure"
			}
			if panicked != nil {
				entry.Status = "failure"
				entry.StatusCode = 500
				entry.Details["handler_failure"] = "处理异常，操作结果需核对"
			}
			if r.Context().Err() != nil {
				entry.Status = "interrupted"
				entry.Details["connection"] = "请求上下文已取消，操作结果需核对"
			}
			entry.Details["request_bytes_read"] = capture.count
			entry.Details["response_bytes"] = response.bytes
			entry.Details["content_type"] = r.Header.Get("Content-Type")
			if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				entry.Details["request"] = auditRequestFields(capture.prefix.Bytes())
				if strings.HasSuffix(r.URL.Path, "/device-ui/action") {
					if fields, ok := entry.Details["request"].(map[string]any); ok {
						describeUIInput(fields)
					}
				}
			} else if capture.count > 0 {
				entry.Details["body_note"] = "文件或非 JSON 正文未复制到审计日志"
			}
			query := map[string]any{}
			for key, values := range r.URL.Query() {
				query[key] = strings.Join(values, ",")
			}
			entry.Details["query"] = query
			var request, responseBody map[string]any
			_ = json.Unmarshal(capture.prefix.Bytes(), &request)
			_ = json.Unmarshal(response.prefix.Bytes(), &responseBody)
			if ctx.session != nil {
				entry.Actor = "ai"
				entry.ProjectID = ctx.session.projectID
				entry.TaskID = ctx.session.taskID
				entry.RunID = ctx.session.runID
				entry.QueueID = ctx.session.queueID
				delete(entry.Details, "identity")
			} else if !strings.HasPrefix(r.URL.Path, "/api/internal/") {
				if entry.ProjectID == "" {
					entry.ProjectID, _ = request["project_id"].(string)
				}
				if entry.TaskID == "" {
					entry.TaskID, _ = request["task_id"].(string)
				}
				if r.URL.Path == "/api/projects" {
					entry.ProjectID, _ = responseBody["id"].(string)
					entry.ProjectName, _ = responseBody["name"].(string)
				}
				if r.URL.Path == "/api/tasks" {
					entry.TaskID, _ = responseBody["id"].(string)
					entry.TaskName, _ = responseBody["name"].(string)
				}
			}
			for _, key := range []string{"id", "name", "status", "deleted", "error", "sample_id", "total", "read_only"} {
				if value, ok := responseBody[key]; ok {
					entry.Details["response_"+key] = value
				}
			}
			if err := s.transaction(func(tx *sql.Tx) error {
				// Keep the pre-operation snapshot if the resource was just deleted.
				var raw []byte
				if err := tx.QueryRow("SELECT body FROM operation_audit WHERE id=?", entry.ID).Scan(&raw); err != nil {
					return err
				}
				var before OperationAudit
				if err := json.Unmarshal(raw, &before); err != nil {
					return err
				}
				if entry.ProjectID == "" {
					entry.ProjectID = before.ProjectID
				}
				if entry.TaskID == "" {
					entry.TaskID = before.TaskID
				}
				if entry.ProjectID == before.ProjectID {
					entry.ProjectName = before.ProjectName
				}
				if entry.TaskID == before.TaskID {
					entry.TaskName = before.TaskName
				}
				return writeOperationAuditTx(tx, entry)
			}); err != nil {
				log.Printf("操作审计完成记录失败 id=%s", entry.ID)
			}
			if panicked != nil {
				panic(panicked)
			}
		}()
		next.ServeHTTP(response, r)
	})
}

func auditMutationTx(tx *sql.Tx, kind, recordID string, raw []byte) error {
	switch kind {
	case "task":
		var task, old Task
		if err := json.Unmarshal(raw, &task); err != nil {
			return err
		}
		old, _ = get[Task](tx, "task", recordID)
		seen := map[string]bool{}
		for _, ev := range old.Events {
			seen[ev.ID+ev.CreatedAt] = true
		}
		events := []Event{}
		for _, ev := range task.Events {
			if !seen[ev.ID+ev.CreatedAt] {
				events = append(events, ev)
			}
		}
		task.Events = events
		seen = map[string]bool{}
		for _, c := range old.Commands {
			seen[c.ID] = true
		}
		commands := []CommandObservation{}
		for _, c := range task.Commands {
			if !seen[c.ID] {
				commands = append(commands, c)
			}
		}
		task.Commands = commands
		if len(task.Events) == 0 && len(task.Commands) == 0 {
			return nil
		}
		return taskOperationAuditTx(tx, task, false)
	case "runtime_run", "guard_review", "device_action", "device_sdk_job", "resource_capture", "appstore_download", "traffic_capture":
		var current, old map[string]any
		if err := json.Unmarshal(raw, &current); err != nil {
			return err
		}
		old, _ = get[map[string]any](tx, kind, recordID)
		status, _ := current["status"].(string)
		if status == "" || status == old["status"] {
			return nil
		}
		if kind == "runtime_run" && status != "running" {
			if err := closeNativeAuditTx(tx, recordID); err != nil {
				return err
			}
		}
		entry := OperationAudit{ID: auditStableID(kind, recordID, status), Actor: "system", Source: "system", Action: kind, Summary: map[string]string{"runtime_run": "AI 执行阶段", "guard_review": "护栏审计 Agent", "device_action": "设备操作", "device_sdk_job": "模拟器管理", "resource_capture": "资源采集", "appstore_download": "应用下载", "traffic_capture": "流量采集"}[kind] + " · " + status, Status: "info", Details: map[string]any{"record_id": recordID, "previous_status": old["status"], "current_status": status}}
		entry.Time, _ = current["updated_at"].(string)
		if entry.Time == "" {
			entry.Time, _ = current["created_at"].(string)
		}
		entry.FinishedAt = entry.Time
		entry.ProjectID, _ = current["project_id"].(string)
		entry.TaskID, _ = current["task_id"].(string)
		entry.Module, _ = current["module"].(string)
		entry.QueueID, _ = current["queue_id"].(string)
		if kind == "runtime_run" || kind == "guard_review" {
			entry.Actor = "ai"
			entry.RunID = recordID
		}
		if status == "failed" || status == "interrupted" {
			entry.Status = "failure"
		} else if status == "completed" {
			entry.Status = "success"
		}
		for _, key := range []string{"error", "operation", "serial", "package", "ref", "agent_id", "agent_name", "stage"} {
			if value, ok := current[key]; ok {
				entry.Details[key] = value
			}
		}
		return writeOperationAuditTx(tx, entry)
	}
	return nil
}

func closeNativeAuditTx(tx *sql.Tx, runID string) error {
	rows, err := tx.Query("SELECT body FROM operation_audit WHERE actor='ai' AND status='running'")
	if err != nil {
		return err
	}
	entries := []OperationAudit{}
	for rows.Next() {
		var raw []byte
		var entry OperationAudit
		if err = rows.Scan(&raw); err != nil {
			break
		}
		if err = json.Unmarshal(raw, &entry); err != nil {
			break
		}
		if entry.RunID == runID {
			entries = append(entries, entry)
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
	for _, entry := range entries {
		entry.Status = "interrupted"
		entry.FinishedAt = now()
		entry.Details["interruption"] = "执行回合已结束，未收到该操作的完成通知，结果需核对"
		start, _ := time.Parse(time.RFC3339Nano, entry.Time)
		end, _ := time.Parse(time.RFC3339Nano, entry.FinishedAt)
		entry.DurationMS = max(0, end.Sub(start).Milliseconds())
		if err := writeOperationAuditTx(tx, entry); err != nil {
			return err
		}
	}
	return nil
}

var auditPages = map[string]string{"overview": "工作总览", "projects": "项目空间", "tasks": "任务工作台", "queue": "执行队列", "traffic": "流量审计", "intelligence": "情报库", "guard": "护栏审计", "audit": "日志审计", "samples": "样本库", "devices": "设备与模拟器", "store": "应用商店", "knowledge": "知识库", "settings": "设置"}

func (s *Store) registerAuditClient(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/audit/client", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Action    string `json:"action"`
			Page      string `json:"page"`
			Theme     string `json:"theme"`
			ProjectID string `json:"project_id"`
			TaskID    string `json:"task_id"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		if auditPages[body.Page] == "" || (body.Action != "navigate" && body.Action != "theme") || (body.Action == "theme" && body.Theme != "light" && body.Theme != "dark") {
			respond(w, 400, nil, bad("页面操作参数无效"))
			return
		}
		entry := OperationAudit{Actor: "user", Source: "web", Action: body.Action, Summary: "打开页面 · " + auditPages[body.Page], Status: "success", ProjectID: body.ProjectID, TaskID: body.TaskID, Details: map[string]any{"page": body.Page}}
		if body.Action == "theme" {
			entry.Summary = "切换界面主题"
			entry.Details["theme"] = body.Theme
		}
		err := s.transaction(func(tx *sql.Tx) error {
			if body.ProjectID != "" || body.TaskID != "" {
				if _, _, err := contextInTx(tx, body.ProjectID, body.TaskID, false); err != nil {
					return err
				}
			}
			entry.Time = now()
			entry.FinishedAt = entry.Time
			return writeOperationAuditTx(tx, entry)
		})
		respond(w, 200, map[string]bool{"recorded": err == nil}, err)
	})
}
