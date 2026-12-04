package platform

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"baiz/internal/appstore"
)

const appStoreJobKind = "appstore_download"

type AppStoreDownloadJob struct {
	ResumeID      string  `json:"resume_id,omitempty"`
	StorageRoot   string  `json:"storage_root,omitempty"`
	ProjectID     string  `json:"project_id"`
	TaskID        string  `json:"task_id,omitempty"`
	ID            string  `json:"id"`
	Ref           string  `json:"ref"`
	Status        string  `json:"status"`
	SampleID      string  `json:"sample_id,omitempty"`
	Sample        *Sample `json:"sample,omitempty"`
	Error         string  `json:"error,omitempty"`
	BytesReceived int64   `json:"bytes_received"`
	TotalBytes    int64   `json:"total_bytes"`
	CreatedAt     string  `json:"created_at"`
	UpdatedAt     string  `json:"updated_at"`
}

type AppStoreIntegration struct {
	store     *Store
	source    appstore.Source
	dir       string
	ctx       context.Context
	cancel    context.CancelFunc
	wake      chan struct{}
	wg        sync.WaitGroup
	mu        sync.Mutex
	closed    bool
	cancels   map[string]context.CancelFunc
	closeOnce sync.Once
}

// Construction never contacts the network. An optional Source enables isolated tests.
func NewAppStoreIntegration(store *Store, sources ...appstore.Source) (*AppStoreIntegration, error) {
	if store == nil {
		return nil, errors.New("应用商店需要持久化存储")
	}
	var source appstore.Source = appstore.NewWandoujia()
	if len(sources) > 0 {
		if sources[0] == nil {
			return nil, errors.New("应用商店来源不能为空")
		}
		source = sources[0]
	}
	ctx, cancel := context.WithCancel(context.Background())
	settings, settingsErr := store.WorkDirectorySettings()
	if settingsErr != nil {
		cancel()
		return nil, settingsErr
	}
	a := &AppStoreIntegration{store: store, source: source, dir: filepath.Join(settings.Path, "appstore-downloads"), ctx: ctx, cancel: cancel, wake: make(chan struct{}, 2), cancels: map[string]context.CancelFunc{}}
	if err := a.recoverDownloads(); err != nil {
		cancel()
		return nil, err
	}
	for range 2 {
		a.wg.Add(1)
		go a.worker()
	}
	return a, nil
}

