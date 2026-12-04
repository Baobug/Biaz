package platform

import (
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"baiz/internal/intelmeta"
)

func TestAppSurfaceOriginalRegexRoundTripsAndIsSearchable(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	pattern := `(?<=https://)(?:trusted\.test|内部域名)(?=/)`
	input := IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "filter_rule", Name: "JS 桥调用白名单", Value: pattern, Source: "Gate.java:42", Details: &IntelDetails{AppSurface: &intelmeta.AppSurface{Kind: "filter_rule", State: "declared", Package: "test.app", Handler: "Gate.check", Filter: &intelmeta.FilterRule{Mode: "allowlist", Pattern: pattern, Engine: "Java Pattern", MatchMode: "search", DecodeOrder: []string{"percent decode", "URI parse"}, OnMiss: "deny"}, Inputs: []string{"page origin"}, Outputs: []string{"bridge eligibility"}}}}
	item, err := s.CreateIntelRecord(input)
	if err != nil {
		t.Fatal(err)
	}
	items, err := s.TaskIntelligence(p.ID, task.ID)
	if err != nil || len(items) != 1 || !reflect.DeepEqual(item.Details, items[0].Details) {
		t.Fatal("surface lost", err)
	}
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	for _, q := range []string{"Gate.check", pattern, "bridge eligibility", "Java Pattern"} {
		out, err := rt.listIntelQuery(&intelSession{projectID: p.ID, taskID: task.ID}, intelListQuery{Scope: "task", Query: q, Limit: 50})
		if err != nil || out["total"] != 1 {
			t.Fatal("metadata not searchable", q, out, err)
		}
	}
	current, _ := s.Task(task.ID)
	if len(current.Findings) != 0 {
		t.Fatal("App capability promoted to finding")
	}
}
func TestAppSurfaceEnrichmentPreservesConflictingObservations(t *testing.T) {
	a := &IntelDetails{AppSurface: &intelmeta.AppSurface{Kind: "jsapi", State: "unknown", Bridge: "Native", Name: "readProfile"}}
	if _, changed, conflict := mergeIntelDetails(a, a); changed || conflict {
		t.Fatal("identical unknown observation falsely counted as progress")
	}
	b := &IntelDetails{AppSurface: &intelmeta.AppSurface{Kind: "jsapi", State: "declared", Signature: "readProfile(args, callback)"}}
	merged, changed, conflict := mergeIntelDetails(a, b)
	if conflict || !changed || merged.AppSurface.Bridge != "Native" || merged.AppSurface.Signature == "" {
		t.Fatal(merged, changed, conflict)
	}
	if a.AppSurface.State != "unknown" || a.AppSurface.Signature != "" {
		t.Fatal("merge mutated original")
	}
	b.AppSurface.Bridge = "DifferentBridge"
	if _, _, conflict = mergeIntelDetails(a, b); !conflict {
		t.Fatal("conflicting bridge overwritten")
	}
	original := IntelInput{Details: a}
	record, err := preserveSubmittedSurface(original, IntelInput{})
	if err != nil || record.Details.AppSurface.Name != "readProfile" {
		t.Fatal("recorder dropped submitted fields", err)
	}
	if _, err = preserveSubmittedSurface(original, IntelInput{Details: b}); err == nil {
		t.Fatal("recorder rewrote source observation")
	}
}
func TestAppSurfaceReferencesHealWithoutLosingObservation(t *testing.T) {
	s := testStore(t)
	p := testProject(t, s)
	task := testTask(t, s, p, "backend")
	seed, err := s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "app_permission", Value: "android.permission.INTERNET", Source: "AndroidManifest.xml"})
	if err != nil {
		t.Fatal(err)
	}
	var endpoint EndpointRecord
	if err = s.transaction(func(tx *sql.Tx) error {
		var e error
		endpoint, e = upsertEndpointTx(tx, p.ID, EndpointInput{Host: "api.baiz.test", Method: "GET", Path: "/orders"}, task.ID, "", "", "")
		return e
	}); err != nil {
		t.Fatal(err)
	}
	item, err := s.CreateIntelRecord(IntelInput{ProjectID: p.ID, TaskID: task.ID, Type: "jsapi", Value: "Native.readProfile", Source: "Bridge.java:8", Details: &IntelDetails{AppSurface: &intelmeta.AppSurface{Kind: "jsapi", Name: "readProfile", RelatedIntelIDs: []string{seed.ID, "intel_foreign"}, EndpointIDs: []string{endpoint.ID, "endpoint_foreign"}, EvidenceIDs: []string{"evidence_foreign"}}}})
	if err != nil {
		t.Fatal(err)
	}
	surface := item.Details.AppSurface
	if !reflect.DeepEqual(surface.RelatedIntelIDs, []string{seed.ID}) || !reflect.DeepEqual(surface.EndpointIDs, []string{endpoint.ID}) || len(surface.EvidenceIDs) != 0 || !strings.Contains(item.Notes, "自愈") {
		t.Fatal("invalid references retained or observation lost", item)
	}
	if surface.Name != "readProfile" {
		t.Fatal("healing discarded fact")
	}
}
func TestAppSurfaceEnumsAndPromptBoundaries(t *testing.T) {
	for _, surface := range []*intelmeta.AppSurface{{Kind: "vulnerability"}, {Kind: "permission", GrantState: "assumed"}, {Kind: "jsapi", State: "exploitable"}, {Kind: "filter_rule", Filter: &intelmeta.FilterRule{MatchMode: "guess"}}} {
		if err := validateIntelDetails(&IntelDetails{AppSurface: surface}); err == nil {
			t.Fatal("invalid semantics accepted", surface)
		}
	}
	text := intelDetailsPolicy()
	for _, term := range []string{"app_surface", "grant_state", "decode_order", "evaluation_order", "related_intel_ids", "Manifest 声明权限不等于", "intel_submit"} {
		if !strings.Contains(text, term) {
			t.Fatal("missing role recording contract", term)
		}
	}
}
