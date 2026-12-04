package platform

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"baiz/internal/agent"
	"baiz/internal/device"
	"baiz/internal/research"
	"baiz/internal/traffic"
)

type hostFixture struct {
	rt     *RuntimeIntegration
	t      Task
	sample Sample
	run    RuntimeRun
	q      QueueEntry
	mux    *http.ServeMux
	token  string
	sess   *intelSession
	ctx    context.Context
}

func newHostFixture(t *testing.T) *hostFixture {
	t.Helper()
	rt, task, sample, _, _ := decompileFixture(t)
	h := &hostFixture{rt: rt, t: task, sample: sample, mux: http.NewServeMux()}
	h.run = RuntimeRun{ID: id("run"), TaskID: task.ID, ProjectID: task.ProjectID, QueueID: task.ID + "_validation", Module: validationModule, ThreadID: "root-thread", Status: "running", CreatedAt: now(), UpdatedAt: now()}
	h.q = QueueEntry{ID: h.run.QueueID, TaskID: task.ID, ProjectID: task.ProjectID, Module: validationModule, Status: "running", CreatedAt: now(), UpdatedAt: now()}
	h.t.Mode = "native"
	h.t.DeviceSerial = "emulator-test-execution"
	h.t.Validation = &ValidationStage{Status: "running", AgentReady: true}
	h.t.Login = &TaskLoginPreparation{Mode: "install", Status: "ready", SessionState: "user_confirmed", ConfirmedAt: now()}
	exit := 0
	h.t.Commands = []CommandObservation{{ID: "command-fixture", RunID: h.run.ID, Command: "read-only fixture", Output: "observed fixture fact", ExitCode: &exit, CreatedAt: now()}}
	h.t.CapabilityUses = []CapabilityUse{{ID: "child1", Kind: "agent", Source: "native_agent", RunID: h.run.ID, ThreadID: "child-one", Status: "running"}, {ID: "child2", Kind: "agent", Source: "native_agent", RunID: h.run.ID, ThreadID: "child-two", Status: "running"}}
	for i := range h.t.Nodes {
		h.t.Nodes[i].Status = "completed"
	}
	n := node(h.t.ID, "validation_dynamic", "validation", "dynamic")
	n.Module = validationModule
	h.t.Nodes = append(h.t.Nodes, n)
	if err := rt.store.transaction(func(tx *sql.Tx) error {
		if _, e := tx.Exec("DELETE FROM records WHERE kind=? AND json_extract(body,'$.task_id')=?", moduleQueueKind, h.t.ID); e != nil {
			return e
		}
		if e := save(tx, "task", h.t.ID, h.t); e != nil {
			return e
		}
		if e := save(tx, moduleQueueKind, h.q.ID, h.q); e != nil {
			return e
		}
		return save(tx, "runtime_run", h.run.ID, h.run)
	}); err != nil {
		t.Fatal(err)
	}
	rt.RegisterIntelRoutes(h.mux, "127.0.0.1:39190")
	ctx, cancel := context.WithCancel(context.Background())
	h.ctx = ctx
	t.Cleanup(cancel)
	h.token, h.sess = rt.issueIntelSession(task.ProjectID, task.ID, h.q.ID, h.run.ID, newSecretSet())
	h.sess.context = ctx
	t.Cleanup(func() { rt.revokeIntelSession(h.sess) })
	return h
}
func (h *hostFixture) call(t *testing.T, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return intelRequest(t, h.mux, "127.0.0.1:1234", h.token, path, body)
}
func hostInt(v int) *int { return &v }
func (h *hostFixture) lead(t *testing.T) string {
	t.Helper()
	i, e := h.rt.store.CreateIntelRecord(IntelInput{ProjectID: h.t.ProjectID, TaskID: h.t.ID, Type: "note", Name: "fixture entry chain", Value: "entry not yet tested", Source: "command-fixture", Research: &research.Record{Kind: "weak_signal", Truth: research.Unknown}})
	if e != nil {
		t.Fatal(e)
	}
	return i.ID
}

