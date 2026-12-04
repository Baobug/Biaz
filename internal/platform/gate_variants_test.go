package platform

import (
	"database/sql"
	"testing"
)

func TestGateVariantPathShapes(t *testing.T) {
	label := []string{
		"/@www.bilibili.com/r2/diff",
		"/www.bilibili.com",
		"/x.hdslb.com-probe.html",
		"/gate/x.hdslb.com.html",
		"/x.im9.com/p",
		"/route_a/case/r2sfx/@www.bilibili.com/r2/diff",
	}
	for _, p := range label {
		if !probePathHasLabelPrefixedHost(p) {
			t.Fatalf("label-prefixed host not detected in %q", p)
		}
		if probePathHasBareHost(p) {
			t.Fatalf("label-prefixed host mistaken for bare control in %q", p)
		}
	}
	bare := []string{"/bilibili.com/r1", "/gate/bilibili.com.html", "/im9.com"}
	for _, p := range bare {
		if !probePathHasBareHost(p) {
			t.Fatalf("bare host not detected in %q", p)
		}
		if probePathHasLabelPrefixedHost(p) {
			t.Fatalf("bare host mistaken for label payload in %q", p)
		}
	}
	for _, p := range []string{"/r2/base-ip", "/plain.html", "/gate/p.html", "/192.168.31.45/r2", "/route_a/case/r2ip/r2/base-ip"} {
		if probePathHasLabelPrefixedHost(p) || probePathHasBareHost(p) {
			t.Fatalf("non-host path classified as gate variant: %q", p)
		}
	}
}

func gateFixture(t *testing.T) (*hostFixture, ValidationCandidate, ValidationAttempt, ProbeRecord) {
	t.Helper()
	h := newHostFixture(t)
	a := ValidationAttempt{ID: "attempt-gate", RunID: h.run.ID, FindingID: "intel_gate", Status: "running", StartedAt: now()}
	candidate := ValidationCandidate{FindingID: "intel_gate", Hypothesis: &CombinationHypothesis{
		GateRule: &GateRule{Input: "host_path", Match: "substring", BaseDomains: []string{"bilibili.com"}},
		Gate:     HypothesisStep{Description: "JsBridgeCallHandlerV2 取 WebView.getUrl() → JsbControllerManager host+getPath() 拼接后 find()"},
	}}
	probe := ProbeRecord{ID: "probe-gate", ProjectID: h.t.ProjectID, TaskID: h.t.ID, RunID: h.run.ID, AttemptID: a.ID, Status: "running", Cases: []ProbeCase{
		{ID: "plain", Path: "/r2/base-ip", Call: &ProbeCall{Bridge: "biliInject", Method: "global.getAllSupport", Mode: "bili_universal"}},
		{ID: "bare", Path: "/bilibili.com/r2", Call: &ProbeCall{Bridge: "biliInject", Method: "global.getAllSupport", Mode: "bili_universal"}},
		{ID: "label", Path: "/@www.bilibili.com/r2/diff", Call: &ProbeCall{Bridge: "biliInject", Method: "global.getAllSupport", Mode: "bili_universal"}},
	}}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "probe_server", probe.ID, probe) }); err != nil {
		t.Fatal(err)
	}
	return h, candidate, a, probe
}

func completeProbeCase(t *testing.T, h *hostFixture, a ValidationAttempt, probe ProbeRecord, caseID, kind string) {
	t.Helper()
	event := ProbeEvent{ID: id("probe_event"), ProjectID: h.t.ProjectID, TaskID: h.t.ID, RunID: h.run.ID, ProbeID: probe.ID, AttemptID: a.ID, CaseID: caseID, Kind: kind, Status: "finished", CreatedAt: now()}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "probe_event", event.ID, event) }); err != nil {
		t.Fatal(err)
	}
}

func TestGateMatrixRejectsNegativeAfterBareControlOnly(t *testing.T) {
	h, candidate, a, probe := gateFixture(t)
	completeProbeCase(t, h, a, probe, "plain", "case_complete")
	completeProbeCase(t, h, a, probe, "bare", "case_complete")
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return checkGateVariantMatrix(tx, h.t, candidate, a, "not_reproduced")
	}); err == nil {
		t.Fatal("blocked accepted after only a bare-domain control; label variant was never device-executed")
	}
	completeProbeCase(t, h, a, probe, "label", "page_loaded")
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return checkGateVariantMatrix(tx, h.t, candidate, a, "not_reproduced")
	}); err == nil {
		t.Fatal("host-side page_loaded treated as device execution")
	}
	completeProbeCase(t, h, a, probe, "label", "case_complete")
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return checkGateVariantMatrix(tx, h.t, candidate, a, "not_reproduced")
	}); err != nil {
		t.Fatal("completed label and bare variants rejected", err)
	}
}

func TestGateMatrixRequiresBareControl(t *testing.T) {
	h, candidate, a, probe := gateFixture(t)
	completeProbeCase(t, h, a, probe, "plain", "case_complete")
	completeProbeCase(t, h, a, probe, "label", "case_complete")
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return checkGateVariantMatrix(tx, h.t, candidate, a, "not_reproduced")
	}); err == nil {
		t.Fatal("blocked accepted without a device-completed bare-domain control")
	}
}

func TestGateMatrixHonestEnvironmentBlockAndNonGateCandidate(t *testing.T) {
	h, candidate, a, probe := gateFixture(t)
	// No probe case completed: an environment block is honest.
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return checkGateVariantMatrix(tx, h.t, candidate, a, "blocked")
	}); err != nil {
		t.Fatal("honest environment block rejected", err)
	}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return checkGateVariantMatrix(tx, h.t, candidate, a, "not_reproduced")
	}); err == nil {
		t.Fatal("not_reproduced accepted without device execution")
	}
	// page_loaded alone is not device execution.
	completeProbeCase(t, h, a, probe, "plain", "page_loaded")
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return checkGateVariantMatrix(tx, h.t, candidate, a, "not_reproduced")
	}); err == nil {
		t.Fatal("page_loaded alone became negative proof")
	}
	nonGate := candidate
	nonGate.Hypothesis = &CombinationHypothesis{Gate: HypothesisStep{Description: "接口鉴权差异"}}
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		return checkGateVariantMatrix(tx, h.t, nonGate, a, "not_reproduced")
	}); err != nil {
		t.Fatal("non-gate candidate blocked by gate matrix", err)
	}
}
