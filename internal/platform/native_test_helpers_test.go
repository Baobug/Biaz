package platform

import (
	"baiz/internal/agent"
	"baiz/internal/device"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func managedSample(t *testing.T, s *Store) Sample {
	t.Helper()
	raw := []byte("synthetic-sample-bytes")
	sample := Sample{ID: id("sample"), Name: "测试.apk", Platform: "android", Size: int64(len(raw)), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), CreatedAt: now()}
	dir, err := workspaceDir(s.Root, "samples")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, sample.ID+".blob"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.transaction(func(tx *sql.Tx) error { return save(tx, "sample", sample.ID, sample) }); err != nil {
		t.Fatal(err)
	}
	return sample
}
func saveAgent(t *testing.T, s *Store, id, role string, subs, skills, mcpIDs, optionalMCPIDs []string) RuntimeItem {
	t.Helper()
	v, e := s.SaveRuntime("agents", RuntimeInput{RuntimeItem: RuntimeItem{ID: id, Name: "Agent " + id, Enabled: true, Content: "Role " + id + " instructions", Role: role, SubagentIDs: subs, SkillIDs: skills, MCPIDs: mcpIDs, OptionalMCPIDs: optionalMCPIDs}})
	if e != nil {
		t.Fatalf("save agent %s: %v", id, e)
	}
	return v
}
func saveSkill(t *testing.T, s *Store, id string) {
	t.Helper()
	if _, e := s.SaveRuntime("skills", RuntimeInput{RuntimeItem: RuntimeItem{ID: id, Name: "Skill " + id, Enabled: true, Content: "Skill " + id + " body"}}); e != nil {
		t.Fatal(e)
	}
}

// A closed loopback port fails at once on every host. A public-looking name
// depends on DNS or a local proxy, which can hold a real engine run for 30s+.
const unreachableProviderURL = "http://127.0.0.1:1/v1"

