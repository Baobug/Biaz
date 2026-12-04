package platform

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"time"

	"baiz/internal/device"
	"baiz/internal/localtime"
)

// SDK jobs are global host operations, independent of projects and execution queues.
type SDKJob struct {
	ID        string              `json:"id"`
	Operation device.SDKOperation `json:"operation"`
	Status    string              `json:"status"`
	Progress  device.SDKProgress  `json:"progress"`
	Error     string              `json:"error,omitempty"`
	CreatedAt string              `json:"created_at"`
	UpdatedAt string              `json:"updated_at"`
}

func recoverSDKJobs(s *Store) error {
	return s.transaction(func(tx *sql.Tx) error {
		jobs, e := list[SDKJob](tx, "device_sdk_job")
		if e != nil {
			return e
		}
		for _, job := range jobs {
			if job.Status == "running" {
				job.Status = "interrupted"
				job.Error = "服务中断；请刷新核对本机安装与 AVD 状态，再手动重试"
				job.UpdatedAt = now()
				if e = save(tx, "device_sdk_job", job.ID, job); e != nil {
					return e
				}
			}
		}
		return nil
	})
}
func (d *DeviceIntegration) sdkJobs() ([]SDKJob, error) {
	var jobs []SDKJob
	e := d.store.transaction(func(tx *sql.Tx) error { var e error; jobs, e = list[SDKJob](tx, "device_sdk_job"); return e })
	if jobs == nil {
		jobs = []SDKJob{}
	}
	sort.Slice(jobs, func(i, j int) bool { return localtime.After(jobs[i].CreatedAt, jobs[j].CreatedAt) })
	if len(jobs) > 20 {
		jobs = jobs[:20]
	}
	return jobs, e
}
func (d *DeviceIntegration) SDKJob(jobID string) (SDKJob, error) {
	var job SDKJob
	e := d.store.transaction(func(tx *sql.Tx) error {
		var e error
		job, e = get[SDKJob](tx, "device_sdk_job", jobID)
		return e
	})
	return job, e
}
func (d *DeviceIntegration) cancelSDKJob(jobID string) {
	d.sdkMu.Lock()
	defer d.sdkMu.Unlock()
	if d.sdkJobID == jobID && d.sdkCancel != nil {
		d.sdkCancel()
	}
}
func (d *DeviceIntegration) saveSDKJob(job SDKJob) error {
	return d.store.transaction(func(tx *sql.Tx) error { return save(tx, "device_sdk_job", job.ID, job) })
}
func (d *DeviceIntegration) startSDKJob(op device.SDKOperation) (SDKJob, error) {
	if err := device.ValidateSDKOperation(op); err != nil {
		return SDKJob{}, err
	}
	d.sdkMu.Lock()
	defer d.sdkMu.Unlock()
	if d.sdkJobID != "" {
		return SDKJob{}, &Error{409, "已有模拟器管理操作正在执行，请等待完成或取消"}
	}
	d.lifeMu.Lock()
	defer d.lifeMu.Unlock()
	if d.closed {
		return SDKJob{}, &Error{503, "设备服务已关闭"}
	}
	job := SDKJob{ID: id("sdk_job"), Operation: op, Status: "running", Progress: device.SDKProgress{Stage: "等待执行"}, CreatedAt: now(), UpdatedAt: now()}
	if e := d.saveSDKJob(job); e != nil {
		return SDKJob{}, e
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.sdkJobID, d.sdkCancel = job.ID, cancel
	d.active.Add(1)
	go func(job SDKJob) {
		defer d.active.Done()
		defer cancel()
		defer func() { d.sdkMu.Lock(); d.sdkJobID = ""; d.sdkCancel = nil; d.sdkMu.Unlock() }()
		var persistErr error
		err := d.manager.RunSDKOperation(ctx, op, func(progress device.SDKProgress) {
			if persistErr != nil {
				return
			}
			job.Progress = progress
			job.UpdatedAt = now()
			if e := d.saveSDKJob(job); e != nil {
				persistErr = e
				cancel()
			}
		})
		job.Status = "completed"
		job.UpdatedAt = now()
		if err != nil {
			job.Status = "failed"
			job.Error = err.Error()
			if errors.Is(ctx.Err(), context.Canceled) {
				job.Status = "cancelled"
				job.Error = "操作已取消，请刷新核对实际状态"
			}
		}
		if persistErr != nil {
			job.Status = "failed"
			job.Error = "进度持久化失败，操作已停止；请刷新核对实际状态"
		}
		if job.Status == "completed" {
			job.Progress.Stage = "操作完成"
		}
		// A failed terminal write remains running on disk and is recovered as interrupted.
		_ = d.saveSDKJob(job)
	}(job)
	return job, nil
}
func (d *DeviceIntegration) registerSDKRoutes(mux *http.ServeMux) {
	register := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, d.request(h)) }
	register("GET /api/devices/android-sdk", func(w http.ResponseWriter, r *http.Request) {
		jobs, e := d.sdkJobs()
		respond(w, 200, map[string]any{"environment": d.manager.SDKStatus(), "jobs": jobs}, e)
	})
	register("GET /api/devices/android-sdk/images", func(w http.ResponseWriter, r *http.Request) {
		remote := r.URL.Query().Get("remote")
		if remote != "" && remote != "true" && remote != "false" {
			reply(w, 400, map[string]string{"error": "remote 参数无效"})
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(85 * time.Second))
		images, e := d.manager.Images(r.Context(), remote == "true")
		deviceRespond(w, 200, map[string]any{"images": images}, e)
	})
	register("POST /api/devices/android-sdk/jobs", func(w http.ResponseWriter, r *http.Request) {
		var op device.SDKOperation
		if !jsonBody(w, r, &op) {
			return
		}
		job, e := d.startSDKJob(op)
		deviceRespond(w, 202, job, e)
	})
	register("POST /api/devices/android-sdk/jobs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		var body struct{}
		if !jsonBody(w, r, &body) {
			return
		}
		d.sdkMu.Lock()
		defer d.sdkMu.Unlock()
		if d.sdkJobID != r.PathValue("id") || d.sdkCancel == nil {
			reply(w, 409, map[string]string{"error": "该操作已结束或不在本进程运行"})
			return
		}
		d.sdkCancel()
		reply(w, 202, map[string]string{"status": "cancelling"})
	})
}
