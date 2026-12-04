package platform

import (
	"baiz/internal/agent"
	"baiz/internal/research"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func researchBinding() research.Binding {
	return research.Binding{Actor: "account-A", Object: "profile-A", Version: "2026.10", Session: "session-A", State: "active"}
}
func researchAtom(kind string) research.Atom {
	return research.Atom{Type: kind, Binding: researchBinding(), Scope: "own-profile"}
}
func saveResearch(t *testing.T, s *Store, p Project, task Task, name string, record *research.Record) Intelligence {
	t.Helper()
	item, err := s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "note", Name: name, Value: name, Source: "synthetic evidence", Research: record})
	if err != nil {
		t.Fatal(err)
	}
	return item
}
func TestResearchCRUDScopeEncryptionAndDeduplication(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	other := testTask(t, s, p, "backend")
	at := researchAtom("identity.authenticated")
	observation := &research.Record{Kind: "weak_signal", Truth: research.True, SourceSeverity: "P4", Facts: []research.Fact{{Atom: at, Truth: research.True}}}
	item := saveResearch(t, s, p, task, "legal capability", observation)
	rule := saveResearch(t, s, p, task, "typed conversion", &research.Record{Kind: "capability", Truth: research.True, Conversion: &research.Conversion{Input: researchBinding(), EffectScope: "own-profile", Requires: &research.Condition{Op: "atom", Atom: &at}, Add: []research.Atom{researchAtom("profile.read")}}})
	plan := ResearchPlan{ProjectID: p.ID, TaskID: task.ID, ConversionIDs: []string{rule.ID}}
	result, err := s.EvaluateResearch(plan)
	if err != nil || !result.Steps[0].Applied || result.Deliverable {
		t.Fatal(result, err)
	}
	plan.TaskID = other.ID
	if _, err = s.EvaluateResearch(plan); err == nil {
		t.Fatal("cross-task composition accepted")
	}
	plan.TaskID = ""
	if _, err = s.EvaluateResearch(plan); err == nil {
		t.Fatal("project view combined unrelated task facts")
	}
	state, _ := s.State()
	if len(state.Tasks[0].Findings)+len(state.Tasks[1].Findings) != 0 {
		t.Fatal("research counted as vulnerabilities")
	}
	secret, err := s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "secret", Value: "synthetic raw", Source: "synthetic evidence", Research: &research.Record{Kind: "weak_signal", Truth: research.True, Facts: []research.Fact{{Atom: research.Atom{Type: "test.fact", Binding: research.Binding{Actor: "private-research-actor", Object: "own", Version: "v1", Session: "s1", State: "active"}, Scope: "own"}, Truth: research.True}}}})
	if err != nil {
		t.Fatal(err)
	}
	var body string
	s.db.QueryRow("SELECT body FROM intelligence WHERE id=?", secret.ID).Scan(&body)
	if strings.Contains(body, "private-research-actor") || strings.Contains(body, "synthetic raw") {
		t.Fatal("research metadata leaked from encrypted record")
	}
	items, err := s.TaskIntelligence(p.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range items {
		if v.ID == secret.ID {
			found = v.Research != nil && v.Research.Facts[0].Atom.Actor == "private-research-actor"
		}
	}
	if !found {
		t.Fatal("encrypted research metadata did not round-trip")
	}
	changed := *observation
	changed.Truth = research.Unknown
	if sameIntelFact(item, IntelInput{Type: item.Type, Value: item.Value, Research: &changed}) {
		t.Fatal("different truth assessments were deduplicated away")
	}
	healed, err := s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "note", Value: "bad reference", Research: &research.Record{Kind: "weak_signal", Truth: research.True, EvidenceIDs: []string{"foreign-evidence"}}})
	if err != nil {
		t.Fatal("unknown evidence reference rejected the record:", err)
	}
	if len(healed.Research.EvidenceIDs) != 0 || !strings.Contains(healed.Notes, "宿主证据自愈") || !strings.Contains(healed.Notes, "foreign-evidence") {
		t.Fatal("unknown evidence reference not stripped", healed.Research, healed.Notes)
	}
}

func TestResearchMCPRemainsTaskBound(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	rule := saveResearch(t, s, p, task, "incomplete", &research.Record{Kind: "capability", Truth: research.Unknown})
	rt := NewRuntimeIntegration(s, "fake")
	nativeTestRecorder(t, rt)
	defer rt.Close()
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	token, session := rt.issueIntelSession(p.ID, task.ID, "q", "run", newSecretSet())
	defer rt.revokeIntelSession(session)
	// Use the same loopback request helper as other internal MCP route tests.
	for _, tt := range []struct {
		payload string
		status  int
	}{{`{"conversion_ids":["` + rule.ID + `"]}`, 200}, {`{"project_id":"foreign","conversion_ids":["` + rule.ID + `"]}`, 400}} {
		req, _ := http.NewRequest("POST", "http://127.0.0.1:39190/api/internal/intel/evaluate", strings.NewReader(tt.payload))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != tt.status {
			t.Fatal(w.Code, w.Body)
		}
	}
}

func TestRuntimeResearchNeverEntersBusinessFindingsOrDelivery(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := runtimeTask(t, s, p)
	rt := NewRuntimeIntegration(s, "fake")
	nativeTestRecorder(t, rt)
	defer rt.Close()
	rt.run = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		return "```json\n" + `{"summary":"合成分类验收","steps":["检查合成材料"],"dynamic_validation":{"status":"blocked","detail":"没有开展新的目标验证"},"findings":[{"kind":"weak_signal","title":"weak-marker","severity":"info","description":"合法单点能力"},{"kind":"capability","title":"cap-marker","severity":"P4","description":"待建模转换"},{"kind":"business_vulnerability","title":"business-marker","severity":"low","description":"独立业务候选，尚待验证"}],"weak_signals":[{"type":"note","name":"low-marker","value":"低危原始告警","research":{"kind":"weak_signal","truth":"unknown","source_severity":"low"}}]}` + "\n```", nil
	}
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	after, err := s.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != "completed" || len(after.Findings) != 1 || after.Findings[0].Title != "business-marker" || after.Findings[0].Severity != "low" {
		t.Fatal("classification used severity or admitted research", after.Findings, after.Status)
	}
	items, err := s.TaskIntelligence(p.ID, task.ID)
	if err != nil || len(items) != 3 {
		t.Fatal("weak signals lost", items, err)
	}
	for _, marker := range []string{"weak-marker", "cap-marker", "low-marker"} {
		if strings.Contains(after.Report, marker) {
			t.Fatal("research leaked into business delivery", marker)
		}
		if !strings.Contains(after.Evidence[0].Content, marker) {
			t.Fatal("original execution material lost")
		}
	}
	if strings.Contains(after.Report, "business-marker") {
		t.Fatal("unverified business candidate entered final delivery")
	}
	if err = s.transaction(func(tx *sql.Tx) error {
		runs, err := list[RuntimeRun](tx, "runtime_run")
		if err == nil && (len(runs) != 1 || !strings.Contains(runs[0].Output, "weak-marker")) {
			t.Fatal("original run output lost")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(items)
	if !strings.Contains(string(encoded), `"source_severity":"P4"`) {
		t.Fatal("scanner grade was not retained")
	}
}
