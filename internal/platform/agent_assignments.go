package platform

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"

	"baiz/internal/agent"
)

type agentAssignment struct {
	ID             string `json:"id"`
	ProjectID      string `json:"project_id"`
	TaskID         string `json:"task_id"`
	RunID          string `json:"run_id"`
	Module         string `json:"module"`
	ThreadID       string `json:"thread_id"`
	ParentThreadID string `json:"parent_thread_id"`
	Role           string `json:"role,omitempty"`
	Tool           string `json:"tool"`
	ToolCallID     string `json:"tool_call_id"`
	Path           string `json:"path"`
	Preview        string `json:"preview"`
	SHA256         string `json:"sha256"`
	Bytes          int    `json:"bytes"`
	CreatedAt      string `json:"created_at"`
}

func (rt *RuntimeIntegration) recordAgentAssignment(task Task, q QueueEntry, run RuntimeRun, ev agent.SubagentEvent, workspace string, secrets *secretSet) error {
	if ev.AssignmentID == "" || ev.ThreadID == "" || ev.Prompt == "" {
		return nil
	}
	if len(ev.Prompt) > 2<<20 {
		return fmt.Errorf("派发简报超过2 MiB，停止并保留会话记录")
	}
	digest := sha256.Sum256([]byte(run.ID + "\x00" + ev.AssignmentID + "\x00" + ev.ThreadID))
	key := "assignment_" + hex.EncodeToString(digest[:12])
	text := ev.Prompt
	content := []byte("# 原生任务派发简报\n\n此内容用于恢复原问题，不改变 task-goal.md 的范围、权限或验收。\n\n" + text + "\n")
	hash := sha256.Sum256(content)
	var previous agentAssignment
	err := rt.store.transaction(func(tx *sql.Tx) error {
		var e error
		previous, e = get[agentAssignment](tx, "agent_assignment", key)
		if e == errNotFound {
			return nil
		}
		return e
	})
	if err != nil {
		return err
	}
	if previous.ID != "" {
		if previous.SHA256 != hex.EncodeToString(hash[:]) {
			return bad("重复派发 ID 的正文发生改变，原简报已保留")
		}
		return nil
	}
	path := filepath.Join("artifacts", "agent-assignments", conversationPart(run.ID), key+".md")
	if err := workspaceWrite(workspace, path, content); err != nil {
		return err
	}
	v := agentAssignment{ID: key, ProjectID: task.ProjectID, TaskID: task.ID, RunID: run.ID, Module: q.Module, ThreadID: ev.ThreadID, ParentThreadID: ev.ParentThreadID, Role: ev.Role, Tool: ev.Tool, ToolCallID: ev.AssignmentID, Path: path, Preview: truncateText(text, 320), SHA256: hex.EncodeToString(hash[:]), Bytes: len(content), CreatedAt: now()}
	return rt.store.transaction(func(tx *sql.Tx) error {
		entry, err := get[QueueEntry](tx, moduleQueueKind, q.ID)
		if err != nil {
			return err
		}
		if entry.Status != "running" || entry.CreatedAt != q.CreatedAt {
			return bad("派发所属运行已结束")
		}
		if _, err = get[agentAssignment](tx, "agent_assignment", key); err == nil {
			return nil
		} else if err != errNotFound {
			return err
		}
		var count int
		if err = tx.QueryRow("SELECT count(*) FROM records WHERE kind='agent_assignment' AND json_extract(body,'$.task_id')=?", task.ID).Scan(&count); err != nil {
			return err
		}
		if count >= 2048 {
			return bad("任务派发超过2048项，记录已保留在工作区")
		}
		current, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		for i := range current.CapabilityUses {
			u := &current.CapabilityUses[i]
			if u.RunID == run.ID && u.ThreadID == ev.ThreadID && u.Kind == "agent" {
				u.AssignmentID = v.ID
				if v.Role == "" {
					v.Role = u.CapabilityID
				}
			}
		}
		if err = save(tx, "agent_assignment", key, v); err != nil {
			return err
		}
		event(&current, "agent_assignment", "已保存子线程派发简报："+v.ID+"；线程 "+v.ThreadID)
		return save(tx, "task", current.ID, current)
	})
}

func taskAssignmentsTx(tx *sql.Tx, taskID string) ([]agentAssignment, error) {
	rows, err := tx.Query("SELECT body FROM records WHERE kind='agent_assignment' AND json_extract(body,'$.task_id')=? ORDER BY rowid DESC LIMIT 64", taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []agentAssignment{}
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		var v agentAssignment
		if err = json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}
