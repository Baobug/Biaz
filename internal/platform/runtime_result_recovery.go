package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"baiz/internal/agent"
)

// Completed assistant messages are kept for the run: late notifications can
// leave a conversational acknowledgement as the final message after the
// contract JSON was already emitted in the same thread.
type contractMessageLog struct {
	mu   sync.Mutex
	text []string
}

func (l *contractMessageLog) record(ev agent.MessageObservation, root string) {
	if root == "" || ev.ThreadID != root || !ev.Completed || strings.TrimSpace(ev.Text) == "" {
		return
	}
	l.mu.Lock()
	l.text = append(l.text, ev.Text)
	l.mu.Unlock()
}

func (l *contractMessageLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.text...)
}

func (l *contractMessageLog) since(mark int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if mark < 0 || mark > len(l.text) {
		mark = len(l.text)
	}
	return append([]string(nil), l.text[mark:]...)
}

// A final message can fail the contract while an earlier completed message of
// the same turn is valid (models often append a conversational receipt). The
// host must reuse the recorded JSON instead of stopping the task.
func (rt *RuntimeIntegration) recoverContractMessage(task Task, run RuntimeRun, spec agent.Spec, texts []string, skip string, requireGoal bool, suffix string) (string, bool, error) {
	for i := len(texts) - 1; i >= 0; i-- {
		text := texts[i]
		if text == skip {
			continue
		}
		if _, err := decodeRuntimeResult(text, false, requireGoal); err != nil {
			continue
		}
		source := run.ID + suffix
		if err := appendRunOutputFile(spec.Workspace, source, text); err != nil {
			return "", false, err
		}
		if err := rt.recordContractRecovery(task, run, "artifacts/runs/"+source+".txt"); err != nil {
			return "", false, err
		}
		return text, true, nil
	}
	return "", false, nil
}

const maxResultRepairTurns = 3
const maxContractAutoResume = 2

// A contract failure is a formatting problem, not a dead end: the host feeds
// the exact error back to the same thread and lets the model correct itself.
// Only after bounded self-correction rounds does this become a hard stop.
type resultContractError struct {
	Detail   string
	Attempts int
}

func (e *resultContractError) Error() string {
	return fmt.Sprintf("最终结果格式经%d轮自校正后仍不符合契约，每次错误均已回传模型，原始结果已保留：%s", e.Attempts, e.Detail)
}

func resultRepairPrompt(original string, lastErr error, attempt int) string {
	return fmt.Sprintf("最终结果格式修复（第%d次，最多%d次，复用当前线程）。读取 artifacts/runs/%s.txt 与 task-goal.md、handoff/goal-review.json，只整理已保存结果；不要重新启动设备、抓包、重放或进行新测试，不编造证据或提升结论。上一次错误：%s。\n你的最后一条消息必须且只能是完整JSON对象本身：不要在JSON之后追加回执、说明或代码围栏，也不要放进代码块。若你此前已输出过符合契约的JSON，请把该JSON作为最后一条消息原样重发。\n输出单个有效JSON：summary、steps数组、dynamic_validation:{status:performed（已执行）或blocked（受阻）,detail}、findings数组，以及%s。goal_review.status仅achieved（已达成）/continue（继续）/waiting_user（等待用户）/blocked（阻塞）；criteria.status仅met（满足）/gap（缺口）/blocked（阻塞）/not_applicable（不适用），not_met与partial保持缺口含义写gap，不能改成met。完整JSON不得带说明或代码围栏。按当前用户目标校正过期环境要求；缺少实际影响就明确缺口，不以漏洞数量作为验收条件。", attempt, maxResultRepairTurns, original, lastErr.Error(), goalReviewContract) + goalCriterionContractPolicy()
}

