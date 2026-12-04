package platform

import (
	"database/sql"
	"fmt"
	"strings"
)

// 断点续跑保护：检测暂停/失败/中断及当前运行未完成的子 Agent。
// 终态语义与 capability_trace.go 一致：started→running，turn 事件回填实际状态（completed 为成功）。

func subagentBaseName(name string) string {
	if i := strings.Index(name, " / "); i >= 0 {
		return name[:i]
	}
	return name
}

func subagentNameKey(u CapabilityUse) string {
	base := subagentBaseName(u.Name)
	if base == "" || base == "子 Agent（角色未上报）" {
		// Two unnamed workers are not interchangeable. Only the same thread
		// resuming to completion can cover an unattributed failure.
		return "thread:" + u.ThreadID
	}
	return "name:" + base
}

func unfinishedSubagents(uses []CapabilityUse, runStatus map[string]string, currentRunID string) []CapabilityUse {
	done := map[string]int{}
	for i, u := range uses {
		if u.Kind != "agent" || u.Source != "native_agent" || u.Status != "completed" {
			continue
		}
		if u.RunID != currentRunID && runStatus[u.RunID] == "" {
			continue // Do not let a different module satisfy this module's gate.
		}
		if u.CapabilityID != "" {
			done["id:"+u.CapabilityID] = i + 1
		}
		done[subagentNameKey(u)] = i + 1
	}
	out := []CapabilityUse{}
	seen := map[string]bool{}
	for i, u := range uses {
		if u.Kind != "agent" || u.Source != "native_agent" {
			continue
		}
		if u.RunID != currentRunID && runStatus[u.RunID] != "paused" && runStatus[u.RunID] != "cancelled" && runStatus[u.RunID] != "failed" && runStatus[u.RunID] != "interrupted" {
			continue
		}
		if u.Status != "failed" && u.Status != "running" && u.Status != "interrupted" && u.Status != "cancelled" {
			continue
		}
		key := u.RunID + "|" + u.ThreadID + "|" + u.Name + "|" + u.CapabilityID
		if seen[key] {
			continue
		}
		seen[key] = true
		threshold := i + 1 // Only a later retry can cover an earlier failure.
		if (u.CapabilityID != "" && done["id:"+u.CapabilityID] > threshold) || (u.CapabilityID == "" && done[subagentNameKey(u)] > threshold) {
			continue
		}
		out = append(out, u)
	}
	return out
}

func subagentNames(uses []CapabilityUse) []string {
	names := []string{}
	seen := map[string]bool{}
	for _, u := range uses {
		name := subagentBaseName(u.Name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names
}

func resumeGateSection(pending []CapabilityUse, reason string) string {
	var b strings.Builder
	b.WriteString("\n## 断点续跑（平台注入）\n")
	if reason != "" {
		b.WriteString("此前一轮运行中断（原因：" + reason + "）。")
	} else {
		b.WriteString("此前一轮运行中断。")
	}
	b.WriteString("以下子 Agent 未完成且未返回结论：\n")
	for _, u := range pending {
		role := u.CapabilityID
		if role == "" {
			role = "未上报"
		}
		fmt.Fprintf(&b, "- %s（角色=%s，状态=%s）\n", u.Name, role, u.Status)
		if u.AssignmentID != "" {
			fmt.Fprintf(&b, "  原派发问题：%s；用 task_context_read 查询该 ID 或读取 assignment_catalog_path，先恢复具体职责再续跑。\n", u.AssignmentID)
		}
	}
	b.WriteString("\n要求：\n1. 逐项重新派发上述子角色完成其既定分析；复用已有 artifacts/evidence，不重复已完成工作。\n2. 不得以“主线程证据复核”替代未完成的子 Agent 分析后直接收尾。\n3. 全部重派角色返回前不给最终结论；确无需重派的，必须在最终 JSON 的 resume_note 字段逐条写明理由与覆盖证据。\n")
	return b.String()
}

// pendingSubagentPrompt carries the resume requirement in the per-run bootstrap
// message. Resumed agent threads keep their earlier conversation and do not
// re-read handoff files, while AGENTS.md stays byte-stable for prompt caching,
// so the gate has to travel with the user message of the resumed run.
func pendingSubagentPrompt(pending []CapabilityUse, reason string) string {
	if len(pending) == 0 {
		return ""
	}
	return resumeGateSection(pending, truncateText(reason, 300)) + "\n宿主校验：本轮结束仍未重派且最终 JSON 的 resume_note 为空时，模块会被判为失败；自动续跑只有一次，请先重派（agent_resume/agent_spawn）再收尾。\n"
}

// pendingSubagentResume 供运行开始时（resume.md 与 bootstrap 提示）查询续跑上下文。
func (s *Store) pendingSubagentResume(t Task, module string) ([]CapabilityUse, string) {
	var runs []RuntimeRun
	var task Task
	_ = s.transaction(func(tx *sql.Tx) error {
		rows, e := list[RuntimeRun](tx, "runtime_run")
		if e != nil {
			return e
		}
		for _, r := range rows {
			if r.TaskID == t.ID && r.Module == module {
				runs = append(runs, r)
			}
		}
		if v, e := get[Task](tx, "task", t.ID); e == nil {
			task = v
		}
		return nil
	})
	runStatus := map[string]string{}
	reason := ""
	for _, r := range runs {
		runStatus[r.ID] = r.Status
		if reason == "" && (r.Status == "paused" || r.Status == "cancelled" || r.Status == "failed" || r.Status == "interrupted") {
			if r.Error != "" {
				reason = r.Error
			} else {
				reason = r.Status
			}
		}
	}
	if task.ID == "" {
		task = t
	}
	return unfinishedSubagents(task.CapabilityUses, runStatus, ""), reason
}
