package platform

import (
	"database/sql"
	"testing"

	"baiz/internal/device"
)

func TestProjectDefaultDeviceValidation(t *testing.T) {
	s := testStore(t)
	if err := s.transaction(func(tx *sql.Tx) error {
		return save(tx, "device", "android:emulator-5554", device.Device{Serial: "emulator-5554", Platform: "android", Registered: true, State: "offline", RootStatus: "unknown"})
	}); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject("设备项目", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	read := func() Project {
		var stored Project
		if err := s.transaction(func(tx *sql.Tx) error {
			var e error
			stored, e = get[Project](tx, "project", p.ID)
			return e
		}); err != nil {
			t.Fatal(err)
		}
		return stored
	}
	if _, err = s.UpdateProject(p.ID, p.Name, "", "emulator-5554", nil); err != nil {
		t.Fatal("set default device", err)
	}
	if stored := read(); stored.DeviceSerial != "emulator-5554" {
		t.Fatal("device not persisted", stored)
	}
	if _, err = s.UpdateProject(p.ID, p.Name, "", "", nil); err == nil {
		t.Fatal("required device cleared")
	}
	if stored := read(); stored.DeviceSerial != "emulator-5554" {
		t.Fatal("failed update mutated device")
	}

	if _, err = s.UpdateProject(p.ID, p.Name, "", "emulator-unknown", nil); err == nil {
		t.Fatal("unknown device accepted")
	}
}
