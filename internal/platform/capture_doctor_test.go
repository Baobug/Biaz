package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baiz/internal/agent"
)

func captureStateFixture() DeviceCaptureState {
	return DeviceCaptureState{Status: "ready", Preparation: "ready", Cleanup: "pending", HTTPS: HTTPSState{Mode: "auto", Trust: "verified", Decryption: "awaiting_app"}}
}

func TestCaptureDoctorTriggerOnlyReportsBrokenCapture(t *testing.T) {
	healthy := captureStateFixture()
	if reason, ok := captureDoctorTrigger(Task{HTTPSMode: "auto"}, healthy); ok {
		t.Fatalf("healthy capture was flagged: %s", reason)
	}
	decrypted := healthy
	decrypted.HTTPS.Decryption = "decrypted"
	if _, ok := captureDoctorTrigger(Task{}, decrypted); ok {
		t.Fatal("decrypted capture was flagged")
	}
	opaque := healthy
	opaque.HTTPS = HTTPSState{Mode: "opaque", Trust: "not_requested", Decryption: "opaque"}
	if _, ok := captureDoctorTrigger(Task{}, opaque); ok {
		t.Fatal("explicit opaque mode was flagged")
	}
	cleaned := healthy
	cleaned.Cleanup = "done"
	if _, ok := captureDoctorTrigger(Task{}, cleaned); ok {
		t.Fatal("finished session was flagged")
	}
	cases := []struct {
		name  string
		edit  func(*DeviceCaptureState)
		match string
	}{
		{"trust_failed", func(s *DeviceCaptureState) { s.HTTPS.Trust = "failed"; s.HTTPS.TrustError = "自检未通过" }, "CA 信任未通过"},
		{"trust_unconfirmed", func(s *DeviceCaptureState) { s.HTTPS.Trust = "unconfirmed" }, "无响应"},
		{"app_rejected", func(s *DeviceCaptureState) { s.HTTPS.Decryption = "app_rejected" }, "拒绝 TLS"},
		{"partial", func(s *DeviceCaptureState) { s.HTTPS.Decryption = "partial"; s.HTTPS.Failures = 3 }, "部分 HTTPS"},
		{"blocked", func(s *DeviceCaptureState) { s.Status = "blocked"; s.Error = "设备离线" }, "受阻"},
		{"interrupted", func(s *DeviceCaptureState) { s.Status = "interrupted"; s.Error = "心跳超时" }, "中断"},
		{"preparation_blocked", func(s *DeviceCaptureState) { s.Preparation = "blocked"; s.Error = "安装失败" }, "环境准备"},
		{"decryption_blocked", func(s *DeviceCaptureState) { s.HTTPS.Decryption = "blocked"; s.HTTPS.TrustError = "TLS 拒绝" }, "解密被阻塞"},
		{"awaiting_certificate", func(s *DeviceCaptureState) { s.Status = "awaiting_certificate" }, "等待证书信任"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := captureStateFixture()
			tc.edit(&state)
			reason, ok := captureDoctorTrigger(Task{HTTPSMode: "auto"}, state)
			if !ok || !strings.Contains(reason, tc.match) {
				t.Fatalf("trigger=%v reason=%q want %q", ok, reason, tc.match)
			}
		})
	}
}

func TestCaptureDoctorIsolatedPerRun(t *testing.T) {
	store := testStore(t)
	task := testTask(t, store, testProject(t, store), "backend")
	task.SampleID = "sample_fixture"
	root, err := store.taskDirectory(task)
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(root, "capture-doctor", "capture-facts.json")
	if err = workspaceWrite(root, filepath.Join("capture-doctor", "capture-facts.json"), []byte(`{"summary":"旧结论"}`)); err != nil {
		t.Fatal(err)
	}
	rt := &RuntimeIntegration{store: store}
	state := captureStateFixture()
	state.Status = "blocked"
	deviceRun := &runtimeDevice{state: state}
	source := agent.Spec{Env: []string{"TEST_SECRET=not_for_diagnosis"}, Network: true, Roles: []agent.Role{{ID: "other"}}, Servers: []agent.MCPServer{{ID: "other"}}, GuardDisabled: true}
	var calls int
	var mode string
	var work string
	rt.captureDoctorRun = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		calls++
		if !spec.NoTools || len(spec.Env)+len(spec.Roles)+len(spec.Servers) != 0 || spec.Network || spec.Snapshot != nil || spec.Relations != nil || spec.Workspace == root {
			t.Fatalf("unisolated spec: %+v", spec)
		}
		if work == spec.Workspace {
			t.Fatal("reused workspace")
		}
		work = spec.Workspace
		if strings.Contains(spec.Prompt, "not_for_diagnosis") {
			t.Fatal("parent environment leaked")
		}
		result := captureDoctorResult{RunID: mode, SessionID: spec.ThreadID, Summary: "本轮观察", NextCheck: "核对设备授权"}
		if mode == "wrong" {
			result.RunID = "previous"
		}
		raw, _ := json.Marshal(result)
		if mode == "timeout" {
			return string(raw), context.DeadlineExceeded
		}
		if mode == "empty" {
			return "", nil
		}
		return string(raw), nil
	}
	setRole := func(enabled bool) {
		t.Helper()
		if err := store.transaction(func(tx *sql.Tx) error {
			return save(tx, "runtime_agents", "runtime_agents:"+captureDoctorAgentID, RuntimeItem{ID: captureDoctorAgentID, Enabled: enabled})
		}); err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(runID string) string {
		mode = runID
		return rt.autoDiagnoseCapture(context.Background(), task, RuntimeRun{ID: runID}, source, deviceRun)
	}
	if note := invoke("missing"); calls != 0 || note != "" {
		t.Fatal("missing role invoked", calls, note)
	}
	setRole(true)
	if note := invoke("success"); calls != 1 || !strings.Contains(note, "只读") {
		t.Fatal("missing success", calls, note)
	}
	raw, err := os.ReadFile(filepath.Join(work, "capture-facts.json"))
	if err != nil || !strings.Contains(string(raw), `"run_id":"success"`) {
		t.Fatal(string(raw), err)
	}
	for _, kind := range []string{"timeout", "wrong", "empty"} {
		note := invoke(kind)
		if !strings.Contains(note, "未发布") || strings.Contains(note, "旧结论") {
			t.Fatal(note)
		}
		if _, err := os.Stat(filepath.Join(work, "capture-facts.json")); !os.IsNotExist(err) {
			t.Fatal("unexpected facts", err)
		}
	}
	setRole(false)
	if note := invoke("disabled"); calls != 4 || note != "" {
		t.Fatal("disabled role invoked", calls, note)
	}
	after, err := store.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var diagnoses, skipped, completed int
	for _, item := range after.Evidence {
		if item.Kind == "capture_doctor" {
			diagnoses++
		}
	}
	for _, item := range after.Events {
		if item.Kind == "capture_doctor" {
			if strings.Contains(item.Message, "未启动") {
				skipped++
			}
			if strings.Contains(item.Message, "诊断完成") {
				completed++
			}
		}
	}
	if diagnoses != 1 || completed != 1 || skipped != 2 {
		t.Fatal(diagnoses, completed, skipped)
	}
	if _, err = os.Stat(legacy); err != nil {
		t.Fatal(err)
	}
}
