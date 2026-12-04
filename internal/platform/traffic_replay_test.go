package platform

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"baiz/internal/traffic"
)

func replayFixture(t *testing.T, s *Store, target string) (Task, TrafficDetail) {
	t.Helper()
	p := testProject(t, s)
	task := runtimeTask(t, s, p)
	off := false
	task.Runtime.Selection.GuardEnabled = &off
	task.Runtime.Selection.Network = true
	task.Status = "completed"
	task.Report = "# 本地合成报告\n"
	if err := s.transaction(func(tx *sql.Tx) error {
		p.Scope = []string{target}
		if err := save(tx, "project", p.ID, p); err != nil {
			return err
		}
		return save(tx, "task", task.ID, task)
	}); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(target)
	body := []byte(`{"owner":"self"}`)
	message := func(raw []byte) traffic.Message {
		return traffic.Message{Protocol: "HTTP/1.1", Headers: http.Header{}, Body: raw, Bytes: int64(len(raw)), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), ReadComplete: true}
	}
	request := message(body)
	request.Headers = http.Header{"Authorization": {"Bearer synthetic-target-token"}, "Cookie": {"account=A"}, "Content-Type": {"application/json"}, "Host": {u.Host}}
	response := message([]byte(`{"baseline":true}`))
	response.Headers = http.Header{"Set-Cookie": {"one=1", "two=2"}}
	flow := traffic.Exchange{ID: id("flow"), Method: "POST", URL: target, Host: u.Host, Path: u.RequestURI(), Scheme: u.Scheme, Source: "device", State: "completed", Status: 200, StartedAt: now(), Request: request, Response: response}
	capture := TrafficCapture{ID: id("capture"), ProjectID: task.ProjectID, TaskID: task.ID, RunID: "original-run", Module: "backend"}
	if err := s.saveTraffic(capture, flow); err != nil {
		t.Fatal(err)
	}
	detail, err := s.trafficDetail(task.ProjectID, task.ID, flow.ID)
	if err != nil {
		t.Fatal(err)
	}
	return task, detail
}
func TestTrafficReplaySendsEditedRequestOnceAndRetainsOriginal(t *testing.T) {
	var count atomic.Int32
	var gotBody, gotToken string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		gotToken = r.Header.Get("Authorization")
		w.Header().Add("Set-Cookie", "a=1")
		w.Header().Add("Set-Cookie", "b=2")
		w.WriteHeader(201)
		io.WriteString(w, `{"replayed":true}`)
	}))
	defer origin.Close()
	s := testStore(t)
	task, original := replayFixture(t, s, origin.URL+"/items")
	rt := NewRuntimeIntegration(s, "fake")
	body := base64.StdEncoding.EncodeToString([]byte(`{"owner":"own-test-B"}`))
	result, err := rt.replayTraffic(context.Background(), original.ID, TrafficReplayInput{ProjectID: task.ProjectID, TaskID: task.ID, BodyBase64: &body}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if count.Load() != 1 || gotBody != `{"owner":"own-test-B"}` || gotToken != "Bearer synthetic-target-token" {
		t.Fatal("request changed or duplicated", count.Load(), gotBody, gotToken)
	}
	if result.ID == original.ID || result.ReplayOf != original.ID || result.Source != "replay" || result.Status != 201 || len(result.Response.Headers.Values("Set-Cookie")) != 2 {
		t.Fatal("replay trace missing", result.TrafficEntry)
	}
	unchanged, _ := s.trafficDetail(task.ProjectID, task.ID, original.ID)
	if string(unchanged.Request.Body) != string(original.Request.Body) || unchanged.Status != 200 {
		t.Fatal("original overwritten")
	}
	if !completeReplayRequest(result) || !result.Response.ReadComplete {
		t.Fatal("replay not fully captured")
	}
}
func TestTrafficReplayNeverFollowsRedirectsAndRejectsUntrustedTargets(t *testing.T) {
	var redirected atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/landing" {
			redirected.Add(1)
		}
		http.Redirect(w, r, "/landing", 302)
	}))
	defer origin.Close()
	s := testStore(t)
	task, original := replayFixture(t, s, origin.URL+"/jump")
	rt := NewRuntimeIntegration(s, "fake")
	result, err := rt.replayTraffic(context.Background(), original.ID, TrafficReplayInput{ProjectID: task.ProjectID}, nil)
	if err != nil || result.Status != 302 || redirected.Load() != 0 {
		t.Fatal("followed redirect", result.Status, redirected.Load(), err)
	}
	changed := "https://outside.example.test/x"
	if _, err = rt.replayTraffic(context.Background(), original.ID, TrafficReplayInput{ProjectID: task.ProjectID, URL: &changed}, nil); err == nil {
		t.Fatal("scope bypass")
	}
	rt.intelURL = origin.URL
	if _, err = rt.replayTraffic(context.Background(), original.ID, TrafficReplayInput{ProjectID: task.ProjectID}, nil); err == nil {
		t.Fatal("control endpoint replayed")
	}
	if _, err = rt.replayTraffic(context.Background(), original.ID, TrafficReplayInput{ProjectID: task.ProjectID, TaskID: "foreign-task"}, nil); err == nil {
		t.Fatal("cross-task replay")
	}
}
func TestReplayRejectsIncompleteBodiesAndSmugglingFields(t *testing.T) {
	s := testStore(t)
	_, d := replayFixture(t, s, "https://api.baiz.test/items")
	modified := d
	modified.Request.Truncated = true
	if _, err := replayRequest(context.Background(), modified, TrafficReplayInput{}); err == nil {
		t.Fatal("truncated replay")
	}
	modified = d
	modified.Request.ReadComplete = false
	if _, err := replayRequest(context.Background(), modified, TrafficReplayInput{}); err == nil {
		t.Fatal("incomplete replay")
	}
	modified = d
	modified.Request.SHA256 = "unknown"
	if _, err := replayRequest(context.Background(), modified, TrafficReplayInput{}); err == nil {
		t.Fatal("unverified bytes")
	}
	header := http.Header{"Host": {"other.test"}}
	if _, err := replayRequest(context.Background(), d, TrafficReplayInput{Headers: &header}); err == nil {
		t.Fatal("Host mismatch")
	}
	header = http.Header{"X-Test": {"value\r\nInjected: yes"}}
	if _, err := replayRequest(context.Background(), d, TrafficReplayInput{Headers: &header}); err == nil {
		t.Fatal("Header injection")
	}
	header = http.Header{"Content-Length": {"999"}, "Transfer-Encoding": {"chunked"}, "Connection": {"X-Remove"}, "X-Remove": {"yes"}, "Proxy-Authorization": {"secret"}}
	req, err := replayRequest(context.Background(), d, TrafficReplayInput{Headers: &header})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"Content-Length", "Transfer-Encoding", "Connection", "X-Remove", "Proxy-Authorization"} {
		if req.Header.Get(key) != "" {
			t.Fatal("framing/auth retained", key)
		}
	}
}
func TestReportTrafficPreservesFullBodyCookiesAndBinary(t *testing.T) {
	s := testStore(t)
	task, d := replayFixture(t, s, "https://api.baiz.test/items")
	// Body exceeds the AI tool's first window; reports must read the store directly.
	full := strings.Repeat("完整正文", 5000) + " END-OF-CAPTURE ``` end"
	raw := traffic.Exchange{ID: id("flow"), Source: "agent", Method: "GET", URL: d.URL, Scheme: "https", Host: d.Host, Path: d.Path, Status: 200, State: "completed", StartedAt: now(), Request: d.Request.Message, Response: traffic.Message{Protocol: "HTTP/2.0", Headers: http.Header{"Set-Cookie": {"raw=one", "raw=two"}}, Body: []byte(full), Bytes: int64(len(full)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(full))), ReadComplete: true}}
	capture := TrafficCapture{ID: "c", ProjectID: task.ProjectID, TaskID: task.ID, RunID: "report-run", Module: "backend"}
	if err := s.saveTraffic(capture, raw); err != nil {
		t.Fatal(err)
	}
	updated, err := s.attachTraffic(task.ProjectID, task.ID, raw.ID, "自有对象差分")
	if err != nil {
		t.Fatal(err)
	}
	report, err := s.reportWithTraffic(updated)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"完整请求", "完整响应", full, "Set-Cookie: raw=one", "Set-Cookie: raw=two", "Authorization: Bearer synthetic-target-token", "Cookie: account=A", "查看与重放此报文", "````http"} {
		if !strings.Contains(report, text) {
			t.Fatal("packet content lost", text[:min(len(text), 90)])
		}
	}
	file, err := os.ReadFile(filepath.Join(task.WorkDirectory, "artifacts", "report.md"))
	if err != nil || !strings.Contains(string(file), full) {
		t.Fatal("disk report missing full packets", err)
	}
	raw.Response.Body = []byte{0, 255, 1}
	raw.Response.Bytes = 3
	raw.ID = id("flow")
	if err = s.saveTraffic(capture, raw); err != nil {
		t.Fatal(err)
	}
	binary, _ := s.trafficDetail(task.ProjectID, task.ID, raw.ID)
	if !strings.Contains(reportPacket(binary, false), "AP8B") {
		t.Fatal("binary content lost")
	}
	h := testHandler(t, s)
	if response := call(h, "GET", "/api/tasks/"+task.ID+"/report", ""); response.Code != 200 || !strings.Contains(response.Body.String(), full) {
		t.Fatal("download lacks packets", response.Code)
	}
	serialized, _ := json.Marshal(updated)
	if strings.Contains(string(serialized), full) {
		t.Fatal("full bodies inflated task/state JSON")
	}
}