func TestBlackboardCASIdempotencyClaimsAndTaskIsolation(t *testing.T) {
	h := newHostFixture(t)
	path := "/api/internal/blackboard/put"
	responses := make([]*httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			responses[i] = h.call(t, path, map[string]any{"request_id": []string{"req-first", "req-second"}[i], "key": "route/browser", "expected_version": 0, "kind": "question", "title": "same question", "body": "specific missing gate", "status": "open"})
		}(i)
	}
	wg.Wait()
	winner := 0
	if responses[0].Code != 200 {
		winner = 1
	}
	if responses[winner].Code != 200 || responses[1-winner].Code != 409 {
		t.Fatal(responses[0].Code, responses[1].Code)
	}
	requestID := []string{"req-first", "req-second"}[winner]
	body := map[string]any{"request_id": requestID, "key": "route/browser", "expected_version": 0, "kind": "question", "title": "same question", "body": "specific missing gate", "status": "open"}
	if r := h.call(t, path, body); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	body["body"] = "changed"
	if r := h.call(t, path, body); r.Code != 409 {
		t.Fatal("request replay changed content", r.Code)
	}
	r := h.call(t, "/api/internal/blackboard/claim", map[string]any{"request_id": "claim-one", "key": "route/browser", "expected_version": 1, "thread_id": "child-one", "lease_seconds": 300})
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	r = h.call(t, "/api/internal/blackboard/claim", map[string]any{"request_id": "claim-two", "key": "route/browser", "expected_version": 2, "thread_id": "child-two"})
	if r.Code != 409 {
		t.Fatal("another worker stole lease", r.Code)
	}
	r = h.call(t, path, map[string]any{"request_id": "answer-one", "key": "route/browser", "expected_version": 2, "thread_id": "child-one", "kind": "question", "title": "same question", "body": "resolved with actual evidence", "status": "resolved", "evidence_ids": []string{"command-fixture"}})
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	r = h.call(t, path, map[string]any{"request_id": "fake-ref", "key": "other", "expected_version": 0, "kind": "observation", "title": "fake", "body": "false", "status": "open", "evidence_ids": []string{"other-task-secret"}})
	if r.Code != 400 {
		t.Fatal("fake ref accepted", r.Code)
	}
	r = h.call(t, path, map[string]any{"request_id": "spoof-thread", "key": "other", "expected_version": 0, "thread_id": "unobserved-thread", "kind": "observation", "title": "fake", "body": "false", "status": "open"})
	if r.Code != 400 {
		t.Fatal("unobserved thread accepted", r.Code)
	}
	root, _ := h.rt.store.taskDirectory(h.t)
	raw, e := os.ReadFile(filepath.Join(root, "handoff/blackboard.json"))
	if e != nil || !bytes.Contains(raw, []byte("resolved with actual evidence")) {
		t.Fatal("missing durable mirror", e)
	}
	other := testTask(t, h.rt.store, testProject(t, h.rt.store), "backend")
	var entries []BlackboardEntry
	h.rt.store.transaction(func(tx *sql.Tx) error { entries, _ = boardEntriesTx(tx, other.ID); return nil })
	if len(entries) != 0 {
		t.Fatal("cross task entries leaked")
	}
}

