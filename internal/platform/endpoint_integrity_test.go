package platform

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"baiz/internal/traffic"
)

func endpointRuntimeFixture(t *testing.T) (*Store, Task, func(string, string) string) {
	t.Helper()
	s := testStore(t)
	p := testProject(t, s)
	task := runtimeTask(t, s, p)
	rt := NewRuntimeIntegration(s, "fake")
	q := QueueEntry{ID: task.ID + "_backend", TaskID: task.ID, ProjectID: p.ID, Module: "backend", Status: "running"}
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, moduleQueueKind, q.ID, q) }); err != nil {
		t.Fatal(err)
	}
	return s, task, newEndpointHarness(t, rt, p.ID, task.ID, q.ID)
}
func TestEndpointRecordAcceptsScopedHostAndRejectsConflictingURL(t *testing.T) {
	s, task, invoke := endpointRuntimeFixture(t)
	good := invoke("/api/internal/endpoint/record", `{"endpoints":[{"host":"API.BAIZ.TEST","method":"get","path":"/orders?page=1","source":"gui"}]}`)
	if strings.Contains(good, `"error"`) || strings.Contains(good, "超出项目范围") {
		t.Fatal(good)
	}
	items, sum := catalogOf(t, s, task.ProjectID, "", "", "")
	if sum.Total != 1 || items[0].Host != "api.baiz.test" || items[0].Path != "/orders" {
		t.Fatal(good, items, sum)
	}
	for _, body := range []string{
		`{"endpoints":[{"host":"api.baiz.test","method":"GET","path":"/orders","url":"https://evil.test/orders"}]}`,
		`{"endpoints":[{"host":"api.baiz.test","method":"GET","path":"/orders","scheme":"http"}]}`,
		`{"endpoints":[{"host":"api.baiz.test","method":"GET","path":"/orders","source":"traffic"}]}`,
	} {
		out := invoke("/api/internal/endpoint/record", body)
		if strings.Contains(out, `"recorded"`) {
			t.Fatal("invalid identity or invented traffic accepted", out)
		}
	}
}
func TestEndpointIdentityAndSourceStrength(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	var first EndpointRecord
	err := s.transaction(func(tx *sql.Tx) error {
		var e error
		first, e = upsertEndpointTx(tx, p.ID, EndpointInput{Host: "API.BAIZ.TEST:443", Scheme: "https", Method: "get", Path: "/orders?page=1", Source: "traffic"}, "a", "", "", "")
		if e != nil {
			return e
		}
		next, e := upsertEndpointTx(tx, p.ID, EndpointInput{Host: "api.baiz.test", Scheme: "https", Method: "GET", Path: "/orders?page=2", Source: "gui"}, "b", "", "", "")
		if e == nil && (next.ID != first.ID || next.Source != "traffic" || next.Path != "/orders") {
			t.Fatalf("identity/source lost: %+v", next)
		}
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []EndpointInput{{Host: "api.baiz.test", Method: "GET x", Path: "/"}, {Host: "https://api.baiz.test", Method: "GET"}, {Host: "api.baiz.test", Method: "GET", Path: "//evil.test/x"}, {Host: "api.baiz.test", Method: "GET", Scheme: "file"}} {
		if _, err := normalizeEndpointInput(in); err == nil {
			t.Fatal("invalid identity accepted", in)
		}
	}
}
func TestEndpointLongURLAndInvalidMetadataNeverDropTraffic(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	for _, contentType := range []string{"application/json", strings.Repeat("x", 250)} {
		ex := traffic.Exchange{ID: id("flow"), Method: "GET", Host: "api.baiz.test", Path: "/orders?q=" + strings.Repeat("x", 3000), URL: "https://api.baiz.test/orders?q=" + strings.Repeat("x", 3000), Scheme: "https", State: "completed", Status: 200, ContentType: contentType, StartedAt: now()}
		if err := s.saveTraffic(TrafficCapture{ProjectID: p.ID, TaskID: task.ID, RunID: "root-run"}, ex); err != nil {
			t.Fatal("raw traffic lost", err)
		}
		if err := s.transaction(func(tx *sql.Tx) error {
			var n int
			e := tx.QueryRow("SELECT count(*) FROM traffic WHERE id=?", ex.ID).Scan(&n)
			if n != 1 {
				t.Fatal("missing raw traffic")
			}
			return e
		}); err != nil {
			t.Fatal(err)
		}
	}
	items, sum := catalogOf(t, s, p.ID, "", "", "")
	if sum.Total != 1 || items[0].Path != "/orders" {
		t.Fatal(items, sum)
	}
}
func TestEndpointTestedRequiresMatchingHTTPAndIsTaskScoped(t *testing.T) {
	s, task, invoke := endpointRuntimeFixture(t)
	var orders, other EndpointRecord
	err := s.transaction(func(tx *sql.Tx) error {
		var e error
		orders, e = upsertEndpointTx(tx, task.ProjectID, EndpointInput{Host: "api.baiz.test", Method: "GET", Path: "/orders", Source: "decompile"}, task.ID, "", "", "")
		if e != nil {
			return e
		}
		other, e = upsertEndpointTx(tx, task.ProjectID, EndpointInput{Host: "api.baiz.test", Method: "DELETE", Path: "/never-requested", Source: "decompile"}, task.ID, "", "", "")
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	ex := traffic.Exchange{ID: id("flow"), Method: "GET", Host: "api.baiz.test", Path: "/orders?page=2", URL: "https://api.baiz.test/orders?page=2", Scheme: "https", State: "completed", Status: 200, StartedAt: now(), Request: traffic.Message{Protocol: "HTTP/1.1"}}
	if err = s.saveTraffic(TrafficCapture{ProjectID: task.ProjectID, TaskID: task.ID, RunID: "root-run"}, ex); err != nil {
		t.Fatal(err)
	}
	record := func(ids []string) string {
		body, _ := json.Marshal(map[string]any{"feature": FeatureCoverage{Name: "订单读取", Endpoint: "https://api.baiz.test/orders", Checks: []FeatureCheck{{Category: "authentication", Status: "tested", Detail: "actual GET", EvidenceIDs: []string{ex.ID}}}}, "endpoint_ids": ids})
		return invoke("/api/internal/work/feature_record", string(body))
	}
	record([]string{orders.ID, other.ID})
	_, sum := catalogOf(t, s, task.ProjectID, "", "", "")
	if sum.Tested != 0 {
		t.Fatal("mismatched batch partially stamped", sum)
	}
	out := record([]string{orders.ID})
	if strings.Contains(out, `"error"`) {
		t.Fatal(out)
	}
	_, sum = catalogOf(t, s, task.ProjectID, task.ID, "", "")
	if sum.Tested != 1 {
		t.Fatal(out, sum)
	}
	err = s.transaction(func(tx *sql.Tx) error {
		_, e := upsertEndpointTx(tx, task.ProjectID, EndpointInput{Host: "api.baiz.test", Method: "GET", Path: "/orders"}, "another-task", "", "", "")
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	_, sum = catalogOf(t, s, task.ProjectID, "another-task", "", "")
	if sum.Tested != 0 || sum.Total != 1 {
		t.Fatal("another task inherited tested", sum)
	}
}

func TestEndpointPaginationIsCompleteAndCombinesHostAndQuery(t *testing.T) {
	s, task, invoke := endpointRuntimeFixture(t)
	if err := s.transaction(func(tx *sql.Tx) error {
		for i := 0; i < 507; i++ {
			_, e := upsertEndpointTx(tx, task.ProjectID, EndpointInput{Host: "api.baiz.test", Method: "GET", Path: fmt.Sprintf("/item/%04d", i), Source: "decompile"}, task.ID, "", "", "")
			if e != nil {
				return e
			}
		}
		_, e := upsertEndpointTx(tx, task.ProjectID, EndpointInput{Host: "other.test", Method: "GET", Path: "/item/external"}, task.ID, "", "", "")
		return e
	}); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	offset := 0
	for {
		body, _ := json.Marshal(map[string]any{"scope": "task", "limit": 200, "offset": offset, "host": "api.baiz.test", "q": "/item"})
		out := invoke("/api/internal/endpoint/list", string(body))
		var c EndpointCatalog
		if err := json.Unmarshal([]byte(out), &c); err != nil {
			t.Fatal(out, err)
		}
		if c.Matched != 507 || c.Summary.Total != 507 {
			t.Fatal("scope or count wrong", out)
		}
		for _, r := range c.Items {
			if seen[r.ID] {
				t.Fatal("duplicate page member")
			}
			seen[r.ID] = true
		}
		if c.NextOffset == nil {
			break
		}
		offset = *c.NextOffset
	}
	if len(seen) != 507 {
		t.Fatal("lost endpoints", len(seen))
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		all, summary, e := endpointTaskHandoffTx(tx, task.ProjectID, task.ID)
		if len(all) != 507 || summary.Total != 507 {
			t.Fatal("truncated handoff", len(all), summary)
		}
		return e
	}); err != nil {
		t.Fatal(err)
	}
	out := invoke("/api/internal/endpoint/list", `{"host":"api.baiz.test","q":"nonexistent"}`)
	var c EndpointCatalog
	_ = json.Unmarshal([]byte(out), &c)
	if len(c.Items) != 0 || c.Matched != 0 {
		t.Fatal("host overwrote q", out)
	}
}
func TestEndpointLegacyIdentityMigrationPreservesAliasesAndOriginals(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	if err := s.transaction(func(tx *sql.Tx) error {
		for i, path := range []string{"/orders?page=1", "/orders?page=2"} {
			r := EndpointRecord{ID: fmt.Sprintf("endpoint_old_%d", i), ProjectID: p.ID, Host: "API.BAIZ.TEST", Method: "get", Path: path, Scheme: "https", URL: "https://API.BAIZ.TEST" + path, Source: "traffic", Tasks: []string{fmt.Sprintf("task_%d", i)}, EvidenceIDs: []string{fmt.Sprintf("flow_%d", i)}, FirstSeen: now(), LastSeen: now(), TestedAt: "legacy-time", TestedSource: "feature"}
			if err := insertEndpointRecordTx(tx, r); err != nil {
				return err
			}
		}
		_, err := tx.Exec("DELETE FROM endpoint_registry_meta")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateEndpointIdentity(); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateEndpointIdentity(); err != nil {
		t.Fatal(err)
	}
	items, sum := catalogOf(t, s, p.ID, "", "", "")
	if len(items) != 1 || sum.Tested != 1 || items[0].Path != "/orders" || len(items[0].Tasks) != 2 || len(items[0].EvidenceIDs) != 2 {
		t.Fatal(items, sum)
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		for i := 0; i < 2; i++ {
			r, e := endpointByIDTx(tx, p.ID, fmt.Sprintf("endpoint_old_%d", i))
			if e != nil || r.ID != items[0].ID {
				t.Fatal("old ID lost", r, e)
			}
		}
		var count int
		if e := tx.QueryRow("SELECT count(*) FROM endpoint_aliases WHERE instr(original,'page=')>0").Scan(&count); e != nil {
			return e
		}
		if count != 2 {
			t.Fatal("original rows lost", count)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, sum = catalogOf(t, s, p.ID, "task_0", "", "")
	if sum.Tested != 0 {
		t.Fatal("legacy global stamp granted task proof", sum)
	}
}
func TestEndpointCoverageCriterionRejectsMissingTaskChecks(t *testing.T) {
	h := newHostFixture(t)
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		_, e := upsertEndpointTx(tx, h.t.ProjectID, EndpointInput{Host: "api.baiz.test", Method: "GET", Path: "/orders"}, h.t.ID, "", "", "")
		return e
	}); err != nil {
		t.Fatal(err)
	}
	review := GoalReview{GoalHash: taskGoalHash(h.t), Status: "achieved", Summary: "all checked", Criteria: []GoalCriterion{{Requirement: "接口检查", Status: "met", Detail: "claimed", EvidenceIDs: []string{"command-fixture"}, Kind: "coverage", Outcome: "observed", ImpactCategory: "none", CoverageTarget: "endpoints"}}}
	task, q := h.t, h.q
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return applyGoalReviewTx(tx, &task, &q, h.run, &review, "performed") }); err != nil {
		t.Fatal(err)
	}
	if task.Status == "completed" || !strings.Contains(task.GoalReview.Summary, "端点覆盖缺口") {
		t.Fatal("missing endpoint checks accepted", task.GoalReview)
	}
}

func TestEndpointSchemePathScopeAndPartialBatchRollback(t *testing.T) {
	s, task, invoke := endpointRuntimeFixture(t)
	if err := s.transaction(func(tx *sql.Tx) error {
		p, e := get[Project](tx, "project", task.ProjectID)
		if e != nil {
			return e
		}
		p.Scope = []string{"http://api.baiz.test:8080/allowed"}
		return save(tx, "project", p.ID, p)
	}); err != nil {
		t.Fatal(err)
	}
	out := invoke("/api/internal/endpoint/record", `{"endpoints":[{"host":"api.baiz.test:8080","method":"GET","path":"/allowed/ok"},{"host":"api.baiz.test:8080","method":"GET","path":"/elsewhere"}]}`)
	if !strings.Contains(out, "超出项目范围") {
		t.Fatal(out)
	}
	_, summary := catalogOf(t, s, task.ProjectID, "", "", "")
	if summary.Total != 0 {
		t.Fatal("partial endpoint batch committed")
	}
	out = invoke("/api/internal/endpoint/record", `{"endpoints":[{"host":"api.baiz.test:8080","method":"GET","path":"/allowed/ok"}]}`)
	items, _ := catalogOf(t, s, task.ProjectID, "", "", "")
	if len(items) != 1 || items[0].Scheme != "http" {
		t.Fatal("failed HTTP scope inference", out, items)
	}
}
func TestEndpointClientChecksDoNotGrantServerCoverageAndReceiptsAreIdempotent(t *testing.T) {
	s, task, _ := endpointRuntimeFixture(t)
	var endpoint EndpointRecord
	if err := s.transaction(func(tx *sql.Tx) error {
		var e error
		endpoint, e = upsertEndpointTx(tx, task.ProjectID, EndpointInput{Host: "api.baiz.test", Scheme: "https", Method: "GET", Path: "/orders"}, task.ID, "", "", "")
		if e != nil {
			return e
		}
		_, e = recordEndpointFeatureTx(tx, task, "root-run", FeatureCoverage{ID: "feature-client", Module: "reverse", Checks: []FeatureCheck{{Category: "authentication", Status: "tested"}}}, endpoint.ID)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	_, sum := catalogOf(t, s, task.ProjectID, "", "", "")
	if sum.Tested != 0 {
		t.Fatal("client observation granted server check", sum)
	}
	ex := traffic.Exchange{ID: id("flow"), Method: "GET", Host: "api.baiz.test", Path: "/orders", URL: "https://api.baiz.test/orders", Scheme: "https", State: "completed", Status: 200, StartedAt: now(), Request: traffic.Message{Protocol: "HTTP/1.1"}}
	if err := s.saveTraffic(TrafficCapture{ProjectID: task.ProjectID, TaskID: task.ID, RunID: "root-run"}, ex); err != nil {
		t.Fatal(err)
	}
	feature := FeatureCoverage{Module: "backend", ID: "feature-backend", Checks: []FeatureCheck{{Category: "authentication", Status: "tested", Detail: "observed", EvidenceIDs: []string{ex.ID}}}}
	if err := s.transaction(func(tx *sql.Tx) error {
		for i := 0; i < 2; i++ {
			if _, e := recordEndpointFeatureTx(tx, task, "root-run", feature, endpoint.ID); e != nil {
				return e
			}
		}
		var n int
		if e := tx.QueryRow("SELECT count(*) FROM endpoint_checks WHERE endpoint_id=?", endpoint.ID).Scan(&n); e != nil {
			return e
		}
		if n != 1 {
			t.Fatal("duplicate receipt", n)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
