package platform

import (
	"baiz/internal/device"
	"context"
	"database/sql"
	"testing"
)

// A device-managed CA belongs to the prepared device environment, so ending a
// task session must report it as still device-owned instead of claiming the
// task removed or never managed a certificate.
func TestDeviceManagedCertificateCleanupStaysDeviceOwned(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	runner := &labRunner{status: "BAIZ2_STOPPED"}
	di, err := NewDeviceIntegration(s, "fake-adb", "", device.Options{Runner: runner, Resolver: func(_, configured string) (string, error) { return configured, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer di.Close()
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	lab, err := di.manager.AcquireLab(context.Background(), p.DeviceSerial)
	if err != nil {
		t.Fatal(err)
	}
	d := &runtimeDevice{rt: rt, t: task, lab: lab, journal: deviceJournal{Serial: p.DeviceSerial, TaskID: task.ID, RunID: "owned"}, state: DeviceCaptureState{Status: "ready", Preparation: "ready", Cleanup: "pending", HTTPS: HTTPSState{Mode: "auto", Certificate: "device_managed", Trust: "verified", Cleanup: "device_owned"}}}
	d.cleanup()
	if got := d.state.HTTPS.Cleanup; got != "device_owned" {
		t.Fatal("device-managed CA reported as task-managed after cleanup:", got)
	}
}

// Environment recovery rewrites the task's last capture state; it must not
// turn a device-managed certificate into a task-restored one.
func TestEnvironmentRecoveryKeepsDeviceManagedCertificateState(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	task := runtimeTask(t, s, p)
	err := s.transaction(func(tx *sql.Tx) error {
		current, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		current.DeviceCapture = &DeviceCaptureState{Serial: current.DeviceSerial, RunID: "environment-recovery", Status: "ready", Cleanup: "failed", HTTPS: HTTPSState{Mode: "auto", Certificate: "device_managed", Trust: "verified", Cleanup: "failed"}}
		return save(tx, "task", current.ID, current)
	})
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeIntegration(s, "fake")
	defer rt.Close()
	rt.recordEnvironmentRestore(&deviceJournal{Serial: task.DeviceSerial, TaskID: task.ID, RunID: "environment-recovery"}, nil)
	var saved Task
	if err = s.transaction(func(tx *sql.Tx) error {
		var e error
		saved, e = get[Task](tx, "task", task.ID)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if saved.DeviceCapture == nil || saved.DeviceCapture.HTTPS.Cleanup != "device_owned" {
		t.Fatal("device-managed CA rewritten by environment recovery:", saved.DeviceCapture)
	}
}