func TestMobileValidationRejectsMissingContractAndAcceptsStructuredHandoff(t *testing.T) {
	h := newHostFixture(t)
	source := h.lead(t)
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) {
		task.Validation.Candidates = []ValidationCandidate{{FindingID: source, SourceID: source, SourceKind: "intelligence", Title: "chain", Priority: 3, Status: "pending"}}
	})
	r := h.call(t, "/api/internal/work/validation_begin", map[string]any{"finding_id": source})
	if r.Code != 409 || !strings.Contains(r.Body.String(), "补证") {
		t.Fatal(r.Code, r.Body.String())
	}
	current, _ := h.rt.store.Task(h.t.ID)
	if current.Validation.Candidates[0].Status != "needs_evidence" || len(current.ValidationAttempts) != 0 {
		t.Fatal("schema bypass", current.Validation)
	}
	var items []BlackboardEntry
	h.rt.store.transaction(func(tx *sql.Tx) error { items, _ = boardEntriesTx(tx, h.t.ID); return nil })
	if len(items) != 1 || items[0].Kind != "question" {
		t.Fatal("no rework request", items)
	}
	step := HypothesisStep{Description: "real fixture observation", EvidenceIDs: []string{"command-fixture"}}
	login := false
	hypothesis := CombinationHypothesis{Version: 1, SourceID: source, SampleID: h.sample.ID, Entry: step, Gate: step, Bridge: step, Sink: step, RequiresLogin: &login}
	r = h.call(t, "/api/internal/hypothesis/submit", map[string]any{"request_id": "hypothesis-one", "expected_version": 0, "thread_id": "child-one", "hypothesis": hypothesis})
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	r = h.call(t, "/api/internal/work/validation_begin", map[string]any{"finding_id": source})
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	var attempt ValidationAttempt
	json.Unmarshal(r.Body.Bytes(), &attempt)
	if attempt.ID == "" {
		t.Fatal("no attempt", r.Body.String())
	}
	hypothesis.Gate.EvidenceIDs = []string{"fake-scope-id"}
	r = h.call(t, "/api/internal/hypothesis/submit", map[string]any{"request_id": "bad-hypothesis", "expected_version": 1, "hypothesis": hypothesis})
	if r.Code != 400 {
		t.Fatal("fake schema evidence accepted", r.Code)
	}
	root, _ := h.rt.store.taskDirectory(h.t)
	raw, _ := os.ReadFile(filepath.Join(root, "validation-context.json"))
	if !bytes.Contains(raw, []byte("required_hypothesis_fields")) {
		t.Fatal("missing schema version in handoff")
	}
}

func TestBlackboardAnonymousWorkersNeedTheirOwnClaimID(t *testing.T) {
	h := newHostFixture(t)
	key := "question/one"
	base := map[string]any{"request_id": "create", "key": key, "expected_version": 0, "kind": "question", "title": "one", "body": "specific gap", "status": "open"}
	if r := h.call(t, "/api/internal/blackboard/put", base); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if r := h.call(t, "/api/internal/blackboard/claim", map[string]any{"request_id": "claim-first", "key": key, "expected_version": 1}); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if r := h.call(t, "/api/internal/blackboard/claim", map[string]any{"request_id": "claim-other", "key": key, "expected_version": 2}); r.Code != 409 {
		t.Fatal("same-run worker stole claim", r.Code)
	}
	base["request_id"], base["expected_version"], base["status"] = "finish", 2, "resolved"
	if r := h.call(t, "/api/internal/blackboard/put", base); r.Code != 409 {
		t.Fatal("anonymous update bypassed lease", r.Code)
	}
	base["claim_id"] = "claim-first"
	base["request_id"] = "finish-owned"
	if r := h.call(t, "/api/internal/blackboard/put", base); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
}

func TestLoginGateWaitsBeforeModelAndUserCanContinueWithoutAccount(t *testing.T) {
	h := newHostFixture(t)
	source := h.lead(t)
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) {
		task.Login = nil
		task.Validation.Candidates = []ValidationCandidate{{FindingID: source, SourceID: source, Title: "account-required", Status: "pending"}}
	})
	h.rt.store.transaction(func(tx *sql.Tx) error {
		q := h.q
		q.Status = "queued"
		if e := save(tx, moduleQueueKind, q.ID, q); e != nil {
			return e
		}
		return h.rt.store.dispatchModuleQueue(tx)
	})
	current, _ := h.rt.store.Task(h.t.ID)
	if current.Status != "waiting_user" || current.Validation.Status != "waiting_user" {
		t.Fatal(current.Status, current.Validation)
	}
	calls := 0
	h.rt.run = func(context.Context, agent.Spec, agent.Callbacks) (string, error) { calls++; return "", nil }
	h.rt.tick(context.Background())
	if calls != 0 {
		t.Fatal("waiting user invoked model")
	}
	r := call(h.mux, "POST", "/api/tasks/"+h.t.ID+"/validation/login", `{"decision":"continue_without_login"}`)
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	current, _ = h.rt.store.Task(h.t.ID)
	if current.Validation.LoginGate.State != "waived" || current.Validation.Candidates[0].Status != "blocked" {
		t.Fatal("account requirement bypass", current.Validation)
	}
}

