package platform

import (
	"baiz/internal/appidentity"
	"baiz/internal/host"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The executor can change its workspace. Host-side preparation must never follow
// a symlink left by a previous turn into another project or the credential store.
func workspaceDir(root, relative string) (string, error) {
	clean := filepath.Clean(relative)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("工作目录路径无效")
	}
	current := root
	for _, part := range strings.Split(clean, string(filepath.Separator)) {
		if part == "." || part == "" {
			continue
		}
		if e := host.ValidateComponent(part); e != nil {
			return "", e
		}
		current = filepath.Join(current, part)
		info, e := os.Lstat(current)
		if os.IsNotExist(e) {
			if e = os.Mkdir(current, 0700); e != nil && !os.IsExist(e) {
				return "", e
			}
			// Another capture writer may have created this directory after Lstat.
			// Recheck its type; accepting EEXIST must not accept a symlink.
			info, e = os.Lstat(current)
		}
		if e != nil {
			return "", e
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || host.ReparsePoint(current) {
			return "", fmt.Errorf("工作目录包含符号链接或非目录，拒绝准备：%s", part)
		}
	}
	return current, nil
}
func workspaceFile(root, relative string, write func(*os.File) error) error {
	dir, e := workspaceDir(root, filepath.Dir(relative))
	if e != nil {
		return e
	}
	file, e := os.CreateTemp(dir, ".preparing-*")
	if e != nil {
		return e
	}
	name := file.Name()
	defer os.Remove(name)
	if e = write(file); e != nil {
		file.Close()
		return e
	}
	if e = file.Close(); e != nil {
		return e
	}
	return os.Rename(name, filepath.Join(root, relative))
}
func workspaceWrite(root, relative string, raw []byte) error {
	return workspaceFile(root, relative, func(file *os.File) error { _, e := file.Write(raw); return e })
}
func workspaceSample(root, relative, source string, sample Sample) error {
	if _, err := workspaceDir(root, filepath.Dir(relative)); err != nil {
		return err
	}
	// Reuse verified staged inputs across modules and resumed turns. Validate
	// content, not just size/mtime, because a worker can alter its workspace.
	if stagedFileMatches(root, relative, sample.Size, sample.SHA256) {
		return nil
	}
	return workspaceFile(root, relative, func(dest *os.File) error {
		input, e := os.Open(source)
		if e != nil {
			return e
		}
		defer input.Close()
		hash := sha256.New()
		size, e := io.Copy(io.MultiWriter(dest, hash), io.LimitReader(input, sample.Size+1))
		if e != nil {
			return e
		}
		if size != sample.Size || hex.EncodeToString(hash.Sum(nil)) != sample.SHA256 {
			return fmt.Errorf("样本 %s 大小或哈希不匹配", sample.ID)
		}
		return nil
	})
}

func stagedFileMatches(root, relative string, size int64, digest string) bool {
	return stagedFileMatchesContext(context.Background(), root, relative, size, digest)
}

type stagedContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r stagedContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func stagedFileMatchesContext(ctx context.Context, root, relative string, size int64, digest string) bool {
	if ctx.Err() != nil {
		return false
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer r.Close()
	info, err := r.Lstat(relative)
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return false
	}
	f, err := r.Open(relative)
	if err != nil {
		return false
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(stagedContextReader{ctx, f}, size+1))
	return err == nil && n == size && hex.EncodeToString(hash.Sum(nil)) == digest
}

// Keep replaced generated catalogs as history rather than deleting their contents.
// Rename moves the entry itself, so a symlink is never traversed.
func preserveRuntimeInputs(root, relative string) error {
	parent, err := workspaceDir(root, filepath.Dir(relative))
	if err != nil {
		return err
	}
	source := filepath.Join(parent, filepath.Base(relative))
	if _, err = os.Lstat(source); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	history, err := workspaceDir(root, filepath.Join(appidentity.AgentDirectory(root), "input-history", id("inputs")))
	if err != nil {
		return err
	}
	return os.Rename(source, filepath.Join(history, filepath.Base(relative)))
}
