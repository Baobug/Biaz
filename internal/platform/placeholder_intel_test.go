package platform

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"baiz/internal/research"
)

func TestEmptyWeakSignalsAreNotPersistedAsPlaceholders(t *testing.T) {
	empty := IntelInput{Research: &research.Record{Kind: "weak_signal", Truth: research.Unknown}}
	result := agentResult{WeakSignals: []IntelInput{empty}}
	if err := normalizeResearchResult(&result, "run-fixture"); err != nil {
		t.Fatal(err)
	}
	if len(result.IntelUpdates) != 0 {
		t.Fatal("metadata-only weak signal persisted as placeholder", result.IntelUpdates)
	}
	named := IntelInput{Name: "lead", Value: "消费链未闭合", Research: &research.Record{Kind: "weak_signal", Truth: research.Unknown}}
	result = agentResult{WeakSignals: []IntelInput{named}}
	if err := normalizeResearchResult(&result, "run-fixture"); err != nil {
		t.Fatal(err)
	}
	if len(result.IntelUpdates) != 1 || result.IntelUpdates[0].Value != "消费链未闭合" {
		t.Fatal("substantive weak signal dropped", result.IntelUpdates)
	}
}

func TestValidationPlanSkipsEmptyIntelPlaceholders(t *testing.T) {
	h := newHostFixture(t)
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		placeholder := map[string]any{"id": "intel_placeholder", "project_id": h.t.ProjectID, "task_id": h.t.ID, "type": "note",
			"value": `{"kind":"weak_signal","truth":"unknown"}`, "research": map[string]any{"kind": "weak_signal", "truth": "unknown"}}
		if err := insertIntelFixture(tx, "intel_placeholder", placeholder); err != nil {
			return err
		}
		plan, err := validationResearchPlan(tx, h.t)
		if err != nil {
			return err
		}
		for _, c := range plan {
			if c.SourceID == "intel_placeholder" {
				t.Fatal("empty placeholder queued as candidate", c)
			}
		}
		real := map[string]any{"id": "intel_real", "project_id": h.t.ProjectID, "task_id": h.t.ID, "type": "note", "name": "real lead",
			"value": "具体断点", "research": map[string]any{"kind": "weak_signal", "truth": "unknown"}}
		if err = insertIntelFixture(tx, "intel_real", real); err != nil {
			return err
		}
		plan, err = validationResearchPlan(tx, h.t)
		if err != nil {
			return err
		}
		for _, c := range plan {
			if c.SourceID == "intel_real" {
				return nil
			}
		}
		t.Fatal("substantive lead dropped", plan)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestFinishValidationStageClosesEmptyPlaceholderInsteadOfParking(t *testing.T) {
	h := newHostFixture(t)
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		placeholder := map[string]any{"id": "intel_placeholder", "project_id": h.t.ProjectID, "task_id": h.t.ID, "type": "note",
			"value": `{"kind":"weak_signal","truth":"unknown"}`, "research": map[string]any{"kind": "weak_signal", "truth": "unknown"}}
		if err := insertIntelFixture(tx, "intel_placeholder", placeholder); err != nil {
			return err
		}
		real := map[string]any{"id": "intel_real", "project_id": h.t.ProjectID, "task_id": h.t.ID, "type": "note", "name": "real lead",
			"value": "具体断点", "research": map[string]any{"kind": "weak_signal", "truth": "unknown"}}
		return save(tx, "intelligence", "intel_real", real)
	}); err != nil {
		t.Fatal(err)
	}
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) {
		task.Module = "reverse"
		if task.SampleID == "" {
			task.SampleID = "sample_fixture"
		}
		task.Validation = &ValidationStage{Status: "running", Candidates: []ValidationCandidate{
			{FindingID: "intel_placeholder", SourceKind: "intelligence", SourceID: "intel_placeholder", Title: "研究线索 · intel_placeholder", Status: "needs_evidence"},
		}}
	})
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		task, e := get[Task](tx, "task", h.t.ID)
		if e != nil {
			return e
		}
		if e = finishValidationStage(tx, &task, h.run.ID, "fixture summary"); e != nil {
			t.Fatal("empty placeholder parked the stage", e)
		}
		if task.Validation.Candidates[0].Status != "blocked" || !strings.Contains(task.Validation.Candidates[0].Detail, "空占位") {
			t.Fatalf("placeholder not closed: %+v", task.Validation.Candidates[0])
		}
		if task.Validation.Status == "needs_evidence" {
			t.Fatal("stage still parked")
		}
		return save(tx, "task", task.ID, task)
	}); err != nil {
		t.Fatal(err)
	}
	// A substantive intel candidate without a hypothesis must still park.
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) {
		task.Validation = &ValidationStage{Status: "running", Candidates: []ValidationCandidate{
			{FindingID: "intel_real", SourceKind: "intelligence", SourceID: "intel_real", Title: "real lead", Status: "needs_evidence"},
		}}
	})
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		task, e := get[Task](tx, "task", h.t.ID)
		if e != nil {
			return e
		}
		var needs *needsEvidenceError
		if e = finishValidationStage(tx, &task, h.run.ID, "fixture summary"); !errors.As(e, &needs) {
			t.Fatal("substantive lead without hypothesis should park", e)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestValidationPlanQueuesUnclosedFilterRuleWithNextValidation(t *testing.T) {
	h := newHostFixture(t)
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		gate := map[string]any{"id": "intel_gate_rule", "project_id": h.t.ProjectID, "task_id": h.t.ID, "type": "filter_rule",
			"name":    "JSB 门禁 host+path 拼接 find()",
			"value":   "JsbControllerManager.k(uri) 使用 host + getPath() 后 find()",
			"details": map[string]any{"next_validation": "在设备上跑 label 前缀与裸域对照"}}
		if err := insertIntelFixture(tx, "intel_gate_rule", gate); err != nil {
			return err
		}
		closed := map[string]any{"id": "intel_closed_rule", "project_id": h.t.ProjectID, "task_id": h.t.ID, "type": "filter_rule",
			"name": "已闭合门禁", "value": "历史规则", "details": map[string]any{"next_validation": "已完成"},
			"research": map[string]any{"kind": "filter_rule", "closure": "closed", "truth": "unknown"}}
		if err := insertIntelFixture(tx, "intel_closed_rule", closed); err != nil {
			return err
		}
		plan, err := validationResearchPlan(tx, h.t)
		if err != nil {
			return err
		}
		foundGate, foundClosed := false, false
		for _, c := range plan {
			foundGate = foundGate || c.SourceID == "intel_gate_rule"
			foundClosed = foundClosed || c.SourceID == "intel_closed_rule"
		}
		if !foundGate {
			t.Fatal("filter_rule with details.next_validation and no research metadata was not queued", plan)
		}
		if foundClosed {
			t.Fatal("closed filter_rule queued as candidate", plan)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func insertIntelFixture(tx *sql.Tx, id string, body map[string]any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO intelligence(id,body,ciphertext) VALUES(?,?,NULL)", id, raw)
	return err
}
