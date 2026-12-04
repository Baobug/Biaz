package platform

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type HypothesisStep struct {
	Description string   `json:"description"`
	EvidenceIDs []string `json:"evidence_ids"`
}
type GateRule struct {
	Input       string   `json:"input"`
	Match       string   `json:"match"`
	BaseDomains []string `json:"base_domains,omitempty"`
}

type CombinationHypothesis struct {
	GateRule      *GateRule      `json:"gate_rule,omitempty"`
	Version       int            `json:"version"`
	SourceID      string         `json:"source_id"`
	SampleID      string         `json:"sample_id"`
	Entry         HypothesisStep `json:"entry"`
	Gate          HypothesisStep `json:"gate"`
	Bridge        HypothesisStep `json:"bridge"`
	Sink          HypothesisStep `json:"sink"`
	RequiresLogin *bool          `json:"requires_login"`
}

func mobileValidation(t Task) bool {
	return len(taskSampleIDs(t)) > 0 && (t.Module == "reverse" || t.Module == "both")
}
func hypothesisMissing(h *CombinationHypothesis) []string {
	if h == nil {
		return []string{"entry", "gate", "bridge", "sink", "requires_login"}
	}
	missing := []string{}
	for _, v := range []struct {
		name string
		step HypothesisStep
	}{{"entry", h.Entry}, {"gate", h.Gate}, {"bridge", h.Bridge}, {"sink", h.Sink}} {
		text := strings.TrimSpace(v.step.Description)
		if text == "" || text == "unknown" || text == "未闭合" || text == "TODO" || len(v.step.EvidenceIDs) == 0 {
			missing = append(missing, v.name)
		}
	}
	if h.RequiresLogin == nil {
		missing = append(missing, "requires_login")
	}
	return missing
}
func validateHypothesisTx(tx *sql.Tx, t Task, h *CombinationHypothesis) error {
	if missing := hypothesisMissing(h); len(missing) > 0 {
		return &Error{409, "组合假设缺项，需补证：" + strings.Join(missing, ",")}
	}
	if h.GateRule != nil {
		if err := validateGateRule(h.GateRule); err != nil {
			return err
		}
	}
	if h.Version != 1 || !strings.HasPrefix(h.SourceID, "intel_") && !strings.HasPrefix(h.SourceID, "finding_") && !strings.HasPrefix(h.SourceID, "board_") {
		return bad("组合假设版本或 source_id 无效")
	}
	belongs := false
	for _, id := range analysisSampleIDs(t) {
		belongs = belongs || id == h.SampleID
	}
	if !belongs {
		return bad("组合假设必须绑定当前任务样本")
	}
	if err := boardRefs(tx, t, []string{h.SourceID}); err != nil {
		found := false
		for _, f := range t.Findings {
			found = found || f.ID == h.SourceID
		}
		if !found {
			return err
		}
	}
	for _, step := range []HypothesisStep{h.Entry, h.Gate, h.Bridge, h.Sink} {
		if len(step.Description) > 2000 || len(step.EvidenceIDs) > 8 {
			return bad("组合假设字段过长")
		}
		if err := boardRefs(tx, t, step.EvidenceIDs); err != nil {
			return err
		}
		observed := false
		for _, id := range step.EvidenceIDs {
			for _, c := range t.Commands {
				observed = observed || c.ID == id && c.ExitCode != nil
			}
			var n int
			err := tx.QueryRow(`SELECT (SELECT count(*) FROM traffic WHERE id=? AND task_id=? AND state='completed')+(SELECT count(*) FROM records WHERE id=? AND kind IN ('device_ui_action','device_ui_snapshot','probe_event') AND json_extract(body,'$.task_id')=?)`, id, t.ID, id, t.ID).Scan(&n)
			if err != nil {
				return err
			}
			observed = observed || n > 0
		}
		if !observed {
			return bad("每一环须至少引用真实命令、设备界面、流量或探针观察；模型叙述/情报ID不能单独代替")
		}
	}
	return nil
}
func hypothesisForCandidateTx(tx *sql.Tx, t Task, c ValidationCandidate) *CombinationHypothesis {
	ids := append([]string{c.FindingID, c.SourceID}, c.SourceIDs...)
	for _, id := range ids {
		if entry, err := get[BlackboardEntry](tx, "blackboard", boardID(t.ID, "hypothesis/"+id)); err == nil && entry.Hypothesis != nil && entry.Status != "rejected" {
			return entry.Hypothesis
		}
	}
	return c.Hypothesis
}
func validationContract(t Task) map[string]any {
	return map[string]any{"schema_version": 1, "hypothesis_schema_path": "handoff/validation/hypothesis.schema.json", "required_hypothesis_fields": []string{"entry", "gate", "bridge", "sink", "requires_login"}, "blackboard_path": "handoff/blackboard.json", "candidates": t.Validation.Candidates, "login_gate": t.Validation.LoginGate, "status": t.Validation.Status, "notice": "entry/gate/bridge/sink 每项需 description 和本任务真实 evidence_ids；结构完整不代表漏洞成立。缺项 validation_begin 拒绝并写补证问题。"}
}
func (rt *RuntimeIntegration) handleHypothesisSubmit(w http.ResponseWriter, r *http.Request) {
	s := rt.requestIntelSession(w, r)
	if s == nil {
		return
	}
	var in struct {
		RequestID       string                 `json:"request_id"`
		ExpectedVersion *int                   `json:"expected_version"`
		ThreadID        string                 `json:"thread_id"`
		ClaimID         string                 `json:"claim_id,omitempty"`
		Hypothesis      *CombinationHypothesis `json:"hypothesis"`
	}
	if !jsonBody(w, r, &in) {
		return
	}
	rt.blackboardMu.Lock()
	defer rt.blackboardMu.Unlock()
	var entry BlackboardEntry
	var task Task
	err := rt.store.transaction(func(tx *sql.Tx) error {
		var err error
		task, err = liveWorkTask(tx, s)
		if err != nil {
			return err
		}
		if err = validateHypothesisTx(tx, task, in.Hypothesis); err != nil {
			return err
		}
		h := in.Hypothesis
		payload := blackboardInput{RequestID: in.RequestID, ExpectedVersion: in.ExpectedVersion, ThreadID: in.ThreadID, ClaimID: in.ClaimID, Key: "hypothesis/" + h.SourceID, Kind: "hypothesis", Title: "组合假设 · " + h.SourceID, Status: "open", Hypothesis: h, Body: "entry → gate → bridge → sink；结构完整，事实与动态效果仍须验证。"}
		entry, err = putBoardTx(tx, task, s, payload, false)
		if err != nil {
			return err
		}
		if task.Validation != nil {
			for i, c := range task.Validation.Candidates {
				if c.FindingID == h.SourceID || c.SourceID == h.SourceID {
					task.Validation.Candidates[i].Hypothesis = h
					if c.Status == "needs_evidence" {
						task.Validation.Candidates[i].Status = "pending"
					}
				}
			}
		}
		if rework, e := get[BlackboardEntry](tx, "blackboard", boardID(task.ID, "rework/"+h.SourceID)); e == nil {
			rework.Status, rework.Body = "resolved", "组合假设结构与引用已补齐；后续动态结果仍须验证"
			rework.Owner, rework.LeaseUntil = "", ""
			rework.Version++
			rework.UpdatedAt = now()
			if e = save(tx, "blackboard", rework.ID, rework); e != nil {
				return e
			}
		}
		return save(tx, "task", task.ID, task)
	})
	if err == nil {
		_ = rt.mirrorBlackboard(task)
		if root, e := rt.store.taskDirectory(task); e == nil && task.Validation != nil {
			raw, _ := json.MarshalIndent(validationContract(task), "", "  ")
			_ = workspaceWrite(root, "validation-context.json", raw)
		}
	}
	respond(w, 200, map[string]any{"id": entry.ID, "version": entry.Version, "source_id": entry.Key, "status": "hypothesis_ready", "notice": "只通过结构和引用校验，不授予漏洞结论。"}, err)
}
func reworkHypothesisTx(tx *sql.Tx, t *Task, c *ValidationCandidate, runID string) error {
	missing := hypothesisMissing(c.Hypothesis)
	c.Status = "needs_evidence"
	c.Detail = "组合假设需补证：" + strings.Join(missing, ",")
	key := "rework/" + c.FindingID
	id := boardID(t.ID, key)
	old, err := get[BlackboardEntry](tx, "blackboard", id)
	if err != nil && err != errNotFound {
		return err
	}
	if old.Status == "needs_evidence" && old.Body == c.Detail {
		return nil
	}
	entry := BlackboardEntry{ID: id, ProjectID: t.ProjectID, TaskID: t.ID, Key: key, Kind: "question", Title: "静态补证 · " + c.Title, Body: c.Detail, Status: "needs_evidence", Version: old.Version + 1, RunID: runID, EvidenceIDs: []string{}, CreatedAt: old.CreatedAt, UpdatedAt: now()}
	if entry.CreatedAt == "" {
		entry.CreatedAt = now()
	}
	return save(tx, "blackboard", id, entry)
}

type needsEvidenceError struct{ Detail string }

func (e *needsEvidenceError) Error() string { return fmt.Sprintf("等待补证：%s", e.Detail) }
