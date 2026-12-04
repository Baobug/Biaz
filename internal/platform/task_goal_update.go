package platform

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
)

const taskClientAcceptance = "最终验收环境、触发方式和账号条件以当前 task-goal.md 为准；未明确要求生产复验时，默认按本任务授权的设备或模拟器验收，不额外要求非Root真机或关闭USB调试。调试工具可辅助准备、观察和启动公开入口，但不能把工具赋予的权限、注入执行或强制放行算作应用漏洞。所有结论须有可重复的真实输入、应用执行路径和结果证据。读取不等于泄露，加载不等于执行，App UID 不等于系统 Root。"

// Goal edits are user actions. A running worker cannot rewrite its own target;
// callers must pause first and supply the fingerprint they actually reviewed.
func (s *Store) UpdateTaskGoal(taskID, goal, expectedHash, reason string) (Task, error) {
	var task Task
	goal, reason = strings.TrimSpace(goal), strings.TrimSpace(reason)
	if goal == "" || len(goal) > 8000 || len(reason) > 2000 || len(expectedHash) != 64 {
		return task, bad("目标须为1–8000字节，并提供当前goal_hash；原因最多2000字节")
	}
	err := s.transaction(func(tx *sql.Tx) error {
		var err error
		task, err = get[Task](tx, "task", taskID)
		if err != nil {
			return err
		}
		if _, _, err = contextInTx(tx, task.ProjectID, task.ID, true); err != nil {
			return err
		}
		if task.Status == "running" || task.Status == "queued" || task.Status == "deleting" {
			return &Error{409, "请先暂停任务，再修改验收目标"}
		}
		if task.Status == "completed" && task.Validation == nil {
			return &Error{409, "该历史任务没有可恢复的验收阶段，不能保留完成状态修改目标"}
		}
		if taskGoalHash(task) != expectedHash {
			return &Error{409, "验收目标已变化，请重读当前目标后修改"}
		}
		if task.Goal == goal {
			return nil
		}
		revision, _ := json.Marshal(map[string]any{"previous_goal": task.Goal, "previous_goal_hash": expectedHash, "previous_review": task.GoalReview, "goal": goal, "reason": reason})
		task.Evidence = append(task.Evidence, Evidence{ID: id("evidence"), Module: "host", Kind: "goal_revision", Title: "用户更新验收目标", Content: string(revision), CreatedAt: now()})
		task.Goal = goal
		if task.Methodology != nil {
			policy := *task.Methodology
			policy.ClientAcceptance = taskClientAcceptance
			task.Methodology = &policy
		}
		if task.Validation != nil && task.Status != "draft" {
			task.GoalReview = &GoalReview{GoalHash: taskGoalHash(task), Status: "continue", Summary: "用户已更新验收目标，恢复后按新目标核对既有材料与剩余缺口", NextActions: []string{"先读当前task-goal.md；处理pending-validation.json中的全部未终态项，再提交完整goal_review"}, UpdatedAt: now()}
			task.Validation.Status = "needs_evidence"
			task.Validation.CompletedAt = ""
			for i := range task.Nodes {
				if nodeModule(task, task.Nodes[i]) == validationModule || task.Nodes[i].Kind == "report" {
					task.Nodes[i].Status = "pending"
				}
			}
			key := task.ID + "_" + validationModule
			q, e := get[QueueEntry](tx, moduleQueueKind, key)
			if e != nil && e != errNotFound {
				return e
			}
			if e == nil {
				q.Status = "needs_evidence"
				q.UpdatedAt = now()
				if err = save(tx, moduleQueueKind, key, q); err != nil {
					return err
				}
			}
			setTaskStatus(&task, "needs_evidence")
		}
		for i := range task.ReportFiles {
			task.ReportFiles[i].Partial = true
		}
		task.UpdatedAt = now()
		event(&task, "goal_updated", "用户更新验收目标；已有证据与尝试保留，旧验收结论不自动适用于新目标。"+reason)
		if err = save(tx, "task", task.ID, task); err != nil {
			return err
		}
		return bumpQueue(tx)
	})
	return task, err
}

func (s *Store) registerTaskGoalUpdate(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tasks/{id}/goal", func(w http.ResponseWriter, r *http.Request) {
		task, err := s.Task(r.PathValue("id"))
		if err != nil {
			respond(w, 200, nil, err)
			return
		}
		respond(w, 200, map[string]string{"goal": task.Goal, "goal_hash": taskGoalHash(task)}, nil)
	})
	mux.HandleFunc("PUT /api/tasks/{id}/goal", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Goal         string `json:"goal"`
			ExpectedHash string `json:"expected_goal_hash"`
			Reason       string `json:"reason"`
		}
		if !jsonBody(w, r, &in) {
			return
		}
		value, err := s.UpdateTaskGoal(r.PathValue("id"), in.Goal, in.ExpectedHash, in.Reason)
		respond(w, 200, value, err)
	})
}

func taskAcceptancePolicy() string {
	return `

## 当前用户验收目标优先
task-goal.md 是本任务验收环境、触发方式和账号条件的权威来源。角色、技能和历史方法论快照中的“必须生产设备、无Root/ADB/Frida、关闭USB调试”不能自动成为新要求。当前目标未明确要求生产复验时，默认按本任务授权的设备或模拟器验收，不额外要求非Root真机；用户在当前目标中明确提出的生产包、非Root或关闭USB调试等要求必须保留，不得自行豁免。旧任务的目标仍有效，需要变更时由用户调整并保留目标修订记录。
Root/ADB/Frida可用于环境准备、被动观察、正常交互或启动公开入口；不得把Root直接读写私有文件、强制调用私有方法、向目标注入执行代码、Hook强制放行/伪造返回等由工具额外赋予的效果冒充应用缺陷。须证明实际可控输入经过应用真实路径到结果，保留工具作用、环境依赖、基线及重复观察。设备有Root不等于利用链依赖Root；生产可迁移性未验证时单独记录，只有当前目标明确要求才影响整体验收。
已复现候选与整体验收分开记录。已满足当前目标的真实影响不因缺少未要求的生产复验而降级或重复测试。只剩当前无法执行的必需环境/人工条件时，条目及goal_review均写blocked并给出具体解除条件；存在其他可执行证据缺口才continue，不能围绕同一缺失环境反复迭代。
`
}

func taskAcceptanceReminder() string {
	return "\n本轮验收以task-goal.md为准：未明确要求生产复验时，不额外要求非Root真机；明确要求则保留，不自动放宽旧目标。Root/ADB/Frida可辅助准备、观察和公开投递，工具直接赋权或伪造结果不能证明漏洞。只剩不可执行的必需条件时goal_review写阻塞（blocked）停等，已有真实链路与证据保留。\n"
}

func validationPendingWork(t Task) []map[string]any {
	out := []map[string]any{}
	if t.Validation != nil {
		for _, c := range t.Validation.Candidates {
			if !validationTerminal(c.Status) {
				out = append(out, map[string]any{"finding_id": c.FindingID, "source_id": c.SourceID, "title": c.Title, "status": c.Status, "missing": hypothesisMissing(c.Hypothesis)})
			}
		}
	}
	return out
}
