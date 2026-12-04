package platform

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"baiz/internal/host"
)

func (s *Store) toolsDirectory() (string, error) {
	path := filepath.Join(s.Root, "tools")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return path, conflict("工具目录尚未生成，安装工具后会自动创建")
	}
	if err != nil {
		return path, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || host.ReparsePoint(path) {
		return path, conflict("工具目录不是普通文件夹，未打开外部位置")
	}
	base, err := filepath.EvalSymlinks(s.Root)
	if err != nil {
		return path, err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path, err
	}
	if resolved != filepath.Join(base, "tools") {
		return path, conflict("工具目录指向外部位置，未打开")
	}
	return path, nil
}

func (s *Store) registerToolsDirectory(mux *http.ServeMux, opener DirectoryOpener) {
	if opener == nil {
		opener = nativeDirectoryOpener
	}
	mux.HandleFunc("POST /api/runtime/tools-directory/open", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		path, err := s.toolsDirectory()
		if err != nil {
			respond(w, 200, nil, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err = opener(ctx, path); err != nil {
			respond(w, 503, nil, &Error{503, err.Error()})
			return
		}
		reply(w, 200, map[string]any{"opened": true, "path": path})
	})
}