func TestLoginSignalsDoNotEquateCookiesOrArbitraryPageToLogin(t *testing.T) {
	x := traffic.Exchange{ID: "flow", Source: "device", State: "completed", Scheme: "https", StartedAt: now(), Request: traffic.Message{Protocol: "HTTP/1.1", Headers: http.Header{"Cookie": {"session=canary"}}}, Response: traffic.Message{Protocol: "HTTP/1.1", Body: []byte(`{"data":{"isLogin":false}}`)}}
	if signal := observeLoginState(x); signal == nil || signal.State != "logged_out" {
		t.Fatal(signal)
	}
	x.Response.Body = []byte(`{"data":{"session":"canary"}}`)
	if signal := observeLoginState(x); signal != nil {
		t.Fatal("cookie inferred login", signal)
	}
	h := newHostFixture(t)
	task := h.t
	task.Login = nil
	task.Validation.Candidates = []ValidationCandidate{{FindingID: "candidate"}}
	task.LoginObservation = &LoginObservation{State: "authenticated", RunID: "untrusted-page-response", At: now()}
	if gate := evaluateLoginGate(task); gate.State != "waiting_user" {
		t.Fatal("page signal asserted authentication", gate)
	}
}

func TestHostProbeConstructsPageValidatesBeaconAndCleansUp(t *testing.T) {
	h := newHostFixture(t)
	value, err := h.rt.startProbe(h.sess, probeStartInput{RequestID: "probe-one", Bridges: []string{"fixtureBridge"}})
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Get(value.URL)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 200 || !bytes.Contains(page, []byte(value.HarmToken)) || !bytes.Contains(page, []byte("BAIZ_BASELINE_BEACON_ACCEPTED")) {
		t.Fatal(response.StatusCode, string(page))
	}
	match := regexp.MustCompile(`nonce=("[^"]+")`).FindSubmatch(page)
	if len(match) != 2 {
		t.Fatal("page not constructed with nonce", string(page))
	}
	var nonce string
	json.Unmarshal(match[1], &nonce)
	beacon := strings.TrimSuffix(value.URL, "/page") + "/beacon"
	post := func(marker, kind, bridge, status string) int {
		raw, _ := json.Marshal(map[string]string{"nonce": nonce, "marker": marker, "kind": kind, "bridge": bridge, "status": status})
		r, e := http.Post(beacon, "application/json", bytes.NewReader(raw))
		if e != nil {
			t.Fatal(e)
		}
		defer r.Body.Close()
		return r.StatusCode
	}
	if status := post("forged", "canary_echo", "", "received"); status != 403 {
		t.Fatal("invalid token accepted", status)
	}
	if status := post(value.HarmToken, "credential_exfiltration", "", "received"); status != 400 {
		t.Fatal("unsupported proof accepted", status)
	}
	if status := post(value.HarmToken, "canary_echo", "", "received"); status != 204 {
		t.Fatal(status)
	}
	if status := post(value.HarmToken, "canary_echo", "", "received"); status != 204 {
		t.Fatal("idempotent duplicate failed", status)
	}
	r := h.call(t, "/api/internal/probe/status", map[string]string{"id": value.ID})
	if r.Code != 200 || !strings.Contains(r.Body.String(), "transport_baseline") {
		t.Fatal(r.Code, r.Body.String())
	}
	root, _ := h.rt.store.taskDirectory(h.t)
	raw, _ := os.ReadFile(filepath.Join(root, value.LogPath))
	if strings.Count(string(raw), "canary_echo") != 1 {
		t.Fatal("beacon duplicated or lost", string(raw))
	}
	h.rt.stopRunProbes(h.run.ID)
	r = h.call(t, "/api/internal/probe/status", map[string]string{"id": value.ID})
	if !strings.Contains(r.Body.String(), `"status":"stopped"`) {
		t.Fatal(r.Body.String())
	}
	client := http.Client{Timeout: time.Second}
	if resp, e := client.Get(value.URL); e == nil {
		resp.Body.Close()
		t.Fatal("probe still listening")
	}
	if retry, e := h.rt.startProbe(h.sess, probeStartInput{RequestID: "probe-one", Bridges: []string{"fixtureBridge"}}); e != nil || retry.Status != "stopped" {
		t.Fatal("replayed start restarted server", retry, e)
	}
}

