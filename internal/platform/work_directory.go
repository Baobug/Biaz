package platform

import (
	"baiz/internal/host"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const taskTemporaryFolder = ".baiz-tmp"

type WorkDirectorySettings struct {
	Path           string `json:"path"`
	DefaultPath    string `json:"default_path"`
	ProjectsPath   string `json:"projects_path"`
	SamplesPath    string `json:"samples_path"`
	DownloadsPath  string `json:"downloads_path"`
	UpdatedAt      string `json:"updated_at,omitempty"`
	Available      bool   `json:"available"`
	PendingExports int    `json:"pending_exports"`
	FailedExports  int    `json:"failed_exports"`
}

type DirectoryPicker func(context.Context) (path string, cancelled bool, err error)

func (s *Store) initWorkDirectories() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS task_file_exports(task_id TEXT PRIMARY KEY,revision TEXT NOT NULL,body BLOB NOT NULL,last_error TEXT NOT NULL DEFAULT '');`)
	return err
}

func (s *Store) workRootTx(tx *sql.Tx) (string, error) {
	value, err := get[WorkDirectorySettings](tx, "system_settings", "work-directory")
	if err == errNotFound {
		return s.Root, nil
	}
	if err != nil {
		return "", err
	}
	return value.Path, nil
}

func (s *Store) WorkDirectorySettings() (WorkDirectorySettings, error) {
	out := WorkDirectorySettings{DefaultPath: s.Root}
	err := s.transaction(func(tx *sql.Tx) error {
		value, err := get[WorkDirectorySettings](tx, "system_settings", "work-directory")
		if err != nil && err != errNotFound {
			return err
		}
		out.Path = value.Path
		out.UpdatedAt = value.UpdatedAt
		if out.Path == "" {
			out.Path = s.Root
		}
		return tx.QueryRow("SELECT count(*),coalesce(sum(last_error<>''),0) FROM task_file_exports").Scan(&out.PendingExports, &out.FailedExports)
	})
	info, statErr := os.Stat(out.Path)
	out.Available = statErr == nil && info.IsDir()
	out.ProjectsPath = filepath.Join(out.Path, "workspaces")
	out.SamplesPath = filepath.Join(out.Path, "samples")
	out.DownloadsPath = filepath.Join(out.Path, "appstore-downloads")
	return out, err
}

func (s *Store) activeWorkTx(tx *sql.Tx) error {
	if len(s.replayActive) > 0 {
		return &Error{409, "流量正在重放，请等待完成后修改工作目录"}
	}
	if len(s.runtimeActive) > 0 {
		return &Error{409, "任务执行进程尚未退出，请等待结束后修改工作目录"}
	}
	for _, kind := range []string{"task", "appstore_download", "resource_capture", "runtime_run"} {
		rows, err := list[map[string]any](tx, kind)
		if err != nil {
			return err
		}
		for _, row := range rows {
			switch row["status"] {
			case "running", "queued", "requested", "downloading", "deleting":
				return &Error{409, "存在执行、排队、下载或采集操作，请结束后修改工作目录"}
			}
		}
	}
	return nil
}

func (s *Store) SetWorkDirectory(path string) (WorkDirectorySettings, error) {
	path = strings.TrimSpace(path)
	if path == "" || len(path) > 4096 || !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return WorkDirectorySettings{}, bad("请填写有效的本机绝对目录路径")
	}
	path = filepath.Clean(path)
	if filepath.Dir(path) == path {
		return WorkDirectorySettings{}, bad("请选择专用工作文件夹，不能使用磁盘根目录")
	}
	err := s.transaction(func(tx *sql.Tx) error {
		if err := s.activeWorkTx(tx); err != nil {
			return err
		}
		projects, err := list[Project](tx, "project")
		if err != nil {
			return err
		}
		validPlacement := func(candidate string) bool {
			for _, project := range projects {
				base := project.WorkDirectory
				if base == "" {
					base = filepath.Join(s.projectStorageRoot(project), "workspaces", project.ID)
				}
				if canonical, err := filepath.EvalSymlinks(base); err == nil {
					base = canonical
				}
				rel, err := filepath.Rel(base, candidate)
				if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					return false
				}
			}
			return true
		}
		if !validPlacement(path) {
			return bad("工作目录不能放在已有项目或任务文件夹内")
		}
		if err := os.MkdirAll(path, 0700); err != nil {
			return bad("工作目录无法创建或访问")
		}
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil {
			return bad("无法解析工作目录")
		}
		path = canonical
		if !validPlacement(path) {
			return bad("工作目录不能放在已有项目或任务文件夹内")
		}
		for _, name := range []string{"workspaces", "samples", "resources", "appstore-downloads"} {
			if _, err = workspaceDir(path, name); err != nil {
				return bad("工作目录包含不可用的子目录或符号链接")
			}
		}
		file, err := os.CreateTemp(path, ".baiz-write-check-*")
		if err != nil {
			return bad("工作目录不可写")
		}
		name := file.Name()
		closeErr := file.Close()
		removeErr := os.Remove(name)
		if closeErr != nil || removeErr != nil {
			return bad("工作目录写入校验失败")
		}
		return save(tx, "system_settings", "work-directory", WorkDirectorySettings{Path: path, UpdatedAt: now()})
	})
	if err != nil {
		return WorkDirectorySettings{}, err
	}
	return s.WorkDirectorySettings()
}

func safeStorageID(value string) bool {
	if value == "" || len(value) > 180 || value == "." || value == ".." {
		return false
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (s *Store) projectStorageRoot(project Project) string {
	if project.StorageRoot != "" {
		return project.StorageRoot
	}
	return s.Root
}
func (s *Store) taskStorageRoot(task Task) string {
	if task.StorageRoot != "" {
		return task.StorageRoot
	}
	return s.Root
}
func (s *Store) sampleStorageRoot(sample Sample) string {
	if sample.StorageRoot != "" {
		return sample.StorageRoot
	}
	return s.Root
}

func (s *Store) taskDirectory(task Task) (string, error) {
	if !safeStorageID(task.ProjectID) || !safeStorageID(task.ID) {
		return "", bad("任务目录标识无效")
	}
	expected := filepath.Join(s.taskStorageRoot(task), "workspaces", task.ProjectID, task.ID)
	if task.WorkDirectory != "" && filepath.Clean(task.WorkDirectory) != expected {
		return "", bad("任务目录与托管位置不匹配")
	}
	return expected, nil
}

func (s *Store) bindTaskDirectoryTx(tx *sql.Tx, task *Task) error {
	if task.WorkDirectory == "" {
		project, err := get[Project](tx, "project", task.ProjectID)
		if err != nil {
			return err
		}
		task.StorageRoot = s.projectStorageRoot(project)
		// Existing tasks keep their original data-directory workspace on resume.
		var persisted Task
		if old, err := get[Task](tx, "task", task.ID); err == nil {
			persisted = old
		}
		if persisted.ID != "" && persisted.WorkDirectory == "" && persisted.StorageRoot == "" {
			task.StorageRoot = s.Root
		}
	}
	return s.ensureTaskDirectory(task)
}

func (s *Store) ensureTaskDirectory(task *Task) error {
	dir, err := s.taskDirectory(*task)
	if err != nil {
		return err
	}
	root := s.taskStorageRoot(*task)
	if err = requireStorageDirectory(root); err != nil {
		return err
	}
	if _, err = workspaceDir(root, filepath.Join("workspaces", task.ProjectID, task.ID)); err != nil {
		return err
	}
	task.WorkDirectory = dir
	for _, name := range []string{"artifacts", "evidence"} {
		if _, err = workspaceDir(dir, name); err != nil {
			return err
		}
	}
	if _, err = workspaceDir(dir, taskTemporaryFolder); err != nil {
		return err
	}
	manifest, _ := json.MarshalIndent(map[string]any{"project_id": task.ProjectID, "task_id": task.ID, "name": task.Name, "temporary_directory": taskTemporaryFolder}, "", "  ")
	return workspaceWrite(dir, ".baiz-task.json", manifest)
}

func (s *Store) sampleFile(sample Sample) (string, error) {
	if !safeStorageID(sample.ID) {
		return "", bad("样本标识无效")
	}
	root := s.sampleStorageRoot(sample)
	if _, err := workspaceDir(root, "samples"); err != nil {
		return "", err
	}
	path := filepath.Join(root, "samples", sample.ID+".blob")
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", bad("样本不是普通文件")
	}
	return path, nil
}

func (s *Store) samplePath(id string) (string, error) {
	var sample Sample
	err := s.transaction(func(tx *sql.Tx) error { var err error; sample, err = get[Sample](tx, "sample", id); return err })
	if err != nil {
		return "", err
	}
	return s.sampleFile(sample)
}

func (s *Store) captureDirectory(job ResourceCapture) (string, error) {
	if !safeStorageID(job.ID) {
		return "", bad("采集记录标识无效")
	}
	root := job.StorageRoot
	if root == "" {
		root = s.Root
	}
	relative := filepath.Join("resources", job.ID)
	if job.Directory != "" {
		if job.ProjectID != "" {
			if !safeStorageID(job.ProjectID) {
				return "", bad("项目标识无效")
			}
			relative = filepath.Join("workspaces", job.ProjectID, "resources", job.ID)
		}
		if job.TaskID != "" {
			if !safeStorageID(job.TaskID) {
				return "", bad("任务标识无效")
			}
			relative = filepath.Join("workspaces", job.ProjectID, job.TaskID, "captures", job.ID)
		}
		if filepath.Join(root, relative) != filepath.Clean(job.Directory) {
			return "", bad("采集目录与托管位置不匹配")
		}
	}
	if err := requireStorageDirectory(root); err != nil {
		return "", err
	}
	return workspaceDir(root, relative)
}

func nativeDirectoryPicker(ctx context.Context) (string, bool, error) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "osascript", "-e", `POSIX path of (choose folder with prompt "选择 Baiz 工作目录")`)
	case "windows":
		cmd = exec.CommandContext(ctx, "powershell", "-NoProfile", "-STA", "-Command", `[Console]::OutputEncoding=New-Object System.Text.UTF8Encoding($false); Add-Type -AssemblyName System.Windows.Forms; $dialog=New-Object System.Windows.Forms.FolderBrowserDialog; $dialog.Description='Select Baiz workspace'; if($dialog.ShowDialog() -eq 'OK'){[Console]::Write($dialog.SelectedPath)}`)
	default:
		if binary, err := exec.LookPath("zenity"); err == nil {
			cmd = exec.CommandContext(ctx, binary, "--file-selection", "--directory", "--title=选择 Baiz 工作目录")
		} else {
			return "", false, &Error{501, "本机未提供文件夹选择器，请手工输入目录路径"}
		}
	}
	cmd.WaitDelay = time.Second
	raw, err := host.Output(cmd)
	if ctx.Err() != nil {
		return "", false, &Error{408, "文件夹选择已超时或取消，请重新选择"}
	}
	if err != nil {
		if runtime.GOOS == "darwin" && strings.Contains(string(exitStderr(err)), "-128") || runtime.GOOS != "darwin" && isPickerCancel(err) {
			return "", true, nil
		}
		return "", false, &Error{503, "无法打开本机文件夹选择器，请手工填写路径"}
	}
	path := strings.TrimSpace(string(raw))
	return path, path == "", nil
}
func exitStderr(err error) []byte {
	if e, ok := err.(*exec.ExitError); ok {
		return e.Stderr
	}
	return nil
}
func isPickerCancel(err error) bool { e, ok := err.(*exec.ExitError); return ok && e.ExitCode() == 1 }

func (s *Store) registerWorkDirectory(mux *http.ServeMux, picker DirectoryPicker) {
	if picker == nil {
		picker = nativeDirectoryPicker
	}
	var pickerMu sync.Mutex
	mux.HandleFunc("GET /api/settings/work-directory", func(w http.ResponseWriter, r *http.Request) {
		value, err := s.WorkDirectorySettings()
		respond(w, 200, value, err)
	})
	mux.HandleFunc("PUT /api/settings/work-directory", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Path string `json:"path"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		value, err := s.SetWorkDirectory(body.Path)
		respond(w, 200, value, err)
	})
	mux.HandleFunc("POST /api/settings/work-directory/select", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		if !pickerMu.TryLock() {
			respond(w, 409, nil, &Error{409, "文件夹选择窗口已打开"})
			return
		}
		defer pickerMu.Unlock()
		ctx, cancel := context.WithTimeout(r.Context(), 85*time.Second)
		defer cancel()
		path, cancelled, err := picker(ctx)
		respond(w, 200, map[string]any{"path": path, "cancelled": cancelled}, err)
	})
}

func terminalTask(status string) bool {
	return status == "completed" || status == "failed" || status == "cancelled"
}

func requireStorageDirectory(path string) error {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return &Error{503, "工作目录不可用，请恢复原目录或在系统设置中重新选择"}
	}
	return nil
}
