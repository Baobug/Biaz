package platform

import (
	"baiz/internal/host"
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultsStreamReportsMissingItemsAndCommitWithoutOverwritingCustomization(t *testing.T) {
	s := testStore(t)
	tc := fakeToolchain()
	tc.Tools = append(tc.Tools, ToolStatus{ID: "frida", Name: "frida"})
	if _, err := EnsureRuntimeDefaults(s, tc, false); err != nil {
		t.Fatal(err)
	}
	deleteRuntimeRecord(t, s, "runtime_agents", "runtime_agents:server-lead")
	if err := s.transaction(func(tx *sql.Tx) error {
		v, err := get[RuntimeItem](tx, "runtime_agents", "runtime_agents:client-lead")
		if err != nil {
			return err
		}
		v.Enabled = false
		v.Content += "\nUSER-CUSTOMIZED"
		return save(tx, "runtime_agents", "runtime_agents:client-lead", v)
	}); err != nil {
		t.Fatal(err)
	}
	rt := &RuntimeIntegration{store: s, detectToolchain: func() Toolchain { return tc }}
	mux := http.NewServeMux()
	rt.RegisterRoutes(mux)
	req := httptest.NewRequest("POST", "/api/runtime/defaults/detect", strings.NewReader("{}"))
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatal(w.Code, w.Body.String())
	}
	events := []defaultsProgress{}
	scan := bufio.NewScanner(w.Body)
	for scan.Scan() {
		if strings.HasPrefix(scan.Text(), "data: ") {
			var event defaultsProgress
			if err := json.Unmarshal([]byte(strings.TrimPrefix(scan.Text(), "data: ")), &event); err != nil {
				t.Fatal(err)
			}
			events = append(events, event)
		}
	}
	if len(events) < 4 || events[0].Phase != "scanning" || events[1].Phase != "checked" || len(events[1].Missing) != 1 || events[1].Missing[0].ID != "server-lead" || len(events[1].MissingTools) != 1 {
		t.Fatal("missing or synthetic progress", events)
	}
	last := events[len(events)-1]
	if last.Phase != "complete" || last.Result == nil || last.Completed != last.Total || last.Total != 41 {
		t.Fatal(last)
	}
	config, _ := s.RuntimeConfig()
	for _, item := range config["agents"] {
		if item.ID == "client-lead" && (item.Enabled || !strings.Contains(item.Content, "USER-CUSTOMIZED")) {
			t.Fatal("customization or disabled state overwritten")
		}
	}
}

func TestDefaultsStreamReportsHostToolInstallFailures(t *testing.T) {
	s := testStore(t)
	// No Java and no device integration: both installers fail before any
	// download, which keeps this test offline while still exercising the
	// auto-install progress and accounting path.
	tc := Toolchain{Tools: []ToolStatus{{ID: "jadx", Name: "jadx"}, {ID: "aapt", Name: "aapt"}}}
	rt := &RuntimeIntegration{store: s, detectToolchain: func() Toolchain { return tc }, hostTools: true}
	mux := http.NewServeMux()
	rt.RegisterRoutes(mux)
	req := httptest.NewRequest("POST", "/api/runtime/defaults/detect", strings.NewReader("{}"))
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	events := []defaultsProgress{}
	scan := bufio.NewScanner(w.Body)
	for scan.Scan() {
		if strings.HasPrefix(scan.Text(), "data: ") {
			var event defaultsProgress
			if err := json.Unmarshal([]byte(strings.TrimPrefix(scan.Text(), "data: ")), &event); err != nil {
				t.Fatal(err)
			}
			events = append(events, event)
		}
	}
	if len(events) < 4 || events[0].Phase != "scanning" || events[1].Phase != "checked" || len(events[1].MissingTools) != 2 {
		t.Fatal("missing or synthetic progress", events)
	}
	failed := map[string]bool{}
	for _, event := range events {
		if event.ToolState == "failed" {
			failed[event.ToolID] = true
		}
	}
	if !failed["jadx"] || !failed["aapt"] {
		t.Fatalf("host tool failures were not reported per tool: %+v", events)
	}
	last := events[len(events)-1]
	if last.Phase != "complete" || last.Result == nil || last.Completed != last.Total || last.Total != 43 {
		t.Fatalf("unexpected completion accounting: %+v", last)
	}
	if len(last.MissingTools) != 2 || !strings.Contains(last.Message, "宿主工具安装成功 0 项，失败 2 项") {
		t.Fatalf("unexpected completion summary: %+v", last)
	}
}

func TestDefaultsProgressFailureRollsBackPreparedItems(t *testing.T) {
	s := testStore(t)
	_, err := EnsureRuntimeDefaults(s, fakeToolchain(), true, func(string, string) error { return fmt.Errorf("synthetic disconnected client") })
	if err == nil {
		t.Fatal("progress failure ignored")
	}
	var count int
	if err = s.db.QueryRow("SELECT count(*) FROM records WHERE kind IN ('runtime_agents','runtime_skills')").Scan(&count); err != nil || count != 0 {
		t.Fatal("uncommitted installation survived rollback", count, err)
	}
}

