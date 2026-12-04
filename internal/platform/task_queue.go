package platform

import (
	"database/sql"
	"net/http"
)

type TaskQueueEntry struct {
	ID              string            `json:"id"`
	TaskID          string            `json:"task_id"`
	ProjectID       string            `json:"project_id"`
	ProjectName     string            `json:"project_name"`
	TaskName        string            `json:"task_name"`
	Status          string            `json:"status"`
	DeviceSerial    string            `json:"device_serial,omitempty"`
	Scheduling      *TaskSchedule     `json:"scheduling,omitempty"`
	Modules         []QueueEntry      `json:"modules"`
	TaskSummary     *QueueTaskSummary `json:"task_summary,omitempty"`
	ExecutionActive bool              `json:"execution_active,omitempty"`
}
type TaskQueueState struct {
	DispatchPaused      bool             `json:"dispatch_paused"`
	LayoutSupported     bool             `json:"layout_supported"`
	Revision            int64            `json:"revision"`
	Running             []TaskQueueEntry `json:"running"`
	Waiting             []TaskQueueEntry `json:"waiting"`
	Available           []TaskQueueEntry `json:"available"`
	SchedulingSupported bool             `json:"scheduling_supported"`
}
type activeQueuedTask struct {
	TaskID string `json:"task_id"`
}

