package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baiz/internal/agent"
	"baiz/internal/modelapi"
)

func TestRuntimeCorrectionRepairsModelOwnedResultOnSameThread(t *testing.T) {
	for _, stage := range []string{"classification", "references", "intel"} {
		t.Run(stage, func(t *testing.T) {
			s := testStore(t)
			task := runtimeTask(t, s, testProject(t, s))
			rt := NewRuntimeIntegration(s, "fake")
			defer rt.Close()
			nativeTestRecorder(t, rt)
			calls := 0
			rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
				calls++
				if calls == 1 {
					if err := cb.Thread("correction-fixture"); err != nil {
						return "", err
					}
					base := map[string]any{"summary": "原始合成结果", "steps": []string{}, "dynamic_validation": map[string]string{"status": "blocked", "detail": "未访问真实目标"}, "findings": []any{}}
					switch stage {
					case "classification":
						base["findings"] = []any{map[string]string{"title": "synthetic", "kind": "invalid-kind"}}
					case "references":
						base["traffic_ids"] = []string{"missing-flow"}
					case "intel":
						base["intel_updates"] = []any{map[string]string{"type": "note", "method": "INVALID", "value": "original fixture fact", "source": "fixture"}}
					}
					raw, _ := json.Marshal(base)
					return string(raw), nil
				}
				if calls != 2 || spec.ThreadID != "correction-fixture" || !strings.Contains(spec.Prompt, "宿主环节纠错") || !strings.Contains(spec.Prompt, "原始结果") {
					t.Fatal("lost same-thread feedback", calls, spec.ThreadID, spec.Prompt)
				}
				if stage == "references" && !strings.Contains(spec.Prompt, "missing-flow") {
					t.Fatal("specific invalid reference missing")
				}
				if stage == "intel" {
					return `{"summary":"已修正请求方法，保留原始观察","steps":[],"dynamic_validation":{"status":"blocked","detail":"仅核对已有材料"},"findings":[],"intel_updates":[{"type":"note","method":"GET","value":"original fixture fact","source":"fixture"}]}`, nil
				}
				return `{"summary":"已按错误修正原始合成结果","steps":[],"dynamic_validation":{"status":"blocked","detail":"仅核对已有材料"},"findings":[]}`, nil
			}
			startCorrectionFixture(t, s, task.ID)
			rt.tick(context.Background())
			waitRuntime(t, rt)
			current, _ := s.Task(task.ID)
			if current.Status != "completed" || calls != 2 {
				t.Fatal("correction failed", current.Status, calls, current.Events)
			}
			var runs []RuntimeRun
			if err := s.transaction(func(tx *sql.Tx) error { var err error; runs, err = list[RuntimeRun](tx, "runtime_run"); return err }); err != nil {
				t.Fatal(err)
			}
			if len(runs) != 1 || len(runs[0].Corrections) != 1 {
				t.Fatal("correction audit missing", runs)
			}
			root, _ := s.taskDirectory(current)
			for _, path := range []string{runs[0].Corrections[0].SourcePath, runs[0].Corrections[0].FeedbackPath} {
				if raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path))); err != nil || len(raw) == 0 {
					t.Fatal("original correction artifact missing", path, err)
				}
			}
			for _, e := range current.Evidence {
				if e.Kind == "runtime_correction" {
					if err := s.transaction(func(tx *sql.Tx) error {
						if taskGoalEvidenceTx(tx, current, e.ID) {
							t.Fatal("feedback counted as verification evidence")
						}
						return nil
					}); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

func TestRuntimeCorrectionNoProgressAndBudgetParkWithoutFailingTask(t *testing.T) {
	for _, changes := range []bool{false, true} {
		t.Run(fmt.Sprint(changes), func(t *testing.T) {
			s := testStore(t)
			task := runtimeTask(t, s, testProject(t, s))
			rt := NewRuntimeIntegration(s, "fake")
			defer rt.Close()
			calls := 0
			rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
				calls++
				if calls == 1 {
					if err := cb.Thread("stalled-correction"); err != nil {
						return "", err
					}
				}
				ref := "missing"
				if changes {
					ref = fmt.Sprintf("missing-%d", calls)
				}
				return fmt.Sprintf(`{"summary":"fixture","steps":[],"dynamic_validation":{"status":"blocked","detail":"fixture"},"findings":[],"traffic_ids":[%q]}`, ref), nil
			}
			startCorrectionFixture(t, s, task.ID)
			rt.tick(context.Background())
			waitRuntime(t, rt)
			current, _ := s.Task(task.ID)
			want := 2
			if changes {
				want = maxRuntimeCorrections + 1
			}
			if current.Status != "needs_evidence" || calls != want {
				t.Fatal("missing bounded wait", calls, current.Status, current.Events)
			}
			if _, err := s.Action(task.ID, "resume"); err != nil {
				t.Fatal("not recoverable", err)
			}
		})
	}
}

func TestModelResponseExhaustionAndAuthenticationAreVisibleWaits(t *testing.T) {
	for _, auth := range []bool{false, true} {
		t.Run(fmt.Sprint(auth), func(t *testing.T) {
			s := testStore(t)
			task := runtimeTask(t, s, testProject(t, s))
			rt := NewRuntimeIntegration(s, "fake")
			defer rt.Close()
			calls := 0
			rt.run = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
				calls++
				if auth {
					return "", &modelapi.APIError{Code: "authentication_error", HTTPStatus: 401, Message: "synthetic bad credential"}
				}
				return "", &agent.CorrectionExhaustedError{Detail: "synthetic empty responses"}
			}
			startCorrectionFixture(t, s, task.ID)
			rt.tick(context.Background())
			waitRuntime(t, rt)
			current, _ := s.Task(task.ID)
			want := "needs_evidence"
			if auth {
				want = "blocked"
			}
			if current.Status != want || calls != 1 {
				t.Fatal("unexpected replay or failure", current.Status, calls)
			}
		})
	}
}

