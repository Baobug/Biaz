package platform

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baiz/internal/agent"
	"baiz/internal/guard"
	"baiz/internal/research"
)

func TestCommandSecurityFieldsAreDeniedAndAudited(t *testing.T) {
	g, s, task, workspace := guardFixture(t, nil)
	for _, req := range []agent.ApprovalRequest{{Kind: "command", Command: "echo safe", AdditionalPermissions: json.RawMessage(`{"network":{"enabled":true}}`)}, {Kind: "command", CommandKind: "stdin"}, {Kind: "command", Command: "echo safe", CommandKind: "future"}} {
		req.CWD = workspace
		if decision, err := g.approve(req); err != nil || decision.Allow {
			t.Fatal(decision, err)
		}
	}
	entries := readGuardLog(t, filepath.Join(s.Root, "guard", task.ProjectID, task.ID, "queue-guard.jsonl"))
	if len(entries) != 3 {
		t.Fatal(entries)
	}
	for _, entry := range entries {
		if entry.Allowed || len(entry.CommandSHA256) != 64 || entry.Rule != "deny_incomplete_or_escalated_command" {
			t.Fatal(entry)
		}
	}
}

func TestScriptReviewPreservesAllowedMetadataAndDepthLimits(t *testing.T) {
	t.Run("literal source search", func(t *testing.T) {
		g, _, _, workspace := guardFixture(t, nil)
		decision, err := g.approve(agent.ApprovalRequest{Kind: "command", Command: `rg -n 'bash missing.sh' sources/`, CWD: workspace})
		if err != nil || !decision.Allow {
			t.Fatal("literal script text was treated as invocation", decision, err)
		}
	})
	t.Run("allowed review", func(t *testing.T) {
		judge := &platformStubJudge{verdict: guard.JudgeVerdict{Allow: true, Reason: "synthetic review"}}
		g, s, task, workspace := guardFixture(t, judge)
		script := []byte("curl https://review.example.test/api/remove/1\n")
		if err := os.WriteFile(filepath.Join(workspace, "review.sh"), script, 0600); err != nil {
			t.Fatal(err)
		}
		decision, err := g.approve(agent.ApprovalRequest{Kind: "command", Command: "bash review.sh", CWD: workspace})
		if err != nil || !decision.Allow || len(judge.seen) != 1 {
			t.Fatal(decision, err)
		}
		entry := readGuardLog(t, filepath.Join(s.Root, "guard", task.ProjectID, task.ID, "queue-guard.jsonl"))[0]
		if !entry.Reviewed || entry.ReviewCount != 1 || entry.JudgeReason != "synthetic review" || len(entry.Scripts) != 1 || entry.Scripts[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256(script)) {
			t.Fatal(entry)
		}
		page, err := s.GuardAudit(task.ProjectID, task.ID, "reviewed", 100, 0)
		if err != nil || page.Reviewed != 1 || len(page.Entries) != 1 || len(page.Entries[0].Scripts) != 1 {
			t.Fatal(page, err)
		}
	})
	t.Run("nested destructive content", func(t *testing.T) {
		g, _, _, workspace := guardFixture(t, nil)
		for name, body := range map[string]string{"outer.sh": "bash middle.sh\n", "middle.sh": "bash inner.sh\n", "inner.sh": "rm synthetic-not-executed\n"} {
			if err := os.WriteFile(filepath.Join(workspace, name), []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		decision, err := g.approve(agent.ApprovalRequest{Kind: "command", Command: "bash outer.sh", CWD: workspace})
		if err != nil || decision.Allow || !strings.Contains(decision.Reason, "inner.sh") {
			t.Fatal(decision, err)
		}
	})
	t.Run("uninspected tail", func(t *testing.T) {
		g, _, _, workspace := guardFixture(t, nil)
		for i := 0; i < maxGuardScriptDepth+2; i++ {
			body := fmt.Sprintf("bash level%d.sh\n", i+1)
			if err := os.WriteFile(filepath.Join(workspace, fmt.Sprintf("level%d.sh", i)), []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		decision, err := g.approve(agent.ApprovalRequest{Kind: "command", Command: "bash level0.sh", CWD: workspace})
		if err != nil || decision.Allow || !strings.Contains(decision.Reason, "上限") {
			t.Fatal(decision, err)
		}
	})
}

func TestDigestPreservesTypesAndLongValuesRequireExactFetch(t *testing.T) {
	long := strings.Repeat("synthetic-token-", 30)
	record := &research.Record{Kind: "weak_signal", Truth: research.Unknown, Facts: []research.Fact{{Atom: research.Atom{Type: "profile.read", Binding: research.Binding{Actor: "A", Object: "own-profile", Version: "v1", Session: "session-A", State: "active"}, Scope: "own-profile"}, Truth: research.Unknown}}}
	items := []Intelligence{{ID: "reference-id", TaskID: "another-task", Type: "token", Value: long, Version: "v1", Source: "source-location", Research: record}}
	text := buildCompactionContext(Project{ID: "p", Name: "P"}, "t", items, false)
	policy, data, err := splitCompactionContext(text)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(policy, "source-location") || strings.Contains(data, long[:50]) || !strings.Contains(data, `"fetch_required":true`) || !strings.Contains(data, `"source_task_id":"another-task"`) || !strings.Contains(data, `"truth":"unknown"`) || !strings.Contains(data, "session-A") || !strings.Contains(data, "source-location") {
		t.Fatal(text)
	}
	for _, enabled := range []bool{false, true} {
		text := buildCompactionDigest(Project{ID: "project_123456789012345678901234"}, Task{}, "task_123456789012345678901234", "backend", items, enabled, 512)
		if text == "" || len(text) > 512 {
			t.Fatal("small context budget not respected", len(text))
		}
		policy, data, err := splitCompactionContext(text)
		if err != nil || !json.Valid([]byte(data)) || strings.Contains(policy, "红线标准") != enabled {
			t.Fatal(text, err)
		}
	}
}

func TestIntelGetResolvesSameProjectReferencesAndRejectsOtherProjects(t *testing.T) {
	s := testStore(t)
	project := testProject(t, s)
	other, err := s.CreateProject("Other", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	a := testTask(t, s, project, "backend")
	b := testTask(t, s, project, "backend")
	secret := strings.Repeat("raw-original-", 40)
	item, err := s.CreateIntelRecord(IntelInput{ProjectID: project.ID, TaskID: b.ID, Type: "token", Value: secret})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := s.CreateIntelRecord(IntelInput{ProjectID: other.ID, Type: "token", Value: "foreign"})
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	token, session := rt.issueIntelSession(project.ID, a.ID, "q", "run", newSecretSet())
	get := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "http://127.0.0.1:39190/api/internal/intel/get", strings.NewReader(`{"id":"`+id+`"}`))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	if response := get(item.ID); response.Code != 200 || !strings.Contains(response.Body.String(), secret) || !strings.Contains(response.Body.String(), b.ID) {
		t.Fatal(response.Code, response.Body.String())
	}
	if response := get(foreign.ID); response.Code != 404 || strings.Contains(response.Body.String(), "foreign") {
		t.Fatal(response.Code, response.Body.String())
	}
	if _, err := s.db.Exec("UPDATE intelligence SET ciphertext=? WHERE id=?", []byte{1, 2, 3}, foreign.ID); err != nil {
		t.Fatal(err)
	}
	if response := get(foreign.ID); response.Code != 404 {
		t.Fatal("foreign ciphertext exposed an existence/error oracle", response.Code)
	}
	rt.revokeIntelSession(session)
	if response := get(item.ID); response.Code != 401 {
		t.Fatal(response.Code)
	}
}

func TestManagedGuardReviewPersistsStructuredResultAndHonorsSwitch(t *testing.T) {
	requests := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var request map[string]any
		json.NewDecoder(r.Body).Decode(&request)
		if request["tool_choice"] != "none" || len(request["tools"].([]any)) != 0 {
			t.Error("tools exposed")
		}
		json.NewEncoder(w).Encode(map[string]any{"output_text": `{"violations":[],"notes":["仅审核收到的宿主记录"]}`})
	}))
	defer provider.Close()
	s := testStore(t)
	p := testProject(t, s)
	p = executionProject(t, s, p)
	if _, err := s.SaveRuntime("providers", RuntimeInput{RuntimeItem: RuntimeItem{ID: "test", Name: "test", Enabled: true, BaseURL: provider.URL, Model: "synthetic"}, Token: "synthetic-token"}); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureRuntimeDefaults(s, Toolchain{}, false); err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTaskWithOptions(p.ID, "audit", "backend", "https://api.baiz.test/x", "goal", TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	rt.intelURL = "http://127.0.0.1:39190"
	_, session := rt.issueIntelSession(p.ID, task.ID, "audit-queue", "audit-run", newSecretSet())
	defer rt.revokeIntelSession(session)
	if err := s.transaction(func(tx *sql.Tx) error {
		return save(tx, moduleQueueKind, session.queueID, QueueEntry{ID: session.queueID, TaskID: task.ID, ProjectID: p.ID, Module: "backend", Status: "running"})
	}); err != nil {
		t.Fatal(err)
	}
	writeGuardAudit(t, s, task, session.queueID, guardAuditEntry{Time: now(), Kind: "command", Command: "echo safe", Allowed: true})
	review, err := rt.reviewGuard(context.Background(), session)
	if err != nil || review.Status != "completed" || review.AuditEntries != 1 || requests != 1 || review.Result == nil {
		t.Fatal(review, err, requests)
	}
	stored, err := getReviewForTest(s, review.ID)
	if err != nil || stored.Result == nil || len(stored.Result.Notes) != 1 {
		t.Fatal(stored, err)
	}
	off := false
	task.Runtime.Selection.GuardEnabled = &off
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "task", task.ID, task) }); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.reviewGuard(context.Background(), session); err == nil || requests != 1 {
		t.Fatal("disabled guard invoked provider", err, requests)
	}
}

func getReviewForTest(s *Store, id string) (GuardReview, error) {
	var out GuardReview
	err := s.transaction(func(tx *sql.Tx) error { var err error; out, err = get[GuardReview](tx, "guard_review", id); return err })
	return out, err
}
