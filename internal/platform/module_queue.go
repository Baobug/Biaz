package platform

import (
	"database/sql"
	"net/http"
	"sort"
)

const moduleQueueKind = "module_queue"

type QueueEntry struct {
	DispatchReason      string            `json:"dispatch_reason,omitempty"`
	ID                  string            `json:"id"`
	ProjectID           string            `json:"project_id"`
	TaskID              string            `json:"task_id"`
	Module              string            `json:"module"`
	Status              string            `json:"status"`
	Order               int64             `json:"order"`
	CreatedAt           string            `json:"created_at"`
	UpdatedAt           string            `json:"updated_at"`
	ProjectName         string            `json:"project_name"`
	TaskName            string            `json:"task_name"`
	AutoResumeCount     int               `json:"auto_resume_count,omitempty"`
	ContractResumeCount int               `json:"contract_resume_count,omitempty"`
	ResearchFollowups   int               `json:"research_followups,omitempty"`
	DeviceSerial        string            `json:"device_serial,omitempty"`
	Scheduling          *TaskSchedule     `json:"scheduling,omitempty"`
	TaskSummary         *QueueTaskSummary `json:"task_summary,omitempty"`
	ExecutionActive     bool              `json:"execution_active,omitempty"`
}
type QueueState struct {
	DispatchPaused bool         `json:"dispatch_paused"`
	Revision       int64        `json:"revision"`
	Running        []QueueEntry `json:"running"`
	Waiting        []QueueEntry `json:"waiting"`
	Available      []QueueEntry `json:"available"`
}
type queueRevision struct {
	Revision int64 `json:"revision"`
}

