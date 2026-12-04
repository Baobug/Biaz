package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"baiz/internal/agent"
)

func (rt *RuntimeIntegration) researchFollowup(ctx context.Context, task Task, q QueueEntry, run *RuntimeRun, spec agent.Spec, callbacks agent.Callbacks, session *intelSession, secrets *secretSet) (string, error) {
	if run.ThreadID == "" {
		return run.Output, nil // Never substitute a fresh thread for a cheap follow-up.
	}
	var result agentResult
	raw := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(run.Output), "```json"), "```"), "```")
	if json.Unmarshal([]byte(raw), &result) != nil || result.Summary == "" || normalizeResearchResult(&result, run.ID) != nil {
		return run.Output, nil
	}
	needsRound := len(result.Findings) == 0
	if mobileValidation(task) {
		for _, f := range result.Findings {
			needsRound = needsRound || len(hypothesisMissing(f.Hypothesis)) > 0
		}
	}
	if !needsRound {
		return run.Output, nil
	}
	if session == nil {
		session = &intelSession{projectID: task.ProjectID, taskID: task.ID, secrets: secrets}
	}
	if err := rt.recordModelIntel(ctx, session, modelIntelRequestID(run.ID, result.IntelUpdates), result.IntelUpdates); err != nil {
		// The ordinary final-result pipeline will return this exact recorder
		// error to the model, reusing the same idempotent batch identity.
		return run.Output, nil
	}
	var leads []ValidationCandidate
	claimed := false
	err := rt.store.transaction(func(tx *sql.Tx) error {
		entry, err := get[QueueEntry](tx, moduleQueueKind, q.ID)
		if err != nil {
			return err
		}
		if entry.Status != "running" || entry.CreatedAt != q.CreatedAt || entry.ResearchFollowups > 0 {
			return nil
		}
		current, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		if len(validationCandidatePlan(current)) != 0 && !mobileValidation(current) {
			return nil
		}
		status := map[string]string{}
		rows, e := tx.Query("SELECT id,coalesce(json_extract(body,'$.status'),'') FROM records WHERE kind='runtime_run' AND json_extract(body,'$.queue_id')=?", q.ID)
		if e != nil {
			return e
		}
		for rows.Next() {
			var id, state string
			if e = rows.Scan(&id, &state); e != nil {
				rows.Close()
				return e
			}
			status[id] = state
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		if len(unfinishedSubagents(current.CapabilityUses, status, run.ID)) > 0 {
			return nil
		}
		for _, u := range current.CapabilityUses {
			if u.RunID == run.ID && u.Source == "native_agent" && u.Kind == "agent" && u.ID != "role_"+run.ID && u.ThreadID != run.ThreadID && u.Status != "completed" {
				return nil
			}
		}
		leads, err = validationResearchPlan(tx, current)
		if err != nil {
			return err
		}
		entry.ResearchFollowups++
		claimed = true
		event(&current, "replan", "空候选或组合假设缺项，宿主收批并复用主线程定向补证（1/1）；不自动认定漏洞。")
		if err = save(tx, "task", current.ID, current); err != nil {
			return err
		}
		return save(tx, moduleQueueKind, entry.ID, entry)
	})
	if err != nil || !claimed {
		return run.Output, err
	}
	if err := appendRunOutputFile(spec.Workspace, run.ID+"-before-followup", run.Output); err != nil {
		return run.Output, err
	}
	current, err := rt.store.Task(task.ID)
	if err != nil {
		return run.Output, err
	}
	if err = rt.prepareHandoff(spec.Workspace, current, q.Module, runtimeForModule(current, q.Module)); err != nil {
		return run.Output, err
	}
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "定向补证（宿主限一次，复用当前线程）。你返回了空业务候选，但以下 intel 弱信号尚未核实。读取 handoff/%s/research.json、checkpoint.md 和已有证据，逐条补证，或明确排除并给反证；条件缺失保留阻塞或未知结论及解除条件，不伪造升级。只做剩余工作，不重做全量侦察、反编译或复制整个历史。入口追到 Manifest 深链全表与实际路由注册表，不能只猜少量 URI；登录缺失只阻塞依赖登录态的步骤。\n", q.Module)
	prompt.WriteString("先 blackboard_read 检查主/子线程未闭合问题；以 hypothesis_submit 提交 entry/gate/bridge/sink 与真实证据ID及 requires_login。没有线索也需完成这轮收批并说明已检查的来源，不把 findings=[] 当作覆盖完成。闭合/排除线索更新 research.closure，保留反证；未闭合保持 open（未闭合）或 needs_evidence（待补证）。业务候选可在每个 finding 的 hypothesis 中附同样结构。\n")
	for i, lead := range leads {
		if i == 24 {
			prompt.WriteString("其余线索见 research.json，均需在产出中交代状态。\n")
			break
		}
		fmt.Fprintf(&prompt, "- %s：%s\n", lead.SourceID, truncateText(lead.Title, 160))
	}
	prompt.WriteString("\n更新简短 checkpoint.md 和对应研究情报；最后按原 JSON 契约输出实际结果。仍无业务漏洞可以保留 findings=[]，但须在 summary/dynamic_validation 中逐条说明补证结果与证据，不得把弱信号直接当漏洞。")
	spec.ThreadID, spec.Prompt = run.ThreadID, prompt.String()
	return rt.run(ctx, spec, callbacks)
}