func TestReplayNetworkAndGuardCannotBeBypassed(t *testing.T) {
	var calls atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer origin.Close()
	s := testStore(t)
	task, d := replayFixture(t, s, origin.URL+"/items")
	rt := NewRuntimeIntegration(s, "fake")
	task.Runtime.Selection.Network = false
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "task", task.ID, task) }); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.replayTraffic(context.Background(), d.ID, TrafficReplayInput{ProjectID: task.ProjectID}, nil); err == nil {
		t.Fatal("network disabled was ignored")
	}
	task.Runtime.Selection.Network = true
	on := true
	task.Runtime.Selection.GuardEnabled = &on
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, "task", task.ID, task) }); err != nil {
		t.Fatal(err)
	}
	method := "DELETE"
	if _, err := rt.replayTraffic(context.Background(), d.ID, TrafficReplayInput{ProjectID: task.ProjectID, Method: &method}, nil); err == nil {
		t.Fatal("delete bypassed guard")
	}
	if calls.Load() != 0 {
		t.Fatal("blocked request reached target", calls.Load())
	}
}

func TestReplaySerializesRequestsAndProtectsProjectDeletion(t *testing.T) {
	ready, release := make(chan struct{}), make(chan struct{})
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(ready); <-release; io.WriteString(w, "ok") }))
	defer origin.Close()
	s := testStore(t)
	task, d := replayFixture(t, s, origin.URL+"/items")
	rt := NewRuntimeIntegration(s, "fake")
	done := make(chan error, 1)
	go func() {
		_, err := rt.replayTraffic(context.Background(), d.ID, TrafficReplayInput{ProjectID: task.ProjectID}, nil)
		done <- err
	}()
	<-ready
	_, secondErr := rt.replayTraffic(context.Background(), d.ID, TrafficReplayInput{ProjectID: task.ProjectID}, nil)
	deleteErr := s.DeleteProject(task.ProjectID)
	_, directoryErr := s.SetWorkDirectory(t.TempDir())
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if secondErr == nil || deleteErr == nil || directoryErr == nil {
		t.Fatal("replay lease ignored", secondErr, deleteErr, directoryErr)
	}
	if _, err := s.SetWorkDirectory(t.TempDir()); err != nil {
		t.Fatal("replay lease leaked", err)
	}
}