func queueRevisionTx(tx *sql.Tx) (int64, error) {
	v, e := get[queueRevision](tx, "queue_meta", "module-queue-revision")
	if e == errNotFound {
		return 0, nil
	}
	return v.Revision, e
}
func bumpQueue(tx *sql.Tx) error {
	v, e := queueRevisionTx(tx)
	if e != nil {
		return e
	}
	return save(tx, "queue_meta", "module-queue-revision", queueRevision{v + 1})
}
func selectedModules(t Task) []string {
	if t.Module == "both" {
		return []string{"backend", "reverse"}
	}
	return []string{t.Module}
}
func nodeModule(t Task, n Node) string {
	if n.Module != "" {
		return n.Module
	}
	if n.Kind == "report" {
		return ""
	}
	return t.Module
}
func moduleDone(t Task, module string) bool {
	for _, n := range t.Nodes {
		if n.Kind == "dynamic" && nodeModule(t, n) == module && n.Status == "completed" {
			return true
		}
	}
	return false
}
func allModulesDone(t Task) bool {
	for _, m := range selectedModules(t) {
		if !moduleDone(t, m) {
			return false
		}
	}
	if t.Validation != nil && !moduleDone(t, validationModule) {
		return false
	}
	return true
}
func queueRows(tx *sql.Tx) ([]QueueEntry, error) {
	rows, e := list[QueueEntry](tx, moduleQueueKind)
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Order != rows[j].Order {
			return rows[i].Order < rows[j].Order
		}
		return rows[i].ID < rows[j].ID
	})
	return rows, e
}
func nextQueueOrder(tx *sql.Tx) (int64, error) {
	rows, e := queueRows(tx)
	var max int64
	for _, v := range rows {
		if v.Order > max {
			max = v.Order
		}
	}
	return max + 1, e
}
func enqueueModuleTx(tx *sql.Tx, t *Task, module string) error {
	if t.Discovery != nil {
		return conflict("接口采集任务不能进入主动测试队列")
	}
	if needsPackingCheck(*t) {
		return conflict("样本尚未完成入队检查，请刷新后重试")
	}
	if t.PackingReview != "" {
		return &Error{409, "任务发现疑似加固标记，请先在任务详情确认是否按原包继续"}
	}
	project, _, err := contextInTx(tx, t.ProjectID, t.ID, true)
	if err != nil {
		return err
	}
	if t.Mode == "native" {
		if err := requireTaskLoginReady(*t); err != nil {
			return err
		}
		if err = requireDeviceTx(tx, t.DeviceSerial); err != nil {
			return err
		}
	}
	if err = requireTaskSamplesTx(tx, *t); err != nil {
		return err
	}
	entry := moduleEntry(*t, module)
	if len(entry) > 7 && entry[:7] == "sample:" {
		sample, e := get[Sample](tx, "sample", entry[7:])
		if e != nil {
			return e
		}
		_ = sample
	} else if !targetInScope(entry, project.Scope) {
		return &Error{403, "入口已不匹配当前项目目标范围"}
	}
	valid := false
	for _, m := range queueModules(*t) {
		if m == module {
			valid = true
		}
	}
	if !valid {
		return bad("此任务未选择该测试方向")
	}
	if moduleDone(*t, module) {
		return &Error{409, "该模块已完成，无需重新执行"}
	}
	key := t.ID + "_" + module
	if module == validationModule && t.Validation != nil {
		t.Validation.Status = "queued"
	}
	previous, e := get[QueueEntry](tx, moduleQueueKind, key)
	if e != nil && e != errNotFound {
		return e
	}
	if previous.Status == "queued" || previous.Status == "running" {
		return &Error{409, "模块已经在执行队列中"}
	}
	order, e := nextQueueOrder(tx)
	if e != nil {
		return e
	}
	item := QueueEntry{ID: key, ProjectID: t.ProjectID, TaskID: t.ID, Module: module, Status: "queued", Order: order, CreatedAt: now(), UpdatedAt: now(), ResearchFollowups: previous.ResearchFollowups}
	item.DispatchReason = "首次入队"
	if previous.ID != "" {
		item.DispatchReason = "模块重新入队"
	}
	for i := range t.Nodes {
		if nodeModule(*t, t.Nodes[i]) == module && t.Nodes[i].Status != "completed" {
			t.Nodes[i].Status = "pending"
		}
	}
	if t.Status != "running" {
		setTaskStatus(t, "queued")
	}
	t.SerialQueue = false
	t.QueueOrder = order
	t.QueuedAt = item.CreatedAt
	event(t, "queued", moduleName(module)+"方向已加入任务执行队列，可拖动整个任务调整顺序。")
	if e = save(tx, moduleQueueKind, key, item); e != nil {
		return e
	}
	return bumpQueue(tx)
}
func parkTaskQueueTx(tx *sql.Tx, out *Task, action string) error {
	rows, e := queueRows(tx)
	if e != nil {
		return e
	}
	for _, v := range rows {
		if v.TaskID == out.ID && (v.Status == "running" || v.Status == "queued" || v.Status == "waiting_user" || v.Status == "needs_evidence" || v.Status == "waiting_device") {
			v.Status = "cancelled"
			if action == "pause" {
				v.Status = "paused"
			}
			v.UpdatedAt = now()
			if e = save(tx, moduleQueueKind, v.ID, v); e != nil {
				return e
			}
		}
	}
	for i := range out.Nodes {
		if out.Nodes[i].Status != "completed" {
			out.Nodes[i].Status = "cancelled"
			if action == "pause" {
				out.Nodes[i].Status = "paused"
			}
		}
	}
	active, e := get[activeQueuedTask](tx, "queue_active", "active-task")
	if e != nil && e != errNotFound {
		return e
	}
	if active.TaskID == out.ID {
		if e = save(tx, "queue_active", "active-task", activeQueuedTask{}); e != nil {
			return e
		}
	}
	for i := range out.ValidationAttempts {
		if out.ValidationAttempts[i].Status == "running" {
			out.ValidationAttempts[i].Status = "cancelled"
			if action == "pause" {
				out.ValidationAttempts[i].Status = "interrupted"
			}
			out.ValidationAttempts[i].CompletedAt = now()
		}
	}
	if action == "pause" {
		setTaskStatus(out, "paused")
	} else {
		setTaskStatus(out, "cancelled")
	}
	if out.Validation != nil && !moduleDone(*out, validationModule) {
		out.Validation.Status = out.Status
	}
	out.QueuePosition = 0
	return nil
}

