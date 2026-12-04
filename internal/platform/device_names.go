package platform

import (
	"database/sql"
	"strings"
	"unicode"
	"unicode/utf8"

	"baiz/internal/device"
)

// Renaming is registry metadata only; serials and execution snapshots stay fixed.
func (s *Store) RenameDevice(serial, name string) (device.Device, error) {
	var out device.Device
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return out, bad("设备名称需要 1–64 个字符，不能包含控制字符")
	}
	e := s.transaction(func(tx *sql.Tx) error {
		var e error
		out, e = get[device.Device](tx, "device", "android:"+serial)
		if e != nil {
			return e
		}
		out.Registered = true
		out.Name = name
		return save(tx, "device", "android:"+serial, out)
	})
	return out, e
}
