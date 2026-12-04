package platform

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"baiz/internal/traffic"
)

func TestScopedDownloadsAndPacketLengths(t *testing.T) {
	store := testStore(t)
	first := testProject(t, store)
	other := testProject(t, store)
	packet := make([]byte, 4096)
	packet[0] = 0x45
	body, _ := json.Marshal(map[string]any{"bytes": 5000, "body_base64": packet})
	for _, project := range []Project{first, other} {
		task := testTask(t, store, project, "backend")
		capture := TrafficCapture{ProjectID: project.ID, TaskID: task.ID, RunID: "run-1"}
		if err := store.saveTraffic(capture, traffic.Exchange{ID: id("flow"), Method: "PACKET", Source: "device_packet", StartedAt: "2026-01-01T00:00:00.123456Z", Request: traffic.Message{Body: body}}); err != nil {
			t.Fatal(err)
		}
		for _, summary := range []string{"first-export-entry", "second-export-entry"} {
			if err := store.recordOperation(OperationAudit{ID: id("audit"), ProjectID: project.ID, Summary: summary, Actor: "user", Status: "success"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	mux := http.NewServeMux()
	store.registerOperationAudit(mux)
	store.registerTrafficRoutes(mux)
	get := func(url string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, httptest.NewRequest("GET", url, nil))
		return res
	}
	audit := get("/api/audit/logs?export=jsonl&limit=1&offset=1&q=export-entry&project_id=" + first.ID)
	if audit.Code != 200 || bytes.Count(audit.Body.Bytes(), []byte("\n")) != 2 || bytes.Contains(audit.Body.Bytes(), []byte(other.ID)) {
		t.Fatalf("audit %d %s", audit.Code, audit.Body)
	}
	index := get("/api/traffic/export?format=jsonl&project_id=" + first.ID)
	if index.Code != 200 || !bytes.Contains(index.Body.Bytes(), []byte(first.ID)) || bytes.Contains(index.Body.Bytes(), []byte(other.ID)) {
		t.Fatalf("index %d %s", index.Code, index.Body)
	}
	result := get("/api/traffic/export?format=pcap&project_id=" + first.ID)
	raw := result.Body.Bytes()
	if result.Code != 200 || len(raw) != 40+len(packet) || binary.LittleEndian.Uint32(raw[20:]) != 101 || binary.LittleEndian.Uint32(raw[28:]) != 123456 || binary.LittleEndian.Uint32(raw[32:]) != 4096 || binary.LittleEndian.Uint32(raw[36:]) != 5000 || !bytes.Equal(raw[40:], packet) {
		t.Fatalf("pcap status=%d length=%d", result.Code, len(raw))
	}
	if get("/api/traffic/export?format=pcap").Code != 400 || get("/api/traffic/export?format=pcap&project_id="+first.ID+"&run_id=another").Code != 404 {
		t.Fatal("empty scope returned a misleading download")
	}
}

func TestClosureDoesNotRewriteDispatchOrInventCoverage(t *testing.T) {
	task := Task{Status: "blocked", Mode: "native", EndedAt: now(), Validation: &ValidationStage{Status: "blocked"}, Nodes: []Node{{Kind: "analysis", Status: "pending"}, {Kind: "dynamic", Module: validationModule, Status: "pending"}, {Kind: "report", Status: "pending"}}, ReportFiles: []TaskReportFile{{Module: "host", Path: "artifact.md", Status: "host_assembled", Partial: true}}}
	for index := range 9 {
		state := "not_reproduced"
		if index >= 5 {
			state = "blocked"
		}
		task.Validation.Candidates = append(task.Validation.Candidates, ValidationCandidate{Status: state})
	}
	snapshot := closureSnapshot(task)
	counts := snapshot["candidate_status_counts"].(map[string]int)
	nodes := snapshot["nodes"].([]Node)
	if counts["blocked"] != 4 || counts["not_reproduced"] != 5 || len(validationPendingWork(task)) != 0 || snapshot["coverage_registered"] != false || nodes[0].Status != "unrecorded" || nodes[1].Status != "blocked" || nodes[2].Status != "completed" || task.Nodes[2].Status != "pending" {
		t.Fatal(snapshot)
	}
	task.Status = "waiting_user"
	presentClosure(&task)
	if task.Nodes[1].Status != "pending" {
		t.Fatal("resumable task was finalized")
	}
}
