package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"

	"baiz/internal/agent"
	"baiz/internal/traffic"
)

func validationTask(t *testing.T, s *Store, module string) Task {
	p := executionProject(t, s, testProject(t, s))
	runtimeTask(t, s, p)
	if _, e := EnsureRuntimeDefaults(s, Toolchain{}, false); e != nil {
		t.Fatal(e)
	}
	v, e := s.CreateTaskWithOptions(p.ID, "自动复现", module, "https://api.baiz.test/orders", "上线前审查", TaskOptions{Mode: "native", AutoValidation: true, Runtime: ExecutionSelection{ProviderID: "test"}})
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestValidationAutomaticallyAppendedAndEvidenceGated(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "backend")
	rt := NewRuntimeIntegration(s, "fake")
	nativeTestRecorder(t, rt)
	defer rt.Close()
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	runs := 0
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		runs++
		if runs == 1 {
			return `{"summary":"发现候选","steps":[],"dynamic_validation":{"status":"blocked","detail":"待逐项复现"},"findings":[{"title":"候选授权差异","severity":"high","description":"自有测试对象待复核"}]}`, nil
		}
		token := nativeIntelToken(spec)
		call := func(name string, body any) string {
			w := intelRequest(t, mux, "127.0.0.1:1234", token, "/api/internal/work/"+name, body)
			if w.Code != 200 {
				t.Fatalf("%s: %d %s", name, w.Code, w.Body)
			}
			return w.Body.String()
		}
		current, _ := s.Task(task.ID)
		if current.Report != "" || current.Validation.Status != "running" {
			t.Fatal("report generated before validation")
		}
		candidate := current.Validation.Candidates[0]
		var attempt ValidationAttempt
		if e := json.Unmarshal([]byte(call("validation_begin", map[string]any{"finding_id": candidate.FindingID})), &attempt); e != nil {
			t.Fatal(e)
		}
		bad := intelRequest(t, mux, "127.0.0.1:1234", token, "/api/internal/work/validation_record", map[string]any{"finding_id": candidate.FindingID, "attempt_id": attempt.ID, "status": "reproduced", "detail": "fake ref", "evidence_ids": []string{"not-real"}})
		if bad.Code != 400 {
			t.Fatal("fabricated evidence accepted", bad.Code)
		}
		exit := 0
		if e := cb.Command(agent.CommandObservation{ID: "observed", Command: "read-only local observation", Output: "expected difference", ExitCode: &exit}); e != nil {
			t.Fatal(e)
		}
		current, _ = s.Task(task.ID)
		ref := current.Commands[len(current.Commands)-1].ID
		call("validation_record", map[string]any{"finding_id": candidate.FindingID, "attempt_id": attempt.ID, "status": "reproduced", "detail": "actual command reference; human review required", "evidence_ids": []string{ref}})
		return goalResult(t, task, `{"summary":"逐项记录完成","steps":[],"dynamic_validation":{"status":"performed","detail":"见宿主逐项证据"},"findings":[]}`, "achieved", ref), nil
	}
	if _, e := s.Action(task.ID, "start"); e != nil {
		t.Fatal(e)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	mid, _ := s.Task(task.ID)
	if mid.Status == "completed" || mid.Validation.Status != "queued" || len(mid.Validation.Candidates) != 1 {
		t.Fatal("validation not appended", mid.Status, mid.Validation)
	}
	if e := s.Advance(); e != nil {
		t.Fatal(e)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	final, _ := s.Task(task.ID)
	if runs != 2 || final.Status != "completed" || final.Validation.Status != "completed" || final.Findings[0].Verdict != "unverified" || final.Findings[0].DynamicValidation.Status != "performed" || len(final.ValidationAttempts) != 1 {
		t.Fatal("bad final state", runs, final.Status, final.Validation)
	}
}

func TestResearchLeadReachesValidationWithNoBusinessFindings(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "backend")
	rt := NewRuntimeIntegration(s, "fake")
	nativeTestRecorder(t, rt)
	defer rt.Close()
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	runs := 0
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		runs++
		if runs == 1 {
			return `{"summary":"保留待核实边界","steps":[],"dynamic_validation":{"status":"blocked","detail":"上游未验证"},"findings":[],"weak_signals":[{"type":"note","name":"synthetic-route-lead","value":"Source to sink, missing delivery proof","source":"synthetic file:10","research":{"kind":"weak_signal","truth":"unknown"}}]}`, nil
		}
		current, err := s.Task(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(current.Findings) != 0 || len(current.Validation.Candidates) != 1 || current.Validation.Candidates[0].SourceKind != "intelligence" {
			t.Fatal("research silently skipped or promoted", current.Validation)
		}
		c := current.Validation.Candidates[0]
		token := nativeIntelToken(spec)
		w := intelRequest(t, mux, "127.0.0.1:42", token, "/api/internal/work/validation_begin", map[string]any{"finding_id": c.FindingID})
		var a ValidationAttempt
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		w = intelRequest(t, mux, "127.0.0.1:42", token, "/api/internal/work/validation_record", map[string]any{"finding_id": c.FindingID, "attempt_id": a.ID, "status": "blocked", "detail": "synthetic device absent; no target requests"})
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		return goalResult(t, task, `{"summary":"线索条件阻塞，未作漏洞结论","steps":[],"dynamic_validation":{"status":"blocked","detail":"见逐项结果"},"findings":[]}`, "blocked", ""), nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		rt.tick(context.Background())
		waitRuntime(t, rt)
		if err := s.Advance(); err != nil {
			t.Fatal(err)
		}
	}
	final, _ := s.Task(task.ID)
	items, err := s.TaskIntelligence(task.ProjectID, task.ID)
	if err != nil || runs != 2 || final.Validation.Status != "blocked" || len(final.Findings) != 0 || len(items) != 1 || items[0].Research.Truth != "unknown" {
		t.Fatal("lost truth boundary or skipped verification", runs, final.Validation, items, err)
	}
}
func TestValidationWaitsForBothDirectionsAndAppendsOnce(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "both")
	if task.ValidationRuntime.Agent.ID != validationAgentID {
		t.Fatal("dedicated agent not frozen")
	}
	if e := s.transaction(func(tx *sql.Tx) error {
		for i := range task.Nodes {
			if nodeModule(task, task.Nodes[i]) == "backend" {
				task.Nodes[i].Status = "completed"
			}
		}
		if e := appendValidationQueueTx(tx, &task); e != nil {
			return e
		}
		if _, e := get[QueueEntry](tx, moduleQueueKind, task.ID+"_validation"); e != errNotFound {
			t.Fatal("validation queued before client")
		}
		for i := range task.Nodes {
			if nodeModule(task, task.Nodes[i]) == "reverse" {
				task.Nodes[i].Status = "completed"
			}
		}
		if e := appendValidationQueueTx(tx, &task); e != nil {
			return e
		}
		before := task.Validation.QueuedAt
		if e := appendValidationQueueTx(tx, &task); e != nil {
			return e
		}
		if before != task.Validation.QueuedAt {
			t.Fatal("duplicate enqueue")
		}
		return save(tx, "task", task.ID, task)
	}); e != nil {
		t.Fatal(e)
	}
}
func TestWorkCoverageRejectsCrossRunAndUnobservedEvidence(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "backend")
	s.Action(task.ID, "start")
	rt := NewRuntimeIntegration(s, "fake")
	nativeTestRecorder(t, rt)
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	token, _ := rt.issueIntelSession(task.ProjectID, task.ID, task.ID+"_backend", "run", newSecretSet())
	f := FeatureCoverage{Name: "订单详情", Identity: "test-A", Endpoint: task.Entry, Object: "own-order", Checks: []FeatureCheck{{Category: "authorization", Status: "tested", Detail: "own A/B diff", EvidenceIDs: []string{"flow-local"}}}}
	call := func() int {
		return intelRequest(t, mux, "127.0.0.1:42", token, "/api/internal/work/feature_record", map[string]any{"feature": f}).Code
	}
	if call() != 400 {
		t.Fatal("missing observation accepted")
	}
	c := TrafficCapture{ProjectID: task.ProjectID, TaskID: task.ID, RunID: "other"}
	x := traffic.Exchange{ID: "flow-local", State: "completed", Method: "GET", Scheme: "https", Request: traffic.Message{Protocol: "HTTP/1.1"}, URL: task.Entry, StartedAt: now()}
	if e := s.saveTraffic(c, x); e != nil {
		t.Fatal(e)
	}
	if call() != 400 {
		t.Fatal("cross-run observation accepted")
	}
	c.RunID = "run"
	x.ID = "flow-current"
	x.State = "opaque"
	s.saveTraffic(c, x)
	f.Checks[0].EvidenceIDs = []string{x.ID}
	if call() != 400 {
		t.Fatal("opaque TLS mistaken for tested authorization")
	}
	x.State = "completed"
	s.saveTraffic(c, x)
	if code := call(); code != 200 {
		t.Fatal("real observation rejected", code)
	}
	current, _ := s.Task(task.ID)
	if len(current.Features) != 1 || len(current.Findings) != 0 {
		t.Fatal("coverage promoted to finding")
	}
	rt.revokeIntelSession(nil)
}
func TestTaskGuardToggleIncludesValidationSnapshot(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "both")
	v, e := s.SetTaskGuard(task.ID, false)
	if e != nil {
		t.Fatal(e)
	}
	if v.ValidationRuntime.Selection.guardEnabled() {
		t.Fatal("validation guard not synchronized")
	}
}