func decodeRuntimeResult(output string, allowNA, requireGoal bool) (agentResult, error) {
	var result agentResult
	raw := strings.TrimSpace(output)
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return result, fmt.Errorf("最终JSON语法错误：%w", err)
	}
	if result.Summary == "" || result.Dynamic.Detail == "" || len(result.Steps) > 24 || (result.Dynamic.Status != "performed" && result.Dynamic.Status != "blocked" && !(allowNA && result.Dynamic.Status == "not_applicable")) {
		return result, fmt.Errorf("最终JSON缺少摘要/动态观察，或状态与步骤数量不符合契约")
	}
	if requireGoal {
		g := result.GoalReview
		if g == nil {
			return result, fmt.Errorf("缺少goal_review")
		}
		if g.Status != "achieved" && g.Status != "continue" && g.Status != "waiting_user" && g.Status != "blocked" {
			return result, fmt.Errorf("goal_review.status不符合契约")
		}
		for i, c := range g.Criteria {
			if err := c.semanticError(); err != nil {
				return result, fmt.Errorf("goal_review.criteria[%d]语义错误：%w", i, err)
			}
			if c.Status != "met" && c.Status != "gap" && c.Status != "blocked" && c.Status != "not_applicable" {
				return result, fmt.Errorf("验收条目status须为满足（met）/缺口（gap）/阻塞（blocked）/不适用（not_applicable）")
			}
		}
	}
	return result, nil
}

func (rt *RuntimeIntegration) recordContractRecovery(task Task, run RuntimeRun, path string) error {
	raw, _ := json.Marshal(map[string]string{"source_path": path, "reason": "最终消息为对话性说明，宿主改用同一运行中已记录的最后一份符合契约的JSON"})
	return rt.store.transaction(func(tx *sql.Tx) error {
		current, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		current.Evidence = append(current.Evidence, Evidence{ID: id("evidence"), Module: run.Module, Kind: "json_contract_recovery", Title: "宿主从本轮消息记录恢复最终JSON（非验证证据）", Content: string(raw), CreatedAt: now()})
		event(&current, "result_contract_recovered", "最终消息只是回执说明；宿主恢复了本轮更早产出且符合契约的JSON，结论与证据未改动。")
		return save(tx, "task", current.ID, current)
	})
}

// A failed final commit must not repeat successful device operations. The
// existing output and evidence are enough for a bounded reconciliation turn.
func (rt *RuntimeIntegration) validationRecoveryRun(task Task, q QueueEntry, currentID string, allRecorded bool) (string, error) {
	if q.Module != validationModule || !allRecorded {
		return "", nil
	}
	var source string
	err := rt.store.transaction(func(tx *sql.Tx) error {
		var e error
		source, e = validationRecoverySourceTx(tx, task.ID, q.ID, currentID)
		return e
	})
	return source, err
}