func (s *Store) TaskQueue() (TaskQueueState, error) {
	q, e := s.Queue()
	out := TaskQueueState{Revision: q.Revision, Running: []TaskQueueEntry{}, Waiting: []TaskQueueEntry{}, Available: []TaskQueueEntry{}, SchedulingSupported: true}
	out.DispatchPaused, out.LayoutSupported = q.DispatchPaused, true
	if e != nil {
		return out, e
	}
	active := map[string]bool{}
	queued := map[string]bool{}
	for _, v := range q.Running {
		active[v.TaskID] = true
	}
	for _, v := range q.Waiting {
		if v.ExecutionActive {
			active[v.TaskID] = true
		}
		queued[v.TaskID] = true
	}
	groups := map[string]*TaskQueueEntry{}
	add := func(v QueueEntry, where string) {
		group := groups[v.TaskID]
		if group == nil {
			group = &TaskQueueEntry{ID: v.TaskID, TaskID: v.TaskID, ProjectID: v.ProjectID, ProjectName: v.ProjectName, TaskName: v.TaskName, Status: where, Modules: []QueueEntry{}}
			group.DeviceSerial, group.Scheduling = v.DeviceSerial, v.Scheduling
			group.TaskSummary, group.ExecutionActive = v.TaskSummary, v.ExecutionActive
			groups[v.TaskID] = group
		}
		v.TaskSummary = nil // The full task summary appears once on the task group.
		group.Modules = append(group.Modules, v)
	}
	for _, v := range q.Running {
		add(v, "running")
	}
	for _, v := range q.Waiting {
		kind := "queued"
		if active[v.TaskID] {
			kind = "running"
		}
		add(v, kind)
	}
	for _, v := range q.Available {
		if !active[v.TaskID] && !queued[v.TaskID] {
			add(v, "available")
		}
	}
	emitted := map[string]bool{}
	for _, list := range [][]QueueEntry{q.Running, q.Waiting, q.Available} {
		for _, v := range list {
			if emitted[v.TaskID] {
				continue
			}
			group := groups[v.TaskID]
			if group == nil {
				continue
			}
			emitted[v.TaskID] = true
			switch group.Status {
			case "running":
				out.Running = append(out.Running, *group)
			case "queued":
				out.Waiting = append(out.Waiting, *group)
			default:
				out.Available = append(out.Available, *group)
			}
		}
	}
	return out, nil
}
func orderTaskQueueTx(tx *sql.Tx, taskIDs []string, revision int64) error {
	current, e := queueRevisionTx(tx)
	if e != nil {
		return e
	}
	if current != revision {
		return &Error{409, "队列已变化，请刷新后重试"}
	}
	rows, e := queueRows(tx)
	if e != nil {
		return e
	}
	running := map[string]bool{}
	for _, v := range rows {
		if v.Status == "running" {
			running[v.TaskID] = true
		}
	}
	expected := map[string]bool{}
	for _, v := range rows {
		if v.Status == "queued" && !running[v.TaskID] {
			expected[v.TaskID] = true
		}
	}
	if len(taskIDs) != len(expected) {
		return &Error{409, "请提交完整的等待任务队列"}
	}
	seen := map[string]bool{}
	for _, taskID := range taskIDs {
		if !expected[taskID] || seen[taskID] {
			return bad("任务队列包含重复或不可移动的任务")
		}
		seen[taskID] = true
	}
	order := int64(0)
	persist := func(v QueueEntry) error {
		order++
		v.Order = order
		v.UpdatedAt = now()
		return save(tx, moduleQueueKind, v.ID, v)
	}
	for _, v := range rows {
		if v.Status == "queued" && running[v.TaskID] {
			if e = persist(v); e != nil {
				return e
			}
		}
	}
	for _, taskID := range taskIDs {
		for _, v := range rows {
			if v.Status == "queued" && v.TaskID == taskID {
				if e = persist(v); e != nil {
					return e
				}
			}
		}
	}
	return bumpQueue(tx)
}
func (s *Store) EnqueueTask(taskID, before string) (TaskQueueState, error) {
	e := s.queueAdmission(taskID, func(tx *sql.Tx, t Task) error {
		rows, e := queueRows(tx)
		if e != nil {
			return e
		}
		for _, v := range rows {
			if v.TaskID == taskID && (v.Status == "queued" || v.Status == "running") {
				return &Error{409, "任务已在队列中"}
			}
		}
		t.Scheduling = nil
		if allModulesDone(t) {
			return &Error{409, "任务已完成"}
		}
		for _, module := range queueModules(t) {
			if !moduleDone(t, module) {
				if e = enqueueModuleTx(tx, &t, module); e != nil {
					return e
				}
			}
		}
		if e = save(tx, "task", t.ID, t); e != nil {
			return e
		}
		rows, e = queueRows(tx)
		if e != nil {
			return e
		}
		active := map[string]bool{}
		for _, v := range rows {
			if v.Status == "running" {
				active[v.TaskID] = true
			}
		}
		ids := []string{}
		seen := map[string]bool{}
		inserted := false
		for _, v := range rows {
			if v.Status != "queued" || active[v.TaskID] || seen[v.TaskID] || v.TaskID == taskID {
				continue
			}
			seen[v.TaskID] = true
			if before != "" && v.TaskID == before {
				ids = append(ids, taskID)
				inserted = true
			}
			ids = append(ids, v.TaskID)
		}
		if before != "" && !inserted {
			return &Error{409, "放置目标已离开等待队列"}
		}
		if !inserted {
			ids = append(ids, taskID)
		}
		revision, e := queueRevisionTx(tx)
		if e != nil {
			return e
		}
		if e = orderTaskQueueTx(tx, ids, revision); e != nil {
			return e
		}
		return s.dispatchModuleQueue(tx)
	})
	if e != nil {
		return TaskQueueState{}, e
	}
	return s.TaskQueue()
}
func (s *Store) registerTaskQueueRoutes(mux *http.ServeMux) {
	s.registerTaskQueueDequeue(mux)
	s.registerQueueLayoutRoutes(mux)
	s.registerQueuePlanRoute(mux)
	mux.HandleFunc("GET /api/queue/tasks", func(w http.ResponseWriter, r *http.Request) { v, e := s.TaskQueue(); respond(w, 200, v, e) })
	mux.HandleFunc("POST /api/queue/tasks/enqueue", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			TaskID string `json:"task_id"`
			Before string `json:"before_task_id"`
		}
		if !jsonBody(w, r, &in) {
			return
		}
		v, e := s.EnqueueTask(in.TaskID, in.Before)
		respond(w, 200, v, e)
	})
	mux.HandleFunc("PUT /api/queue/tasks/order", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			TaskIDs  []string `json:"task_ids"`
			Revision int64    `json:"revision"`
		}
		if !jsonBody(w, r, &in) {
			return
		}
		e := s.transaction(func(tx *sql.Tx) error { return orderTaskQueueTx(tx, in.TaskIDs, in.Revision) })
		if e != nil {
			respond(w, 200, nil, e)
			return
		}
		v, e := s.TaskQueue()
		respond(w, 200, v, e)
	})
	mux.HandleFunc("POST /api/queue/tasks/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		_, e := s.Action(r.PathValue("id"), "cancel")
		if e != nil {
			respond(w, 200, nil, e)
			return
		}
		v, e := s.TaskQueue()
		respond(w, 200, v, e)
	})
}
