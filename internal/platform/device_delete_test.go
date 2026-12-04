package platform

import (
	"context"
	"database/sql"
	"testing"
)

func TestDeviceUnregisterPreservesTaskBindingsAndRecovery(t *testing.T) {
	for _, kind := range []string{moduleQueueKind, "resource_capture", "device_journal"} {
		t.Run(kind, func(t *testing.T) {
			s := testStore(t)
			p := executionProject(t, s, testProject(t, s))
			task := runtimeTask(t, s, p)
			serial := task.DeviceSerial
			d := mustDeviceIntegration(t, s)
			h, e := NewHandlerWithIntegrations(s, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: d})
			if e != nil {
				t.Fatal(e)
			}
			value := any(QueueEntry{ID: "busy-record", TaskID: task.ID, ProjectID: p.ID, Status: "queued"})
			recordID := "busy-record"
			if kind == "resource_capture" {
				value = ResourceCapture{ID: recordID, Serial: serial, Status: "running"}
			}
			if kind == "device_journal" {
				value = sealedDeviceJournal{}
				recordID = "capture:" + serial
			}
			if e = s.transaction(func(tx *sql.Tx) error { return save(tx, kind, recordID, value) }); e != nil {
				t.Fatal(e)
			}
			w := call(h, "DELETE", "/api/devices/"+serial, "")
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			rows, _ := s.RegisteredDevices()
			if len(rows) != 0 {
				t.Fatal("device still registered", rows)
			}
			current, _ := s.Task(task.ID)
			if current.DeviceSerial != serial {
				t.Fatal("historical binding removed")
			}
			if e = s.transaction(func(tx *sql.Tx) error {
				project, e := get[Project](tx, "project", p.ID)
				if e == nil && project.DeviceSerial != serial {
					t.Fatal("project default rewritten")
				}
				return e
			}); e != nil {
				t.Fatal(e)
			}
			if _, e = s.Action(task.ID, "start"); e == nil {
				t.Fatal("unregistered device task admitted")
			}
			if e = (deviceRegistry{store: s}).Delete(context.Background(), serial); e != errNotFound {
				t.Fatal("missing device deletion", e)
			}
		})
	}
}
