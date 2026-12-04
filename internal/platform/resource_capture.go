package platform

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type RuntimeResource struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	SampleID string `json:"sample_id,omitempty"`
}
type ResourceCapture struct {
	SampleRoot  string            `json:"sample_storage_root,omitempty"`
	StorageRoot string            `json:"storage_root,omitempty"`
	Directory   string            `json:"directory,omitempty"`
	ID          string            `json:"id"`
	ProjectID   string            `json:"project_id"`
	TaskID      string            `json:"task_id,omitempty"`
	Serial      string            `json:"serial"`
	Package     string            `json:"package"`
	APKs        bool              `json:"apks"`
	Logs        bool              `json:"logs"`
	Status      string            `json:"status"`
	Files       []RuntimeResource `json:"files"`
	Warnings    []string          `json:"warnings"`
	Error       string            `json:"error,omitempty"`
	CreatedAt   string            `json:"created_at"`
	UpdatedAt   string            `json:"updated_at"`
}

func (d *DeviceIntegration) registerCaptureRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/resources", d.request(func(w http.ResponseWriter, r *http.Request) {
		pid, tid := r.URL.Query().Get("project_id"), r.URL.Query().Get("task_id")
		out := []ResourceCapture{}
		e := d.store.transaction(func(tx *sql.Tx) error {
			if e := optionalContextInTx(tx, pid, tid, false); e != nil {
				return e
			}
			rows, e := list[ResourceCapture](tx, "resource_capture")
			for _, v := range rows {
				if (pid == "" || v.ProjectID == pid) && (tid == "" || v.TaskID == tid) {
					out = append(out, v)
				}
			}
			return e
		})
		respond(w, 200, out, e)
	}))
	mux.HandleFunc("POST /api/resources", d.request(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ProjectID string `json:"project_id"`
			TaskID    string `json:"task_id"`
			Serial    string `json:"serial"`
			Package   string `json:"package"`
			APKs      bool   `json:"apks"`
			Logs      bool   `json:"logs"`
		}
		if !jsonBody(w, r, &in) {
			return
		}
		bound, e := d.store.deviceRegistered(in.Serial)
		if e != nil {
			respond(w, 400, nil, e)
			return
		}
		if !bound {
			respond(w, 403, nil, &Error{403, "请先登记设备"})
			return
		}
		job := ResourceCapture{ID: id("capture"), ProjectID: in.ProjectID, TaskID: in.TaskID, Serial: in.Serial, Package: in.Package, APKs: in.APKs, Logs: in.Logs, Status: "running", Files: []RuntimeResource{}, Warnings: []string{}, CreatedAt: now(), UpdatedAt: now()}
		// Validate scope and reserve the device in the same transaction as the audit row.
		e = d.store.transaction(func(tx *sql.Tx) error {
			if e := requireDeviceTx(tx, job.Serial); e != nil {
				return e
			}
			if e := optionalContextInTx(tx, job.ProjectID, job.TaskID, true); e != nil {
				return e
			}
			rows, e := list[ResourceCapture](tx, "resource_capture")
			if e != nil {
				return e
			}
			active := 0
			for _, v := range rows {
				if v.Status == "running" {
					active++
					if v.Serial == job.Serial {
						return &Error{409, "该设备已有资源采集任务"}
					}
				}
			}
			if active >= 2 {
				return &Error{409, "资源采集并发已满，请稍后重试"}
			}
			root, rootErr := d.store.workRootTx(tx)
			if rootErr != nil {
				return rootErr
			}
			job.StorageRoot = root
			job.SampleRoot = root
			if job.ProjectID != "" {
				project, err := get[Project](tx, "project", job.ProjectID)
				if err != nil {
					return err
				}
				job.StorageRoot = d.store.projectStorageRoot(project)
				job.Directory = filepath.Join(job.StorageRoot, "workspaces", job.ProjectID, "resources", job.ID)
			}
			if job.TaskID != "" {
				task, err := get[Task](tx, "task", job.TaskID)
				if err != nil {
					return err
				}
				job.StorageRoot = d.store.taskStorageRoot(task)
				job.ProjectID = task.ProjectID
				taskDir, err := d.store.taskDirectory(task)
				if err != nil {
					return err
				}
				job.Directory = filepath.Join(taskDir, "captures", job.ID)
			}
			if job.Directory == "" {
				job.Directory = filepath.Join(job.StorageRoot, "resources", job.ID)
			}
			if _, err := d.store.captureDirectory(job); err != nil {
				return err
			}
			return save(tx, "resource_capture", job.ID, job)
		})
		if e != nil {
			respond(w, 400, nil, e)
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		d.captureMu.Lock()
		d.captures[job.ID] = cancel
		d.captureMu.Unlock()
		d.active.Add(1)
		go func() {
			defer d.active.Done()
			defer cancel()
			defer func() { d.captureMu.Lock(); delete(d.captures, job.ID); d.captureMu.Unlock() }()
			d.collect(ctx, job)
		}()
		reply(w, 202, job)
	}))
	mux.HandleFunc("POST /api/resources/{id}/cancel", d.request(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ProjectID string `json:"project_id"`
			TaskID    string `json:"task_id"`
		}
		if !jsonBody(w, r, &in) {
			return
		}
		var job ResourceCapture
		e := d.store.transaction(func(tx *sql.Tx) error {
			var e error
			job, e = get[ResourceCapture](tx, "resource_capture", r.PathValue("id"))
			if e != nil {
				return e
			}
			if in.ProjectID != "" && job.ProjectID != in.ProjectID || in.TaskID != "" && job.TaskID != in.TaskID {
				return &Error{403, "采集任务不属于当前上下文"}
			}
			return nil
		})
		if e == nil {
			d.captureMu.Lock()
			cancel := d.captures[job.ID]
			if cancel != nil {
				cancel()
			}
			d.captureMu.Unlock()
		}
		respond(w, 200, map[string]bool{"requested": e == nil}, e)
	}))
	mux.HandleFunc("GET /api/resources/{id}/files/{file}", d.request(func(w http.ResponseWriter, r *http.Request) {
		var job ResourceCapture
		var file RuntimeResource
		e := d.store.transaction(func(tx *sql.Tx) error {
			var e error
			job, e = get[ResourceCapture](tx, "resource_capture", r.PathValue("id"))
			if e != nil {
				return e
			}
			pid, tid := r.URL.Query().Get("project_id"), r.URL.Query().Get("task_id")
			if (pid != "" && job.ProjectID != pid) || (tid != "" && job.TaskID != tid) {
				return &Error{403, "资源不属于当前上下文"}
			}
			if e = optionalContextInTx(tx, pid, tid, false); e != nil {
				return e
			}
			for _, f := range job.Files {
				if f.ID == r.PathValue("file") {
					file = f
					return nil
				}
			}
			return errNotFound
		})
		if e != nil {
			respond(w, 200, nil, e)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", file.Name))
		dir, dirErr := d.store.captureDirectory(job)
		if dirErr != nil {
			respond(w, 500, nil, dirErr)
			return
		}
		http.ServeFile(w, r, filepath.Join(dir, file.Name))
	}))
}
func (d *DeviceIntegration) collect(ctx context.Context, job ResourceCapture) {
	dir, dirErr := d.store.captureDirectory(job)
	if dirErr != nil {
		job.Status = "failed"
		job.Error = "无法准备资源采集目录"
		job.UpdatedAt = now()
		_ = d.store.transaction(func(tx *sql.Tx) error { return save(tx, "resource_capture", job.ID, job) })
		return
	}
	result, err := d.manager.Capture(ctx, job.Serial, job.Package, dir, job.APKs, job.Logs)
	job.Warnings = result.Warnings
	job.Status = "completed"
	if err != nil {
		job.Status = "failed"
		job.Error = err.Error()
	}
	if ctx.Err() != nil {
		job.Status = "cancelled"
	}
	if len(job.Warnings) > 0 && err == nil {
		job.Status = "partial"
	}
	job.UpdatedAt = now()
	samples := []Sample{}
	for _, f := range result.Files {
		if ctx.Err() != nil {
			break
		}
		input, e := os.Open(f.Path)
		if e != nil {
			job.Warnings = append(job.Warnings, "资源校验失败："+f.Name)
			job.Status = "partial"
			continue
		}
		hash := sha256.New()
		size, e := io.Copy(hash, captureContextReader{ctx: ctx, reader: input})
		input.Close()
		if e != nil {
			job.Warnings = append(job.Warnings, "资源校验失败："+f.Name)
			job.Status = "partial"
			continue
		}
		item := RuntimeResource{ID: id("resource"), Name: f.Name, Kind: f.Kind, Size: size, SHA256: hex.EncodeToString(hash.Sum(nil))}
		if f.Kind == "apk" {
			sampleRoot := job.SampleRoot
			if sampleRoot == "" {
				sampleRoot = job.StorageRoot
			}
			sample := Sample{StorageRoot: sampleRoot, ID: id("sample"), ProjectID: job.ProjectID, TaskID: job.TaskID, Name: job.Package + "-" + f.Name, Platform: "android", Size: size, SHA256: item.SHA256, CreatedAt: now(), Source: "runtime_capture", PackageName: job.Package, SourceRef: job.ID}
			input, e := os.Open(f.Path)
			if e == nil {
				var sampleDir string
				sampleDir, e = workspaceDir(d.store.sampleStorageRoot(sample), "samples")
				if e == nil {
					var out *os.File
					out, e = os.OpenFile(filepath.Join(sampleDir, sample.ID+".blob"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
					if e == nil {
						_, e = io.Copy(out, captureContextReader{ctx: ctx, reader: input})
						closeErr := out.Close()
						if e == nil {
							e = closeErr
						}
						if e != nil {
							_ = os.Remove(out.Name())
						}
					}
				}
				input.Close()
			}
			if e == nil {
				item.SampleID = sample.ID
				samples = append(samples, sample)
			} else {
				job.Warnings = append(job.Warnings, "APK 样本入库失败，原始资源仍可下载")
				if job.Status == "completed" {
					job.Status = "partial"
				}
			}
		}
		job.Files = append(job.Files, item)
	}
	if ctx.Err() != nil {
		job.Status = "cancelled"
		// Drop only outputs that were not fully verified and registered.
		retained := map[string]bool{}
		for _, file := range job.Files {
			retained[file.Name] = true
		}
		for _, file := range result.Files {
			if !retained[file.Name] {
				_ = os.Remove(file.Path)
			}
		}
	}
	job.UpdatedAt = now()
	_ = d.store.transaction(func(tx *sql.Tx) error {
		for _, sample := range samples {
			if e := save(tx, "sample", sample.ID, sample); e != nil {
				return e
			}
		}
		if job.TaskID != "" {
			t, e := get[Task](tx, "task", job.TaskID)
			if e != nil {
				return e
			}
			event(&t, "capture", fmt.Sprintf("Android 资源采集 %s：%d 个文件，%s", job.Package, len(job.Files), job.Status))
			if e = save(tx, "task", t.ID, t); e != nil {
				return e
			}
		}
		return save(tx, "resource_capture", job.ID, job)
	})
}
func resourceFileNameSafe(name string) bool {
	return filepath.Base(name) == name && !strings.ContainsAny(name, "\x00\r\n")
}

type captureContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r captureContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
