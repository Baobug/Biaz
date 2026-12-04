package platform

import (
	"baiz/internal/device"
	"database/sql"
	"strings"
)

func requireDeviceTx(tx *sql.Tx, serial string) error {
	if serial == "" || len(serial) > 128 || strings.ContainsAny(serial, "\x00\r\n\t ") {
		return bad("请选择已登记的执行设备或模拟器")
	}
	d, e := get[device.Device](tx, "device", "android:"+serial)
	if e == errNotFound {
		return bad("执行设备尚未登记，请先在设备页登记")
	}
	if e != nil {
		return e
	}
	if d.Serial != serial || !d.Registered {
		return bad("执行设备尚未登记，请先在设备页登记")
	}
	return nil
}

// Optional source attribution never makes a shared resource require a project.
func optionalContextInTx(tx *sql.Tx, pid, tid string, write bool) error {
	if pid == "" && tid == "" {
		return nil
	}
	_, _, e := contextInTx(tx, pid, tid, write)
	return e
}
func (s *Store) ValidateResourceContext(pid, tid string, write bool) error {
	return s.transaction(func(tx *sql.Tx) error { return optionalContextInTx(tx, pid, tid, write) })
}
func (s *Store) deviceRegistered(serial string) (bool, error) {
	out := false
	e := s.transaction(func(tx *sql.Tx) error {
		v, e := get[map[string]any](tx, "device", "android:"+serial)
		if e == errNotFound {
			return nil
		}
		out = e == nil && v["serial"] == serial
		return e
	})
	return out, e
}
