package session

import (
	"baiz/internal/host"
	"fmt"
	"os"
	"path/filepath"
)

// An OS lock rejects concurrent writers and releases automatically after a crash.
func Lock(root, id string) (func(), error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(root, id+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = host.TryLock(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("session already running: %w", err)
	}
	return func() { host.Unlock(f); f.Close() }, nil
}