func setModuleQueueTaskPositions(tx *sql.Tx, tasks []Task) error {
	rows, e := queueRows(tx)
	if e != nil {
		return e
	}
	positions := map[string]int{}
	running := map[string]bool{}
	for _, v := range rows {
		if v.Status == "running" {
			running[v.TaskID] = true
		}
	}
	position := 0
	for _, v := range rows {
		if v.Status == "queued" && !running[v.TaskID] && positions[v.TaskID] == 0 {
			position++
			positions[v.TaskID] = position
		}
	}

	for i := range tasks {
		tasks[i].QueuePosition = positions[tasks[i].ID]
	}
	return nil
}
func (s *Store) moduleAction(taskID, action string) (Task, error) {
	var out Task
	var check packingCheck
	if action == "start" || action == "resume" {
		var err error
		check, err = s.samplePackingReview(taskID)
		if err != nil {
			return out, err
		}
	}
	e := s.transaction(func(tx *sql.Tx) error {
		var e error
		out, e = get[Task](tx, "task", taskID)
		if e != nil {
			return e
		}
		if out.Status == "deleting" {
			return &Error{409, "任务正在删除，不能继续操作"}
		}
		if out.Discovery != nil {
			return conflict("请在接口采集面板操作，此任务不启动主动测试")
		}
		if unpackActive(out) && (action == "start" || action == "resume" || action == "review-original" || action == "cancel") {
			return &Error{409, "脱壳作业已在进行中，请等待完成或先取消脱壳作业"}
		}
		if action == "review-original" {
			if out.PackingReview == "" || out.Status != "paused" && out.Status != "cancelled" {
				return &Error{409, "任务没有待确认的加固标记"}
			}
			event(&out, "packing_decision", "用户选择不脱壳，按原始样本继续："+out.PackingReview)
			out.PackingReview = ""
			out.PackingChecked = true
			action = "resume"
		} else if action == "resume" && out.PackingReview != "" {
			return &Error{409, "请先确认是否按原始样本继续"}
		}
		if action != "cancel" && action != "pause" {
			if _, _, e = contextInTx(tx, out.ProjectID, out.ID, true); e != nil {
				return e
			}
		}
		switch action {
		case "start", "resume":
			out.Scheduling = nil
			if action == "start" && out.Status != "draft" {
				return &Error{409, "仅草稿任务可以启动"}
			}
			check.apply(&out)
			if out.PackingReview != "" {
				return save(tx, "task", out.ID, out)
			}
			if action == "resume" && out.Status != "cancelled" && out.Status != "paused" && out.Status != "failed" && out.Status != "needs_evidence" && out.Status != "blocked" {
				return &Error{409, "仅暂停、失败或取消的任务可以恢复"}
			}
			recoveringFinalization := false
			if action == "resume" && out.Validation != nil && len(out.Validation.Candidates) > 0 {
				allTerminal := true
				for _, c := range out.Validation.Candidates {
					allTerminal = allTerminal && validationTerminal(c.Status)
				}
				if allTerminal {
					source, e := validationRecoverySourceTx(tx, out.ID, out.ID+"_"+validationModule, "")
					if e != nil {
						return e
					}
					recoveringFinalization = source != ""
				}
			}
			if goalContractReviewOnly(out) {
				recoveringFinalization = true
			}
			if action == "resume" && out.Validation != nil {
				// Empty intelligence placeholders can never satisfy a hypothesis;
				// close them here (and keep them closed across resumes) so they
				// stop reappearing as pending work.
				for i := range out.Validation.Candidates {
					c := &out.Validation.Candidates[i]
					if !validationTerminal(c.Status) && emptyIntelCandidateTx(tx, *c) {
						c.Status = "blocked"
						c.Detail = "宿主自动收敛：该情报为空占位（无名称/内容/证据），不构成可验证假设"
					}
				}
			}
			if action == "resume" && out.GoalReview != nil && out.Validation != nil && !recoveringFinalization {
				// Re-expose only candidates the review explicitly asked to retry.
				// Documented blocked breakpoints stay terminal across resumes;
				// otherwise every resume re-runs work already recorded as closed.
				retry := map[string]bool{}
				for _, candidate := range out.GoalReview.RetryCandidateIDs {
					retry[candidate] = true
				}
				for i := range out.Validation.Candidates {
					c := &out.Validation.Candidates[i]
					if emptyIntelCandidateTx(tx, *c) {
						continue
					}
					if retry[c.FindingID] && (c.Status == "blocked" || c.Status == "unverified") {
						c.Status = "pending"
						c.AttemptID = ""
					}
				}
			}
			if out.Validation != nil && !mainModulesDone(out) {
				out.Validation.Status = "pending"
			}
			for _, module := range queueModules(out) {
				if !moduleDone(out, module) {
					if e = enqueueModuleTx(tx, &out, module); e != nil {
						return e
					}
				}
			}
		case "cancel", "pause":
			if action == "pause" && out.Status != "running" && out.Status != "queued" {
				return &Error{409, "仅执行中或排队的任务可以暂停"}
			}
			if out.Status == "completed" {
				return &Error{409, "已完成任务不能取消"}
			}
			if e = parkTaskQueueTx(tx, &out, action); e != nil {
				return e
			}
			if action == "pause" {
				event(&out, "scheduler", "任务已暂停，停止当前回合并保留线程、证据与工作目录；恢复时继续未完成阶段。")
			} else {
				event(&out, "scheduler", "任务已取消，未完成方向已移出队列；已有证据保留。")
			}
			if e = bumpQueue(tx); e != nil {
				return e
			}
		default:
			return bad("未知任务操作")
		}
		if e = save(tx, "task", out.ID, out); e != nil {
			return e
		}
		if e = s.dispatchModuleQueue(tx); e != nil {
			return e
		}
		out, e = taskWithQueuePosition(tx, out.ID)
		return e
	})
	return out, e
}
func (s *Store) dispatchModuleQueue(tx *sql.Tx) error {
	return s.dispatchPlannedQueue(tx)
}
func (s *Store) advanceModuleQueue() error {
	return s.transaction(func(tx *sql.Tx) error {
		if e := s.dispatchModuleQueue(tx); e != nil {
			return e
		}
		rows, e := queueRows(tx)
		if e != nil {
			return e
		}
		for _, entry := range rows {
			if entry.Status != "running" {
				continue
			}
			t, e := get[Task](tx, "task", entry.TaskID)
			if e != nil {
				return e
			}
			if t.Mode == "native" {
				continue
			}
			if e = s.bindTaskDirectoryTx(tx, &t); e != nil {
				return e
			}
			t.executionModule = entry.Module
			if e = s.advanceTask(tx, &t); e != nil {
				return e
			}
			if t.Status == "failed" {
				entry.Status = "failed"
			} else if moduleDone(t, entry.Module) {
				entry.Status = "completed"
				event(&t, "module_completed", moduleName(entry.Module)+"模块已完成，证据已保留。")
				if allModulesDone(t) {
					t.executionModule = ""
					if e = s.advanceTask(tx, &t); e != nil {
						return e
					}
				} else {
					setTaskStatus(&t, "paused")
					for _, other := range rows {
						if other.ID != entry.ID && other.TaskID == t.ID && (other.Status == "queued" || other.Status == "running") {
							setTaskStatus(&t, "queued")
						}
					}
					for i := range t.Nodes {
						if t.Nodes[i].Status == "running" {
							t.Nodes[i].Status = "pending"
						}
					}
				}
			}
			entry.UpdatedAt = now()
			if e = save(tx, moduleQueueKind, entry.ID, entry); e != nil {
				return e
			}
			if e = save(tx, "task", t.ID, t); e != nil {
				return e
			}
			if entry.Status != "running" {
				if e = bumpQueue(tx); e != nil {
					return e
				}
			}
		}
		return s.dispatchModuleQueue(tx)
	})
}
func (s *Store) recoverModuleQueue() error {
	return s.transaction(func(tx *sql.Tx) error {
		tasks, e := list[Task](tx, "task")
		if e != nil {
			return e
		}
		sort.SliceStable(tasks, func(i, j int) bool { return queueLess(tasks[i], tasks[j]) })
		known := map[string]bool{}
		entries, e := queueRows(tx)
		if e != nil {
			return e
		}
		for _, entry := range entries {
			known[entry.TaskID] = true
		}
		for _, t := range tasks {
			if t.Status != "running" && t.Status != "queued" {
				continue
			}
			for i := range t.Nodes {
				if t.Nodes[i].Status == "running" {
					t.Nodes[i].Status = "pending"
				}
			}
			setTaskStatus(&t, "queued")
			if t.DeviceCapture != nil {
				t.DeviceCapture.Status = "interrupted"
				t.DeviceCapture.Hook = "interrupted"
				t.DeviceCapture.Cleanup = "pending"
				t.DeviceCapture.Error = "服务重启：下次使用设备前自动核对并恢复任务采集通道"
			}
			for i := range t.ValidationAttempts {
				if t.ValidationAttempts[i].Status == "running" {
					t.ValidationAttempts[i].Status = "interrupted"
					t.ValidationAttempts[i].CompletedAt = now()
				}
			}
			for _, module := range queueModules(t) {
				if moduleDone(t, module) {
					continue
				}
				key := t.ID + "_" + module
				entry, e := get[QueueEntry](tx, moduleQueueKind, key)
				if e == errNotFound {
					if known[t.ID] {
						continue
					}
					if e = enqueueModuleTx(tx, &t, module); e != nil {
						return e
					}
				} else if e != nil {
					return e
				} else if entry.Status == "running" {
					entry.DispatchReason = "服务重启后恢复队列"
					entry.Status = "queued"
					entry.UpdatedAt = now()
					if module == validationModule && t.Validation != nil {
						t.Validation.Status = "queued"
						for i := range t.Validation.Candidates {
							if t.Validation.Candidates[i].Status == "running" {
								t.Validation.Candidates[i].Status = "pending"
							}
						}
					}
					if e = save(tx, moduleQueueKind, key, entry); e != nil {
						return e
					}
				}
			}
			event(&t, "recovery", "服务重启：恢复模块队列顺序，已完成节点不重跑。")
			if e = save(tx, "task", t.ID, t); e != nil {
				return e
			}
		}
		if e = bumpQueue(tx); e != nil {
			return e
		}
		return s.dispatchModuleQueue(tx)
	})
}
func (s *Store) Queue() (QueueState, error) {
	state := QueueState{Running: []QueueEntry{}, Waiting: []QueueEntry{}, Available: []QueueEntry{}}
	e := s.transaction(func(tx *sql.Tx) error {
		var e error
		state.Revision, e = queueRevisionTx(tx)
		if e != nil {
			return e
		}
		state.DispatchPaused, e = queueDispatchPausedTx(tx)
		if e != nil {
			return e
		}
		executing := map[string]bool{}
		for _, reservation := range s.runtimeActive {
			executing[reservation.TaskID] = true
		}
		rows, e := queueRows(tx)
		if e != nil {
			return e
		}
		tasks, e := list[Task](tx, "task")
		if e != nil {
			return e
		}
		projects, e := list[Project](tx, "project")
		if e != nil {
			return e
		}
		names := map[string]string{}
		for _, p := range projects {
			names[p.ID] = p.Name
		}
		byID := map[string]QueueEntry{}
		for _, v := range rows {
			byID[v.ID] = v
		}
		for _, t := range tasks {
			if t.Status == "completed" || t.Status == "deleting" {
				continue
			}
			for _, module := range queueModules(t) {
				if moduleDone(t, module) {
					continue
				}
				key := t.ID + "_" + module
				v, ok := byID[key]
				if !ok {
					v = QueueEntry{ID: key, ProjectID: t.ProjectID, TaskID: t.ID, Module: module, Status: "draft"}
				}
				v.ProjectName = names[t.ProjectID]
				v.TaskName = t.Name
				v.DeviceSerial, v.Scheduling = t.DeviceSerial, t.Scheduling
				v.TaskSummary, v.ExecutionActive = queueTaskSummary(t), executing[t.ID]
				switch v.Status {
				case "running":
					state.Running = append(state.Running, v)
				case "queued":
					state.Waiting = append(state.Waiting, v)
				default:
					state.Available = append(state.Available, v)
				}
			}
		}
		sort.Slice(state.Waiting, func(i, j int) bool { return state.Waiting[i].Order < state.Waiting[j].Order })
		return nil
	})
	return state, e
}
func reorderQueueTx(tx *sql.Tx, ids []string) error {
	rows, e := queueRows(tx)
	if e != nil {
		return e
	}
	waiting := map[string]QueueEntry{}
	for _, v := range rows {
		if v.Status == "queued" {
			waiting[v.ID] = v
		}
	}
	if len(ids) != len(waiting) {
		return &Error{409, "队列已变化，请刷新后再排序"}
	}
	order, e := nextQueueOrder(tx)
	if e != nil {
		return e
	}
	seen := map[string]bool{}
	for i, key := range ids {
		v, ok := waiting[key]
		if !ok || seen[key] {
			return &Error{409, "队列包含重复、运行中或已变化的项目"}
		}
		seen[key] = true
		v.Order = order + int64(i)
		v.UpdatedAt = now()
		if e = save(tx, moduleQueueKind, key, v); e != nil {
			return e
		}
	}
	return bumpQueue(tx)
}
func (s *Store) ReorderQueue(ids []string, revision int64) error {
	return s.transaction(func(tx *sql.Tx) error {
		current, e := queueRevisionTx(tx)
		if e != nil {
			return e
		}
		if current != revision {
			return &Error{409, "执行进度已变化，请刷新队列后重试"}
		}
		return reorderQueueTx(tx, ids)
	})
}
func (s *Store) EnqueueModule(taskID, module, before string) error {
	return s.queueAdmission(taskID, func(tx *sql.Tx, t Task) error {
		var e error
		if e = enqueueModuleTx(tx, &t, module); e != nil {
			return e
		}
		if e = save(tx, "task", t.ID, t); e != nil {
			return e
		}
		if before != "" {
			rows, e := queueRows(tx)
			if e != nil {
				return e
			}
			ids := []string{}
			found := false
			for _, v := range rows {
				if v.Status != "queued" || v.ID == t.ID+"_"+module {
					continue
				}
				if v.ID == before {
					ids = append(ids, t.ID+"_"+module)
					found = true
				}
				ids = append(ids, v.ID)
			}
			if !found {
				return &Error{409, "放置位置已变化，请刷新后重试"}
			}
			if e = reorderQueueTx(tx, ids); e != nil {
				return e
			}
		}
		return s.dispatchModuleQueue(tx)
	})
}
func (s *Store) CancelModule(key string) error {
	return s.transaction(func(tx *sql.Tx) error {
		entry, e := get[QueueEntry](tx, moduleQueueKind, key)
		if e != nil {
			return e
		}
		if entry.Status != "running" && entry.Status != "queued" {
			return &Error{409, "模块已不在执行队列中"}
		}
		entry.Status = "cancelled"
		entry.UpdatedAt = now()
		if e = save(tx, moduleQueueKind, key, entry); e != nil {
			return e
		}
		t, e := get[Task](tx, "task", entry.TaskID)
		if e != nil {
			return e
		}
		for i := range t.Nodes {
			if nodeModule(t, t.Nodes[i]) == entry.Module && t.Nodes[i].Status != "completed" {
				t.Nodes[i].Status = "pending"
			}
		}
		setTaskStatus(&t, "paused")
		rows, e := queueRows(tx)
		if e != nil {
			return e
		}
		for _, v := range rows {
			if v.TaskID == t.ID && v.Status == "queued" {
				setTaskStatus(&t, "queued")
			}
			if v.TaskID == t.ID && v.Status == "running" {
				setTaskStatus(&t, "running")
				break
			}
		}
		event(&t, "module_cancelled", moduleName(entry.Module)+"模块已移出队列，完成记录保留。")
		if e = save(tx, "task", t.ID, t); e != nil {
			return e
		}
		if e = bumpQueue(tx); e != nil {
			return e
		}
		return s.dispatchModuleQueue(tx)
	})
}
func (s *Store) registerQueueRoutes(mux *http.ServeMux) {
	respondQueue := func(w http.ResponseWriter, e error) {
		if e != nil {
			respond(w, 200, nil, e)
			return
		}
		v, e := s.Queue()
		respond(w, 200, v, e)
	}
	mux.HandleFunc("GET /api/queue", func(w http.ResponseWriter, r *http.Request) { respondQueue(w, nil) })
	mux.HandleFunc("POST /api/queue/enqueue", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			TaskID string `json:"task_id"`
			Module string `json:"module"`
			Before string `json:"before_id"`
		}
		if !jsonBody(w, r, &b) {
			return
		}
		respondQueue(w, s.EnqueueModule(b.TaskID, b.Module, b.Before))
	})
	mux.HandleFunc("PUT /api/queue/order", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			IDs      []string `json:"entry_ids"`
			Revision int64    `json:"revision"`
		}
		if !jsonBody(w, r, &b) {
			return
		}
		respondQueue(w, s.ReorderQueue(b.IDs, b.Revision))
	})
	mux.HandleFunc("POST /api/queue/entries/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		respondQueue(w, s.CancelModule(r.PathValue("id")))
	})
}
