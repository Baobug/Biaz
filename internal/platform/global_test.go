package platform

import (
	"baiz/internal/device"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGlobalOverviewSeparatesSimulationAndEvidenceLinkedValidation(t *testing.T) {
	s := testStore(t)
	a := testProject(t, s)
	b := testProject(t, s)
	sim := testTask(t, s, a, "reverse")
	sim.Findings = []Finding{{ID: "sim", Severity: "high", Verdict: "verified_simulation"}}
	real := testTask(t, s, b, "backend")
	real.Mode = "native"
	real.Evidence = []Evidence{{ID: "proof", Kind: "agent_dynamic"}}
	real.Findings = []Finding{{ID: "tested", Severity: "high", Verdict: "unverified", DynamicValidation: &DynamicValidation{Status: "performed", Detail: "实际请求与响应差异", EvidenceIDs: []string{"proof"}}}, {ID: "claimed", Severity: "medium", DynamicValidation: &DynamicValidation{Status: "verified", Detail: "missing evidence", EvidenceIDs: []string{"missing"}}}, {ID: "blocked", Severity: "low", DynamicValidation: &DynamicValidation{Status: "blocked", Detail: "缺测试账号"}}, {ID: "info", Severity: "info"}}
	s.transaction(func(tx *sql.Tx) error { save(tx, "task", sim.ID, sim); return save(tx, "task", real.ID, real) })
	h := testHandler(t, s)
	r := call(h, "GET", "/api/overview?project_id="+a.ID, "")
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	var overview Overview
	json.Unmarshal(r.Body.Bytes(), &overview)
	if overview.Tasks["total"] != 2 || overview.Findings != 3 || overview.DynamicTested != 1 || overview.Confirmed != 0 || overview.Pending != 2 || overview.Simulated != 1 {
		t.Fatal(overview)
	}
	for _, v := range overview.RecentFindings {
		if v.ID == "claimed" && v.DynamicStatus != "pending" {
			t.Fatal("unlinked assertion counted as verified")
		}
	}
}
func TestWholeTaskQueueCrossProjectOrderPersistsAndCompletesBothDirections(t *testing.T) {
	s := testStore(t)
	a := testProject(t, s)
	b := testProject(t, s)
	a1 := testTask(t, s, a, "both")
	a2 := testTask(t, s, a, "backend")
	b1 := testTask(t, s, b, "backend")
	for _, task := range []Task{a1, a2, b1} {
		if _, e := s.EnqueueTask(task.ID, ""); e != nil {
			t.Fatal(e)
		}
	}
	q, e := s.TaskQueue()
	if e != nil || len(q.Running) != 1 || q.Running[0].TaskID != a1.ID || len(q.Running[0].Modules) != 2 || len(q.Waiting) != 2 {
		t.Fatal(q, e)
	}
	if e = s.transaction(func(tx *sql.Tx) error { return orderTaskQueueTx(tx, []string{b1.ID, a2.ID}, q.Revision) }); e != nil {
		t.Fatal(e)
	}
	if e = s.transaction(func(tx *sql.Tx) error { return orderTaskQueueTx(tx, []string{a2.ID, b1.ID}, q.Revision) }); e == nil {
		t.Fatal("stale revision accepted")
	}
	positioned, _ := s.Task(b1.ID)
	if positioned.QueuePosition != 1 {
		t.Fatal("module phases distorted task position", positioned.QueuePosition)
	}
	root := s.Root
	s.Close()
	s, e = Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	q, e = s.TaskQueue()
	if e != nil || q.Waiting[0].TaskID != b1.ID {
		t.Fatal(q, e)
	}
	advanceUntil(t, s, func() bool { q, _ := s.TaskQueue(); return len(q.Running) == 1 && q.Running[0].TaskID == b1.ID })
	finished, _ := s.Task(a1.ID)
	if finished.Status != "completed" || !moduleDone(finished, "reverse") || finished.Report == "" {
		t.Fatal("A1 was interrupted by B1")
	}
	advanceUntil(t, s, func() bool { q, _ := s.TaskQueue(); return len(q.Running) == 1 && q.Running[0].TaskID == a2.ID })
	finished, _ = s.Task(b1.ID)
	if finished.Status != "completed" {
		t.Fatal("B1 did not finish before A2")
	}
}
func TestSharedSamplesAndKnowledgeSurviveSourceProjectDeletion(t *testing.T) {
	s := testStore(t)
	a := testProject(t, s)
	b := testProject(t, s)
	origin := testTask(t, s, a, "reverse")
	raw := []byte("shared immutable sample")
	digest := sha256.Sum256(raw)
	sample := Sample{ID: "shared", ProjectID: a.ID, TaskID: origin.ID, Name: "shared.apk", Size: int64(len(raw)), SHA256: hex.EncodeToString(digest[:])}
	os.MkdirAll(filepath.Join(s.Root, "samples"), 0700)
	os.WriteFile(filepath.Join(s.Root, "samples", "shared.blob"), raw, 0600)
	s.AddSample(sample)
	task, e := s.CreateTask(b.ID, "共享分析", "reverse", "sample:shared", "验收")
	if e != nil {
		t.Fatal(e)
	}
	s.transaction(func(tx *sql.Tx) error {
		return save(tx, "knowledge", "shared-kb", Knowledge{ID: "shared-kb", ProjectID: a.ID, TaskID: "old"})
	})
	if e = s.DeleteProject(a.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Publish("shared-kb"); e != nil {
		t.Fatal("source deletion blocked global publication", e)
	}
	rtask := runtimeTask(t, s, b)
	task.Mode = "native"
	task.DeviceSerial = rtask.DeviceSerial
	task.Runtime = rtask.Runtime
	spec, _, prepareErr := NewRuntimeIntegration(s, "fake").prepare(task, "backend", "", nil)
	if prepareErr != nil {
		t.Fatal("shared input could not be copied after source task deletion", prepareErr)
	}
	copied, _ := os.ReadFile(filepath.Join(spec.Workspace, "shared.blob"))
	if string(copied) != string(raw) {
		t.Fatal("shared bytes changed")
	}
	if _, e = s.Action(task.ID, "start"); e != nil {
		t.Fatal("shared sample lost after source deletion", e)
	}
	global, _ := s.State()
	if len(global.Samples) != 1 || len(global.Knowledge) != 1 {
		t.Fatal("shared resources deleted")
	}
}
func TestGlobalDeviceRegistrationAndResourcesNeedNoProject(t *testing.T) {
	s := testStore(t)
	di, e := NewDeviceIntegration(s, "fake", "fake")
	if e != nil {
		t.Fatal(e)
	}
	defer di.Close()
	if e = s.ValidateResourceContext("", "", true); e != nil {
		t.Fatal(e)
	}
	h, e := NewHandlerWithIntegrations(s, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: di})
	if e != nil {
		t.Fatal(e)
	}
	r := call(h, "GET", "/api/resources", "")
	if r.Code != 200 || r.Body.String() != "[]\n" {
		t.Fatal(r.Code, r.Body)
	}
	state, _ := s.State()
	if len(state.Projects) != 0 {
		t.Fatal("global view created a fake project")
	}
}

func TestGlobalRootControlsStillRequireRegistrationAndRejectPhysicalPhone(t *testing.T) {
	s := testStore(t)
	runner := &routeDeviceRunner{}
	di, e := NewDeviceIntegration(s, "fake", "fake", device.Options{Runner: runner, Resolver: func(_, configured string) (string, error) { return configured, nil }, RootTimeout: time.Second, PollInterval: time.Millisecond})
	if e != nil {
		t.Fatal(e)
	}
	defer di.Close()
	h, e := NewHandlerWithIntegrations(s, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: di})
	if e != nil {
		t.Fatal(e)
	}
	if r := call(h, "GET", "/api/devices", ""); r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	if r := call(h, "POST", "/api/devices/emulator-5554/root", `{}`); r.Code != 403 {
		t.Fatal("unregistered root allowed")
	}
	for _, serial := range []string{"emulator-5554", "phone-1"} {
		if r := call(h, "POST", "/api/devices/"+serial+"/register", `{}`); r.Code != 200 {
			t.Fatal(r.Code, r.Body)
		}
	}
	if r := call(h, "POST", "/api/devices/emulator-5554/root", `{}`); r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	if r := call(h, "POST", "/api/devices/phone-1/root", `{}`); r.Code != 403 {
		t.Fatal("physical root allowed")
	}
	state, _ := s.State()
	if len(state.Projects) != 0 {
		t.Fatal("global devices created a project")
	}
}