func TestValidationCannotFinishWithMissingPerCandidateResult(t *testing.T) {
	s := testStore(t)
	task := validationTask(t, s, "backend")
	rt := NewRuntimeIntegration(s, "fake")
	nativeTestRecorder(t, rt)
	defer rt.Close()
	rt.RegisterIntelRoutes(http.NewServeMux(), "127.0.0.1:39190")
	calls := 0
	rt.run = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		calls++
		if calls == 1 {
			return `{"summary":"候选","steps":[],"dynamic_validation":{"status":"blocked","detail":"pending"},"findings":[{"title":"candidate","severity":"high","description":"pending"}]}`, nil
		}
		return `{"summary":"声称完成但没逐项提交","steps":[],"dynamic_validation":{"status":"performed","detail":"no references"},"findings":[]}`, nil
	}
	s.Action(task.ID, "start")
	rt.tick(context.Background())
	waitRuntime(t, rt)
	s.Advance()
	rt.tick(context.Background())
	waitRuntime(t, rt)
	final, _ := s.Task(task.ID)
	if final.Status != "needs_evidence" || moduleDone(final, validationModule) || final.Validation.CompletedAt != "" || final.Validation.Status != "needs_evidence" || final.Validation.Candidates[0].Status != "pending" {
		t.Fatal("missing per-candidate results were accepted", final.Status, final.Validation)
	}
}
