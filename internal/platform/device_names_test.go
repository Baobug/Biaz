package platform

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"baiz/internal/device"
)

func TestDeviceNameIsOfflineMetadataAndPreservedByProbeSave(t *testing.T) {
	s := testStore(t)
	p := executionProject(t, s, testProject(t, s))
	original, _ := s.RegisteredDevices()
	serial := original[0].Serial
	task := runtimeTask(t, s, p)
	named, e := s.RenameDevice(serial, "  安卓审查 · A机  ")
	if e != nil || named.Name != "安卓审查 · A机" || named.Serial != serial {
		t.Fatal(named, e)
	}
	// A concurrent inventory/root update may hold an old empty name. Registry
	// metadata must survive that update without changing immutable task bindings.
	if e = (deviceRegistry{store: s}).Save(context.Background(), device.Device{Serial: serial, Platform: "android", State: "offline", Model: "Updated model", AVDName: "Baiz_API_35", DeviceName: "Pixel audit", Emulator: true, Registered: true}); e != nil {
		t.Fatal(e)
	}
	stored, _ := s.RegisteredDevices()
	if stored[0].Name != named.Name || stored[0].State != "offline" || stored[0].AVDName != "Baiz_API_35" || stored[0].DeviceName != "Pixel audit" {
		t.Fatal("probe overwrote custom name", stored)
	}
	frozen, _ := s.Task(task.ID)
	if frozen.DeviceSerial != serial {
		t.Fatal("rename changed task binding")
	}
	h, _ := NewHandlerWithIntegrations(s, t.TempDir(), "127.0.0.1:39190", Integrations{Devices: mustDeviceIntegration(t, s)})
	for _, name := range []string{"", "\n\t", strings.Repeat("中", 65), "control\x00name"} {
		if _, e = s.RenameDevice(serial, name); e == nil {
			t.Fatal("invalid name accepted", name)
		}
	}
	if _, e = s.RenameDevice("missing", "name"); e == nil {
		t.Fatal("unregistered serial renamed")
	}
	r := call(h, "POST", "/api/devices/"+serial+"/name", `{"name":"离线设备新名称"}`)
	if r.Code != 200 || !strings.Contains(r.Body.String(), "离线设备新名称") {
		t.Fatal(r.Code, r.Body)
	}
	if e = s.transaction(func(tx *sql.Tx) error {
		var d device.Device
		d, e = get[device.Device](tx, "device", "android:"+serial)
		if e == nil && d.Serial != serial {
			t.Fatal("serial mutated")
		}
		return e
	}); e != nil {
		t.Fatal(e)
	}
}
func mustDeviceIntegration(t *testing.T, s *Store) *DeviceIntegration {
	t.Helper()
	d, e := NewDeviceIntegration(s, "/not-used/adb", "/not-used/emulator")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { d.Close() })
	return d
}
