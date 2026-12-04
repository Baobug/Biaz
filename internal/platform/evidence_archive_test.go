package platform

import (
	"baiz/internal/traffic"
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func confirmedArchiveTask(t *testing.T, s *Store) Task {
	t.Helper()
	task := runtimeTask(t, s, testProject(t, s))
	task.Status = "completed"
	task.Evidence = []Evidence{{ID: "host-proof", Kind: "validation_attempt", Title: "宿主确认", Content: "实际影响", CreatedAt: now()}}
	task.Findings = []Finding{{ID: "finding-proof", Title: "真实影响", Severity: "high", Verdict: "verified_dynamic", EvidenceIDs: []string{"host-proof"}, DynamicValidation: &DynamicValidation{Status: "verified", Detail: "真实观察", EvidenceIDs: []string{"host-proof"}}}}
	if e := s.transaction(func(tx *sql.Tx) error { return save(tx, "task", task.ID, task) }); e != nil {
		t.Fatal(e)
	}
	return task
}

func TestArchivedTrafficSurvivesCleanupAndCannotBeReadThroughAnotherTask(t *testing.T) {
	s := testStore(t)
	task := confirmedArchiveTask(t, s)
	ex := traffic.Exchange{ID: "flow_original", StartedAt: now(), Method: "GET", URL: "https://api.baiz.test/orders", Host: "api.baiz.test", Path: "/orders", Scheme: "https", Status: 200, State: "completed", Request: traffic.Message{Protocol: "HTTP/1.1", Headers: http.Header{"Cookie": []string{"RAW-SYNTHETIC-COOKIE"}}, ReadComplete: true}, Response: traffic.Message{Protocol: "HTTP/1.1", Headers: http.Header{"Content-Type": []string{"application/json"}}, Body: []byte(`{"actual":"RAW-SYNTHETIC-RESPONSE"}`), ReadComplete: true}}
	if e := s.saveTraffic(TrafficCapture{ProjectID: task.ProjectID, TaskID: task.ID, RunID: "run-real"}, ex); e != nil {
		t.Fatal(e)
	}
	task.Findings[0].EvidenceIDs = append(task.Findings[0].EvidenceIDs, ex.ID)
	if e := s.transaction(func(tx *sql.Tx) error { return save(tx, "task", task.ID, task) }); e != nil {
		t.Fatal(e)
	}
	if e := s.freezeConfirmedEvidence(task.ID); e != nil {
		t.Fatal(e)
	}
	if e := s.transaction(func(tx *sql.Tx) error { _, e := tx.Exec("DELETE FROM traffic WHERE id=?", ex.ID); return e }); e != nil {
		t.Fatal(e)
	}
	var archive EvidenceArchive
	s.transaction(func(tx *sql.Tx) error {
		all, e := list[EvidenceArchive](tx, "evidence_archive")
		if e == nil && len(all) > 0 {
			archive = all[0]
		}
		return e
	})
	var blob EvidenceBlob
	for _, i := range archive.Items {
		if i.SourceID == ex.ID && len(i.Blobs) > 0 {
			blob = i.Blobs[0]
		}
	}
	raw, e := s.readEvidenceBlob(blob)
	if e != nil {
		t.Fatal(e)
	}
	var original traffic.Exchange
	if e = json.Unmarshal(raw, &original); e != nil || original.Request.Headers.Get("Cookie") != "RAW-SYNTHETIC-COOKIE" || !strings.Contains(string(original.Response.Body), "RAW-SYNTHETIC-RESPONSE") {
		t.Fatal(original, e)
	}
	mux := http.NewServeMux()
	s.registerEvidenceArchives(mux)
	w := call(mux, "GET", "/api/tasks/other-task/evidence-archives/"+archive.ID+"/blobs/"+blob.SHA256, "")
	if w.Code != 404 {
		t.Fatal("cross-task archive access", w.Code)
	}
	w = call(mux, "GET", "/api/tasks/"+task.ID+"/evidence-archives/"+archive.ID+"/blobs/"+blob.SHA256, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	facts := reportFacts{Detailed: []reportFinding{{ID: task.Findings[0].ID}}}
	root, _ := s.taskDirectory(task)
	if e = s.restoreArchivedReportFacts(task, root, &facts); e != nil {
		t.Fatal(e)
	}
	found := false
	for _, o := range facts.Detailed[0].Observations {
		found = found || strings.Contains(o.Text, "RAW-SYNTHETIC-RESPONSE")
	}
	if !found {
		t.Fatal("archived response not available to report")
	}
}
func TestConfirmedArchiveSurvivesSourceCleanupAndProtectsReferencedBlobs(t *testing.T) {
	s := testStore(t)
	task := confirmedArchiveTask(t, s)
	root, e := s.taskDirectory(task)
	if e != nil {
		t.Fatal(e)
	}
	var pngData bytes.Buffer
	png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 8, 8)))
	raw := pngData.Bytes()
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	path := "evidence/live.png"
	if e = workspaceWrite(root, path, raw); e != nil {
		t.Fatal(e)
	}
	snap := uiObservation{ID: "ui_snapshot_real", TaskID: task.ID, ProjectID: task.ProjectID, RunID: "run-real", Status: "observed", ImagePath: path, ImageSHA256: digest, CreatedAt: now()}
	task.Findings[0].EvidenceIDs = append(task.Findings[0].EvidenceIDs, snap.ID)
	if e = s.transaction(func(tx *sql.Tx) error {
		if e := save(tx, "device_ui_snapshot", snap.ID, snap); e != nil {
			return e
		}
		return save(tx, "task", task.ID, task)
	}); e != nil {
		t.Fatal(e)
	}
	if e = s.freezeConfirmedEvidence(task.ID); e != nil {
		t.Fatal(e)
	}
	os.Remove(filepath.Join(root, path))
	s.transaction(func(tx *sql.Tx) error { _, e := tx.Exec("DELETE FROM records WHERE id=?", snap.ID); return e })
	if e = s.freezeConfirmedEvidence(task.ID); e != nil {
		t.Fatal("cleanup invalidated archive", e)
	}
	var archives []EvidenceArchive
	s.transaction(func(tx *sql.Tx) error {
		var e error
		archives, e = list[EvidenceArchive](tx, "evidence_archive")
		return e
	})
	if len(archives) != 1 {
		t.Fatal("archive was not idempotent after cleanup", archives)
	}
	facts := reportFacts{Detailed: []reportFinding{{ID: task.Findings[0].ID}}}
	if e = s.restoreArchivedReportFacts(task, root, &facts); e != nil || len(facts.Detailed[0].Figures) != 1 {
		t.Fatal(facts, e)
	}
	orphan, e := s.evidenceBlob([]byte("orphan-original"), "test")
	if e != nil {
		t.Fatal(e)
	}
	at := time.Now().Add(-48 * time.Hour)
	for _, h := range []string{digest, orphan.SHA256} {
		os.Chtimes(filepath.Join(s.Root, "evidence-blobs", h), at, at)
	}
	if e = s.collectEvidenceBlobs(time.Now()); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(s.Root, "evidence-blobs", digest)); e != nil {
		t.Fatal("referenced evidence collected", e)
	}
	if _, e = os.Stat(filepath.Join(s.Root, "evidence-blobs", orphan.SHA256)); !os.IsNotExist(e) {
		t.Fatal("orphan not collected", e)
	}
	os.WriteFile(filepath.Join(s.Root, "evidence-blobs", digest), []byte("tampered"), 0600)
	if _, e = s.readEvidenceBlob(EvidenceBlob{SHA256: digest, Bytes: len(raw)}); e == nil {
		t.Fatal("tampered blob accepted")
	}
}
