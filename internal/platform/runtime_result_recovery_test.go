package platform

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"baiz/internal/agent"
	"baiz/internal/traffic"
)

func TestFinalMessageAckDoesNotDiscardContractJSONFromSameRun(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	valid := `{"summary":"fixture 收尾","steps":["核对保存结果"],"dynamic_validation":{"status":"blocked","detail":"本模块无动态验证"},"findings":[]}`
	var turns atomic.Int32
	rt.run = func(_ context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		if strings.HasPrefix(spec.Prompt, "最终结果格式修复") {
			turns.Add(100)
			return "", nil
		}
		turns.Add(1)
		thread := spec.ThreadID
		if thread == "" {
			thread = "session-contract-fixture"
		}
		if err := cb.Thread(thread); err != nil {
			return "", err
		}
		if err := cb.Message(agent.MessageObservation{ThreadID: thread, TurnID: "turn-fixture", ItemID: "message-contract", Text: valid, Completed: true}); err != nil {
			return "", err
		}
		if err := cb.Message(agent.MessageObservation{ThreadID: thread, TurnID: "turn-fixture", ItemID: "message-ack", Text: "情报记录员回执已确认，结论不变。", Completed: true}); err != nil {
			return "", err
		}
		return "情报记录员回执已确认，结论不变。", nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	after, _ := s.Task(task.ID)
	if after.Status != "completed" {
		t.Fatalf("run did not recover contract JSON: status=%s events=%v", after.Status, after.Events)
	}
	if turns.Load() != 1 {
		t.Fatalf("expected only the main turn, got %d", turns.Load())
	}
	found := false
	for _, e := range after.Evidence {
		if e.Kind == "json_contract_recovery" {
			found = true
		}
	}
	if !found {
		t.Fatal("recovery not recorded", after.Evidence)
	}
}

func TestConcurrentTrafficWritersCreateDirectoryWithoutLostExports(t *testing.T) {
	root := t.TempDir()
	const writers = 96
	start := make(chan struct{})
	failures := make(chan error, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			failures <- workspaceWrite(root, filepath.Join("traffic", "new-run", "packets", fmt.Sprintf("flow-%03d.json", i)), []byte(`{"captured":true}`))
		}(i)
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal("concurrent directory initialization lost an export", err)
		}
	}
	files, err := os.ReadDir(filepath.Join(root, "traffic", "new-run", "packets"))
	if err != nil || len(files) != writers {
		t.Fatal(len(files), err)
	}
}