func TestUnclosedLegacyAndBlackboardLeadsAreCollected(t *testing.T) {
	h := newHostFixture(t)
	_, err := h.rt.store.CreateIntelRecord(IntelInput{ProjectID: h.t.ProjectID, TaskID: h.t.ID, Type: "note", Name: "legacy lead", Value: "消费链未闭合", Source: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	r := h.call(t, "/api/internal/blackboard/put", map[string]any{"request_id": "unclosed-one", "key": "lead/independent", "expected_version": 0, "kind": "question", "title": "independent unresolved", "body": "needs exact consumer", "status": "needs_evidence"})
	if r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	err = h.rt.store.transaction(func(tx *sql.Tx) error {
		task, e := get[Task](tx, "task", h.t.ID)
		if e != nil {
			return e
		}
		for i := range task.Nodes {
			task.Nodes[i].Status = "completed"
		}
		for i := range task.Nodes {
			if nodeModule(task, task.Nodes[i]) == validationModule {
				task.Nodes[i].Status = "pending"
			}
		}
		task.Validation.Candidates = nil
		task.Validation.Status = "pending"
		_, e = tx.Exec("DELETE FROM records WHERE kind=? AND id=?", moduleQueueKind, h.q.ID)
		if e != nil {
			return e
		}
		if e = appendValidationQueueTx(tx, &task); e != nil {
			return e
		}
		if len(task.Validation.Candidates) != 2 {
			t.Fatalf("unclosed intel/blackboard leads lost: %+v", task.Validation.Candidates)
		}
		return save(tx, "task", task.ID, task)
	})
	if err != nil {
		t.Fatal(err)
	}
	// Direct research collector must include the legacy untyped signal.
	h.rt.store.transaction(func(tx *sql.Tx) error {
		plan, e := validationResearchPlan(tx, h.t)
		if e != nil {
			return e
		}
		if len(plan) != 1 {
			t.Fatal("legacy unclosed signal dropped", plan)
		}
		return nil
	})
}

func TestConversationMarkdownContainsInterleavedChildrenAndCheckpointRefs(t *testing.T) {
	root := t.TempDir()
	secrets := newSecretSet()
	secrets.add("fixture-platform-secret")
	c, err := newRuntimeConversation(root, "run", secrets)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []agent.MessageObservation{{ThreadID: "root", TurnID: "t", ItemID: "r", Text: "root analysis fixture-platform-"}, {ThreadID: "child", TurnID: "ct", ItemID: "c", Text: "child exact partial evidence"}, {ThreadID: "root", TurnID: "t", ItemID: "r", Text: "secret retained"}} {
		if err = c.record(e); err != nil {
			t.Fatal(err)
		}
	}
	streamed, e := os.ReadFile(filepath.Join(root, "artifacts/conversations/run/child/conversation.md"))
	if e != nil || !bytes.Contains(streamed, []byte("child exact partial evidence")) {
		t.Fatal("short child delta waited until root finished", e, string(streamed))
	}
	if err = c.syncCheckpoint(); err != nil {
		t.Fatal(err)
	}
	if err = c.close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"conversation.md", "root/conversation.md", "child/conversation.md"} {
		raw, e := os.ReadFile(filepath.Join(root, "artifacts/conversations/run", path))
		if e != nil || bytes.Contains(raw, []byte("[REDACTED]")) {
			t.Fatal(path, e)
		}
		if path == "root/conversation.md" && !bytes.Contains(raw, []byte("fixture-platform-secret")) {
			t.Fatal("root credential was changed", string(raw))
		}
		if path == "child/conversation.md" && !bytes.Contains(raw, []byte("child exact partial evidence")) {
			t.Fatal("lost child", string(raw))
		}
	}
}

func TestHostReportUsesRecordedFactsAndRealFiles(t *testing.T) {
	h := newHostFixture(t)
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) {
		task.Status = "completed"
		task.Findings = []Finding{{ID: "finding-fixture", Title: "fixture boundary", Module: "reverse", Verdict: "unverified", Severity: "medium", EvidenceIDs: []string{"command-fixture"}, Analysis: &FindingAnalysis{Cause: "cause with fixture evidence", Impact: "potential only", Remediation: "validate boundary"}}}
		task.SampleIdentities = []TaskSampleIdentity{{SampleID: h.sample.ID, SHA256: h.sample.SHA256, APKIdentity: device.APKIdentity{Package: "com.baiz.test", VersionName: "8.3.1", VersionCode: "8031300"}}}
	})
	root, _ := h.rt.store.taskDirectory(h.t)
	workspaceWrite(root, "artifacts/real-poc.txt", []byte("actual fixture file"))
	if err := h.rt.assembleHostReport(h.t.ID, h.run.ID, newSecretSet()); err != nil {
		t.Fatal(err)
	}
	current, _ := h.rt.store.Task(h.t.ID)
	if len(current.ReportFiles) != 2 || current.ReportFiles[0].Status != "published" || current.ReportFiles[1].Format != "docx" {
		t.Fatal(current.ReportFiles)
	}
	for _, part := range []string{"## 第一章 App 信息", "## 第二章 已打通漏洞", "## 第三章 漏洞详情", "## 第四章 候补漏洞", "## 第五章 免责声明", "本次测试没有已打通的高危或严重漏洞", "8.3.1"} {
		if !strings.Contains(current.Report, part) {
			t.Fatal("missing canonical section", part)
		}
	}
	confirmed, candidates, present := strings.Cut(current.Report, "## 第四章 候补漏洞")
	if !present || !strings.Contains(candidates, "fixture boundary") || !strings.Contains(candidates, "command-fixture") ||
		strings.Contains(confirmed, "fixture boundary") || current.Findings[0].Verdict != "unverified" {
		t.Fatal("evidenced observation was lost or misclassified", current.Report)
	}
	for _, f := range current.ReportFiles {
		raw, e := os.ReadFile(filepath.Join(root, f.Path))
		if e != nil || len(raw) != f.Bytes || !strings.HasPrefix(f.Path, "result/") {
			t.Fatal("missing final export", f.Path, e)
		}
	}
}