func saveProvider(t *testing.T, s *Store) {
	t.Helper()
	saveTestProvider(t, s, unreachableProviderURL, "")
}
func saveTestProvider(t *testing.T, s *Store, baseURL, apiFormat string) RuntimeItem {
	t.Helper()
	provider, e := s.SaveRuntime("providers", RuntimeInput{RuntimeItem: RuntimeItem{ID: "test", Name: "Test", Enabled: true, BaseURL: baseURL, APIFormat: apiFormat, Model: "test-model"}, Token: "synthetic-provider-secret-123"})
	if e != nil {
		t.Fatal(e)
	}
	return provider
}
func runtimeTask(t *testing.T, s *Store, p Project) Task {
	t.Helper()
	return runtimeTaskWithProvider(t, s, p, unreachableProviderURL, "")
}
func runtimeTaskWithProvider(t *testing.T, s *Store, p Project, baseURL, apiFormat string) Task {
	t.Helper()
	p = executionProject(t, s, p)
	provider := saveTestProvider(t, s, baseURL, apiFormat)
	task, e := s.CreateTaskWithOptions(p.ID, "真实执行测试", "backend", "https://api.baiz.test/orders", "只读验证", TaskOptions{Mode: "native", Runtime: ExecutionSelection{ProviderID: provider.ID, TimeoutSeconds: 30}})
	if e != nil {
		t.Fatal(e)
	}
	return task
}
func waitRuntime(t *testing.T, rt *RuntimeIntegration) {
	t.Helper()
	rt.mu.Lock()
	workers := make([]runtimeWorker, 0, len(rt.workers))
	for _, worker := range rt.workers {
		workers = append(workers, worker)
	}
	rt.mu.Unlock()
	if len(workers) == 0 {
		t.Fatal("no worker")
	}
	// Native race runs also finish SQLite commits, evidence fsync and task
	// materialization. A three-second wall-clock cap made CI load look like a
	// functional failure. Keep one bounded budget for workers and reports.
	timeout := 30 * time.Second
	if deadline, ok := t.Deadline(); ok && time.Until(deadline)-time.Second < timeout {
		timeout = time.Until(deadline) - time.Second
	}
	if timeout <= 0 {
		t.Fatal("test deadline exhausted before runtime wait")
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	expired := func(stage string) {
		stack := make([]byte, 128<<10)
		n := runtime.Stack(stack, true)
		t.Fatalf("runtime did not finish within %s (%s); goroutines:\n%s", timeout, stage, stack[:n])
	}
	for _, worker := range workers {
		select {
		case <-worker.done:
		case <-timer.C:
			expired("worker completion")
		}
	}
	reportsDone := make(chan struct{})
	go func() { rt.reportWG.Wait(); close(reportsDone) }()
	select {
	case <-reportsDone:
	case <-timer.C:
		expired("report completion")
	}

}

type httpResult struct {
	Code int
	Body []byte
}

func executionProject(t *testing.T, s *Store, p Project) Project {
	t.Helper()
	err := s.transaction(func(tx *sql.Tx) error {
		current, e := get[Project](tx, "project", p.ID)
		if e != nil {
			return e
		}
		if current.DeviceSerial != "" {
			p = current
			return nil
		}
		serial := "emulator-test-execution"
		if e = save(tx, "device", "android:"+serial, device.Device{Serial: serial, Platform: "android", State: "online", Registered: true, Emulator: true}); e != nil {
			return e
		}
		current.DeviceSerial = serial
		p = current
		return save(tx, "project", p.ID, p)
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func selectedWorkRoot(t *testing.T, s *Store) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "Baiz 产出")
	settings, err := s.SetWorkDirectory(path)
	if err != nil {
		t.Fatal(err)
	}
	return settings.Path
}

func nativeRoleText(spec agent.Spec, id string) string {
	for _, r := range spec.Roles {
		if r.ID == id {
			return r.Instructions
		}
	}
	return ""
}
func nativeIntelToken(spec agent.Spec) string {
	for _, s := range spec.Servers {
		if s.ID == reservedIntelMCPID {
			return s.Token
		}
	}
	return ""
}

// Fake the recorder model only; tests still execute encrypted inbox, role checks and real store writes.
func nativeTestRecorder(t *testing.T, rt *RuntimeIntegration) {
	t.Helper()
	if _, err := rt.store.SaveRuntime("agents", RuntimeInput{RuntimeItem: RuntimeItem{ID: intelRecorderAgentID, Name: "Test Recorder", Role: "specialist", SubagentOnly: true, Enabled: true, Content: "fixture recorder"}}); err != nil {
		t.Fatal(err)
	}
	rt.recorderRun = func(ctx context.Context, spec agent.Spec, cb agent.Callbacks) (string, error) {
		if !spec.NoTools || spec.RoleID != intelRecorderAgentID || len(spec.Servers) != 0 {
			t.Fatal("recorder gained execution privileges")
		}
		_, raw, ok := strings.Cut(spec.Prompt, "\n")
		if !ok {
			return "", fmt.Errorf("missing observations")
		}
		var records []IntelInput
		if err := json.Unmarshal([]byte(raw), &records); err != nil {
			return "", err
		}
		out, err := json.Marshal(map[string]any{"records": records})
		return string(out), err
	}
}

func recorderHostFixture(t *testing.T) *hostFixture {
	t.Helper()
	return recorderHostFixtureWithModel(t, "http://127.0.0.1:1")
}

func recorderHostFixtureWithModel(t *testing.T, baseURL string) *hostFixture {
	t.Helper()
	h := newHostFixture(t)
	nativeTestRecorder(t, h.rt)
	provider := saveTestProvider(t, h.rt.store, baseURL, "responses")
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) {
		task.Runtime = &RuntimeBundle{Selection: ExecutionSelection{ProviderID: provider.ID}, Provider: provider}
		task.ValidationRuntime = nil
	})
	return h
}