func (a *AppStoreIntegration) recoverDownloads() error {
	if err := a.cleanupDownloadStaging(true); err != nil {
		return err
	}
	return a.store.transaction(func(tx *sql.Tx) error {
		jobs, err := list[AppStoreDownloadJob](tx, appStoreJobKind)
		if err != nil {
			return err
		}
		for _, job := range jobs {
			if job.Status != "queued" && job.Status != "downloading" {
				continue
			}
			job.Status = "failed"
			job.Error = "服务重启，未完成下载已中断；重新下载将从可用断点继续。"
			job.UpdatedAt = now()
			if err = save(tx, appStoreJobKind, job.ID, job); err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *AppStoreIntegration) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/appstore/wandoujia/search", func(w http.ResponseWriter, r *http.Request) {
		query := strings.TrimSpace(r.URL.Query().Get("q"))
		if query == "" || len(query) > 500 {
			respond(w, 200, nil, bad("搜索关键词必填且最多 500 字节"))
			return
		}
		ctx, cancel := a.requestContext(r.Context())
		defer cancel()
		results, err := a.source.Search(ctx, query)
		if err != nil {
			a.sourceError(w, err)
			return
		}
		if results == nil {
			results = []appstore.StoreSearchResult{}
		}
		reply(w, 200, map[string]any{"results": results})
	})
	mux.HandleFunc("GET /api/appstore/wandoujia/lookup", func(w http.ResponseWriter, r *http.Request) {
		ref := strings.TrimSpace(r.URL.Query().Get("ref"))
		if err := appstore.ValidateRef(ref); err != nil {
			respond(w, 200, nil, bad(err.Error()))
			return
		}
		ctx, cancel := a.requestContext(r.Context())
		defer cancel()
		entry, err := a.source.Lookup(ctx, ref)
		if err != nil {
			a.sourceError(w, err)
			return
		}
		reply(w, 200, map[string]any{"app": entry})
	})
	mux.HandleFunc("GET /api/appstore/wandoujia/icon", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := a.requestContext(r.Context())
		defer cancel()
		data, typ, err := a.source.FetchIcon(ctx, r.URL.Query().Get("url"))
		if err != nil {
			a.sourceError(w, err)
			return
		}
		if typ != "image/png" && typ != "image/jpeg" && typ != "image/webp" && typ != "image/gif" {
			respond(w, 200, nil, bad("图标不是支持的位图格式"))
			return
		}
		if len(data) > 4<<20 || http.DetectContentType(data) != typ {
			respond(w, 200, nil, bad("图标内容与类型不匹配或超过大小限制"))
			return
		}
		w.Header().Set("Content-Type", typ)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Write(data)
	})
	mux.HandleFunc("POST /api/appstore/wandoujia/download", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Ref       string `json:"ref"`
			ProjectID string `json:"project_id"`
			TaskID    string `json:"task_id"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		job, err := a.EnqueueFor(body.ProjectID, body.TaskID, body.Ref)
		respond(w, 202, map[string]any{"job": job}, err)
	})
	mux.HandleFunc("GET /api/appstore/downloads", func(w http.ResponseWriter, r *http.Request) {
		jobs, err := a.Jobs()
		if err == nil {
			filtered := []AppStoreDownloadJob{}
			pid, tid := r.URL.Query().Get("project_id"), r.URL.Query().Get("task_id")
			if pid != "" || tid != "" {
				err = a.store.ValidateContext(pid, tid, false)
			}
			for _, job := range jobs {
				if (pid == "" || job.ProjectID == pid) && (tid == "" || job.TaskID == tid) {
					filtered = append(filtered, job)
				}
			}
			jobs = filtered
		}
		respond(w, 200, map[string]any{"jobs": jobs}, err)
	})
	mux.HandleFunc("GET /api/appstore/downloads/{id}", func(w http.ResponseWriter, r *http.Request) {
		job, err := a.Job(r.PathValue("id"))
		if err == nil {
			err = a.checkJobContext(r, job)
		}
		respond(w, 200, map[string]any{"job": job}, err)
	})
	mux.HandleFunc("POST /api/appstore/downloads/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		existing, err := a.Job(r.PathValue("id"))
		if err == nil {
			err = a.checkJobContext(r, existing)
		}
		if err != nil {
			respond(w, 200, nil, err)
			return
		}
		job, err := a.Cancel(r.PathValue("id"))
		respond(w, 200, map[string]any{"job": job}, err)
	})
	mux.HandleFunc("DELETE /api/appstore/downloads/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > 0 && !emptyBody(w, r) {
			return
		}
		existing, err := a.Job(r.PathValue("id"))
		if err == nil {
			err = a.checkJobContext(r, existing)
		}
		if err != nil {
			respond(w, 200, nil, err)
			return
		}
		err = a.Delete(r.PathValue("id"))
		respond(w, 200, map[string]any{"deleted": err == nil}, err)
	})
}

func (a *AppStoreIntegration) requestContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(parent, 35*time.Second)
	stop := context.AfterFunc(a.ctx, cancel)
	return ctx, func() { stop(); cancel() }
}
func (a *AppStoreIntegration) sourceError(w http.ResponseWriter, err error) {
	reply(w, http.StatusBadGateway, map[string]string{"error": "应用商店请求失败：" + a.publicError(err)})
}
func (a *AppStoreIntegration) publicError(err error) string {
	return truncateText(err.Error(), 800)
}

func (a *AppStoreIntegration) Enqueue(ref string) (AppStoreDownloadJob, error) {
	return a.EnqueueFor("", "", ref)
}
func (a *AppStoreIntegration) EnqueueFor(projectID, taskID, ref string) (AppStoreDownloadJob, error) {
	ref = strings.TrimSpace(ref)
	if err := appstore.ValidateRef(ref); err != nil {
		return AppStoreDownloadJob{}, bad(err.Error())
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return AppStoreDownloadJob{}, &Error{503, "应用商店已关闭"}
	}
	job := AppStoreDownloadJob{ProjectID: projectID, TaskID: taskID, ID: id("download"), Ref: ref, Status: "queued", CreatedAt: now(), UpdatedAt: now()}
	err := a.store.transaction(func(tx *sql.Tx) error {
		if err := optionalContextInTx(tx, projectID, taskID, true); err != nil {
			return err
		}
		root, err := a.store.workRootTx(tx)
		if err != nil {
			return err
		}
		job.StorageRoot = root
		if job.TaskID != "" && job.ProjectID == "" {
			task, err := get[Task](tx, "task", job.TaskID)
			if err != nil {
				return err
			}
			job.ProjectID = task.ProjectID
		}
		previous, err := list[AppStoreDownloadJob](tx, appStoreJobKind)
		if err != nil {
			return err
		}
		for _, old := range previous {
			if old.Ref != ref || old.ProjectID != job.ProjectID || old.TaskID != taskID || old.StorageRoot != root {
				continue
			}
			if old.Status == "queued" || old.Status == "downloading" {
				job = old
				return nil
			}
			if _, exiting := a.cancels[old.ID]; exiting {
				return &Error{409, "上一次下载正在退出，请稍后重试；断点数据会保留"}
			}
		}
		for index := len(previous) - 1; index >= 0; index-- {
			old := previous[index]
			if old.Ref != ref || old.ProjectID != job.ProjectID || old.TaskID != taskID || old.StorageRoot != root {
				continue
			}
			if old.Status == "queued" || old.Status == "downloading" {
				job = old
				return nil
			}
			if old.Status == "failed" || old.Status == "cancelled" {
				if dir, e := a.stageDirectory(old); e == nil && downloadHasPartial(dir) {
					job.ResumeID = old.ID
					if old.ResumeID != "" {
						job.ResumeID = old.ResumeID
					}
					break
				}
			}
		}
		return save(tx, appStoreJobKind, job.ID, job)
	})
	if err != nil {
		return AppStoreDownloadJob{}, err
	}
	for range 2 {
		select {
		case a.wake <- struct{}{}:
		default:
		}
	}
	return job, nil
}
func (a *AppStoreIntegration) Jobs() ([]AppStoreDownloadJob, error) {
	var jobs []AppStoreDownloadJob
	err := a.store.transaction(func(tx *sql.Tx) error {
		var err error
		jobs, err = list[AppStoreDownloadJob](tx, appStoreJobKind)
		return err
	})
	return jobs, err
}
func (a *AppStoreIntegration) Job(jobID string) (AppStoreDownloadJob, error) {
	var job AppStoreDownloadJob
	err := a.store.transaction(func(tx *sql.Tx) error {
		var err error
		job, err = get[AppStoreDownloadJob](tx, appStoreJobKind, jobID)
		return err
	})
	return job, err
}
func (a *AppStoreIntegration) Cancel(jobID string) (AppStoreDownloadJob, error) {
	var job AppStoreDownloadJob
	err := a.store.transaction(func(tx *sql.Tx) error {
		var err error
		job, err = get[AppStoreDownloadJob](tx, appStoreJobKind, jobID)
		if err != nil {
			return err
		}
		if job.Status == "completed" || job.Status == "failed" {
			return &Error{409, "该下载已结束，不能取消"}
		}
		if job.Status == "cancelled" {
			return nil
		}
		job.Status = "cancelled"
		job.Error = "用户已取消下载"
		job.UpdatedAt = now()
		return save(tx, appStoreJobKind, job.ID, job)
	})
	if err == nil {
		a.mu.Lock()
		cancel := a.cancels[jobID]
		a.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	return job, err
}

// Delete 移除一条已结束的下载任务记录。排队/下载中的任务需先取消；
// 已入库样本不受影响，样本管理走样本库自身的删除流程。
func (a *AppStoreIntegration) Delete(jobID string) error {
	return a.store.transaction(func(tx *sql.Tx) error {
		job, err := get[AppStoreDownloadJob](tx, appStoreJobKind, jobID)
		if err != nil {
			return err
		}
		if job.Status == "queued" || job.Status == "downloading" {
			return &Error{409, "下载仍在进行，请先取消后再删除记录"}
		}
		_, err = tx.Exec("DELETE FROM records WHERE kind=? AND id=?", appStoreJobKind, jobID)
		return err
	})
}
func (a *AppStoreIntegration) claim() (AppStoreDownloadJob, bool, error) {
	var claimed AppStoreDownloadJob
	found := false
	err := a.store.transaction(func(tx *sql.Tx) error {
		jobs, err := list[AppStoreDownloadJob](tx, appStoreJobKind)
		if err != nil {
			return err
		}
		for i := len(jobs) - 1; i >= 0; i-- {
			if jobs[i].Status != "queued" {
				continue
			}
			claimed = jobs[i]
			claimed.Status = "downloading"
			claimed.UpdatedAt = now()
			found = true
			return save(tx, appStoreJobKind, claimed.ID, claimed)
		}
		return nil
	})
	return claimed, found, err
}
func (a *AppStoreIntegration) worker() {
	defer a.wg.Done()
	for {
		if a.ctx.Err() != nil {
			return
		}
		job, found, err := a.claim()
		if err != nil {
			return
		}
		if found {
			a.run(job)
			continue
		}
		select {
		case <-a.ctx.Done():
			return
		case <-a.wake:
		}
	}
}

type progressSource interface {
	DownloadWithProgress(context.Context, string, string, func(int64, int64)) (appstore.StoreDownloadResult, error)
}

func (a *AppStoreIntegration) run(job AppStoreDownloadJob) {
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
	defer cancel()
	a.mu.Lock()
	a.cancels[job.ID] = cancel
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.cancels, job.ID); a.mu.Unlock() }()
	current, err := a.Job(job.ID)
	if err != nil || current.Status != "downloading" {
		return
	}
	stage, stageErr := a.stageDirectory(job)
	if stageErr != nil {
		a.fail(job.ID, stageErr)
		return
	}
	if err = os.MkdirAll(stage, 0700); err != nil {
		a.fail(job.ID, err)
		return
	}
	defer func() {
		if !downloadHasPartial(stage) {
			_ = os.RemoveAll(stage)
		}
	}()
	lastProgress := time.Time{}
	progress := func(received, total int64) {
		if received < 0 || total < 0 {
			return
		}
		if time.Since(lastProgress) < 200*time.Millisecond && (total == 0 || received != total) {
			return
		}
		lastProgress = time.Now()
		_ = a.store.transaction(func(tx *sql.Tx) error {
			value, err := get[AppStoreDownloadJob](tx, appStoreJobKind, job.ID)
			if err != nil {
				return err
			}
			if value.Status != "downloading" {
				cancel()
				return nil
			}
			value.BytesReceived = received
			value.TotalBytes = total
			value.UpdatedAt = now()
			return save(tx, appStoreJobKind, value.ID, value)
		})
	}
	var result appstore.StoreDownloadResult
	if source, ok := a.source.(progressSource); ok {
		result, err = source.DownloadWithProgress(ctx, job.Ref, stage, progress)
	} else {
		result, err = a.source.Download(ctx, job.Ref, stage)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		a.fail(job.ID, err)
		return
	}
	sample, err := a.importSample(ctx, job, result, stage)
	if err != nil {
		a.fail(job.ID, err)
		return
	}
	_ = sample
}

func (a *AppStoreIntegration) fail(jobID string, cause error) {
	_ = a.store.transaction(func(tx *sql.Tx) error {
		job, err := get[AppStoreDownloadJob](tx, appStoreJobKind, jobID)
		if err != nil {
			return err
		}
		if job.Status == "cancelled" || job.Status == "completed" || job.Status == "failed" {
			return nil
		}
		job.Status = "failed"
		job.Error = a.publicError(cause)
		job.UpdatedAt = now()
		return save(tx, appStoreJobKind, job.ID, job)
	})
}
func (a *AppStoreIntegration) importSample(ctx context.Context, job AppStoreDownloadJob, result appstore.StoreDownloadResult, stage string) (Sample, error) {
	var sample Sample
	path, err := filepath.Abs(result.Path)
	if err != nil {
		return sample, errors.New("下载文件路径无效")
	}
	relative, err := filepath.Rel(stage, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return sample, errors.New("下载文件不在当前作业目录")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return sample, errors.New("下载文件不是普通文件")
	}
	if info.Size() <= 0 || info.Size() > appstore.WandoujiaMaxAPKBytes {
		return sample, errors.New("下载 APK 为空或超过 2 GiB 限制")
	}
	if err = appstore.ValidateAPKStructure(path); err != nil {
		return sample, err
	}
	file, err := os.Open(path)
	if err != nil {
		return sample, err
	}
	sha, md := sha256.New(), md5.New()
	size, err := io.Copy(io.MultiWriter(sha, md), file)
	file.Close()
	if err != nil {
		return sample, err
	}
	digest := hex.EncodeToString(sha.Sum(nil))
	if result.SHA256 != "" && !strings.EqualFold(result.SHA256, digest) {
		return sample, errors.New("下载内容 SHA-256 校验失败")
	}
	if result.MD5 != "" && !strings.EqualFold(result.MD5, hex.EncodeToString(md.Sum(nil))) {
		return sample, errors.New("下载内容 MD5 校验失败")
	}
	if err = ctx.Err(); err != nil {
		return sample, err
	}
	version := result.VersionName
	if version == "" {
		version = result.VersionCode
	}
	sample = Sample{StorageRoot: job.StorageRoot, ProjectID: job.ProjectID, TaskID: job.TaskID, ID: id("sample"), Name: result.Name, Platform: "android", Size: size, SHA256: digest, CreatedAt: now(), Source: "wandoujia", PackageName: result.Package, VersionName: version, SourceRef: job.Ref}
	if sample.Name == "" {
		sample.Name = result.Package
	}
	sample.Name += ".apk"
	dir, dirErr := workspaceDir(a.store.sampleStorageRoot(sample), "samples")
	if err = dirErr; err != nil {
		return sample, err
	}
	final := filepath.Join(dir, sample.ID+".blob")
	marker, err := os.OpenFile(filepath.Join(stage, "sample-publication"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return sample, err
	}
	_, err = marker.WriteString(sample.ID)
	if err == nil {
		err = marker.Sync()
	}
	closeErr := marker.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return sample, err
	}
	if err = os.Rename(path, final); err != nil {
		return sample, err
	}
	err = a.store.transaction(func(tx *sql.Tx) error {
		current, err := get[AppStoreDownloadJob](tx, appStoreJobKind, job.ID)
		if err != nil {
			return err
		}
		if current.Status != "downloading" {
			return errors.New("下载已取消或结束")
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		current.Status = "completed"
		current.SampleID = sample.ID
		current.Sample = &sample
		current.BytesReceived = size
		current.TotalBytes = size
		current.UpdatedAt = now()
		if err = optionalContextInTx(tx, job.ProjectID, job.TaskID, true); err != nil {
			return err
		}
		if err = save(tx, "sample", sample.ID, sample); err != nil {
			return err
		}
		return save(tx, appStoreJobKind, current.ID, current)
	})
	if err != nil {
		os.Remove(final)
	}
	return sample, err
}
func (a *AppStoreIntegration) Close() error {
	var result error
	a.closeOnce.Do(func() {
		a.mu.Lock()
		a.closed = true
		a.cancel()
		a.mu.Unlock()
		a.wg.Wait()
		result = a.store.transaction(func(tx *sql.Tx) error {
			jobs, err := list[AppStoreDownloadJob](tx, appStoreJobKind)
			if err != nil {
				return err
			}
			for _, job := range jobs {
				if job.Status != "queued" && job.Status != "downloading" {
					continue
				}
				job.Status = "failed"
				job.Error = "服务关闭，未完成下载已中断；重新下载将从可用断点继续。"
				job.UpdatedAt = now()
				if err = save(tx, appStoreJobKind, job.ID, job); err != nil {
					return err
				}
			}
			return nil
		})
		if err := a.cleanupDownloadStaging(false); result == nil {
			result = err
		}
	})
	return result
}

func (a *AppStoreIntegration) checkJobContext(r *http.Request, job AppStoreDownloadJob) error {
	pid, tid := r.URL.Query().Get("project_id"), r.URL.Query().Get("task_id")
	if pid == "" && tid == "" {
		return nil
	}
	if err := a.store.ValidateContext(pid, tid, false); err != nil {
		return err
	}
	if pid != "" && job.ProjectID != pid || tid != "" && job.TaskID != tid {
		return &Error{403, "下载不属于当前项目/任务"}
	}
	return nil
}