func TestReusedHTTPSPreflightDoesNotRepeatForEveryDeviceStatus(t *testing.T) {
	s := testStore(t)
	task := runtimeTask(t, s, testProject(t, s))
	rt := NewRuntimeIntegration(s)
	defer rt.Close()
	d := &runtimeDevice{rt: rt, t: task}
	d.update(func(state *DeviceCaptureState) {
		state.HTTPS = HTTPSState{Mode: "auto", Certificate: "device_managed", Trust: "verified", Decryption: "awaiting_app", PreflightReused: true}
	})
	for _, phase := range []string{"root", "vpn", "ui", "hook", "ready"} {
		d.update(func(state *DeviceCaptureState) {
			state.PreparationStage = phase
			state.Status = "ready"
			state.Hook = "ready"
		})
	}
	d.update(func(state *DeviceCaptureState) { state.HTTPS.Decryption = "decrypted"; state.HTTPS.Decrypted = 1 })
	saved, _ := s.Task(task.ID)
	for _, event := range saved.Events {
		if event.Kind == "https" {
			t.Fatal("normal reused state repeated a certificate message", event.Message)
		}
	}
	d.update(func(state *DeviceCaptureState) {
		state.HTTPS.Failures++
		state.HTTPS.Decryption = "partial"
		state.HTTPS.Error = "TLS synthetic failure"
	})
	saved, _ = s.Task(task.ID)
	found := false
	for _, event := range saved.Events {
		found = found || event.Kind == "https" && strings.Contains(event.Message, "TLS synthetic failure")
	}
	if !found {
		t.Fatal("real TLS failure was suppressed")
	}
}

func TestDefaultsStreamInstallsFridaAndReportsVerifiedReady(t *testing.T) {
	fail := false
	rt, _ := fixtureFridaInstaller(t, &fail)
	rt.store = testStore(t)
	rt.hostTools = true
	rt.detectToolchain = func() Toolchain {
		binary := host.FindExecutable(managedFridaBin(), "frida")
		return Toolchain{UV: "fixture-uv", Tools: []ToolStatus{{ID: "frida", Name: "frida", Available: managedFridaBin() != "" && binary != "", Path: binary}}}
	}
	mux := http.NewServeMux()
	rt.RegisterRoutes(mux)
	request := httptest.NewRequest("POST", "/api/runtime/defaults/detect", strings.NewReader("{}"))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "text/event-stream")
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	installed := false
	var last defaultsProgress
	scanner := bufio.NewScanner(recorder.Body)
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "data: ") {
			var event defaultsProgress
			if err := json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "data: ")), &event); err != nil {
				t.Fatal(err)
			}
			if event.ToolID == "frida" && event.ToolState == "installed" {
				installed = true
			}
			last = event
		}
	}
	if !installed || last.Phase != "complete" || len(last.MissingTools) != 0 || last.Completed != last.Total {
		t.Fatal("Frida was not installed and verified", last)
	}
}

func TestDefaultsStreamRepairsBrokenFridaAndRetainsFailureDiagnostic(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "repair", true: "failure"}[failed], func(t *testing.T) {
			fail := failed
			rt, root := fixtureFridaInstaller(t, &fail)
			rt.store = testStore(t)
			rt.hostTools = true
			original := rt.hostInstallRun
			rt.hostInstallRun = func(ctx context.Context, binary string, args, env []string, stage string, report func(string, int64, int64)) ([]byte, error) {
				if stage == "核对现有 Frida" {
					return nil, fmt.Errorf("synthetic broken Python module")
				}
				return original(ctx, binary, args, env, stage, report)
			}
			rt.detectToolchain = func() Toolchain {
				binary := host.FindExecutable(managedFridaBin(), "frida")
				if managedFridaBin() == "" {
					binary = filepath.Join(root, "old-frida")
				}
				return Toolchain{UV: "fixture-uv", Tools: []ToolStatus{{ID: "frida", Name: "frida", Available: true, Path: binary}}}
			}
			mux := http.NewServeMux()
			rt.RegisterRoutes(mux)
			request := httptest.NewRequest("POST", "/api/runtime/defaults/detect", strings.NewReader("{}"))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", "text/event-stream")
			recorder := httptest.NewRecorder()
			mux.ServeHTTP(recorder, request)
			var last defaultsProgress
			scan := bufio.NewScanner(strings.NewReader(recorder.Body.String()))
			for scan.Scan() {
				if strings.HasPrefix(scan.Text(), "data: ") {
					if err := json.Unmarshal([]byte(strings.TrimPrefix(scan.Text(), "data: ")), &last); err != nil {
						t.Fatal(err)
					}
				}
			}
			if last.Phase != "complete" {
				t.Fatal(last)
			}
			if failed {
				if len(last.MissingTools) != 1 || !strings.Contains(last.MissingTools[0].Diagnostic, "synthetic package download failure") || rt.Toolchain().Tools[0].Available {
					t.Fatal("failed repair was hidden", last.MissingTools, rt.Toolchain())
				}
			} else if len(last.MissingTools) != 0 || managedFridaBin() == "" {
				t.Fatal("broken Frida was not repaired", last.MissingTools, last.Message)
			}
		})
	}
}
