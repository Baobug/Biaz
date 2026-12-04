package platform

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"baiz/internal/traffic"
)

func catalogOf(t *testing.T, s *Store, projectID, taskID, q, tested string) ([]EndpointRecord, EndpointSummary) {
	t.Helper()
	var items []EndpointRecord
	var summary EndpointSummary
	if e := s.transaction(func(tx *sql.Tx) error {
		var e error
		items, summary, e = endpointCatalogTx(tx, projectID, taskID, q, tested, 200, 0)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	return items, summary
}

func TestEndpointUpsertMergesAndDedupes(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	var first EndpointRecord
	if e := s.transaction(func(tx *sql.Tx) error {
		rec, e := upsertEndpointTx(tx, p.ID, EndpointInput{Host: "api.baiz.test", Method: "post", Path: "/orders", Scheme: "https", Source: "gui", Title: "下单", EvidenceIDs: []string{"ev1"}}, "task-a", "", "", "")
		first = rec
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if first.Method != "POST" || first.URL != "https://api.baiz.test/orders" {
		t.Fatal("normalize lost", first.Method, first.URL)
	}
	var second EndpointRecord
	if e := s.transaction(func(tx *sql.Tx) error {
		rec, e := upsertEndpointTx(tx, p.ID, EndpointInput{Host: "api.baiz.test", Method: "POST", Path: "/orders", Source: "traffic", StatusCode: 200}, "task-b", "f1", "ft1", "")
		second = rec
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if second.ID != first.ID {
		t.Fatal("duplicate endpoint row", first.ID, second.ID)
	}
	for _, want := range []string{"task-a", "task-b"} {
		if !slices.Contains(second.Tasks, want) {
			t.Fatal("tasks not merged", second.Tasks)
		}
	}
	if !slices.Contains(second.Findings, "f1") || !slices.Contains(second.Features, "ft1") || !slices.Contains(second.EvidenceIDs, "ev1") {
		t.Fatal("anchors lost", second.Findings, second.Features, second.EvidenceIDs)
	}
	if second.Title != "下单" || second.StatusCode != 200 {
		t.Fatal("advisory fields lost", second.Title, second.StatusCode)
	}
	if second.Source != "traffic" {
		t.Fatal("strongest source must win", second.Source)
	}
	if second.LastSeen <= first.LastSeen {
		t.Fatal("last_seen not advanced")
	}
}

func TestEndpointNormalizeRejects(t *testing.T) {
	for _, in := range []EndpointInput{
		{Method: "GET", Path: "/"},
		{Host: "api.baiz.test"},
		{Host: "api.baiz.test", Method: "GET", Source: "osint"},
		{Host: "api.baiz.test", Method: "GET", StatusCode: 700},
	} {
		if _, e := normalizeEndpointInput(in); e == nil {
			t.Fatal("accepted invalid input", in)
		}
	}
}

func TestSaveTrafficDerivesEndpoints(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	exchange := func(method string) traffic.Exchange {
		return traffic.Exchange{ID: id("flow"), Method: method, URL: "https://api.baiz.test/orders", Host: "api.baiz.test", Path: "/orders", Scheme: "https", Source: "device", State: "completed", Status: 200, StartedAt: now()}
	}
	capture := TrafficCapture{ID: id("capture"), ProjectID: p.ID, TaskID: task.ID, RunID: "run-1", Module: "backend"}
	if e := s.saveTraffic(capture, exchange("GET")); e != nil {
		t.Fatal(e)
	}
	if e := s.saveTraffic(capture, exchange("CONNECT")); e != nil {
		t.Fatal(e)
	}
	items, summary := catalogOf(t, s, p.ID, "", "", "")
	if len(items) != 1 || summary.Total != 1 || summary.Untested != 1 {
		t.Fatal("traffic should derive exactly one untested endpoint, CONNECT skipped", len(items), summary)
	}
	rec := items[0]
	if rec.Source != "traffic" || rec.Method != "GET" || rec.StatusCode != 200 || !slices.Contains(rec.Tasks, task.ID) {
		t.Fatal("derived endpoint metadata lost", rec)
	}
}

func TestEndpointCatalogFiltersAndSummary(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	if e := s.transaction(func(tx *sql.Tx) error {
		if _, e := upsertEndpointTx(tx, p.ID, EndpointInput{Host: "api.baiz.test", Method: "GET", Path: "/orders", Source: "traffic"}, "t1", "", "", ""); e != nil {
			return e
		}
		if _, e := upsertEndpointTx(tx, p.ID, EndpointInput{Host: "api.baiz.test", Method: "POST", Path: "/login", Source: "decompile", Title: "登录"}, "", "", "", ""); e != nil {
			return e
		}
		_, e := upsertEndpointTx(tx, p.ID, EndpointInput{Host: "api.baiz.test", Method: "POST", Path: "/login", Source: "traffic"}, "t1", "", "", "feature")
		return e
	}); e != nil {
		t.Fatal(e)
	}
	_, summary := catalogOf(t, s, p.ID, "", "", "")
	if summary.Total != 2 || summary.Tested != 1 || summary.Untested != 1 {
		t.Fatal("summary wrong", summary)
	}
	if items, _ := catalogOf(t, s, p.ID, "", "login", ""); len(items) != 1 || items[0].Path != "/login" {
		t.Fatal("q filter wrong", items)
	}
	if items, _ := catalogOf(t, s, p.ID, "", "", "true"); len(items) != 1 || items[0].TestedAt == "" {
		t.Fatal("tested filter wrong", items)
	}
	if items, _ := catalogOf(t, s, p.ID, "", "", "false"); len(items) != 1 || items[0].TestedAt != "" {
		t.Fatal("untested filter wrong", items)
	}
	if items, _ := catalogOf(t, s, p.ID, "t1", "", ""); len(items) != 2 {
		t.Fatal("task filter wrong", items)
	}
}

func TestLinkEndpointStampsTestedOnceAndRejectsUnknown(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	var rec EndpointRecord
	if e := s.transaction(func(tx *sql.Tx) error {
		var e error
		rec, e = upsertEndpointTx(tx, p.ID, EndpointInput{Host: "api.baiz.test", Method: "GET", Path: "/orders", Source: "traffic"}, "t1", "", "", "")
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if e := s.transaction(func(tx *sql.Tx) error {
		_, e := linkEndpointFeatureTx(tx, p.ID, rec.ID, "ft1", true)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	linked, _ := catalogOf(t, s, p.ID, "", "", "")
	if len(linked) != 1 || linked[0].TestedAt == "" || linked[0].TestedSource != "feature" || !slices.Contains(linked[0].Features, "ft1") {
		t.Fatal("feature link lost", linked)
	}
	stamped := linked[0].TestedAt
	if e := s.transaction(func(tx *sql.Tx) error {
		_, e := linkEndpointFeatureTx(tx, p.ID, rec.ID, "ft2", true)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	linked, _ = catalogOf(t, s, p.ID, "", "", "")
	if linked[0].TestedAt != stamped || !slices.Contains(linked[0].Features, "ft2") {
		t.Fatal("tested stamp must be sticky, features must still merge", linked[0])
	}
	if e := s.transaction(func(tx *sql.Tx) error {
		_, e := linkEndpointFeatureTx(tx, p.ID, "endpoint-missing", "ft3", true)
		return e
	}); e == nil || !strings.Contains(e.Error(), "endpoint_id 不存在") {
		t.Fatal("unknown endpoint must be rejected", e)
	}
}

func TestEndpointRecordHandlerRejectsOutOfScopeAndIdleQueue(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := runtimeTask(t, s, p)
	rt := NewRuntimeIntegration(s, "fake")
	q := QueueEntry{ID: task.ID + "_backend", TaskID: task.ID, ProjectID: task.ProjectID, Module: "backend", Status: "running"}
	if e := s.transaction(func(tx *sql.Tx) error { return save(tx, moduleQueueKind, q.ID, q) }); e != nil {
		t.Fatal(e)
	}
	invoke := newEndpointHarness(t, rt, p.ID, task.ID, q.ID)
	out := invoke("/api/internal/endpoint/record", `{"endpoints":[{"host":"evil.test","method":"GET","path":"/steal","source":"gui"}]}`)
	if !strings.Contains(out, "超出项目范围") {
		t.Fatal("out-of-scope host must be rejected", out)
	}
	if _, summary := catalogOf(t, s, p.ID, "", "", ""); summary.Total != 0 {
		t.Fatal("rejected endpoint must not persist", summary)
	}
	if e := s.transaction(func(tx *sql.Tx) error {
		q.Status = "completed"
		return save(tx, moduleQueueKind, q.ID, q)
	}); e != nil {
		t.Fatal(e)
	}
	idle := invoke("/api/internal/endpoint/record", `{"endpoints":[{"host":"api.baiz.test","method":"GET","path":"/orders","source":"gui"}]}`)
	if !strings.Contains(idle, "运行已结束") {
		t.Fatal("idle queue must be rejected", idle)
	}
}

func TestEndpointResumeTextCarriesHostTruth(t *testing.T) {
	summary := EndpointSummary{Total: 23, Tested: 3, Untested: 20}
	items := make([]EndpointRecord, 0, 25)
	for i := 0; i < 22; i++ {
		items = append(items, EndpointRecord{Host: "api.baiz.test", Method: "GET", Path: fmt.Sprintf("/p%d", i), Source: "traffic"})
	}
	text := endpointResumeText("backend", items, summary)
	if !strings.Contains(text, "共 23，已测 3，未测 20") || !strings.Contains(text, "endpoint_list") {
		t.Fatal("resume must carry coverage truth", text)
	}
	if strings.Count(text, "\n- ") > 21 {
		t.Fatal("resume must cap the endpoint list", text)
	}
	if endpointResumeText("backend", items, EndpointSummary{Total: 22, Tested: 22, Untested: 0}) != "" {
		t.Fatal("fully covered project must not add resume section")
	}
	if endpointResumeText("reverse", items, summary) != "" {
		t.Fatal("only backend module carries endpoint resume")
	}
}

// newEndpointHarness issues a live intel session and returns an invoker that
// POSTs JSON bodies to the registered internal endpoint routes.
func newEndpointHarness(t *testing.T, rt *RuntimeIntegration, projectID, taskID, queueID string) func(path, body string) string {
	t.Helper()
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39191")
	token, session := rt.issueIntelSession(projectID, taskID, queueID, "root-run", newSecretSet())
	if token == "" || session == nil {
		t.Fatal("session not initialized")
	}
	t.Cleanup(func() { rt.revokeIntelSession(session) })
	return func(path, body string) string {
		request := httptest.NewRequest("POST", path, strings.NewReader(body))
		request.RemoteAddr = "127.0.0.1:12345"
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		var payload map[string]any
		_ = json.Unmarshal(response.Body.Bytes(), &payload)
		if payload == nil {
			return response.Body.String()
		}
		if message, ok := payload["error"].(string); ok {
			return message
		}
		return response.Body.String()
	}
}
