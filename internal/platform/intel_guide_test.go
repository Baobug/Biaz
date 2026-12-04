package platform

import (
	"baiz/internal/intelmeta"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTaskPreparesIntelligenceGuideAlongsideKnowledge(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := runtimeTask(t, s, p)
	_, err := s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "jsapi", Name: "Native.readProfile", Value: "readProfile(args, callback)", Source: "Bridge.java:42"})
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	spec, _, err := rt.prepare(task, "backend", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(spec.Workspace, "intelligence", "README.md"))
	if err != nil {
		t.Fatal("task lacks AI intelligence guide", err)
	}
	if !strings.Contains(string(text), "Native.readProfile") {
		t.Fatal("guide omitted available material")
	}
	if !strings.Contains(spec.System, "intelligence/README.md") {
		t.Fatal("root not told to read guide")
	}
}

func guideIndexForTest(t *testing.T, text string) intelGuideIndex {
	t.Helper()
	start := strings.LastIndex(text, "```json\n")
	end := strings.LastIndex(text, "\n```")
	if start < 0 || end <= start {
		t.Fatal("missing JSON guide index")
	}
	var index intelGuideIndex
	if err := json.Unmarshal([]byte(text[start+8:end]), &index); err != nil {
		t.Fatal(err)
	}
	return index
}
func TestIntelligenceGuideClassifiesAndIsolatesProjectBeforeDecryption(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	other := testTask(t, s, p, "backend")
	refs := []IntelInput{
		{ProjectID: p.ID, TaskID: task.ID, Type: "jsapi", Name: "Native.readProfile", Value: "readProfile(args, callback)", Source: "Bridge.java:42", Details: &IntelDetails{ValueLevel: "high", AppSurface: &intelmeta.AppSurface{Kind: "jsapi", State: "declared", Bridge: "Native", Name: "readProfile"}}},
		{ProjectID: p.ID, TaskID: "", Type: "domain", Name: "共享域名", Value: "api.baiz.test", Source: "manual"},
		{ProjectID: p.ID, TaskID: other.ID, Type: "credential", Name: "历史身份", Value: "synthetic-long-credential-raw", Source: "fixture", Details: &IntelDetails{ValueLevel: "medium"}},
	}
	for _, in := range refs {
		if _, err := s.CreateIntelRecord(in); err != nil {
			t.Fatal(err)
		}
	}
	foreign := testProject(t, s)
	secret, err := s.CreateIntelRecord(IntelInput{ProjectID: foreign.ID, Type: "secret", Value: "foreign-raw-value", Source: "foreign-only"})
	if err != nil {
		t.Fatal(err)
	}
	// A foreign corrupt encrypted record must never be decoded by this project's guide.
	if err = s.transaction(func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE intelligence SET ciphertext=? WHERE id=?", []byte("broken foreign cipher"), secret.ID)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	text, err := s.intelligenceGuide(p.ID, task.ID, "project")
	if err != nil {
		t.Fatal(err)
	}
	index := guideIndexForTest(t, text)
	if index.Total != 3 || index.CurrentTask != 1 || index.ProjectShared != 1 || index.OtherTasks != 1 || len(index.MaterialKinds) != 1 || index.MaterialKinds[0].Name != "jsapi" {
		t.Fatal(index)
	}
	if strings.Contains(text, "foreign-only") || strings.Contains(text, "synthetic-long-credential-raw") {
		t.Fatal("unrequested raw body or foreign data in guide")
	}
	if index.Items[0].Name != "Native.readProfile" || index.Items[0].Importance != "high" || !index.Items[0].FetchRequired {
		t.Fatal("priorities or full-text reference wrong", index)
	}
	text, err = s.intelligenceGuide(p.ID, task.ID, "task")
	if err != nil {
		t.Fatal(err)
	}
	index = guideIndexForTest(t, text)
	if index.Total != 1 || index.OtherTasks != 0 {
		t.Fatal(index)
	}
	if _, err = s.intelligenceGuide(foreign.ID, task.ID, "project"); err == nil {
		t.Fatal("mismatched task/project accepted")
	}
	if _, err = s.intelligenceGuide(p.ID, task.ID, "global"); err == nil {
		t.Fatal("global scope accepted")
	}
	if _, err = time.Parse(time.RFC3339, index.GeneratedAt); err != nil || !strings.HasSuffix(index.GeneratedAt, "+08:00") {
		t.Fatal("guide clock is not Beijing", index.GeneratedAt)
	}
}
func TestIntelligenceGuideBudgetDoesNotLimitStoredRecords(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	for i := 0; i < 150; i++ {
		if _, err := s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "note", Name: fmt.Sprintf("素材 %03d %s", i, strings.Repeat("说明", 30)), Value: fmt.Sprint(i), Source: strings.Repeat("源码位置", 80)}); err != nil {
			t.Fatal(err)
		}
	}
	text, err := s.intelligenceGuide(p.ID, task.ID, "task")
	if err != nil {
		t.Fatal(err)
	}
	index := guideIndexForTest(t, text)
	if len(text) > intelGuideByteBudget || index.Total != 150 || index.Included == 0 || index.Included > 120 || index.Omitted != 150-index.Included {
		t.Fatal("budget is silently dropping coverage counts", len(text), index)
	}
	if !strings.Contains(text, "intel_list") || !strings.Contains(text, "offset") {
		t.Fatal("missing recovery path for omitted records")
	}
	items, err := s.TaskIntelligence(p.ID, task.ID)
	if err != nil || len(items) != 150 {
		t.Fatal("guide altered source records", err, len(items))
	}
}
func TestIntelGuideHandlerIsAuthenticatedReadOnlyAndLive(t *testing.T) {
	s, task, invoke := endpointRuntimeFixture(t)
	first := invoke("/api/internal/intel/guide", `{}`)
	var response struct {
		Guide    string `json:"guide"`
		ReadOnly bool   `json:"read_only"`
	}
	if err := json.Unmarshal([]byte(first), &response); err != nil || !response.ReadOnly {
		t.Fatal(first, err)
	}
	if guideIndexForTest(t, response.Guide).Total != 0 {
		t.Fatal("nonempty fixture")
	}
	if _, err := s.CreateIntelRecord(IntelInput{ProjectID: task.ProjectID, TaskID: task.ID, Type: "app_permission", Name: "新增权限", Value: "android.permission.INTERNET", Source: "Manifest"}); err != nil {
		t.Fatal(err)
	}
	rejected := invoke("/api/internal/intel/guide", `{"scope":"task","project_id":"foreign-attempt"}`)
	if !strings.Contains(rejected, "JSON 格式") {
		t.Fatal("identity override was not rejected", rejected)
	}
	second := invoke("/api/internal/intel/guide", `{"scope":"task"}`)
	_ = json.Unmarshal([]byte(second), &response)
	if guideIndexForTest(t, response.Guide).Total != 1 || !strings.Contains(response.Guide, "新增权限") {
		t.Fatal("guide stale or identity overridden", second)
	}
	rt := NewRuntimeIntegration(s, "fake")
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39191")
	for _, remote := range []string{"127.0.0.1:1234", "203.0.113.1:1234"} {
		r := httptest.NewRequest("POST", "/api/internal/intel/guide", strings.NewReader(`{}`))
		r.RemoteAddr = remote
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != 401 && w.Code != 403 {
			t.Fatal("unauthenticated guide accepted", w.Code)
		}
	}
}
func TestIntelligenceGuideRefreshesOnPreparationAndSurvivesCheckpoint(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := runtimeTask(t, s, p)
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	spec, _, err := rt.prepare(task, "backend", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "filter_rule", Name: "新增门禁规则", Value: "pattern", Source: "Gate.java:9"}); err != nil {
		t.Fatal(err)
	}
	spec, _, err = rt.prepare(task, "backend", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(spec.Workspace, intelGuidePath))
	if err != nil || !strings.Contains(string(text), "新增门禁规则") {
		t.Fatal("prepare reused stale guide", err)
	}
	for _, role := range spec.Roles {
		if !strings.Contains(role.Instructions, intelGuidePath) {
			t.Fatal("child lacks guide instructions", role.ID)
		}
	}
	checkpoint, err := s.runtimeCheckpoint(p.ID, task.ID, "backend", 8192, false)
	if err != nil || !strings.Contains(checkpoint, intelGuidePath) {
		t.Fatal("compaction checkpoint lost guide", err, checkpoint)
	}
	handoff, err := os.ReadFile(filepath.Join(spec.Workspace, "handoff/backend/context.json"))
	if err != nil || !strings.Contains(string(handoff), "intelligence_guide_path") {
		t.Fatal("handoff lacks guide", err)
	}
}
