package platform

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"baiz/internal/device"
)

func TestDeviceDetachKeepsRecoveryAndTaskMaterialsWhileParkingQueue(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	task.Evidence = []Evidence{{ID: "existing-proof", Content: "keep"}}
	if err := s.transaction(func(tx *sql.Tx) error {
		task.Status = "queued"
		task.QueuedAt = now()
		if err := save(tx, "task", task.ID, task); err != nil {
			return err
		}
		if err := save(tx, moduleQueueKind, "pending", QueueEntry{ID: "pending", TaskID: task.ID, ProjectID: p.ID, Module: "backend", Status: "queued"}); err != nil {
			return err
		}
		return save(tx, "device_journal", "capture:"+task.DeviceSerial, sealedDeviceJournal{Data: []byte("recover later")})
	}); err != nil {
		t.Fatal(err)
	}
	if err := (deviceRegistry{store: s}).Delete(context.Background(), task.DeviceSerial); err != nil {
		t.Fatal("metadata removal blocked by recovery/queue", err)
	}
	current, _ := s.Task(task.ID)
	if current.Status != "paused" || current.DeviceSerial != task.DeviceSerial || !reflect.DeepEqual(current.Evidence, task.Evidence) {
		t.Fatal("task or proof not preserved", current)
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		if _, e := get[sealedDeviceJournal](tx, "device_journal", "capture:"+task.DeviceSerial); e != nil {
			return e
		}
		row, e := get[QueueEntry](tx, moduleQueueKind, "pending")
		if e == nil && row.Status != "paused" {
			t.Fatal("pending task still admitted", row)
		}
		return e
	}); err != nil {
		t.Fatal(err)
	}
}
func TestPausedTaskCanReplaceDeletedDeviceWithoutReusingLoginOrCapture(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	if err := s.transaction(func(tx *sql.Tx) error {
		task.Status = "paused"
		task.QueuedAt = now()
		task.Login = &TaskLoginPreparation{Mode: "install", Status: "ready", RunID: "old-login", SessionState: "user_confirmed", CredentialIDs: []string{"old-credential"}}
		task.DeviceCapture = &DeviceCaptureState{Status: "ready"}
		task.Evidence = []Evidence{{ID: "old-proof", Content: "keep"}}
		if e := save(tx, "task", task.ID, task); e != nil {
			return e
		}
		return save(tx, "device", "android:emulator-new", device.Device{Serial: "emulator-new", Registered: true, Platform: "android", State: "online"})
	}); err != nil {
		t.Fatal(err)
	}
	if err := (deviceRegistry{store: s}).Delete(context.Background(), task.DeviceSerial); err != nil {
		t.Fatal(err)
	}
	changed, err := s.SetTaskDevice(task.ID, "emulator-new")
	if err != nil {
		t.Fatal("retained task cannot switch", err)
	}
	if changed.Status != "paused" || changed.DeviceSerial != "emulator-new" || changed.DeviceCapture != nil || changed.Login.Status == "ready" || changed.Login.SessionState == "user_confirmed" || len(changed.Login.CredentialIDs) != 0 || !reflect.DeepEqual(changed.Evidence, task.Evidence) {
		t.Fatal("old device readiness inherited or materials lost", changed)
	}
}
func TestDeviceReplacementWaitsForOldWorkerAndPreservesCompletedVerdict(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	if err := s.transaction(func(tx *sql.Tx) error {
		task.Status = "paused"
		if e := save(tx, "task", task.ID, task); e != nil {
			return e
		}
		s.runtimeActive = map[string]runtimeReservation{"old-worker": {TaskID: task.ID, DeviceSerial: task.DeviceSerial}}
		return save(tx, "device", "android:emulator-new", device.Device{Serial: "emulator-new", Registered: true, Platform: "android"})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTaskDevice(task.ID, "emulator-new"); err == nil {
		t.Fatal("rebound before old worker exited")
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		delete(s.runtimeActive, "old-worker")
		task.Status = "completed"
		task.GoalReview = &GoalReview{Status: "achieved"}
		return save(tx, "task", task.ID, task)
	}); err != nil {
		t.Fatal(err)
	}
	changed, err := s.SetTaskDevice(task.ID, "emulator-new")
	if err != nil || changed.Status != "completed" || changed.GoalReview.Status != "achieved" {
		t.Fatal("binding change restarted or invalidated completed task", err)
	}
}

func TestDeviceDetachCancelsOwnedRuntimeButKeepsReservations(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	rt := NewRuntimeIntegration(s, "fake")
	cancelled, otherCancelled, loginCancelled, envCancelled := false, false, false, false
	done := make(chan struct{})
	close(done)
	rt.workers = map[string]runtimeWorker{"owned": {cancel: func() { cancelled = true }, done: done}, "other": {cancel: func() { otherCancelled = true }, done: done}}
	rt.deviceSessions = map[string]*taskDeviceSession{task.ID: {task: task, cancel: func() { loginCancelled = true }, done: done}}
	rt.environments = map[string]*deviceEnvironmentJob{task.DeviceSerial: {cancel: func() { envCancelled = true }, done: done}}
	if err := s.transaction(func(tx *sql.Tx) error {
		s.runtimeActive = map[string]runtimeReservation{"owned": {TaskID: task.ID, DeviceSerial: task.DeviceSerial}, "other": {TaskID: "other", DeviceSerial: "other-device"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := (deviceRegistry{store: s}).Delete(context.Background(), task.DeviceSerial); err != nil {
		t.Fatal(err)
	}
	rt.onDeviceUnregistered(task.DeviceSerial)
	if !cancelled || !loginCancelled || !envCancelled || otherCancelled {
		t.Fatal("wrong resources cancelled", cancelled, loginCancelled, envCancelled, otherCancelled)
	}
	if len(s.runtimeActive) != 2 {
		t.Fatal("detach released executing leases early")
	}
}
func TestDeviceChangeArchivesPreparationAndSupportsNewLogin(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	if err := s.transaction(func(tx *sql.Tx) error {
		task.Status = "paused"
		task.QueuedAt = now()
		task.Login = &TaskLoginPreparation{Mode: "install", Status: "ready", RunID: "old-login", SessionState: "user_confirmed"}
		task.DeviceCapture = &DeviceCaptureState{Status: "ready"}
		if e := save(tx, "task", task.ID, task); e != nil {
			return e
		}
		if e := save(tx, "device", "android:emulator-new", device.Device{Serial: "emulator-new", Registered: true, Platform: "android"}); e != nil {
			return e
		}
		return save(tx, "task_https_preflight", "task_https_preflight:"+task.ID, taskHTTPSPreflight{TaskID: task.ID, Serial: task.DeviceSerial, RunID: "old-run", Fingerprint: "old-cert"})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetTaskDevice(task.ID, "emulator-new"); err != nil {
		t.Fatal(err)
	}
	if err := s.transaction(func(tx *sql.Tx) error {
		changes, e := list[taskDeviceChange](tx, "task_device_change")
		if e != nil {
			return e
		}
		if len(changes) != 1 || changes[0].DeviceCapture.Status != "ready" || changes[0].Login.RunID != "old-login" || changes[0].HTTPSPreflight.Fingerprint != "old-cert" {
			t.Fatal("old preparation not archived", changes)
		}
		_, e = get[taskHTTPSPreflight](tx, "task_https_preflight", "task_https_preflight:"+task.ID)
		if e != errNotFound {
			t.Fatal("stale preflight reused", e)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	updated, err := s.setTaskLogin(task.ID, func(t *Task) error { t.Login.Status = "awaiting_login"; t.Login.RunID = "new-login"; return nil })
	if err != nil || updated.Status != "paused" || updated.Login.RunID != "new-login" {
		t.Fatal("cannot prepare replacement login", updated, err)
	}
	rt := NewRuntimeIntegration(s, "fake")
	if err := s.transaction(func(tx *sql.Tx) error {
		t, e := get[Task](tx, "task", task.ID)
		if e != nil {
			return e
		}
		t.DeviceCapture = &DeviceCaptureState{Status: "ready", Cleanup: "pending"}
		return save(tx, "task", t.ID, t)
	}); err != nil {
		t.Fatal(err)
	}
	rt.recordEnvironmentRestore(&deviceJournal{TaskID: task.ID, Serial: task.DeviceSerial}, nil)
	current, _ := s.Task(task.ID)
	if current.DeviceCapture.Status != "ready" || current.DeviceCapture.Cleanup != "pending" {
		t.Fatal("old-device restore overwrote replacement environment")
	}
}

func TestLateDeviceCompletionCannotRecreateDeletedRegistration(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	registry := deviceRegistry{store: s}
	if err := registry.Delete(context.Background(), p.DeviceSerial); err != nil {
		t.Fatal(err)
	}
	if err := registry.Update(context.Background(), device.Device{Serial: p.DeviceSerial, Registered: true, RootStatus: "root"}); err == nil {
		t.Fatal("late root/probe completion recreated registration")
	}
	devices, _ := s.RegisteredDevices()
	if len(devices) != 0 {
		t.Fatal(devices)
	}
}

func TestMetadataDeleteHTTPRetainsOfflineRecoveryWithoutContactingADB(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	di, err := NewDeviceIntegration(s, "not-called", "", device.Options{Resolver: func(tool, configured string) (string, error) {
		t.Fatal("unregister attempted to restore offline device", tool)
		return "", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer di.Close()
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	if err = s.saveDeviceEnvironmentLease(deviceEnvironmentLease{Serial: task.DeviceSerial, RootOriginal: "shell"}); err != nil {
		t.Fatal(err)
	}
	h, err := NewHandlerWithIntegrations(s, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: di, Runtime: rt})
	if err != nil {
		t.Fatal(err)
	}
	w := call(h, "DELETE", "/api/devices/"+task.DeviceSerial, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	lease, err := s.deviceEnvironmentLease(task.DeviceSerial)
	if err != nil || lease.RootOriginal != "shell" {
		t.Fatal("recovery removed", lease, err)
	}
	environment, err := s.deviceEnvironment(task.DeviceSerial)
	if err != nil || environment.Status != "unregistered" || !environment.RecoveryPending {
		t.Fatal(environment, err)
	}
}

func TestChangingDeviceRetainsTaskDirectory(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	dir, e := s.taskDirectory(task)
	if e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(dir, "artifacts", "device-fixture.txt")
	if e = os.WriteFile(file, []byte("keep fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = s.transaction(func(tx *sql.Tx) error {
		task.Status = "paused"
		if e := save(tx, "task", task.ID, task); e != nil {
			return e
		}
		return save(tx, "device", "android:emulator-new", device.Device{Serial: "emulator-new", Registered: true, Platform: "android"})
	}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.SetTaskDevice(task.ID, "emulator-new"); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(file)
	if e != nil || string(raw) != "keep fixture" {
		t.Fatal("task files lost", e)
	}
}
