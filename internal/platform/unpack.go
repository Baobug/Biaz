package platform

import (
	"context"
	"database/sql"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const unpackAgentID = "app-unpack"

var unpackRequestEmulatorPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)

type unpackJob struct {
	id     string
	cancel context.CancelFunc
	done   chan struct{}
}

func unpackActive(t Task) bool {
	if t.Unpack == nil {
		return false
	}
	switch t.Unpack.Status {
	case "queued", "provisioning", "running", "verifying":
		return true
	}
	return false
}

func unpackStrategyLabel(strategy string) string {
	if strategy == "new" {
		return "新建模拟器"
	}
	return "本机已有模拟器"
}

func (rt *RuntimeIntegration) registerUnpackRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/tasks/{id}/unpack", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Strategy string `json:"strategy"`
			Emulator string `json:"emulator"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		v, e := rt.requestUnpack(r.PathValue("id"), body.Strategy, body.Emulator)
		respond(w, 200, v, e)
	})
	mux.HandleFunc("POST /api/tasks/{id}/unpack/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		v, e := rt.cancelUnpack(r.PathValue("id"))
		respond(w, 200, v, e)
	})
}

func (rt *RuntimeIntegration) requestUnpack(taskID, strategy, emulator string) (Task, error) {
	strategy = strings.TrimSpace(strategy)
	emulator = strings.TrimSpace(emulator)
	if strategy != "existing" && strategy != "new" {
		return Task{}, bad("脱壳策略只支持 existing（本机模拟器）或 new（新建模拟器）")
	}
	if emulator != "" && !unpackRequestEmulatorPattern.MatchString(emulator) {
		return Task{}, bad("模拟器名称无效")
	}
	if strategy == "new" {
		emulator = ""
	}
	var out Task
	err := rt.store.transaction(func(tx *sql.Tx) error {
		t, e := get[Task](tx, "task", taskID)
		if e != nil {
			return e
		}
		if t.Mode != "native" {
			return bad("仅 BaizAgent 任务支持脱壳")
		}
		if t.Status != "paused" || t.PackingReview == "" {
			return &Error{409, "仅检测到加固标记并已暂停的任务可以脱壳"}
		}
		if unpackActive(t) {
			return &Error{409, "脱壳作业已在进行中，请等待完成或先取消"}
		}
		if loginInProgress(t.Login) {
			return &Error{409, "登录准备仍在运行，请先结束当前登录会话"}
		}
		if t.ReportGeneration.active() {
			return &Error{409, "报告正在生成，请等待完成后脱壳"}
		}
		rows, e := queueRows(tx)
		if e != nil {
			return e
		}
		for _, row := range rows {
			if row.TaskID == t.ID && (row.Status == "running" || row.Status == "queued") {
				return &Error{409, "任务仍在执行队列中，请先暂停并等待队列退出"}
			}
		}
		var active int
		if e = tx.QueryRow(`SELECT count(*) FROM records WHERE kind='runtime_run' AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.status')='running'`, t.ID).Scan(&active); e != nil {
			return e
		}
		if active > 0 {
			return &Error{409, "原执行回合仍在收尾，请稍后重试"}
		}
		t.Unpack = &UnpackState{ID: id("unpack"), Strategy: strategy, Status: "queued", Stage: "等待开始", Emulator: emulator, StartedAt: now()}
		event(&t, "unpack_requested", "已请求脱壳（"+unpackStrategyLabel(strategy)+"）；后台将准备模拟器并运行脱壳 Agent。")
		out = t
		return save(tx, "task", t.ID, t)
	})
	if err != nil {
		return Task{}, err
	}
	rt.startUnpackJob(taskID, out.Unpack.ID)
	return out, nil
}

