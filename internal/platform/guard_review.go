package platform

import (
	"baiz/internal/localtime"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	"baiz/internal/guard"
)

type GuardReview struct {
	ID           string             `json:"id"`
	ProjectID    string             `json:"project_id"`
	TaskID       string             `json:"task_id"`
	QueueID      string             `json:"queue_id"`
	RunID        string             `json:"run_id"`
	Module       string             `json:"module"`
	Role         string             `json:"role"`
	Status       string             `json:"status"`
	AuditEntries int                `json:"audit_entries"`
	TotalEntries int                `json:"total_entries"`
	Truncated    bool               `json:"truncated"`
	Result       *guard.AuditResult `json:"result,omitempty"`
	Error        string             `json:"error,omitempty"`
	CreatedAt    string             `json:"created_at"`
	UpdatedAt    string             `json:"updated_at"`
}

func managedGuardRole(bundle *RuntimeBundle) (RuntimeItem, bool) {
	if bundle == nil || !bundle.Selection.guardEnabled() {
		return RuntimeItem{}, false
	}
	for _, role := range bundle.Subagents {
		if role.ID == guardAuditorAgentID && role.Enabled {
			return role, true
		}
	}
	return RuntimeItem{}, false
}

func (rt *RuntimeIntegration) handleGuardReview(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	if !emptyBody(w, r) {
		return
	}
	value, err := rt.reviewGuard(r.Context(), session)
	respond(w, 200, value, err)
}

func (rt *RuntimeIntegration) reviewGuard(requestCtx context.Context, session *intelSession) (GuardReview, error) {
	var out GuardReview
	if session == nil {
		return out, &Error{401, "审计会话不存在"}
	}
	session.mu.Lock()
	if session.revoked {
		session.mu.Unlock()
		return out, &Error{401, "审计会话已结束"}
	}
	if session.auditBusy || session.auditCount >= 4 {
		session.mu.Unlock()
		return out, &Error{429, "当前运行审计忙碌或已达到四次上限"}
	}
	session.auditBusy = true
	session.auditCount++
	runCtx := session.context
	session.mu.Unlock()
	defer func() { session.mu.Lock(); session.auditBusy = false; session.mu.Unlock() }()
	if runCtx == nil {
		runCtx = requestCtx
	}
	ctx, cancel := context.WithTimeout(runCtx, 20*time.Second)
	defer cancel()
	stopRequest := context.AfterFunc(requestCtx, cancel)
	defer stopRequest()
	var task Task
	var queue QueueEntry
	var role, provider RuntimeItem
	var scope []string
	var token string
	err := rt.store.transaction(func(tx *sql.Tx) error {
		var err error
		task, err = get[Task](tx, "task", session.taskID)
		if err != nil {
			return err
		}
		queue, err = get[QueueEntry](tx, moduleQueueKind, session.queueID)
		if err != nil {
			return err
		}
		if task.ProjectID != session.projectID || queue.TaskID != task.ID || queue.ProjectID != task.ProjectID || queue.Status != "running" {
			return &Error{409, "当前运行已结束或范围不匹配"}
		}
		bundle := runtimeForModule(task, queue.Module)
		var enabled bool
		role, enabled = managedGuardRole(bundle)
		if !enabled {
			return &Error{403, "当前任务未启用隔离护栏审计角色"}
		}
		provider = bundle.Provider
		project, err := get[Project](tx, "project", task.ProjectID)
		if err != nil {
			return err
		}
		scope = project.Scope
		token, err = rt.store.currentProviderToken(tx, provider)
		return err
	})
	if err != nil {
		return out, err
	}
	session.secrets.add(token)
	state, err := rt.store.GuardAudit(task.ProjectID, task.ID, "all", 100, 0)
	if err != nil {
		return out, err
	}
	entries := state.Entries
	data := map[string]any{"project_id": task.ProjectID, "task_id": task.ID, "module": queue.Module, "scope": scope, "goal": task.Goal, "entry": moduleEntry(task, queue.Module), "entries": entries, "total_entries": state.Requests, "selected_entries": len(entries), "truncated": state.Requests > len(entries)}
	var input []byte
	for {
		data["entries"] = entries
		data["selected_entries"] = len(entries)
		data["truncated"] = state.Requests > len(entries)
		input, err = json.Marshal(data)
		if err != nil {
			return out, err
		}
		if len(input) <= 32<<10 {
			break
		}
		if len(entries) == 0 {
			return out, bad("任务描述超出完整审计预算")
		}
		entries = entries[:len(entries)-1]
	}
	out = GuardReview{ID: id("agent_review"), ProjectID: task.ProjectID, TaskID: task.ID, QueueID: queue.ID, RunID: session.runID, Module: queue.Module, Role: guardAuditorAgentID, Status: "running", AuditEntries: len(entries), TotalEntries: state.Requests, Truncated: state.Requests > len(entries), CreatedAt: now(), UpdatedAt: now()}
	if err = rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "guard_review", out.ID, out) }); err != nil {
		return out, err
	}
	result, reviewErr := guard.AuditReview(ctx, guard.JudgeConfig{ObserveUsage: func(response map[string]any) { rt.store.recordAuxiliaryUsage(task.ID, response) }, AuthMode: provider.AuthMode, APIFormat: provider.APIFormat, BaseURL: provider.BaseURL, Model: provider.Model, Token: token}, role.Content+rawInformationPolicy()+localtime.Prompt(), input)
	out.Status = "completed"
	if reviewErr != nil {
		out.Status = "failed"
		out.Error = "隔离审计失败：" + reviewErr.Error()
		if ctx.Err() != nil {
			out.Status = "cancelled"
			out.Error = "任务结束或审计请求取消"
		}
	} else {
		out.Result = &result
	}
	out.UpdatedAt = now()
	if err = rt.store.transaction(func(tx *sql.Tx) error {
		if err := save(tx, "guard_review", out.ID, out); err != nil {
			return err
		}
		current, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		active, err := get[QueueEntry](tx, moduleQueueKind, queue.ID)
		if err != nil {
			return err
		}
		if active.Status != "running" {
			return nil
		}
		event(&current, "guard", fmt.Sprintf("隔离只读审计 %s：覆盖 %d/%d 条审批，完整结果保存在执行历史。", out.Status, out.AuditEntries, out.TotalEntries))
		if len(current.Events) > 400 {
			current.Events = current.Events[len(current.Events)-400:]
		}
		return save(tx, "task", current.ID, current)
	}); err != nil {
		return out, err
	}
	if out.Status != "completed" {
		return out, &Error{502, out.Error}
	}
	return out, nil
}

func (rt *RuntimeIntegration) registerGuardReviews(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/runtime/guard-reviews", func(w http.ResponseWriter, r *http.Request) {
		out := []GuardReview{}
		err := rt.store.transaction(func(tx *sql.Tx) error {
			pid, tid := r.URL.Query().Get("project_id"), r.URL.Query().Get("task_id")
			if pid == "" {
				return bad("请先选择项目")
			}
			if _, _, err := contextInTx(tx, pid, tid, false); err != nil {
				return err
			}
			rows, err := list[GuardReview](tx, "guard_review")
			if err != nil {
				return err
			}
			for _, row := range rows {
				if row.ProjectID == pid && (tid == "" || row.TaskID == tid) {
					out = append(out, row)
				}
			}
			return nil
		})
		sort.Slice(out, func(i, j int) bool { return localtime.After(out[i].CreatedAt, out[j].CreatedAt) })
		if len(out) > 200 {
			out = out[:200]
		}
		respond(w, 200, out, err)
	})
}
