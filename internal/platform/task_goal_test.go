package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"baiz/internal/agent"
)

func goalResult(t *testing.T, task Task, raw string, status, ref string) string {
	t.Helper()
	var result map[string]any
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatal(err)
	}
	criterion := GoalCriterion{Requirement: task.Goal, Status: "met", Detail: "已核对实际观察及交付物", EvidenceIDs: []string{ref}}
	if status != "achieved" {
		criterion.Status = "blocked"
		criterion.EvidenceIDs = nil
	}
	result["goal_review"] = GoalReview{GoalHash: taskGoalHash(task), Status: status, Summary: "按完整目标核对，保留覆盖与限制", Criteria: []GoalCriterion{criterion}, NextActions: []string{"补齐已说明的环境条件后继续"}}
	out, _ := json.Marshal(result)
	return string(out)
}

func TestGoalGateRequiresEvidenceAndPersistsNextRound(t *testing.T) {
	h := newHostFixture(t)
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return save(tx, "device_ui_action", "observed-action", uiAction{ID: "observed-action", TaskID: h.t.ID, ProjectID: h.t.ProjectID, RunID: h.run.ID, Action: "tap", Status: "completed", BeforeID: "before", AfterID: "after"})
	}); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"achieved", "continue", "waiting_user", "blocked"} {
		t.Run(status, func(t *testing.T) {
			task := h.t
			q := h.q
			review := GoalReview{GoalHash: taskGoalHash(task), Status: status, Summary: "具体覆盖或解除条件", Criteria: []GoalCriterion{{Requirement: task.Goal, Status: "met", Detail: "已核对", EvidenceIDs: []string{"command-fixture"}}}, NextActions: []string{"补测实际业务页面"}}
			if status != "achieved" {
				review.Criteria[0].Status = "gap"
			}
			task.DeviceCapture = &DeviceCaptureState{UICompleted: 1}
			if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "performed") }); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"achieved": "completed", "continue": "queued", "waiting_user": "queued", "blocked": "blocked"}[status]
			if task.Status != want || task.GoalReview.Round != 1 || (status != "achieved" && moduleDone(task, validationModule)) {
				t.Fatal(task.Status, q, task.GoalReview)
			}
			if status == "continue" {
				if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "performed") }); err != nil {
					t.Fatal(err)
				}
				if task.Status != "needs_evidence" {
					t.Fatal("no-progress work spun forever", task.Status)
				}
			}
		})
	}
	for _, badRef := range []string{"not-real", "other-task-proof"} {
		task := h.t
		q := h.q
		review := GoalReview{GoalHash: taskGoalHash(task), Status: "achieved", Summary: "claim", Criteria: []GoalCriterion{{Requirement: task.Goal, Status: "met", Detail: "claim", EvidenceIDs: []string{badRef}}}}
		h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "performed") })
		if task.Status == "completed" {
			t.Fatal("unobserved evidence completed goal")
		}
	}
}

