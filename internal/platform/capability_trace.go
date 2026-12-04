package platform

import (
	"database/sql"
	"net/http"
	"strings"

	"baiz/internal/agent"
)

type CapabilityUse struct {
	AssignmentID   string `json:"assignment_id,omitempty"`
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	CapabilityID   string `json:"capability_id"`
	Name           string `json:"name"`
	Module         string `json:"module"`
	RunID          string `json:"run_id"`
	ThreadID       string `json:"thread_id,omitempty"`
	ParentThreadID string `json:"parent_thread_id,omitempty"`
	NodeID         string `json:"node_id,omitempty"`
	Status         string `json:"status"`
	Source         string `json:"source"`
	Detail         string `json:"detail,omitempty"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

func putCapabilityUse(task *Task, use CapabilityUse) {
	use.UpdatedAt = now()
	if use.CreatedAt == "" {
		use.CreatedAt = use.UpdatedAt
	}
	for i, old := range task.CapabilityUses {
		if old.ID == use.ID {
			if use.AssignmentID == "" {
				use.AssignmentID = old.AssignmentID
			}
			use.CreatedAt = old.CreatedAt
			if use.Name == "" {
				use.Name = old.Name
			}
			if use.CapabilityID == "" {
				use.CapabilityID = old.CapabilityID
			}
			if use.ParentThreadID == "" {
				use.ParentThreadID = old.ParentThreadID
			}
			task.CapabilityUses[i] = use
			return
		}
	}
	task.CapabilityUses = append(task.CapabilityUses, use)
}
func (rt *RuntimeIntegration) recordRootRole(task Task, run RuntimeRun, status string) {
	bundle := runtimeForModule(task, run.Module)
	if bundle == nil || bundle.Agent.ID == "" {
		return
	}
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		current, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		if status != "running" && current.Status == "paused" {
			status = "paused"
		}
		putCapabilityUse(&current, CapabilityUse{ID: "role_" + run.ID, Kind: "agent", CapabilityID: bundle.Agent.ID, Name: bundle.Agent.Name, Module: run.Module, RunID: run.ID, ThreadID: run.ThreadID, Status: status, Source: "runtime", Detail: "实际运行的任务主角色"})
		event(&current, "capability", "Agent · "+bundle.Agent.Name+" · "+status)
		return save(tx, "task", current.ID, current)
	})
}
func recordSubagentRole(task *Task, run RuntimeRun, ev agent.SubagentEvent, bundle *RuntimeBundle) {
	if ev.Kind != "started" && ev.Kind != "turn" {
		return
	}
	name := ev.Role
	key := "child_" + run.ID + "_" + ev.ThreadID
	assignmentID := ""
	{
		// 恢复子会话时可能仅收到回合通知，需要保留既有角色归因。
		// 角色来自同任务已观察的同一线程，不能把一次恢复记成无归因的新专家。
		for i := len(task.CapabilityUses) - 1; i >= 0; i-- {
			old := task.CapabilityUses[i]
			if old.Kind == "agent" && old.Source == "native_agent" && old.ThreadID == ev.ThreadID {
				if ev.Role == "" {
					name = old.Name
					ev.Role = old.CapabilityID
				}
				assignmentID = old.AssignmentID
				if ev.ParentThreadID == "" {
					ev.ParentThreadID = old.ParentThreadID
				}
				break
			}
		}
	}
	for _, role := range taskExecutionRoles(bundle) {
		if role.ID == ev.Role {
			name = role.Name
			break
		}
	}
	if name == "" {
		name = "子 Agent（角色未上报）"
	}
	if ev.Nickname != "" {
		name += " / " + ev.Nickname
	}
	status := ev.Status
	if ev.Kind == "started" {
		status = "running"
	}
	putCapabilityUse(task, CapabilityUse{ID: key, AssignmentID: assignmentID, Kind: "agent", CapabilityID: ev.Role, Name: name, Module: run.Module, RunID: run.ID, ThreadID: ev.ThreadID, ParentThreadID: ev.ParentThreadID, Status: status, Source: "native_agent", Detail: "原生子线程的启动 / 结束通知"})
}
func (rt *RuntimeIntegration) handleSkillLoad(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	var body struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
		NodeID string `json:"node_id"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	if len(body.Reason) > 1000 || len(body.ID) > 100 || len(body.NodeID) > 200 {
		respond(w, 400, nil, bad("技能引用或调用说明过长"))
		return
	}
	var out map[string]any
	err := rt.store.transaction(func(tx *sql.Tx) error {
		if err := knowledgeSessionError(session); err != nil {
			return err
		}
		task, err := get[Task](tx, "task", session.taskID)
		if err != nil {
			return err
		}
		q, err := get[QueueEntry](tx, moduleQueueKind, session.queueID)
		if err != nil {
			return err
		}
		if q.TaskID != task.ID || task.ProjectID != session.projectID || q.Status != "running" {
			return &Error{409, "当前运行已结束"}
		}
		if body.NodeID != "" {
			found := false
			for _, node := range task.Nodes {
				if node.ID == body.NodeID && nodeModule(task, node) == q.Module {
					found = true
				}
			}
			if !found {
				return bad("节点不属于当前执行阶段")
			}
		}
		bundle := runtimeForModule(task, q.Module)
		if bundle == nil {
			return errNotFound
		}
		for _, skill := range bundle.Skills {
			if skill.ID != body.ID {
				continue
			}
			use := CapabilityUse{ID: id("skill_use"), Kind: "skill", CapabilityID: skill.ID, Name: skill.Name, Module: q.Module, RunID: session.runID, NodeID: body.NodeID, Status: "loaded", Source: "skill_load", Detail: strings.TrimSpace(body.Reason)}
			putCapabilityUse(&task, use)
			event(&task, "capability", "Skill · "+skill.Name+" · 已载入"+func() string {
				if body.Reason != "" {
					return " · " + body.Reason
				}
				return ""
			}())
			if err = save(tx, "task", task.ID, task); err != nil {
				return err
			}
			out = map[string]any{"id": skill.ID, "name": skill.Name, "content": skill.Content, "workspace_path": ".agents/skills/" + skill.ID + "/SKILL.md", "trace_id": use.ID, "notice": "已载入指令，不能据此声称完成该技能的分析或动态验证"}
			return nil
		}
		return errNotFound
	})
	respond(w, 200, out, err)
}

func (s *Store) recoverCapabilityHistory() {
	_ = s.transaction(func(tx *sql.Tx) error {
		runs, err := list[RuntimeRun](tx, "runtime_run")
		if err != nil {
			return err
		}
		for _, run := range runs {
			if run.ThreadID == "" || run.AgentID == "" {
				continue
			}
			task, err := get[Task](tx, "task", run.TaskID)
			if err == errNotFound {
				continue
			}
			if err != nil {
				return err
			}
			key := "role_" + run.ID
			found := false
			for _, item := range task.CapabilityUses {
				if item.ID == key {
					found = true
					break
				}
			}
			if found {
				continue
			}
			task.CapabilityUses = append(task.CapabilityUses, CapabilityUse{ID: key, Kind: "agent", CapabilityID: run.AgentID, Name: run.AgentName, Module: run.Module, RunID: run.ID, ThreadID: run.ThreadID, Status: run.Status, Source: "execution_history", Detail: "从已保存的执行器运行记录恢复", CreatedAt: run.CreatedAt, UpdatedAt: run.UpdatedAt})
			if err = save(tx, "task", task.ID, task); err != nil {
				return err
			}
		}
		return nil
	})
}