func (rt *RuntimeIntegration) startUnpackJob(taskID, stateID string) {
	rt.mu.Lock()
	if rt.closed {
		rt.mu.Unlock()
		return
	}
	if rt.unpackJobs == nil {
		rt.unpackJobs = map[string]unpackJob{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	rt.unpackJobs[taskID] = unpackJob{id: stateID, cancel: cancel, done: done}
	rt.unpackWG.Add(1)
	rt.mu.Unlock()
	go func() {
		defer rt.unpackWG.Done()
		defer close(done)
		defer cancel()
		defer func() {
			rt.mu.Lock()
			if current, ok := rt.unpackJobs[taskID]; ok && current.id == stateID {
				delete(rt.unpackJobs, taskID)
			}
			rt.mu.Unlock()
		}()
		rt.runUnpackTask(ctx, taskID, stateID)
	}()
}

func (rt *RuntimeIntegration) cancelUnpack(taskID string) (Task, error) {
	rt.mu.Lock()
	job, ok := rt.unpackJobs[taskID]
	rt.mu.Unlock()
	if !ok {
		return Task{}, &Error{409, "没有正在运行的脱壳作业"}
	}
	job.cancel()
	_ = rt.updateUnpack(taskID, job.id, func(t *Task, s *UnpackState) { s.Stage = "正在取消" })
	return rt.store.Task(taskID)
}

// stopUnpack is used by task deletion: cancel and wait for the worker to
// release the emulator lease before the task directory is removed.
func (rt *RuntimeIntegration) stopUnpack(ctx context.Context, taskID string) error {
	rt.mu.Lock()
	job, ok := rt.unpackJobs[taskID]
	rt.mu.Unlock()
	if !ok {
		return nil
	}
	job.cancel()
	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	select {
	case <-job.done:
		return nil
	case <-wait.Done():
		return conflict("后台作业仍在清理，未删除任务，请稍后重试")
	}
}

func (rt *RuntimeIntegration) recoverUnpack() {
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		tasks, e := list[Task](tx, "task")
		if e != nil {
			return e
		}
		for i := range tasks {
			t := tasks[i]
			if !unpackActive(t) {
				continue
			}
			t.Unpack.Status, t.Unpack.Stage, t.Unpack.EndedAt = "failed", "", now()
			t.Unpack.Error = "服务中断，脱壳作业已停止；原包与已产出文件保留，可重试"
			event(&t, "unpack_failed", t.Unpack.Error)
			if e = save(tx, "task", t.ID, t); e != nil {
				return e
			}
		}
		return nil
	})
}

// updateUnpack ignores writes from a replaced or finished job so a stale
// goroutine cannot overwrite a newer retry.
func (rt *RuntimeIntegration) updateUnpack(taskID, stateID string, update func(*Task, *UnpackState)) error {
	return rt.store.transaction(func(tx *sql.Tx) error {
		t, e := get[Task](tx, "task", taskID)
		if e != nil {
			return e
		}
		if t.Unpack == nil || t.Unpack.ID != stateID {
			return errNotFound
		}
		update(&t, t.Unpack)
		t.UpdatedAt = now()
		return save(tx, "task", taskID, t)
	})
}

func (rt *RuntimeIntegration) unpackStage(taskID, stateID, status, stage string) error {
	return rt.updateUnpack(taskID, stateID, func(t *Task, s *UnpackState) {
		s.Status, s.Stage = status, stage
	})
}

func (rt *RuntimeIntegration) unpackEvent(taskID, kind, message string) {
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		t, e := get[Task](tx, "task", taskID)
		if e != nil {
			return e
		}
		event(&t, kind, message)
		return save(tx, "task", taskID, t)
	})
}

func (rt *RuntimeIntegration) finishUnpackFailure(taskID, stateID string, err error, cancelled bool) {
	status, kind, message := "failed", "unpack_failed", "脱壳未完成："+err.Error()
	if cancelled {
		status, kind, message = "cancelled", "unpack_cancelled", "脱壳已取消；原包与已产出文件保留，可重试"
	}
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		t, e := get[Task](tx, "task", taskID)
		if e != nil {
			return e
		}
		if t.Unpack == nil || t.Unpack.ID != stateID || t.Unpack.Status == "completed" {
			return nil
		}
		t.Unpack.Status, t.Unpack.Stage, t.Unpack.EndedAt = status, "", now()
		t.Unpack.Error = message
		event(&t, kind, message)
		return save(tx, "task", taskID, t)
	})
}