// Optional real-browser loopback verification, without any app/device/model.
func TestControlledProbeBrowserSmoke(t *testing.T) {
	path := os.Getenv("BAIZ2_TEST_PROBE_BROWSER_FILE")
	if path == "" {
		t.Skip("browser smoke opt-in")
	}
	h := newHostFixture(t)
	probe, e := h.rt.startProbe(h.sess, probeStartInput{RequestID: "browser-fixture", Bridges: []string{"fixtureBridge"}})
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(probe)
	if e = os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if _, e = os.Stat(path + ".done"); e == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	var events []ProbeEvent
	e = h.rt.store.transaction(func(tx *sql.Tx) error {
		rows, err := tx.Query("SELECT body FROM records WHERE kind='probe_event' AND json_extract(body,'$.probe_id')=?", probe.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			var event ProbeEvent
			rows.Scan(&raw)
			json.Unmarshal(raw, &event)
			events = append(events, event)
		}
		return rows.Err()
	})
	if e != nil {
		t.Fatal(e)
	}
	kinds := map[string]bool{}
	for _, event := range events {
		kinds[event.Kind] = true
	}
	for _, kind := range []string{"page_loaded", "canary_echo", "bridge_inventory"} {
		if !kinds[kind] {
			t.Fatal("browser did not complete fixed probe", kind, events)
		}
	}
	t.Log("Browser executed fixed page, accepted canary and bridge inventory; events are baseline/client claims, not an exploit verdict")
}
