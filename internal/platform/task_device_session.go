package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"time"
)

type taskDeviceSession struct {
	rt      *RuntimeIntegration
	task    Task
	run     RuntimeRun
	ctx     context.Context
	cancel  context.CancelFunc
	once    sync.Once
	mu      sync.Mutex
	device  *runtimeDevice
	capture *taskTraffic
	done    chan struct{}
}

func (s *Store) updateDeviceSessionTask(taskID string, update func(*Task) error) (Task, error) {
	var task Task
	err := s.transaction(func(tx *sql.Tx) error {
		var err error
		task, err = get[Task](tx, "task", taskID)
		if err != nil {
			return err
		}
		if _, _, err = contextInTx(tx, task.ProjectID, task.ID, true); err != nil {
			return err
		}
		if !canPrepareTaskDevice(task.Mode, task.Status) {
			return &Error{409, "请在任务暂停或尚未启动时准备设备会话"}
		}
		for _, reservation := range s.runtimeActive {
			if reservation.TaskID == task.ID {
				return &Error{409, "原执行回合仍在退出，请稍后准备设备会话"}
			}
		}
		if err = update(&task); err != nil {
			return err
		}
		task.UpdatedAt = now()
		return save(tx, "task", task.ID, task)
	})
	return task, err
}

func canPrepareTaskDevice(mode, status string) bool {
	return mode == "native" && status != "running" && status != "queued" && status != "deleting" && status != "completed"
}

func (rt *RuntimeIntegration) deviceSession(taskID string) *taskDeviceSession {
	rt.deviceSessionMu.Lock()
	defer rt.deviceSessionMu.Unlock()
	return rt.deviceSessions[taskID]
}

func (rt *RuntimeIntegration) startDeviceSession(taskID, kind string, begin func(*Task, string) error, ready func(string, string) error, terminal func(string, string, string)) (Task, error) {
	rt.deviceSessionMu.Lock()
	defer rt.deviceSessionMu.Unlock()
	rt.mu.Lock()
	closed := rt.closed
	rt.mu.Unlock()
	if closed {
		return Task{}, conflict("服务正在停止")
	}
	if rt.deviceSessions[taskID] != nil {
		return Task{}, conflict("该任务已有设备会话")
	}
	runID := id(kind + "_run")
	task, err := rt.store.updateDeviceSessionTask(taskID, func(task *Task) error { return begin(task, runID) })
	if err != nil {
		return task, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	module := task.Module
	if module == "both" {
		module = "reverse"
	}
	session := &taskDeviceSession{rt: rt, task: task, run: RuntimeRun{ID: runID, TaskID: task.ID, ProjectID: task.ProjectID, Module: module}, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	if rt.deviceSessions == nil {
		rt.deviceSessions = map[string]*taskDeviceSession{}
	}
	rt.deviceSessions[taskID] = session
	go session.prepare(kind, func(pkg string) error { return ready(runID, pkg) }, func(status, detail string) { terminal(runID, status, detail) })
	return task, nil
}

func (s *taskDeviceSession) prepare(kind string, ready func(string) error, terminal func(string, string)) {
	var terminalStatus, terminalDetail string
	end := func(status, detail string) { terminalStatus, terminalDetail = status, detail }
	defer s.complete(func() {
		if s.ctx.Err() == context.DeadlineExceeded {
			end("interrupted", "设备会话达到 20 分钟时限，可重新开始")
		} else if s.ctx.Err() == context.Canceled {
			end("interrupted", "设备会话已停止，可重新开始")
		}
		if terminalStatus != "" {
			terminal(terminalStatus, terminalDetail)
		}
	})
	task := s.task
	task.DeviceTraffic = true
	if task.HTTPSMode == "" {
		task.HTTPSMode = "auto"
	}
	q := QueueEntry{ID: task.ID + "_" + kind, TaskID: task.ID, Module: s.run.Module}
	capture, err := s.rt.startTraffic(s.ctx, task, q, s.run)
	if err != nil {
		end("failed", "流量采集准备失败："+err.Error())
		return
	}
	s.mu.Lock()
	s.capture = capture
	s.mu.Unlock()
	d := s.rt.startDeviceForPurpose(s.ctx, task, q, s.run, capture, true)
	s.mu.Lock()
	s.device = d
	s.mu.Unlock()
	if d == nil {
		end("failed", "设备、APK 或采集环境不可用，无法打开 App")
		return
	}
	if err = d.waitPrepared(s.ctx); err != nil {
		end("failed", "设备准备失败："+err.Error())
		return
	}
	if err = d.startApp(true); err != nil {
		end("failed", "无法打开 App："+err.Error())
		return
	}
	if err = ready(d.status().Package); err != nil {
		end("failed", "无法保存设备就绪状态："+err.Error())
		return
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if state := d.status(); state.Status == "interrupted" || state.Status == "blocked" {
				detail := state.Error
				if detail == "" {
					detail = "设备或流量通道已断开"
				}
				end("interrupted", detail)
				return
			}
			var status string
			err := s.rt.store.transaction(func(tx *sql.Tx) error {
				return tx.QueryRow("SELECT json_extract(body,'$.status') FROM records WHERE kind='task' AND id=?", task.ID).Scan(&status)
			})
			if err != nil || !canPrepareTaskDevice(task.Mode, status) {
				end("interrupted", "任务状态已变更或无法读取，设备会话已停止")
				return
			}
		}
	}
}

func (s *taskDeviceSession) finish() { s.complete(nil) }

func (s *taskDeviceSession) complete(afterCleanup func()) {
	s.once.Do(func() {
		s.mu.Lock()
		d, c := s.device, s.capture
		s.mu.Unlock()
		if d != nil {
			d.Close()
		}
		if c != nil {
			_ = c.finish()
		}
		if afterCleanup != nil {
			afterCleanup()
		}
		s.cancel()
		s.rt.deviceSessionMu.Lock()
		if s.rt.deviceSessions[s.task.ID] == s {
			delete(s.rt.deviceSessions, s.task.ID)
		}
		s.rt.deviceSessionMu.Unlock()
		close(s.done)
	})
}

func (rt *RuntimeIntegration) stopDeviceSession(taskID string) {
	rt.deviceSessionMu.Lock()
	s := rt.deviceSessions[taskID]
	rt.deviceSessionMu.Unlock()
	if s != nil {
		s.cancel()
		<-s.done
	}
}
func (rt *RuntimeIntegration) closeDeviceSessions() {
	rt.deviceSessionMu.Lock()
	sessions := []*taskDeviceSession{}
	for _, s := range rt.deviceSessions {
		sessions = append(sessions, s)
	}
	rt.deviceSessionMu.Unlock()
	for _, s := range sessions {
		s.cancel()
		<-s.done
	}
}

func (s *Store) recoverDeviceSessionTasks(query string, recoverTask func(*Task)) error {
	return s.transaction(func(tx *sql.Tx) error {
		rows, err := tx.Query(query)
		if err != nil {
			return err
		}
		defer rows.Close()
		var tasks []Task
		for rows.Next() {
			var raw []byte
			if err = rows.Scan(&raw); err != nil {
				return err
			}
			var task Task
			if err = json.Unmarshal(raw, &task); err != nil {
				return err
			}
			tasks = append(tasks, task)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if err = rows.Close(); err != nil {
			return err
		}
		for _, task := range tasks {
			recoverTask(&task)
			if err = save(tx, "task", task.ID, task); err != nil {
				return err
			}
		}
		return nil
	})
}
