package platform

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"baiz/internal/agent"
)

func auditQuery(t *testing.T, s *Store, q operationAuditQuery) OperationAuditState {
	t.Helper()
	if q.Limit == 0 {
		q.Limit = 200
	}
	out, err := s.operationAudits(q)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestOperationAuditRecordsFailuresAndSnapshotsDeletedProject(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	h := testHandler(t, s)
	if response := call(h, "POST", "/api/tasks", `{"project_id":"`+p.ID+`","name":"bad","module":"invalid"}`); response.Code != 400 {
		t.Fatal(response.Code)
	}
	if response := call(h, "DELETE", "/api/projects/"+p.ID, `{}`); response.Code != 200 {
		t.Fatal(response.Code, response.Body)
	}
	out := auditQuery(t, s, operationAuditQuery{Actor: "user", ProjectID: p.ID})
	if out.Total != 2 || out.Failures != 1 {
		t.Fatalf("unexpected counts: %+v", out)
	}
	deleted := out.Entries[0]
	if deleted.Method != "DELETE" || deleted.Status != "success" || deleted.ProjectName != p.Name || deleted.FinishedAt == "" {
		t.Fatal("deletion lost its context", deleted)
	}
	if out.Entries[1].StatusCode != 400 {
		t.Fatal("failed operation missing")
	}
	if response := call(h, "GET", "/api/audit/logs?project_id="+p.ID, ""); response.Code != 200 {
		t.Fatal(response.Code)
	}
	for _, method := range []string{"DELETE", "PUT", "POST"} {
		if response := call(h, method, "/api/audit/logs", `{}`); response.Code < 400 {
			t.Fatal("audit log accepted mutation", method)
		}
	}
}

func TestOperationAuditPreservesNestedOriginalValuesAndDoesNotLogPolls(t *testing.T) {
	s := testStore(t)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body any
		_ = json.NewDecoder(r.Body).Decode(&body)
		respond(w, 200, map[string]any{"id": "safe", "status": "queued"}, nil)
	})
	h := s.auditHTTP(next)
	response := call(h, "POST", "/api/runtime/config/providers/example?api_key=synthetic-query-secret", `{"name":"safe","token":"synthetic-top-secret","env":{"KEY":"synthetic-env-secret"},"nested":{"password":"synthetic-password"},"items":[{"value":"synthetic-intel-secret"}]}`)
	if response.Code != 200 || response.Header().Get("X-Baiz-Audit-ID") == "" {
		t.Fatal(response.Code)
	}
	out := auditQuery(t, s, operationAuditQuery{})
	raw, _ := json.Marshal(out)
	for _, secret := range []string{"synthetic-query-secret", "synthetic-top-secret", "synthetic-env-secret", "synthetic-password", "synthetic-intel-secret"} {
		if !strings.Contains(string(raw), secret) {
			t.Fatal("original value missing from audit", secret)
		}
	}
	before := out.Total
	platform := testHandler(t, s)
	for _, path := range []string{"/api/state", "/api/overview", "/api/projects", "/api/audit/logs"} {
		call(platform, "GET", path, "")
	}
	if auditQuery(t, s, operationAuditQuery{}).Total != before {
		t.Fatal("polling polluted audit")
	}
}