func TestMissingTrafficCopyCanBeRecoveredFromDatabaseWithoutNewRequests(t *testing.T) {
	s := testStore(t)
	task := testTask(t, s, testProject(t, s), "backend")
	capture := TrafficCapture{ID: "capture-copy", TaskID: task.ID, ProjectID: task.ProjectID, RunID: "run-copy", Status: "failed", Failures: 1}
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "traffic_capture", capture.ID, capture) }); err != nil {
		t.Fatal(err)
	}
	x := traffic.Exchange{ID: "flow-copy", URL: "https://api.baiz.test/readonly", State: "completed", StartedAt: now(), Request: traffic.Message{Body: []byte("original-request")}, Response: traffic.Message{Body: []byte("original-response")}}
	if err := s.saveTraffic(capture, x); err != nil {
		t.Fatal(err)
	}
	dir, err := s.taskDirectory(task)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "traffic", capture.RunID, x.ID+".json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	count, err := s.RepairTrafficExports(task.ID, capture.RunID)
	if err != nil || count != 1 {
		t.Fatal(count, err)
	}
	recovered, err := os.ReadFile(path)
	if err != nil || string(original) != string(recovered) {
		t.Fatal("recovery changed captured bytes", err)
	}
	if count, err = s.RepairTrafficExports(task.ID, capture.RunID); err != nil || count != 0 {
		t.Fatal("recovery not idempotent", count, err)
	}
	other := testTask(t, s, testProject(t, s), "backend")
	if _, err = s.RepairTrafficExports(other.ID, capture.RunID); err == nil {
		t.Fatal("foreign run exports accepted")
	}
	if err = s.transaction(func(tx *sql.Tx) error {
		c, e := get[TrafficCapture](tx, "traffic_capture", capture.ID)
		if c.Failures != 1 || c.Status != "failed" {
			t.Fatal("historical failure erased", c)
		}
		return e
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRepairTurnValidJSONBeforeAckIsRecovered(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	valid := `{"summary":"修复轮已产出结果","steps":[],"dynamic_validation":{"status":"blocked","detail":"仅整理已有结果"},"findings":[]}`
	var calls atomic.Int32
	var extra atomic.Value
	rt.run = func(_ context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		n := calls.Add(1)
		thread := spec.ThreadID
		if thread == "" {
			thread = "session-repair-fixture"
		}
		if err := cb.Thread(thread); err != nil {
			return "", err
		}
		if n == 1 {
			if err := cb.Message(agent.MessageObservation{ThreadID: thread, TurnID: "turn-main", ItemID: "message-bad", Text: `{"summary":"回 {"state":3}",}`, Completed: true}); err != nil {
				return "", err
			}
			return "本轮观察已记录。", nil
		}
		if n != 2 {
			extra.Store(spec.Prompt)
			return valid, nil
		}
		if err := cb.Message(agent.MessageObservation{ThreadID: thread, TurnID: "turn-repair", ItemID: "message-repair-json", Text: valid, Completed: true}); err != nil {
			return "", err
		}
		return "已按契约重发。", nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	current, _ := s.Task(task.ID)
	if current.Status != "completed" || calls.Load() != 2 {
		t.Fatalf("repair-turn JSON was not recovered: status=%s calls=%d events=%v", current.Status, calls.Load(), current.Events)
	}
	found := false
	for _, e := range current.Evidence {
		if e.Kind == "json_contract_recovery" {
			found = true
		}
	}
	if !found {
		t.Fatal("recovery not recorded", current.Evidence)
	}
}

func TestContractRepairFeedsErrorBackAndRetries(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	invalid := `{"summary":"回 {"state":3}"}`
	valid := `{"summary":"第二次修复成功","steps":[],"dynamic_validation":{"status":"blocked","detail":"仅整理已有结果"},"findings":[]}`
	var calls atomic.Int32
	var mu sync.Mutex
	var prompts []string
	rt.run = func(_ context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		mu.Lock()
		prompts = append(prompts, spec.Prompt)
		mu.Unlock()
		switch calls.Add(1) {
		case 1:
			if err := cb.Thread("retry-thread"); err != nil {
				return "", err
			}
			return invalid, nil
		case 2:
			return invalid, nil
		case 3:
			return valid, nil
		}
		return valid, nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	current, _ := s.Task(task.ID)
	mu.Lock()
	defer mu.Unlock()
	if current.Status != "completed" || calls.Load() != 3 || len(prompts) < 3 {
		t.Fatalf("bounded self-correction failed: status=%s calls=%d events=%v", current.Status, calls.Load(), current.Events)
	}
	if !strings.Contains(prompts[1], "第1次") || !strings.Contains(prompts[1], "上一次错误：") {
		t.Fatalf("first repair turn missing feedback: %s", prompts[1])
	}
	if !strings.Contains(prompts[2], "第2次") || !strings.Contains(prompts[2], "invalid character") {
		t.Fatalf("second repair turn missing concrete parse error: %s", prompts[2])
	}
}

func TestContractFailureRequeuesInsteadOfStopping(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	invalid := `{"summary":"回 {"state":3}"}`
	valid := `{"summary":"续跑后已按上轮错误修正","steps":[],"dynamic_validation":{"status":"blocked","detail":"仅整理已有结果"},"findings":[]}`
	var boots atomic.Int32
	var mu sync.Mutex
	var resumeText string
	var resumeErr error
	rt.run = func(_ context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		if strings.HasPrefix(spec.Prompt, "最终结果格式修复") {
			return invalid, nil
		}
		if strings.HasPrefix(spec.Prompt, "定向补证") {
			return valid, nil
		}
		if boots.Add(1) == 1 {
			if err := cb.Thread("requeue-thread"); err != nil {
				return "", err
			}
			return invalid, nil
		}
		raw, err := os.ReadFile(filepath.Join(spec.Workspace, "handoff", "backend", "resume.md"))
		mu.Lock()
		resumeText, resumeErr = string(raw), err
		mu.Unlock()
		return valid, nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	// The contract failure must have queued a retry instead of ending the task.
	rt.tick(context.Background())
	waitRuntime(t, rt)
	deadline := time.Now().Add(3 * time.Second)
	var current Task
	for {
		current, _ = s.Task(task.ID)
		if current.Status == "completed" || current.Status == "failed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task did not settle: %s events=%v", current.Status, current.Events)
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	resumeOK := resumeErr == nil && strings.Contains(resumeText, "上轮中断原因：") && strings.Contains(resumeText, "不符合契约")
	mu.Unlock()
	if current.Status != "completed" || boots.Load() != 2 || !resumeOK {
		t.Fatalf("requeue self-correction failed: status=%s boots=%d resume_err=%v resume=%s events=%v", current.Status, boots.Load(), resumeErr, resumeText, current.Events)
	}
	var entry QueueEntry
	if err := s.transaction(func(tx *sql.Tx) error {
		var e error
		entry, e = get[QueueEntry](tx, moduleQueueKind, task.ID+"_backend")
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if entry.ContractResumeCount != 1 {
		t.Fatalf("contract resume was not recorded: %+v", entry)
	}
}

func TestMalformedResultGetsOneFormatOnlyRepairOnSameThread(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	calls := 0
	rt.run = func(_ context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		calls++
		if calls == 1 {
			if err := cb.Thread("result-thread"); err != nil {
				return "", err
			}
			return `{"summary":"broken",}`, nil
		}
		if calls != 2 || spec.ThreadID != "result-thread" || !strings.Contains(spec.Prompt, "格式修复") || !strings.Contains(spec.Prompt, "不要重新启动设备") {
			t.Fatal(calls, spec.ThreadID, spec.Prompt)
		}
		return `{"summary":"仅整理已有结果","steps":[],"dynamic_validation":{"status":"blocked","detail":"未执行目标测试"},"findings":[]}`, nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	current, _ := s.Task(task.ID)
	if calls != 2 || current.Status != "completed" {
		t.Fatal(calls, current.Status)
	}
	dir, _ := s.taskDirectory(task)
	files, _ := filepath.Glob(filepath.Join(dir, "artifacts/runs/*-before-json-repair.txt"))
	if len(files) != 1 {
		t.Fatal("original malformed output lost", files)
	}
}

func TestFinalizationRecoveryPreservesTerminalCandidatesAndDoesNotStartCapture(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "backend")
	key := task.ID + "_" + validationModule
	mutateTask(t, s, task.ID, func(v *Task) {
		v.Status = "failed"
		v.Validation.Candidates = []ValidationCandidate{{FindingID: "gap", Status: "blocked"}}
		v.GoalReview = &GoalReview{GoalHash: taskGoalHash(*v), Status: "continue"}
		for i := range v.Nodes {
			if nodeModule(*v, v.Nodes[i]) != validationModule && v.Nodes[i].Kind != "report" {
				v.Nodes[i].Status = "completed"
			}
		}
	})
	if err := s.transaction(func(tx *sql.Tx) error {
		if e := save(tx, moduleQueueKind, key, QueueEntry{ID: key, TaskID: task.ID, ProjectID: task.ProjectID, Module: validationModule, Status: "failed"}); e != nil {
			return e
		}
		return save(tx, "runtime_run", "failed-output", RuntimeRun{ID: "failed-output", TaskID: task.ID, ProjectID: task.ProjectID, QueueID: key, Module: validationModule, ThreadID: "existing-thread", Status: "failed", Output: `{"summary":"preserved but malformed",}`})
	}); err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	calls := 0
	rt.run = func(_ context.Context, spec agent.Spec, _ agent.Callbacks) (string, error) {
		calls++
		if spec.ThreadID != "existing-thread" || !strings.Contains(spec.Prompt, "收尾恢复") {
			t.Fatal(spec.ThreadID, spec.Prompt)
		}
		current, _ := s.Task(task.ID)
		if current.Validation.Candidates[0].Status != "blocked" {
			t.Fatal("completed work reopened", current.Validation)
		}
		return goalResult(t, task, `{"summary":"已有结果已复核","steps":[],"dynamic_validation":{"status":"performed","detail":"仅复核既有证据"},"findings":[]}`, "blocked", ""), nil
	}
	if _, err := s.Action(task.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	current, _ := s.Task(task.ID)
	if current.Status != "blocked" || calls != 1 {
		t.Fatal(current.Status, calls)
	}
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM records WHERE kind='traffic_capture' AND json_extract(body,'$.task_id')=?", task.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("finalization repeated capture", count, err)
	}
}

func TestKnownPunctuationRepairKeepsOriginalWithoutCallingModelAgain(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	original := `{"summary":"只保留既有观察","steps":[],"dynamic_validation":{"status":"blocked","detail":"缺真实影响证据。","},"findings":[]}`
	calls := 0
	rt.run = func(context.Context, agent.Spec, agent.Callbacks) (string, error) { calls++; return original, nil }
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	current, _ := s.Task(task.ID)
	if calls != 1 || current.Status != "completed" {
		t.Fatal(calls, current.Status)
	}
	var formatEvidence string
	for _, e := range current.Evidence {
		if e.Kind == "json_format_repair" {
			formatEvidence = e.ID
		}
	}
	if formatEvidence == "" {
		t.Fatal("format repair was not auditable")
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		if taskGoalEvidenceTx(tx, current, formatEvidence) {
			t.Fatal("format metadata became verification proof")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	dir, _ := s.taskDirectory(task)
	files, _ := filepath.Glob(filepath.Join(dir, "artifacts/runs/*-before-json-repair.txt"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil || string(raw) != original {
		t.Fatal("original JSON was overwritten", err)
	}
}

func TestGoalContractOnlyRepairPreservesCandidatesAndSkipsCapture(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "backend")
	mutateTask(t, s, task.ID, func(v *Task) {
		v.Status = "needs_evidence"
		v.Validation.Candidates = []ValidationCandidate{{FindingID: "gap", Status: "blocked"}}
		v.GoalReview = &GoalReview{GoalHash: taskGoalHash(*v), Status: "continue", Summary: "验收核对结构、目标指纹或证据引用不完整"}
		for i := range v.Nodes {
			if nodeModule(*v, v.Nodes[i]) != validationModule && v.Nodes[i].Kind != "report" {
				v.Nodes[i].Status = "completed"
			}
		}
	})
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	rt.run = func(_ context.Context, spec agent.Spec, _ agent.Callbacks) (string, error) {
		if !strings.Contains(spec.Prompt, "本轮只修验收结构/引用") {
			t.Fatal(spec.Prompt)
		}
		current, _ := s.Task(task.ID)
		if current.Validation.Candidates[0].Status != "blocked" {
			t.Fatal("contract repair reopened terminal work")
		}
		return goalResult(t, task, `{"summary":"引用已核对","steps":[],"dynamic_validation":{"status":"performed","detail":"仅核对历史材料"},"findings":[]}`, "blocked", ""), nil
	}
	if _, err := s.Action(task.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	current, _ := s.Task(task.ID)
	if current.Status != "blocked" {
		t.Fatal(current.Status)
	}
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM records WHERE kind='traffic_capture' AND json_extract(body,'$.task_id')=?", task.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("reference repair started capture", count, err)
	}
}
