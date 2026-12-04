package platform

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baiz/internal/agent"
)

func intelRequest(t *testing.T, h http.Handler, remote, token, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, e := json.Marshal(body)
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("POST", "http://127.0.0.1:39190"+path, bytes.NewReader(raw))
	r.RemoteAddr = remote
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func mutateTask(t *testing.T, s *Store, taskID string, mutate func(*Task)) {
	t.Helper()
	if e := s.transaction(func(tx *sql.Tx) error {
		task, e := get[Task](tx, "task", taskID)
		if e != nil {
			return e
		}
		mutate(&task)
		return save(tx, "task", task.ID, task)
	}); e != nil {
		t.Fatal(e)
	}
}

func TestIntelRoutesAuthScopeOriginalValuesAndRevocation(t *testing.T) {
	type addResult struct {
		Item struct {
			ID     string `json:"id"`
			Type   string `json:"type"`
			Value  string `json:"value"`
			Masked bool   `json:"masked"`
		} `json:"item"`
		Duplicate bool `json:"duplicate"`
		Remaining int  `json:"remaining"`
	}
	type listResult struct {
		Items []struct {
			Type   string `json:"type"`
			Value  string `json:"value"`
			Masked bool   `json:"masked"`
		} `json:"items"`
		Remaining int `json:"remaining"`
	}
	var addReply addResult
	var listReply listResult
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	other := testTask(t, s, p, "backend")
	if _, e := s.CreateIntel(p.ID, other.ID, "url", "https://api.baiz.test/other", "seed"); e != nil {
		t.Fatal(e)
	}
	rt := NewRuntimeIntegration(s, "fake")
	nativeTestRecorder(t, rt)
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	token, session := rt.issueIntelSession(p.ID, task.ID, "queue", "run", newSecretSet())
	session.intelWriter = true // exercise the privileged writer endpoint, not a task agent token
	if token == "" || session == nil {
		t.Fatal("no intel session")
	}
	if w := intelRequest(t, mux, "203.0.113.9:4444", token, "/api/internal/intel/list", map[string]any{}); w.Code != 403 {
		t.Fatalf("non-loopback accepted: %d %s", w.Code, w.Body)
	}
	if w := intelRequest(t, mux, "127.0.0.1:5555", "", "/api/internal/intel/list", map[string]any{}); w.Code != 401 {
		t.Fatalf("missing token accepted: %d", w.Code)
	}
	if w := intelRequest(t, mux, "127.0.0.1:5555", "wrong-token", "/api/internal/intel/list", map[string]any{}); w.Code != 401 {
		t.Fatalf("wrong token accepted: %d", w.Code)
	}

	w := intelRequest(t, mux, "127.0.0.1:5555", token, "/api/internal/intel/add", map[string]any{"type": "url", "value": "https://api.baiz.test/new", "source": "synthetic"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if e := json.Unmarshal(w.Body.Bytes(), &addReply); e != nil || addReply.Item.ID == "" || addReply.Duplicate || addReply.Remaining != -1 {
		t.Fatalf("bad add reply: %v %+v", e, addReply)
	}
	w = intelRequest(t, mux, "127.0.0.1:5555", token, "/api/internal/intel/list", map[string]any{"limit": 10})
	if e := json.Unmarshal(w.Body.Bytes(), &listReply); e != nil || len(listReply.Items) != 1 || listReply.Items[0].Value != "https://api.baiz.test/new" {
		t.Fatalf("task scoping broken: %v %+v", e, listReply)
	}
	w = intelRequest(t, mux, "127.0.0.1:5555", token, "/api/internal/intel/add", map[string]any{"type": "url", "value": "https://api.baiz.test/new"})
	if e := json.Unmarshal(w.Body.Bytes(), &addReply); e != nil || !addReply.Duplicate {
		t.Fatalf("non-secret duplicate accepted: %v %+v", e, addReply)
	}

	raw := "synthetic-intel-secret-xyz"
	w = intelRequest(t, mux, "127.0.0.1:5555", token, "/api/internal/intel/add", map[string]any{"type": "token", "value": raw, "source": "synthetic"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), raw) || strings.Contains(w.Body.String(), "••••••••") {
		t.Fatalf("original credential unavailable: %d %s", w.Code, w.Body)
	}
	w = intelRequest(t, mux, "127.0.0.1:5555", token, "/api/internal/intel/add", map[string]any{"type": "token", "value": raw})
	if e := json.Unmarshal(w.Body.Bytes(), &addReply); e != nil || !addReply.Duplicate {
		t.Fatalf("secret duplicate accepted: %v %+v", e, addReply)
	}
	w = intelRequest(t, mux, "127.0.0.1:5555", token, "/api/internal/intel/list", map[string]any{})
	if !strings.Contains(w.Body.String(), raw) || strings.Contains(w.Body.String(), "••••••••") {
		t.Fatalf("list did not return original credential: %s", w.Body)
	}
	var body string
	s.db.QueryRow("SELECT group_concat(body) FROM records").Scan(&body)
	if strings.Contains(body, raw) {
		t.Fatal("secret stored in plaintext")
	}

	rt.revokeIntelSession(session)
	if w := intelRequest(t, mux, "127.0.0.1:5555", token, "/api/internal/intel/list", map[string]any{}); w.Code != 401 {
		t.Fatalf("revoked token accepted: %d", w.Code)
	}
	if _, e := rt.addIntel(session, "note", "after revoke", ""); e == nil {
		t.Fatal("revoked session accepted direct add")
	}

	token, session = rt.issueIntelSession(p.ID, task.ID, "queue", "run2", newSecretSet())
	session.intelWriter = true
	for i := 0; i < 100; i++ {
		w := intelRequest(t, mux, "127.0.0.1:5555", token, "/api/internal/intel/add", map[string]any{"type": "note", "value": "note-" + string(rune('a'+i%26)) + "-" + strings.Repeat("x", i/26)})
		if w.Code != 200 {
			t.Fatalf("add %d failed: %d %s", i, w.Code, w.Body)
		}
	}
	w = intelRequest(t, mux, "127.0.0.1:5555", token, "/api/internal/intel/add", map[string]any{"type": "note", "value": "over-limit"})
	if w.Code != 200 {
		t.Fatalf("recorder must not retain the old cumulative write cap: %d %s", w.Code, w.Body)
	}
}

func TestIntelRegistrationPreservesOriginalTaskAndRun(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	raw := "synthetic-midrun-secret-9"
	mutateTask(t, s, task.ID, func(task *Task) {
		event(task, "native", "观察 "+raw)
		task.Evidence = append(task.Evidence, Evidence{ID: "e1", Title: "证据 " + raw, Kind: "native", Content: "内容 " + raw})
		task.Findings = append(task.Findings, Finding{ID: "f1", Title: "标题 " + raw, Description: "说明 " + raw, DynamicValidation: &DynamicValidation{Status: "performed", Detail: "动态 " + raw}})
		task.Messages = append(task.Messages, Message{Role: "user", Content: raw})
		task.Report = "报告 " + raw
	})
	if e := s.transaction(func(tx *sql.Tx) error {
		return save(tx, "runtime_run", "run-scrub", RuntimeRun{ID: "run-scrub", ProjectID: p.ID, TaskID: task.ID, Output: "输出 " + raw, Error: "错误 " + raw})
	}); e != nil {
		t.Fatal(e)
	}
	rt := NewRuntimeIntegration(s, "fake")
	nativeTestRecorder(t, rt)
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	_, session := rt.issueIntelSession(p.ID, task.ID, "queue", "run-scrub", newSecretSet())
	if _, e := rt.addIntel(session, "password", raw, "synthetic"); e != nil {
		t.Fatal(e)
	}
	if session.secrets.redact(raw) != raw {
		t.Fatal("target intelligence was added to authentication redactor")
	}
	after, e := s.Task(task.ID)
	if e != nil {
		t.Fatal(e)
	}
	encoded, _ := json.Marshal(after)
	if !strings.Contains(string(encoded), raw) || !strings.Contains(after.Report, raw) || !strings.Contains(after.Evidence[0].Content, raw) || !strings.Contains(after.Findings[0].DynamicValidation.Detail, raw) {
		t.Fatal("original task material was modified")
	}
	s.transaction(func(tx *sql.Tx) error {
		run, e := get[RuntimeRun](tx, "runtime_run", "run-scrub")
		if e != nil {
			t.Fatal(e)
		}
		if !strings.Contains(run.Output, raw) || !strings.Contains(run.Error, raw) {
			t.Fatal("original run material was modified")
		}
		return nil
	})
}

func TestRuntimeIntelFallbackUpdatesAndOutputRedaction(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := runtimeTask(t, s, p)
	rt := NewRuntimeIntegration(s, "fake")
	nativeTestRecorder(t, rt)
	defer rt.Close()
	rt.RegisterIntelRoutes(http.NewServeMux(), "127.0.0.1:39190")
	raw := "synthetic-fallback-secret-777"
	rt.run = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		return `{"summary":"记录 ` + raw + `","steps":["检查 ` + raw + `"],"dynamic_validation":{"status":"blocked","detail":"未执行 ` + raw + `"},"findings":[{"title":"候选 ` + raw + `","severity":"high","description":"说明 ` + raw + `"}],"intel_updates":[{"type":"url","value":"https://api.baiz.test/new","source":"synthetic"},{"type":"secret","value":"` + raw + `","source":"synthetic"}]}`, nil
	}
	if _, e := s.Action(task.ID, "start"); e != nil {
		t.Fatal(e)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	after, e := s.Task(task.ID)
	if e != nil {
		t.Fatal(e)
	}
	items, e := s.TaskIntelligence(p.ID, task.ID)
	if e != nil || len(items) != 2 {
		t.Fatalf("fallback intel not registered: %v %+v", e, items)
	}
	var secret, url int
	for _, item := range items {
		switch {
		case item.Encrypted:
			secret++
			if item.Value != raw || item.Masked {
				t.Fatal("fallback original credential unavailable")
			}
		case item.Value == "https://api.baiz.test/new":
			url++
		}
	}
	if secret != 1 || url != 1 {
		t.Fatalf("unexpected intel: %+v", items)
	}
	encoded, _ := json.Marshal(after)
	if !strings.Contains(string(encoded), raw) || !strings.Contains(after.Evidence[0].Content, raw) {
		t.Fatal("task/output lost original target intelligence")
	}
	if strings.Contains(after.Report, raw) {
		t.Fatal("ordinary unlinked credential entered final report")
	}
	if e := s.transaction(func(tx *sql.Tx) error {
		runs, e := list[RuntimeRun](tx, "runtime_run")
		if e != nil || len(runs) != 1 {
			return e
		}
		if !strings.Contains(runs[0].Output, raw) {
			t.Fatal("run output lost original target intelligence")
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	var body string
	s.db.QueryRow("SELECT group_concat(body) FROM intelligence").Scan(&body)
	if strings.Contains(body, raw) {
		t.Fatal("credential record persisted in plaintext")
	}
	root := filepath.Join(s.Root, "workspaces")
	filepath.Walk(root, func(path string, info os.FileInfo, e error) error {
		if e != nil || info.IsDir() {
			return e
		}
		raw, _ := os.ReadFile(path)
		relative, _ := filepath.Rel(root, path)
		if strings.Contains(string(raw), "synthetic-fallback-secret-777") && !strings.Contains(relative, string(filepath.Separator)+"artifacts"+string(filepath.Separator)) {
			t.Fatalf("target credential entered generated runtime instructions/configuration: %s", path)
		}
		return nil
	})
}