func validationRecoverySourceTx(tx *sql.Tx, taskID, queueID, currentID string) (string, error) {
	var id, status, output string
	e := tx.QueryRow(`SELECT id,coalesce(json_extract(body,'$.status'),''),coalesce(json_extract(body,'$.output'),'') FROM records WHERE kind='runtime_run' AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.queue_id')=? AND id!=? ORDER BY rowid DESC LIMIT 1`, taskID, queueID, currentID).Scan(&id, &status, &output)
	if e == sql.ErrNoRows {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	if (status == "failed" || status == "needs_evidence") && strings.TrimSpace(output) != "" {
		return id, nil
	}
	return "", nil
}

// Latest user goal revisions must also be visible in the resumed user turn;
// older role and conversation text must not reintroduce waived prerequisites.
func currentGoalRevisionPrompt(task Task) string {
	for i := len(task.Evidence) - 1; i >= 0; i-- {
		e := task.Evidence[i]
		if e.Kind != "goal_revision" {
			continue
		}
		var revision struct {
			Goal   string `json:"goal"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal([]byte(e.Content), &revision) != nil || revision.Goal != task.Goal {
			continue
		}
		paragraph := task.Goal
		if lines := strings.Split(task.Goal, "\n"); len(lines) > 1 {
			paragraph = lines[1]
		}
		return "\n用户最新修订（覆盖旧线程/模板中的相反前提）：" + truncateText(revision.Reason, 600) + "\n当前验收环境与触发要求：" + truncateText(paragraph, 1800) + "\n完整要求仍读task-goal.md，goal_hash=" + taskGoalHash(task) + "。不得将已获用户允许的模拟器、ADB公开入口触发改回无调试设备阻塞。\n"
	}
	return ""
}

func (rt *RuntimeIntegration) repairRuntimeResult(ctx context.Context, task Task, q QueueEntry, run *RuntimeRun, spec agent.Spec, callbacks agent.Callbacks, secrets *secretSet, messages *contractMessageLog) (string, error) {
	requireGoal := q.Module == validationModule
	_, problem := decodeRuntimeResult(run.Output, false, requireGoal)
	if problem == nil {
		return run.Output, nil
	}
	var prior []string
	if messages != nil {
		prior = messages.list()
	}
	// The final message may be only an acknowledgement of a late notification.
	// Prefer the last completed assistant message in this run that satisfies
	// the contract; it is still host-recorded model output, not a guess.
	if recovered, ok, err := rt.recoverContractMessage(task, *run, spec, prior, run.Output, requireGoal, "-contract-message"); err != nil {
		return run.Output, err
	} else if ok {
		return recovered, nil
	}
	original := run.ID + "-before-json-repair"
	if run.JSONRepairTurns > 0 {
		original += fmt.Sprintf("-after-%d", run.JSONRepairTurns)
	}
	if err := appendRunOutputFile(spec.Workspace, original, run.Output); err != nil {
		return run.Output, err
	}
	if fixed, ok := repairResultPunctuation(run.Output); ok {
		if _, err := decodeRuntimeResult(fixed, false, requireGoal); err == nil {
			if err = rt.recordResultPunctuation(task, *run, "artifacts/runs/"+original+".txt", fixed); err != nil {
				return run.Output, err
			}
			return fixed, nil
		}
	}
	if run.ThreadID == "" {
		// No thread to carry the correction feedback: leave the output to the
		// downstream stage validation, which reports its own precise reason.
		return run.Output, nil
	}
	spec.ThreadID = run.ThreadID
	fixed := run.Output
	lastErr := problem
	remaining := maxResultRepairTurns - run.JSONRepairTurns
	for used := 0; used < remaining; used++ {
		run.JSONRepairTurns++
		attempt := run.JSONRepairTurns
		if err := ctx.Err(); err != nil {
			return fixed, err
		}
		mark := 0
		if messages != nil {
			mark = len(messages.list())
		}
		spec.Prompt = resultRepairPrompt(original, lastErr, attempt) + currentGoalRevisionPrompt(task)
		out, err := rt.run(ctx, spec, callbacks)
		if strings.TrimSpace(out) != "" {
			fixed = out
		}
		if err != nil {
			if ctx.Err() != nil {
				return fixed, err
			}
			lastErr = err
			continue
		}
		if cleaned, ok := repairResultPunctuation(fixed); ok {
			source := fmt.Sprintf("%s-model-json-repair-raw-%d", run.ID, attempt)
			if err = appendRunOutputFile(spec.Workspace, source, fixed); err != nil {
				return fixed, err
			}
			if _, e := decodeRuntimeResult(cleaned, false, requireGoal); e == nil {
				if err = rt.recordResultPunctuation(task, *run, "artifacts/runs/"+source+".txt", cleaned); err != nil {
					return fixed, err
				}
				return cleaned, nil
			}
		}
		if _, e := decodeRuntimeResult(fixed, false, requireGoal); e == nil {
			return fixed, nil
		} else {
			lastErr = e
		}
		// The model may have emitted a valid JSON earlier in this same repair
		// turn and then ended with a conversational acknowledgement; the host
		// recorded every completed message, so reuse it instead of another call.
		if messages != nil {
			if recovered, ok, e := rt.recoverContractMessage(task, *run, spec, messages.since(mark), fixed, requireGoal, "-contract-message-repair"); e != nil {
				return fixed, e
			} else if ok {
				return recovered, nil
			}
		}
	}
	return fixed, &resultContractError{Detail: lastErr.Error(), Attempts: run.JSONRepairTurns}
}

func goalContractReviewOnly(t Task) bool {
	if t.GoalReview == nil {
		return false
	}
	return t.GoalReview.ReviewOnly || (len(t.GoalReview.Criteria) == 0 && strings.HasPrefix(t.GoalReview.Summary, "验收核对结构、目标指纹或证据引用不完整"))
}
