package platform

import (
	"baiz/internal/host"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type DirectoryOpener func(context.Context, string) error

func nativeDirectoryOpener(ctx context.Context, path string) error {
	return host.OpenExternal(ctx, path)
}

func (s *Store) managedTaskDirectory(task Task) (string, error) {
	if task.Status == "deleting" {
		return "", conflict("任务正在删除")
	}
	path, err := s.taskDirectory(task)
	if err != nil {
		return "", err
	}
	base := s.taskStorageRoot(task)
	canonicalRoot, err := filepath.EvalSymlinks(base)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if os.IsNotExist(err) {
		return "", conflict("任务工作目录尚未生成")
	}
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(base, path)
	if err != nil {
		return "", err
	}
	if resolved != filepath.Join(canonicalRoot, relative) {
		return "", conflict("任务目录包含符号链接，未打开外部位置")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", conflict("任务工作目录不是文件夹")
	}
	return path, nil
}

func (s *Store) registerTaskDirectory(mux *http.ServeMux, opener DirectoryOpener) {
	if opener == nil {
		opener = nativeDirectoryOpener
	}
	mux.HandleFunc("POST /api/tasks/{id}/directory/open", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		task, err := s.Task(r.PathValue("id"))
		if err != nil {
			respond(w, 200, nil, err)
			return
		}
		path, err := s.managedTaskDirectory(task)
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

func (s *Store) resultDirectory(task Task) (string, error) {
	if task.Status == "deleting" {
		return "", conflict("任务正在删除")
	}
	workspace, err := s.taskDirectory(task)
	if err != nil {
		return "", err
	}
	path := filepath.Join(workspace, "result")
	storageRoot, err := filepath.EvalSymlinks(s.taskStorageRoot(task))
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(s.taskStorageRoot(task), path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if os.IsNotExist(err) {
		return "", conflict("result 文件夹尚未生成，请先生成最终报告")
	}
	if err != nil {
		return "", err
	}
	if resolved != filepath.Join(storageRoot, relative) {
		return "", conflict("任务目录包含符号链接，未打开外部位置")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", conflict("result 不是文件夹")
	}
	return path, nil
}

func (s *Store) registerResultDirectory(mux *http.ServeMux, opener DirectoryOpener) {
	if opener == nil {
		opener = nativeDirectoryOpener
	}
	mux.HandleFunc("POST /api/tasks/{id}/result/open", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		task, err := s.Task(r.PathValue("id"))
		if err != nil {
			respond(w, 200, nil, err)
			return
		}
		path, err := s.resultDirectory(task)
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
		respond(w, 200, map[string]any{"opened": true, "path": path}, nil)
	})
}
