package execution

import (
	"baiz/internal/host"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func Path(root, name string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	path := name
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path outside task workspace")
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if host.PrivateComponent(part) {
			return "", fmt.Errorf("private runtime path")
		}
	}
	cur := root
	parts := strings.Split(rel, string(filepath.Separator))
	for _, part := range parts {
		if err := host.ValidateComponent(part); err != nil {
			return "", err
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 || host.ReparsePoint(cur) {
			return "", fmt.Errorf("symlinks are not allowed")
		}
	}
	return path, nil
}
func Write(root, name string, data []byte) error {
	path, err := Path(root, name)
	if err != nil {
		return err
	}
	mode := os.FileMode(0600)
	if info, statErr := os.Lstat(path); statErr == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("write target must be a regular file")
		}
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".baiz-write-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
