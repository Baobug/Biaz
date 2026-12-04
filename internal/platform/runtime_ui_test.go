package platform

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"baiz/internal/agent"
	"baiz/internal/device"
)

type uiFixtureRunner struct {
	request          device.UIRequest
	calls, mutations int
	changed          bool
}

func TestUIInterruptedActionsRemainUncertainAndAreDeletedWithTheirTask(t *testing.T) {
	directory := t.TempDir()
	s, err := Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	task := testTask(t, s, testProject(t, s), "backend")
	if err = s.transaction(func(tx *sql.Tx) error {
		if err := save(tx, "device_ui_action", "interrupted-ui", uiAction{ID: "interrupted-ui", TaskID: task.ID, ProjectID: task.ProjectID, RunID: "old-run", Status: "running"}); err != nil {
			return err
		}
		return save(tx, "device_ui_snapshot", "old-snapshot", uiObservation{ID: "old-snapshot", TaskID: task.ID, ProjectID: task.ProjectID, RunID: "old-run", Status: "observed"})
	}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.transaction(func(tx *sql.Tx) error {
		operation, err := get[uiAction](tx, "device_ui_action", "interrupted-ui")
		if err != nil {
			return err
		}
		if operation.Status != "uncertain" || operation.FinishedAt == "" || operation.Error == "" {
			t.Fatal("interrupted action may be replayed", operation)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteTask(task.ID); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err = s.db.QueryRow(`SELECT count(*) FROM records WHERE kind IN ('device_ui_action','device_ui_snapshot') AND json_extract(body,'$.task_id')=?`, task.ID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatal("orphan GUI evidence remained", remaining, err)
	}
}

func TestUIInputIsPreservedInNativeAndHTTPAudit(t *testing.T) {
	s, rt, d, _, mux, token := runtimeUIFixture(t)
	secret := "synthetic-gui-input-value"
	raw, _ := json.Marshal(map[string]any{"request_id": "input-1", "action": "input", "text": secret})
	if err := rt.recordNativeOperation(d.t, d.run, agent.OperationObservation{ID: "ui-input", Type: "mcpToolCall", Phase: "started", Tool: "device_ui_action", Arguments: raw}, newSecretSet()); err != nil {
		t.Fatal(err)
	}
	w := intelRequest(t, s.auditHTTP(mux), "127.0.0.1:99", token, "/api/internal/device-ui/action", map[string]any{"request_id": "input-invalid", "action": "input", "text": secret})
	if w.Code == 200 {
		t.Fatal("input without snapshot accepted")
	}
	var body string
	if err := s.db.QueryRow(`SELECT coalesce(group_concat(body),'') FROM operation_audit`).Scan(&body); err != nil || !strings.Contains(body, secret) || !strings.Contains(body, "input_chars") {
		t.Fatal("GUI input value missing from audit", err)
	}
}

func (f *uiFixtureRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	command := strings.Join(args[2:], " ")
	if command == "get-state" {
		return []byte("device"), nil
	}
	if command == "shell getprop ro.kernel.qemu" {
		return []byte("1"), nil
	}
	if command == "shell pm path com.baiz.capture" {
		return []byte("package:/data/app/baiz/base.apk"), nil
	}
	if strings.HasPrefix(command, "shell pidof baiz-ui-") {
		return nil, nil
	}
	if strings.HasPrefix(command, "shell CLASSPATH=") {
		f.calls++
		raw, err := base64.RawURLEncoding.DecodeString(args[len(args)-1])
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &f.request); err != nil {
			return nil, err
		}
		if f.request.Action != "observe" && !f.changed {
			f.mutations++
		}
		result := device.UIResult{OK: true, TargetPackage: f.request.Package, Package: f.request.Package, Bounds: [4]int{0, 0, 100, 200}, Fingerprint: strings.Repeat("b", 64), Nodes: []device.UINode{{Path: "0/1", Fingerprint: strings.Repeat("a", 64), Package: f.request.Package, Class: "android.widget.Button", Description: "test_button", Text: "测试按钮", Enabled: true, Clickable: true, CenterX: 500, CenterY: 400}}}
		if f.request.Action != "observe" {
			result.ActionDelivered = true
			result.Nodes[0].Text = "操作后界面"
			if f.changed {
				result.OK = false
				result.ActionDelivered = false
				result.Error = "stale_node_refresh_required"
			}
		}
		raw, err = json.Marshal(map[string]any{"nonce": f.request.Nonce, "result": result})
		return append([]byte("baiz_payload="), raw...), err
	}
	return nil, fmt.Errorf("unexpected UI fixture command: %s", command)
}

func runtimeUIFixture(t *testing.T) (*Store, *RuntimeIntegration, *runtimeDevice, *uiFixtureRunner, *http.ServeMux, string) {
	t.Helper()
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	if _, err := s.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	directory, err := s.taskDirectory(task)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	runner := &uiFixtureRunner{}
	di, err := NewDeviceIntegration(s, "fake-adb", "", device.Options{Runner: runner, Resolver: func(_, configured string) (string, error) { return configured, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = di.Close() })
	lab, err := di.manager.AcquireLab(context.Background(), p.DeviceSerial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lab.Close)
	rt := NewRuntimeIntegration(s, "fake")
	t.Cleanup(rt.Close)
	mux := http.NewServeMux()
	rt.RegisterIntelRoutes(mux, "127.0.0.1:39190")
	run := RuntimeRun{ID: "ui-fixture-run", TaskID: task.ID, ProjectID: task.ProjectID}
	d := &runtimeDevice{rt: rt, t: task, run: run, lab: lab, ctx: context.Background(), state: DeviceCaptureState{UI: "ready", Status: "ready", Package: "com.baiz.fixture"}}
	token, session := rt.issueIntelSession(p.ID, task.ID, task.ID+"_backend", run.ID, newSecretSet())
	session.device = d
	session.context = d.ctx
	t.Cleanup(func() { rt.revokeIntelSession(session) })
	return s, rt, d, runner, mux, token
}

func TestUIActionsAreTaskScopedIdempotentAndProduceUsableEvidence(t *testing.T) {
	s, _, d, runner, mux, token := runtimeUIFixture(t)
	observe := intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/observe", map[string]any{"screenshot": false})
	if observe.Code != 200 {
		t.Fatal(observe.Code, observe.Body)
	}
	var snapshot map[string]any
	json.Unmarshal(observe.Body.Bytes(), &snapshot)
	args := map[string]any{"request_id": "click-once", "action": "tap", "snapshot_id": snapshot["snapshot_id"], "node_id": "n0", "screenshot": false}
	first := intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/action", args)
	if first.Code != 200 || runner.mutations != 1 {
		t.Fatal(first.Code, first.Body, runner.mutations)
	}
	var result struct {
		Operation uiAction `json:"operation"`
	}
	json.Unmarshal(first.Body.Bytes(), &result)
	if result.Operation.BeforePackage != runner.request.Package {
		t.Fatal("pre-action package was not persisted", result.Operation.BeforePackage, runner.request.Package)
	}
	if result.Operation.Status != "completed" || result.Operation.AfterID == "" {
		t.Fatal(first.Body)
	}
	second := intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/action", args)
	if second.Code != 200 || runner.mutations != 1 || runner.calls != 2 {
		t.Fatal("action was replayed", second.Code, runner.mutations, runner.calls)
	}
	args["action"] = "back"
	if w := intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/action", args); w.Code != 409 {
		t.Fatal("request ID collision accepted", w.Code, w.Body)
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		if err := checkWorkRefs(tx, d.t, d.run.ID, "", []string{result.Operation.ID, result.Operation.AfterID}, true); err != nil {
			return err
		}
		if err := checkWorkRefs(tx, d.t, "other-run", "", []string{result.Operation.ID}, true); err == nil {
			t.Fatal("cross-run UI evidence accepted")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if w := intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/observe", map[string]any{"serial": "emulator-other"}); w.Code != 400 {
		t.Fatal("caller supplied device accepted", w.Code)
	}
}

func TestUIAllowsControlledBrowserAndProbeDeliveryURLs(t *testing.T) {
	s, rt, d, runner, mux, token := runtimeUIFixture(t)
	caseURL := "http://127.0.0.1:15555/route_fixture/case/delivery/www.bilibili.com/index.html"
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.CreateTemp(t.TempDir(), "probe-*.log")
	if err != nil {
		t.Fatal(err)
	}
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	probe := &probeServer{rt: rt, record: ProbeRecord{ID: "probe_fixture", ProjectID: d.t.ProjectID, TaskID: d.t.ID, RunID: d.run.ID, Status: "running", Listen: "loopback", URL: "http://127.0.0.1:15555/route_fixture/page", Cases: []ProbeCase{{ID: "delivery", Path: "/www.bilibili.com/index.html", URL: caseURL}}}, listener: listener, log: log, nonces: map[string]string{}, seen: map[string]bool{}, cancel: cancel, lastActivity: time.Now()}
	rt.probeMu.Lock()
	if rt.probes == nil {
		rt.probes = map[string]*probeServer{}
	}
	rt.probes[probe.record.ID] = probe
	rt.probeMu.Unlock()
	t.Cleanup(probe.Close)

	observe := intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/observe", map[string]any{"package": "com.android.chrome", "screenshot": false})
	if observe.Code != 200 || runner.request.Package != "com.android.chrome" {
		t.Fatal(observe.Code, observe.Body, runner.request.Package)
	}
	other := intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/observe", map[string]any{"package": "com.example.unrelated"})
	if other.Code != 400 {
		t.Fatal("unrelated package accepted", other.Code, other.Body)
	}
	open := intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/action", map[string]any{"request_id": "deliver-open", "package": "com.android.chrome", "action": "open_url", "url": caseURL, "screenshot": false})
	if open.Code != 200 || runner.request.Action != "open_url" || runner.request.URL != caseURL || runner.request.Package != "com.android.chrome" {
		t.Fatal(open.Code, open.Body, runner.request)
	}
	var result struct {
		Operation uiAction `json:"operation"`
	}
	json.Unmarshal(open.Body.Bytes(), &result)
	if result.Operation.TargetPackage != "com.android.chrome" || result.Operation.ProbeID != "probe_fixture" || result.Operation.AfterID == "" {
		t.Fatal(result.Operation)
	}
	for _, bad := range []map[string]any{
		{"request_id": "deliver-query", "package": "com.android.chrome", "action": "open_url", "url": caseURL + "?x=1"},
		{"request_id": "deliver-page", "package": "com.android.chrome", "action": "open_url", "url": "http://127.0.0.1:15555/route_fixture/page"},
		{"request_id": "deliver-app", "package": "com.baiz.fixture", "action": "open_url", "url": caseURL},
		{"request_id": "deliver-other", "package": "com.example.unrelated", "action": "open_url", "url": caseURL},
	} {
		if w := intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/action", bad); w.Code != 400 {
			t.Fatal("invalid open_url accepted", bad, w.Code, w.Body)
		}
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		if checkWorkRefs(tx, d.t, d.run.ID, "", []string{result.Operation.ID}, true) != nil {
			t.Fatal("open_url evidence is not attributable to the run")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUIRejectsInactiveTaskAndKeepsUncertainActionsFromReplaying(t *testing.T) {
	s, _, d, runner, mux, token := runtimeUIFixture(t)
	w := intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/observe", map[string]any{"screenshot": false})
	var snapshot map[string]any
	json.Unmarshal(w.Body.Bytes(), &snapshot)
	runner.changed = true
	args := map[string]any{"request_id": "stale-click", "action": "tap", "snapshot_id": snapshot["snapshot_id"], "node_id": "n0", "screenshot": false}
	for i := 0; i < 2; i++ {
		w = intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/action", args)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"uncertain"`) {
			t.Fatal(w.Code, w.Body)
		}
	}
	if runner.calls != 2 || runner.mutations != 0 {
		t.Fatal("uncertain action replayed", runner.calls, runner.mutations)
	}
	mutateTask(t, s, d.t.ID, func(task *Task) { task.Status = "paused" })
	w = intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/observe", map[string]any{"screenshot": false})
	if w.Code != 409 || runner.calls != 2 {
		t.Fatal("paused task controlled device", w.Code, runner.calls)
	}
}

func TestUIEvidenceDoesNotFollowWorkspaceSymlinks(t *testing.T) {
	_, _, d, _, mux, token := runtimeUIFixture(t)
	workspace, err := d.rt.store.taskDirectory(d.t)
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err = os.RemoveAll(filepath.Join(workspace, "evidence")); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, filepath.Join(workspace, "evidence")); err != nil {
		t.Fatal(err)
	}
	w := intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/observe", map[string]any{"screenshot": false})
	if w.Code == 200 {
		t.Fatal("wrote evidence outside task")
	}
	files, err := os.ReadDir(outside)
	if err != nil || len(files) != 0 {
		t.Fatal("outside directory changed", err)
	}
}

func TestUIEvidenceViewChecksTaskScopeAndOriginalHash(t *testing.T) {
	s, _, d, _, mux, token := runtimeUIFixture(t)
	w := intelRequest(t, mux, "127.0.0.1:99", token, "/api/internal/device-ui/observe", map[string]any{"screenshot": false})
	var snapshot map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	address := "/api/tasks/" + d.t.ID + "/ui-evidence/" + snapshot["snapshot_id"].(string) + "?view=data"
	read := call(mux, "GET", address, "")
	if read.Code != 200 || !strings.Contains(read.Body.String(), "测试按钮") {
		t.Fatal(read.Code, read.Body)
	}
	other := testTask(t, s, testProject(t, s), "backend")
	read = call(mux, "GET", strings.Replace(address, d.t.ID, other.ID, 1), "")
	if read.Code != 404 {
		t.Fatal("cross-task GUI evidence visible", read.Code)
	}
	workspace, err := s.taskDirectory(d.t)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(workspace, snapshot["hierarchy_path"].(string)), []byte(`{"forged":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	read = call(mux, "GET", address, "")
	if read.Code != 409 {
		t.Fatal("modified GUI evidence presented as original", read.Code, read.Body)
	}
}