func startCorrectionFixture(t *testing.T, s *Store, taskID string) {
	t.Helper()
	if _, err := s.Action(taskID, "start"); err != nil {
		t.Fatal(err)
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		q, err := get[QueueEntry](tx, moduleQueueKind, taskID+"_backend")
		if err != nil {
			return err
		}
		q.ResearchFollowups = 1
		return save(tx, moduleQueueKind, q.ID, q)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCandidateErrorIsCorrectedWithLiveToolsInSameRun(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "backend")
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	nativeTestRecorder(t, rt)
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	calls := 0
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		calls++
		if calls == 1 {
			return `{"summary":"fixture candidate","steps":[],"dynamic_validation":{"status":"blocked","detail":"fixture"},"findings":[{"title":"fixture","severity":"high","description":"pending validation"}]}`, nil
		}
		if calls == 2 {
			if err := cb.Thread("live-correction-thread"); err != nil {
				return "", err
			}
		}
		if calls == 3 {
			if spec.ThreadID != "live-correction-thread" || !strings.Contains(spec.Prompt, "validation_candidates") {
				t.Fatal("candidate error not fed back", spec.ThreadID, spec.Prompt)
			}
			current, err := s.Task(task.ID)
			if err != nil {
				return "", err
			}
			finding := current.Validation.Candidates[0].FindingID
			token := nativeIntelToken(spec)
			response := intelRequest(t, mux, "127.0.0.1:1234", token, "/api/internal/work/validation_begin", map[string]any{"finding_id": finding})
			if response.Code != 200 {
				t.Fatal("tools closed before correction", response.Body.String())
			}
			var attempt ValidationAttempt
			if err = json.Unmarshal(response.Body.Bytes(), &attempt); err != nil {
				return "", err
			}
			response = intelRequest(t, mux, "127.0.0.1:1234", token, "/api/internal/work/validation_record", map[string]any{"finding_id": finding, "attempt_id": attempt.ID, "status": "blocked", "detail": "synthetic unavailable prerequisite, no target requests"})
			if response.Code != 200 {
				t.Fatal(response.Body.String())
			}
		}
		if calls > 3 {
			t.Fatal("unbounded candidate repair", calls)
		}
		review := GoalReview{GoalHash: taskGoalHash(task), Status: "blocked", Summary: "候选等待明确的环境条件", Criteria: []GoalCriterion{{Requirement: "验证候选", Status: "blocked", Detail: "synthetic prerequisite unavailable", Kind: "coverage", Outcome: "unknown", ImpactCategory: "none"}}, NextActions: []string{"仅补环境条件后继续"}}
		raw, err := json.Marshal(map[string]any{"summary": "保留候选断点", "steps": []string{}, "dynamic_validation": map[string]string{"status": "blocked", "detail": "fixture only"}, "findings": []any{}, "goal_review": review})
		return string(raw), err
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rt.tick(context.Background())
		waitRuntime(t, rt)
		if err := s.Advance(); err != nil {
			t.Fatal(err)
		}
	}
	current, _ := s.Task(task.ID)
	if calls != 3 || current.Status != "blocked" || current.Validation.Candidates[0].Status != "blocked" || len(current.ValidationAttempts) != 1 {
		t.Fatal("candidate correction did not retain same attempt", calls, current.Status, current.Validation)
	}
}

func TestFormatBudgetIsSharedAcrossBusinessCorrectionTurns(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	calls := 0
	rt.run = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		calls++
		return "still invalid", nil
	}
	run := RuntimeRun{ID: "format-shared-budget", ThreadID: "thread", Output: "invalid", JSONRepairTurns: 2}
	spec := agent.Spec{Workspace: t.TempDir(), ThreadID: run.ThreadID}
	_, err := rt.repairRuntimeResult(context.Background(), task, QueueEntry{Module: "backend"}, &run, spec, agent.Callbacks{}, newSecretSet(), nil)
	if err == nil || calls != 1 || run.JSONRepairTurns != 3 {
		t.Fatal("format budget reset", calls, run.JSONRepairTurns, err)
	}
	_, err = rt.repairRuntimeResult(context.Background(), task, QueueEntry{Module: "backend"}, &run, spec, agent.Callbacks{}, newSecretSet(), nil)
	if err == nil || calls != 1 {
		t.Fatal("exhausted budget called model again", calls, err)
	}
}

func TestPreparationFailureIsHandedToAgentBeforeTaskStops(t *testing.T) {
	rt, _, serial := baselineFixture(t)
	task := runtimeTask(t, rt.store, testProject(t, rt.store))
	mutateTask(t, rt.store, task.ID, func(tk *Task) { tk.DeviceSerial = serial; tk.DeviceTraffic = true })
	called := false
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		called = true
		if !strings.Contains(spec.Prompt, "宿主设备准备反馈") || !strings.Contains(spec.Prompt, "device_status") {
			t.Fatal("preparation problem not given to agent", spec.Prompt)
		}
		return `{"summary":"环境缺口已记录，未请求目标","steps":[],"dynamic_validation":{"status":"blocked","detail":"缺少任务目标包，仅分析已有材料"},"findings":[]}`, nil
	}
	startCorrectionFixture(t, rt.store, task.ID)
	rt.tick(context.Background())
	waitRuntime(t, rt)
	if !called {
		t.Fatal("preparation stopped before agent received the failure")
	}
}