func TestTerminalCandidatesCloseOnceAcrossRestart(t *testing.T) {
	h := newHostFixture(t)
	task, queue, run := h.t, h.q, h.run
	task.DispatchRound, task.Events = 0, nil
	for index := range 32 {
		task.ReportFiles = append(task.ReportFiles, TaskReportFile{ID: strconv.Itoa(index), Kind: "analysis"})
	}
	for _, name := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"} {
		task.Validation.Candidates = append(task.Validation.Candidates, ValidationCandidate{FindingID: name, Status: "not_reproduced"})
	}
	review := GoalReview{GoalHash: taskGoalHash(task), Status: "continue", Summary: "缺少交互观察", Criteria: []GoalCriterion{{Requirement: "观察", Status: "gap", Detail: "无记录"}}, NextActions: []string{"核对观察"}}
	store := h.rt.store
	if err := store.transaction(func(tx *sql.Tx) error {
		for range 2 {
			if err := applyGoalReviewTx(tx, &task, &queue, run, &review, "performed"); err != nil {
				return err
			}
		}
		run.Status = "completed"
		if err := save(tx, "runtime_run", run.ID, run); err != nil {
			return err
		}
		if err := save(tx, moduleQueueKind, queue.ID, queue); err != nil {
			return err
		}
		return save(tx, "task", task.ID, task)
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.Advance(); err != nil {
			t.Fatal(err)
		}
		if err := h.rt.assembleHostReport(task.ID, run.ID, newSecretSet()); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.transaction(func(tx *sql.Tx) error {
		legacy, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		legacy.Status = "blocked"
		legacyQueue := queue
		legacyQueue.Status = "blocked"
		if err = save(tx, moduleQueueKind, queue.ID, legacyQueue); err != nil {
			return err
		}
		return save(tx, "task", task.ID, legacy)
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(store.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.Advance(); err != nil {
		t.Fatal(err)
	}
	got, err := reopened.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "completed" || queue.Status != "completed" || got.GoalReview.Status != "blocked" || got.EndedAt == "" || got.GoalReview.Round != 1 || got.DispatchRound != 1 || !got.GoalReview.ClosedNoWork || !strings.Contains(got.Report, review.Summary) || len(got.ReportFiles) != 33 || got.ReportFiles[32].Kind != "closure" {
		t.Fatalf("status=%s queue=%s review=%+v reports=%d", got.Status, queue.Status, got.GoalReview, len(got.ReportFiles))
	}
}

func TestGoalIgnoresRephrasingAndUnrelatedTraffic(t *testing.T) {
	h := newHostFixture(t)
	task, queue := h.t, h.q
	task.Validation.Candidates = []ValidationCandidate{{FindingID: "fixture", Status: "pending"}}
	review := GoalReview{GoalHash: taskGoalHash(task), Status: "continue", Summary: "待核对", Criteria: []GoalCriterion{{Requirement: "验收项", Status: "gap", Detail: "缺记录"}}, NextActions: []string{"检查记录"}}
	err := h.rt.store.transaction(func(tx *sql.Tx) error {
		if err := applyGoalReviewTx(tx, &task, &queue, h.run, &review, "performed"); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO traffic VALUES ('noise',?,?, 'fixture','','GET','','','',200,'completed','','','')`, task.ProjectID, task.ID); err != nil {
			return err
		}
		review.Criteria[0].Detail = "仍然没有可核对的记录"
		review.NextActions = []string{"再次查看记录"}
		return applyGoalReviewTx(tx, &task, &queue, h.run, &review, "performed")
	})
	if err != nil {
		t.Fatal(err)
	}
	if queue.Status != "needs_evidence" || task.GoalReview.StalledRounds != 1 {
		t.Fatal(queue.Status, task.GoalReview)
	}
}

func TestGoalContinuesAfterEmptyCandidatesOnSameThread(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "backend")
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	calls := 0
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		calls++
		raw := `{"summary":"覆盖核对","steps":[],"dynamic_validation":{"status":"performed","detail":"实际只读观察"},"findings":[]}`
		if calls == 1 {
			return raw, nil
		}
		if calls == 2 {
			if err := cb.Thread("validation-goal-thread"); err != nil {
				return "", err
			}
			var result map[string]any
			json.Unmarshal([]byte(raw), &result)
			result["goal_review"] = GoalReview{GoalHash: taskGoalHash(task), Status: "continue", Summary: "缺只读对照", Criteria: []GoalCriterion{{Requirement: task.Goal, Status: "gap", Detail: "缺对照"}}, NextActions: []string{"复用既有静态材料补一个只读对照"}}
			out, _ := json.Marshal(result)
			return string(out), nil
		}
		if calls != 3 || spec.ThreadID != "validation-goal-thread" {
			t.Fatal("did not resume goal thread", calls, spec.ThreadID)
		}
		if !strings.Contains(spec.Prompt, "task-goal.md") {
			t.Fatal(spec.Prompt)
		}
		exit := 0
		if err := cb.Command(agent.CommandObservation{Command: "fixture read-only comparison", Output: "observed", ExitCode: &exit}); err != nil {
			return "", err
		}
		current, _ := s.Task(task.ID)
		return goalResult(t, task, raw, "achieved", current.Commands[len(current.Commands)-1].ID), nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		rt.tick(context.Background())
		waitRuntime(t, rt)
		if err := s.Advance(); err != nil {
			t.Fatal(err)
		}
	}
	current, _ := s.Task(task.ID)
	if calls != 3 || current.Status != "completed" || current.GoalReview == nil || current.GoalReview.Round != 2 {
		t.Fatal(calls, current.Status, current.GoalReview)
	}
}

func TestGoalDoesNotAcceptBlockedDynamicOrMissingUI(t *testing.T) {
	h := newHostFixture(t)
	task := h.t
	q := h.q
	task.Validation.Candidates = []ValidationCandidate{{FindingID: "documented-breakpoint", Status: "blocked", Detail: "环境受限，已记录断点"}}
	review := GoalReview{GoalHash: taskGoalHash(task), Status: "achieved", Summary: "premature", Criteria: []GoalCriterion{{Requirement: task.Goal, Status: "met", Detail: "claim", EvidenceIDs: []string{"command-fixture"}}}}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "blocked") }); err != nil {
		t.Fatal(err)
	}
	if task.GoalReview.Status == "achieved" || !strings.Contains(task.GoalReview.Summary, "本轮动态验证受阻") {
		t.Fatal(task.GoalReview)
	}
	if strings.Contains(task.GoalReview.Summary, "候选待补证") {
		t.Fatal("documented blocked breakpoint still blocks acceptance", task.GoalReview.Summary)
	}
}

func TestGoalKeepsUnverifiedCandidateAsGap(t *testing.T) {
	h := newHostFixture(t)
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return save(tx, "device_ui_action", "observed-action", uiAction{ID: "observed-action", TaskID: h.t.ID, ProjectID: h.t.ProjectID, RunID: h.run.ID, Action: "tap", Status: "completed", BeforeID: "before", AfterID: "after"})
	}); err != nil {
		t.Fatal(err)
	}
	task := h.t
	q := h.q
	task.Validation.Candidates = []ValidationCandidate{{FindingID: "unverified-case", Status: "unverified"}}
	review := GoalReview{GoalHash: taskGoalHash(task), Status: "achieved", Summary: "premature", Criteria: []GoalCriterion{{Requirement: task.Goal, Status: "met", Detail: "claim", EvidenceIDs: []string{"command-fixture"}}}}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "performed") }); err != nil {
		t.Fatal(err)
	}
	if task.GoalReview.Status == "achieved" || !strings.Contains(task.GoalReview.Summary, "候选待补证：unverified-case") {
		t.Fatal(task.GoalReview)
	}
}

func TestGoalAcceptsDocumentedBlockedBreakpoints(t *testing.T) {
	h := newHostFixture(t)
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return save(tx, "device_ui_action", "observed-action", uiAction{ID: "observed-action", TaskID: h.t.ID, ProjectID: h.t.ProjectID, RunID: h.run.ID, Action: "tap", Status: "completed", BeforeID: "before", AfterID: "after"})
	}); err != nil {
		t.Fatal(err)
	}
	task := h.t
	task.DeviceCapture = &DeviceCaptureState{UICompleted: 1}
	task.Validation.Candidates = []ValidationCandidate{{FindingID: "documented-breakpoint", Status: "blocked", Detail: "写原语仅 root/adb，属任务排除条件"}}
	q := h.q
	review := GoalReview{GoalHash: taskGoalHash(task), Status: "achieved", Summary: "B met；A/C/D 已有排除证据，保留断点", Criteria: []GoalCriterion{{Requirement: task.Goal, Status: "met", Detail: "已核对实际观察与交付物", EvidenceIDs: []string{"command-fixture"}}}}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "performed") }); err != nil {
		t.Fatal(err)
	}
	if task.Status != "completed" || task.GoalReview.Status != "achieved" {
		t.Fatal(task.Status, task.GoalReview)
	}
	if len(task.Validation.Candidates) != 1 || task.Validation.Candidates[0].Status != "blocked" {
		t.Fatal("documented breakpoint was rewritten", task.Validation.Candidates)
	}
}

func TestGoalRecoveryRetainsBlockedHistoryAndResumesOnlyMissingWork(t *testing.T) {
	h := newHostFixture(t)
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) {
		task.Status = "completed"
		task.Validation.Status = "blocked"
		task.Validation.Candidates = []ValidationCandidate{{FindingID: "missing", Status: "blocked"}, {FindingID: "done", Status: "not_reproduced"}}
		for i := range task.Nodes {
			task.Nodes[i].Status = "completed"
		}
	})
	if err := h.rt.store.recoverGoalAcceptance(); err != nil {
		t.Fatal(err)
	}
	task, _ := h.rt.store.Task(h.t.ID)
	if task.Status != "blocked" || task.GoalReview == nil || moduleDone(task, validationModule) || len(task.Commands) == 0 {
		t.Fatal(task.Status, task.GoalReview)
	}
	if err := h.rt.store.recoverGoalAcceptance(); err != nil {
		t.Fatal(err)
	}
	if err := h.rt.store.recoverModuleQueue(); err != nil {
		t.Fatal(err)
	}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		q, e := get[QueueEntry](tx, moduleQueueKind, h.q.ID)
		if e == nil && q.Status != "blocked" {
			t.Fatal(q)
		}
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.rt.store.Action(task.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	task, _ = h.rt.store.Task(task.ID)
	if task.Validation.Candidates[0].Status != "pending" || task.Validation.Candidates[1].Status != "not_reproduced" {
		t.Fatal(task.Validation.Candidates)
	}
}

func TestResumeKeepsDocumentedBreakpointsWithoutRetryRequest(t *testing.T) {
	h := newHostFixture(t)
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) {
		task.Status = "paused"
		task.Validation.Status = "paused"
		task.Validation.Candidates = []ValidationCandidate{{FindingID: "documented", Status: "blocked", Detail: "写原语仅 root/adb，属任务排除条件"}}
		task.GoalReview = &GoalReview{GoalHash: taskGoalHash(*task), Status: "continue", Summary: "验收条目需要按排除依据修正", Criteria: []GoalCriterion{{Requirement: "A", Status: "gap", Detail: "待按排除依据修正"}}, NextActions: []string{"仅修正 goal_review 的排除结论"}}
	})
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		q, e := get[QueueEntry](tx, moduleQueueKind, h.q.ID)
		if e != nil {
			return e
		}
		q.Status = "paused"
		return save(tx, moduleQueueKind, h.q.ID, q)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.rt.store.Action(h.t.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	task, _ := h.rt.store.Task(h.t.ID)
	if task.Validation.Candidates[0].Status != "blocked" {
		t.Fatal("resume re-opened a documented breakpoint without retry request", task.Validation.Candidates)
	}
}

func TestValidationRoundCanSupplementFeatureCoverageWithoutWeakeningBackendProof(t *testing.T) {
	h := newHostFixture(t)
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) { task.Module = "both" })
	makeFeature := func(module string) map[string]any {
		return map[string]any{"feature": FeatureCoverage{Module: module, Name: "只读业务对照", Checks: []FeatureCheck{{Category: "authentication", Status: "tested", Detail: "本轮观察", EvidenceIDs: []string{"command-fixture"}}}}}
	}
	if r := h.call(t, "/api/internal/work/feature_record", makeFeature("reverse")); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := h.call(t, "/api/internal/work/feature_record", makeFeature("backend")); r.Code != 400 {
		t.Fatal("backend accepted command-only proof", r.Code, r.Body.String())
	}
	if r := h.call(t, "/api/internal/work/feature_record", makeFeature("")); r.Code != 400 {
		t.Fatal("missing direction accepted for joint task", r.Code, r.Body.String())
	}
}

func TestGoalRechecksNewLeadsBeforeAcceptingCompletion(t *testing.T) {
	h := newHostFixture(t)
	source := h.lead(t)
	task := h.t
	q := h.q
	review := GoalReview{GoalHash: taskGoalHash(task), Status: "achieved", Summary: "claimed complete", Criteria: []GoalCriterion{{Requirement: task.Goal, Status: "met", Detail: "prior observation", EvidenceIDs: []string{"command-fixture"}}}}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "performed") }); err != nil {
		t.Fatal(err)
	}
	if task.Status == "completed" || len(task.Validation.Candidates) != 1 || task.Validation.Candidates[0].FindingID != source || task.Validation.Candidates[0].Status != "pending" {
		t.Fatal(task.Status, task.Validation)
	}
}

func TestGoalWaitingUserRequeuesOnlyWhenLoginGateSettled(t *testing.T) {
	h := newHostFixture(t)
	task := h.t
	q := h.q
	task.Validation.Candidates = []ValidationCandidate{{FindingID: "cand-login", SourceID: "cand-login", Title: "login-dependent", Status: "pending"}}
	review := GoalReview{GoalHash: taskGoalHash(task), Status: "waiting_user", Summary: "等待授权下一轮真实探针", Criteria: []GoalCriterion{{Requirement: task.Goal, Status: "gap", Detail: "getUserInfo 回调未落证"}}, NextActions: []string{"下一轮补真实探针"}}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "performed") }); err != nil {
		t.Fatal(err)
	}
	if task.Status != "queued" || task.GoalReview.Status != "continue" || !strings.Contains(task.GoalReview.Summary, "登录门禁已确认") {
		t.Fatal(task.Status, q.Status, task.GoalReview)
	}
	if task.Validation.LoginGate != nil {
		t.Fatal("settled gate must not be overwritten", task.Validation.LoginGate)
	}
	// Without a settled gate the identical request still parks for the human.
	task.Login = nil
	task.LoginObservation = &LoginObservation{State: "logged_out", At: now()}
	replay := GoalReview{GoalHash: taskGoalHash(task), Status: "waiting_user", Summary: "等待授权下一轮真实探针", Criteria: []GoalCriterion{{Requirement: task.Goal, Status: "gap", Detail: "getUserInfo 回调未落证"}}, NextActions: []string{"下一轮补真实探针"}}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &replay, "performed") }); err != nil {
		t.Fatal(err)
	}
	if task.Status != "waiting_user" || q.Status != "waiting_user" || task.Validation.LoginGate.State != "waiting_user" {
		t.Fatal(task.Status, q.Status, task.Validation.LoginGate)
	}
}

func TestGoalDebunksFabricatedQuotaClaimsWithoutProbeActivity(t *testing.T) {
	h := newHostFixture(t)
	task := h.t
	q := h.q
	task.Validation.Candidates = []ValidationCandidate{{FindingID: "cand-quota", SourceID: "cand-quota", Title: "jsb-chain", Status: "blocked", Detail: "探针配额被历史会话占满，无法验证"}}
	claim := func() GoalReview {
		return GoalReview{
			GoalHash:    taskGoalHash(task),
			Status:      "blocked",
			Summary:     "探针服务配额已被占满，须释放或提升配额后才能继续",
			Criteria:    []GoalCriterion{{Requirement: task.Goal, Status: "gap", Detail: "getUserInfo 回调未落证"}},
			NextActions: []string{"等待配额释放"},
		}
	}
	review := claim()
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "performed") }); err != nil {
		t.Fatal(err)
	}
	if task.GoalReview.Status != "continue" || !strings.Contains(task.GoalReview.Summary, "「配额/占满」主张与宿主状态不符") {
		t.Fatal(task.GoalReview)
	}
	if task.Validation.Candidates[0].Status != "pending" {
		t.Fatal(task.Validation.Candidates[0])
	}
	if task.Status != "queued" || q.Status != "queued" {
		t.Fatal(task.Status, q.Status)
	}
	// Second consecutive quota claim with still-zero probe activity is
	// fabrication, not observation: pause instead of looping.
	repeat := claim()
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &repeat, "performed") }); err != nil {
		t.Fatal(err)
	}
	if task.Status != "needs_evidence" || q.Status != "needs_evidence" {
		t.Fatal(task.Status, q.Status, task.GoalReview)
	}
}

func TestGoalHealsFilePathEvidenceInsteadOfRejecting(t *testing.T) {
	h := newHostFixture(t)
	task := h.t
	q := h.q
	review := GoalReview{GoalHash: taskGoalHash(task), Status: "continue", Summary: "核对结果", Criteria: []GoalCriterion{{Requirement: task.Goal, Status: "met", Detail: "已有观察", EvidenceIDs: []string{"artifacts/runs/old.txt"}}}, NextActions: []string{"整理结果"}}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "performed") }); err != nil {
		t.Fatal(err)
	}
	if task.GoalReview.ReviewOnly || len(task.GoalReview.Criteria) != 1 {
		t.Fatal(task.GoalReview)
	}
	c := task.GoalReview.Criteria[0]
	if c.Status != "gap" || len(c.EvidenceIDs) != 0 || !strings.Contains(c.Detail, "已降级为 gap") {
		t.Fatal(c)
	}
	if !strings.Contains(task.GoalReview.Summary, "artifacts/runs/old.txt") || !strings.Contains(task.GoalReview.Summary, "平台复核自动修正") || q.Status != "queued" {
		t.Fatal(task.GoalReview, q)
	}
	// Repeating the identical unhealed submission is zero progress; the stall
	// detector pauses scheduling instead of looping on the same repair.
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "performed") }); err != nil {
		t.Fatal(err)
	}
	if task.Status != "needs_evidence" || task.GoalReview.StalledRounds != 1 {
		t.Fatal(task.Status, task.GoalReview)
	}
}