func TestAgentReplayAndReportToolsUseCurrentSessionAndRevoke(t *testing.T) {
	var count atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		io.WriteString(w, strings.Repeat("x", 20000))
	}))
	defer origin.Close()
	s := testStore(t)
	task, d := replayFixture(t, s, origin.URL+"/items")
	rt := NewRuntimeIntegration(s, "fake")
	q := QueueEntry{ID: task.ID + "_backend", TaskID: task.ID, ProjectID: task.ProjectID, Module: "backend", Status: "completed"}
	if err := s.transaction(func(tx *sql.Tx) error { return save(tx, moduleQueueKind, q.ID, q) }); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	token, session := rt.issueIntelSession(task.ProjectID, task.ID, q.ID, "root-run", newSecretSet())
	if token == "" || session == nil {
		t.Fatal("session not initialized")
	}
	defer rt.revokeIntelSession(session)
	invoke := func(path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest("POST", path, strings.NewReader(body))
		request.RemoteAddr = "127.0.0.1:12345"
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		return response
	}
	response := invoke("/api/internal/traffic/replay", `{"id":"`+d.ID+`","project_id":"spoofed","task_id":"spoofed"}`)
	if response.Code != 201 {
		t.Fatal(response.Code, response.Body)
	}
	var value struct {
		ID       string
		Entry    TrafficEntry
		Response struct {
			HasMore       bool `json:"has_more"`
			ReturnedBytes int  `json:"returned_bytes"`
		}
	}
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	if value.Entry.TaskID != task.ID || value.Entry.ReplayActor != "ai" || value.Entry.RunID != "root-run" || !value.Response.HasMore || value.Response.ReturnedBytes != 16384 {
		t.Fatal("session scope or paging lost", value)
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		valid, err := hasPlaintextWorkRef(tx, task.ID, "root-run", []string{value.ID})
		if err != nil {
			return err
		}
		if !valid {
			t.Fatal("replay excluded from current-run validation evidence")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	attached := invoke("/api/internal/traffic/attach", `{"id":"`+value.ID+`","note":"baseline comparison"}`)
	if attached.Code != 200 {
		t.Fatal(attached.Code, attached.Body)
	}
	task, err := s.Task(task.ID)
	if err != nil || len(task.ReportTraffic) != 1 || task.ReportTraffic[0].ID != value.ID {
		t.Fatal("host reference missing", err)
	}
	rt.revokeIntelSession(session)
	response = invoke("/api/internal/traffic/replay", `{"id":"`+d.ID+`"}`)
	if response.Code != 401 || count.Load() != 1 {
		t.Fatal("revoked session sent another request", response.Code, count.Load())
	}
}