func TestOperationAuditAuthenticatesAIToolIdentity(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	rt := NewRuntimeIntegration(s, "unused")
	rt.intelURL = "http://127.0.0.1:39190"
	token, _ := rt.issueIntelSession(p.ID, task.ID, "queue", "run", newSecretSet())
	h, err := NewHandlerWithIntegrations(s, t.TempDir(), "127.0.0.1:39190", Integrations{Runtime: rt})
	if err != nil {
		t.Fatal(err)
	}
	request := func(credential string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://127.0.0.1:39190/api/internal/intel/list", strings.NewReader(`{}`))
		r.RemoteAddr = "127.0.0.1:4567"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+credential)
		r.Header.Set("X-Baiz-Actor", "ai")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if request(token).Code != 200 {
		t.Fatal("valid tool failed")
	}
	if request("invalid").Code != 401 {
		t.Fatal("invalid token accepted")
	}
	ai := auditQuery(t, s, operationAuditQuery{Actor: "ai", TaskID: task.ID})
	if ai.Total != 1 || ai.Entries[0].RunID != "run" || ai.Entries[0].ProjectID != p.ID {
		t.Fatal(ai)
	}
	unauthorized := auditQuery(t, s, operationAuditQuery{Actor: "system", Status: "failure"})
	if unauthorized.Total != 1 {
		t.Fatal("unverified caller claimed AI identity", unauthorized)
	}
}

func TestOperationAuditPairsNativeCommandAndDoesNotDuplicateTaskSaves(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	rt := NewRuntimeIntegration(s, "unused")
	run := RuntimeRun{ID: "run-1", TaskID: task.ID, ProjectID: p.ID, QueueID: "queue-1", Module: "backend"}
	secrets := newSecretSet()
	secrets.add("synthetic-provider-secret")
	if err := rt.recordNativeOperation(task, run, agent.OperationObservation{ID: "item-1", ThreadID: "root", Type: "commandExecution", Phase: "started", Command: "echo synthetic-provider-secret"}, secrets); err != nil {
		t.Fatal(err)
	}
	exit := 2
	task.Commands = append(task.Commands, CommandObservation{ID: "observed-1", ItemID: "item-1", ThreadID: "root", RunID: run.ID, Command: "echo [REDACTED]", Output: "failed", ExitCode: &exit, CreatedAt: now()})
	for range 3 {
		if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "task", task.ID, task) }); err != nil {
			t.Fatal(err)
		}
	}
	out := auditQuery(t, s, operationAuditQuery{Actor: "ai", Query: "echo"})
	if out.Total != 1 || out.Entries[0].Status != "failure" || out.Entries[0].FinishedAt == "" {
		t.Fatal(out)
	}
	if strings.Contains(out.Entries[0].Details["command"].(string), "synthetic-provider-secret") {
		t.Fatal("command leaked secret")
	}
}

func TestOperationAuditRecoveryAndHistoryBackfillAreIdempotent(t *testing.T) {
	root := t.TempDir()
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	// Simulate a pre-audit database, retaining its actual event timestamps.
	if err := s.transaction(func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM operation_audit; DELETE FROM audit_migrations")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.recordOperation(OperationAudit{ID: "unfinished", Actor: "user", Source: "http", Action: "POST /api/tasks", Summary: "in flight", Status: "running"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	for range 2 {
		s, err = Open(root)
		if err != nil {
			t.Fatal(err)
		}
		out := auditQuery(t, s, operationAuditQuery{TaskID: task.ID})
		if out.Total != len(task.Events) {
			t.Fatal("history duplicated or omitted", out.Total, len(task.Events))
		}
		if out.Total > 0 && out.Entries[0].Details["historical"] != true {
			t.Fatal("history mislabelled")
		}
		interrupted := auditQuery(t, s, operationAuditQuery{Status: "interrupted"})
		if interrupted.Total != 1 || interrupted.Entries[0].ID != "unfinished" {
			t.Fatal(interrupted)
		}
		s.Close()
	}
}

func TestOperationAuditFilteringValidationAndSubsecondOrdering(t *testing.T) {
	s := testStore(t)
	for i, stamp := range []string{"2026-10-22T00:00:00Z", "2026-10-22T00:00:00.001Z", "2026-10-22T00:00:00.0005Z"} {
		if err := s.recordOperation(OperationAudit{ID: []string{"older", "newest", "middle"}[i], Time: stamp, Actor: "user", Source: "web", Action: "navigate", Summary: "page 100%", Status: "success"}); err != nil {
			t.Fatal(err)
		}
	}
	from, _ := time.Parse(time.RFC3339Nano, "2026-10-22T00:00:00Z")
	out := auditQuery(t, s, operationAuditQuery{Actor: "user", Query: "100%", From: from, Limit: 1, Offset: 1})
	if out.Total != 3 || len(out.Entries) != 1 || out.Entries[0].ID != "middle" {
		t.Fatal(out)
	}
	h := testHandler(t, s)
	for _, q := range []string{"actor=forged", "status=bad", "limit=0", "limit=201", "offset=-1", "from=bad", "from=2026-10-23T00:00:00Z&until=2026-10-22T00:00:00Z"} {
		if response := call(h, "GET", "/api/audit/logs?"+q, ""); response.Code != 400 {
			t.Fatal(q, response.Code)
		}
	}
	if response := call(h, "POST", "/api/audit/client", `{"action":"navigate","page":"audit","actor":"ai"}`); response.Code != 400 {
		t.Fatal("client forged actor")
	}
}

func TestOperationAuditPanicAndRunTerminationNeverClaimSuccess(t *testing.T) {
	s := testStore(t)
	h := s.auditHTTP(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("synthetic private diagnostic") }))
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("panic swallowed")
			}
		}()
		call(h, "POST", "/api/tasks", `{}`)
	}()
	failures := auditQuery(t, s, operationAuditQuery{Status: "failure"})
	if failures.Total != 1 || failures.Entries[0].StatusCode != 500 {
		t.Fatal(failures)
	}
	raw, _ := json.Marshal(failures)
	if strings.Contains(string(raw), "synthetic private diagnostic") {
		t.Fatal("private panic copied")
	}
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	rt := NewRuntimeIntegration(s, "unused")
	run := RuntimeRun{ID: "incomplete-run", ProjectID: p.ID, TaskID: task.ID, Status: "running", CreatedAt: now(), UpdatedAt: now()}
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "runtime_run", run.ID, run) }); err != nil {
		t.Fatal(err)
	}
	if err := rt.recordNativeOperation(task, run, agent.OperationObservation{ID: "unfinished-item", ThreadID: "root", Type: "mcpToolCall", Phase: "started", Server: "local", Tool: "test", Arguments: json.RawMessage(`{"query":"original query"}`)}, newSecretSet()); err != nil {
		t.Fatal(err)
	}
	run.Status = "failed"
	run.UpdatedAt = now()
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "runtime_run", run.ID, run) }); err != nil {
		t.Fatal(err)
	}
	interrupted := auditQuery(t, s, operationAuditQuery{Actor: "ai", Status: "interrupted"})
	if interrupted.Total != 1 || interrupted.Entries[0].RunID != run.ID {
		t.Fatal(interrupted)
	}
}

func TestOperationAuditNativeCompletionPreservesOriginalParameters(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	rt := NewRuntimeIntegration(s, "unused")
	run := RuntimeRun{ID: "run", ProjectID: p.ID, TaskID: task.ID}
	for _, op := range []agent.OperationObservation{
		{ID: "tool", ThreadID: "root", Type: "mcpToolCall", Phase: "started", Server: "search", Tool: "lookup", Arguments: json.RawMessage(`{"query":"persistent parameters","token":"synthetic-private-key"}`)},
		{ID: "tool", ThreadID: "root", Type: "mcpToolCall", Phase: "completed", Status: "failed"},
	} {
		if err := rt.recordNativeOperation(task, run, op, newSecretSet()); err != nil {
			t.Fatal(err)
		}
	}
	out := auditQuery(t, s, operationAuditQuery{Actor: "ai", Query: "persistent parameters"})
	if out.Total != 1 || out.Entries[0].Status != "failure" || out.Entries[0].Details["tool"] != "lookup" {
		t.Fatal(out)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), "synthetic-private-key") {
		t.Fatal("tool credential value missing")
	}
}
