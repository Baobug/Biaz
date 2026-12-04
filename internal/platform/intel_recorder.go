package platform

import (
	"baiz/internal/agent"
	"baiz/internal/agent/contract"
	"baiz/internal/appidentity"
	"baiz/internal/localtime"
	"baiz/internal/provider"
	"baiz/internal/storage"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
)

const (
	intelRecorderAgentID = "intel-recorder"
	intelRecorderChunk   = 8
	intelRecorderTries   = 3
)

var recorderLocks sync.Map

type intelSubmission struct {
	ID        string   `json:"id"`
	TaskID    string   `json:"task_id"`
	RunID     string   `json:"run_id"`
	RequestID string   `json:"request_id"`
	SecretRef string   `json:"-"`
	Status    string   `json:"status"`
	SessionID string   `json:"session_id"`
	RecordIDs []string `json:"record_ids"`
	Error     string   `json:"error,omitempty"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
}

// The stored form keeps the encrypted payload reference, while API replies omit it.
type storedIntelSubmission struct {
	intelSubmission
	PayloadRef    string `json:"payload_ref"`
	NormalizedRef string `json:"normalized_ref,omitempty"`
}
type intelSubmitInput struct {
	RequestID    string       `json:"request_id"`
	Observations []IntelInput `json:"observations"`
}

func (rt *RuntimeIntegration) registerIntelRecorder(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/internal/intel/submit", func(w http.ResponseWriter, r *http.Request) {
		session := rt.requestIntelSession(w, r)
		if session == nil {
			return
		}
		var in intelSubmitInput
		if !jsonBody(w, r, &in) {
			return
		}
		ctx := r.Context()
		session.mu.Lock()
		if session.context != nil {
			ctx = session.context
		}
		session.mu.Unlock()
		result, err := rt.submitIntelObservations(ctx, session, in)
		respond(w, 200, result, err)
	})
}
func (rt *RuntimeIntegration) submitIntelObservations(ctx context.Context, parent *intelSession, in intelSubmitInput) (intelSubmission, error) {
	var zero intelSubmission
	if parent == nil {
		return zero, bad("任务运行会话不存在")
	}
	if !safeStorageID(in.RequestID) || len(in.RequestID) > 160 || len(in.Observations) == 0 {
		return zero, bad("需要有效request_id及原始observations")
	}
	for i := range in.Observations {
		if in.Observations[i].ProjectID != "" || in.Observations[i].TaskID != "" {
			return zero, bad("任务身份由宿主绑定")
		}
		if err := validateIntel(&in.Observations[i]); err != nil {
			return zero, err
		}
	}
	key := sha256.Sum256([]byte(parent.taskID + "/" + in.RequestID))
	id := "intel_submission_" + hex.EncodeToString(key[:12])
	lock, _ := recorderLocks.LoadOrStore(rt.store.Root+"/"+parent.taskID, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	raw, err := json.Marshal(in.Observations)
	if err != nil {
		return zero, err
	}
	var job storedIntelSubmission
	err = rt.store.transaction(func(tx *sql.Tx) error {
		old, e := get[storedIntelSubmission](tx, "intel_submission", id)
		if e != nil && e != errNotFound {
			return e
		}
		if e == nil {
			original, e := rt.store.runtimeSecret(tx, old.PayloadRef)
			if e != nil {
				return e
			}
			if original != string(raw) {
				return &Error{409, "request_id已用于其他情报观察"}
			}
			job = old
			return nil
		}
		ref, e := rt.store.putRuntimeSecret(tx, string(raw))
		if e != nil {
			return e
		}
		job = storedIntelSubmission{intelSubmission: intelSubmission{ID: id, TaskID: parent.taskID, RunID: parent.runID, RequestID: in.RequestID, Status: "pending", SessionID: contract.ID("session"), RecordIDs: []string{}, CreatedAt: now(), UpdatedAt: now()}, PayloadRef: ref}
		return save(tx, "intel_submission", id, job)
	})
	if err != nil {
		return zero, err
	}
	if job.Status == "completed" {
		return job.intelSubmission, nil
	}
	if err = ctx.Err(); err != nil {
		return job.intelSubmission, err
	}
	task, err := rt.store.Task(parent.taskID)
	if err != nil {
		return job.intelSubmission, err
	}
	module := task.executionModule
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		entry, e := get[QueueEntry](tx, moduleQueueKind, parent.queueID)
		if e == nil {
			module = entry.Module
		}
		return e
	})
	bundle := runtimeForModule(task, module)
	if bundle == nil {
		bundle = task.Runtime
	}
	if bundle == nil {
		return job.intelSubmission, bad("缺少情报记录员模型配置")
	}
	var role RuntimeItem
	var token string
	err = rt.store.transaction(func(tx *sql.Tx) error {
		var e error
		role, e = get[RuntimeItem](tx, "runtime_agents", "runtime_agents:"+intelRecorderAgentID)
		if e != nil {
			return e
		}
		if !role.Enabled {
			return bad("情报记录员已停用；观察已加密保留，未直接入库")
		}
		token, e = rt.store.currentProviderToken(tx, bundle.Provider)
		return e
	})
	if err != nil {
		return job.intelSubmission, err
	}
	root, err := rt.store.taskDirectory(task)
	if err != nil {
		return job.intelSubmission, err
	}
	job.Status = "recording"
	job.Error = ""
	job.UpdatedAt = now()
	if err = rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "intel_submission", id, job) }); err != nil {
		return job.intelSubmission, err
	}
	records := []IntelInput{}
	if job.NormalizedRef != "" {
		var normalized string
		err = rt.store.transaction(func(tx *sql.Tx) error {
			var e error
			normalized, e = rt.store.runtimeSecret(tx, job.NormalizedRef)
			return e
		})
		if err == nil {
			err = json.Unmarshal([]byte(normalized), &records)
		}
	} else {
		for start := 0; start < len(in.Observations); start += intelRecorderChunk {
			end := min(start+intelRecorderChunk, len(in.Observations))
			chunk := in.Observations[start:end]
			payload, _ := json.Marshal(chunk)
			parent.mu.Lock()
			rootSessionID := parent.rootSessionID
			parent.mu.Unlock()
			traceID := ""
			if rootSessionID != "" {
				if db, e := storage.Open(filepath.Join(rt.store.Root, "agent.sqlite")); e == nil {
					rootState, e := db.Load(rootSessionID)
					if e == nil {
						traceID = rootState.TraceID
					}
					db.Close()
				}
			}
			prompt := intelRecorderPrompt(chunk, payload, "")
			var recorded []IntelInput
			for attempt := 0; attempt < intelRecorderTries; attempt++ {
				spec := agent.Spec{TraceID: traceID, ParentID: rootSessionID, Workspace: root, Home: appidentity.AgentHome(root), Database: filepath.Join(rt.store.Root, "agent.sqlite"), TaskID: task.ID, RoleID: intelRecorderAgentID, ThreadID: job.SessionID, System: role.Content + rawInformationPolicy() + localtime.Prompt(), Prompt: prompt, Provider: provider.New(providerConfig(bundle.Provider, token)), ContextWindow: bundle.Provider.ContextWindow, MaxOutput: bundle.Provider.MaxOutputTokens, Concurrency: 1, NoTools: true}
				if start > 0 || attempt > 0 {
					spec.ThreadID = contract.ID("session")
				}
				rt.recordRecorderRole(task, parent, job.SessionID, "running")
				output, runErr := rt.recorderRun(ctx, spec, agent.Callbacks{Usage: func(sid string, u agent.TokenUsage) error {
					return rt.store.recordTokenUsage(task.ID, sid, tokenCounters(u), "intel_recorder")
				}})
				if runErr != nil {
					err = runErr
					break
				}
				recorded, err = parseRecorderOutput(output, chunk)
				if err == nil {
					break
				}
				prompt = intelRecorderPrompt(chunk, payload, err.Error())
			}
			if err != nil {
				break
			}
			records = append(records, recorded...)
		}
		if err == nil {
			normalized, _ := json.Marshal(records)
			err = rt.store.transaction(func(tx *sql.Tx) error {
				ref, e := rt.store.putRuntimeSecret(tx, string(normalized))
				if e != nil {
					return e
				}
				job.NormalizedRef = ref
				return save(tx, "intel_submission", job.ID, job)
			})
		}
	}

	if err == nil {
		writer := &intelSession{projectID: parent.projectID, taskID: parent.taskID, queueID: parent.queueID, runID: parent.runID, secrets: parent.secrets, intelWriter: true}
		for index, record := range records {
			if index < len(job.RecordIDs) {
				continue
			}
			if err = ctx.Err(); err != nil {
				break
			}
			result, e := rt.addIntelRecord(writer, record)
			if e != nil {
				err = e
				break
			}
			item, ok := result["item"].(Intelligence)
			if ok {
				job.RecordIDs = append(job.RecordIDs, item.ID)
				if e := rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "intel_submission", job.ID, job) }); e != nil {
					err = e
					break
				}
			}
		}
	}
	job.UpdatedAt = now()
	job.Status = "completed"
	if err != nil {
		job.Status = "pending"
		job.Error = err.Error()
	}
	saveErr := rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "intel_submission", job.ID, job) })
	rt.recordRecorderRole(task, parent, job.SessionID, job.Status)
	if saveErr != nil {
		return job.intelSubmission, saveErr
	}
	if err != nil {
		var problem *Error
		if errors.As(err, &problem) {
			err = &Error{Status: problem.Status, Message: problem.Message + "；请使用相同 request_id 重试（宿主会重新调用记录员），不要更换 request_id"}
		}
	}
	return job.intelSubmission, err
}

// intelRecorderPrompt keeps the observations payload immediately after the first
// newline; retry guidance rides on the instruction line so the payload stays intact.
func intelRecorderPrompt(chunk []IntelInput, payload []byte, correction string) string {
	indices := make([]string, len(chunk))
	for i := range indices {
		indices[i] = fmt.Sprintf("%d", i)
	}
	list := "[" + strings.Join(indices, ",") + "]"
	line := fmt.Sprintf("本次输入恰好 %d 条观察。请审阅以下原始观察并返回JSON对象{\"record_indices\":%s}，按原顺序确认每一条观察。宿主通过序号保留原始value/type/source和详细字段，不需要回显长秘密值；也可返回{\"records\":[...]}，此时原始字段必须逐字保留。禁止掩码、编造、丢弃或新增事实。", len(chunk), list)
	if correction != "" {
		line += "上次输出未通过宿主校验（" + correction + "）。record_indices 必须完整覆盖 " + list + "，每个序号只出现一次，不要输出范围外的序号。"
	}
	return line + "\n" + string(payload)
}

// parseRecorderOutput accepts a reference list that covers every observation at
// least once, ignoring duplicated or out-of-range extras produced by miscounting,
// while still refusing dropped, fabricated or rewritten facts.
func parseRecorderOutput(output string, chunk []IntelInput) ([]IntelInput, error) {
	var result struct {
		Records []IntelInput `json:"records"`
		Indices []int        `json:"record_indices"`
	}
	text := strings.TrimSpace(output)
	text = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(text, "```json"), "```"), "```")
	if e := json.Unmarshal([]byte(text), &result); e != nil {
		return nil, fmt.Errorf("情报记录员返回无效JSON；原始观察已保留")
	}
	if len(result.Indices) > 0 {
		seen := make([]bool, len(chunk))
		for _, index := range result.Indices {
			if index >= 0 && index < len(chunk) {
				seen[index] = true
			}
		}
		for i, ok := range seen {
			if !ok {
				return nil, bad(fmt.Sprintf("记录员遗漏第%d条观察序号，未入库", i))
			}
		}
		result.Records = append([]IntelInput(nil), chunk...)
	}
	if len(result.Records) != len(chunk) {
		return nil, bad("情报记录员遗漏或新增观察，未入库")
	}
	for i, record := range result.Records {
		if record.Value != chunk[i].Value || record.Type != chunk[i].Type || record.Source != chunk[i].Source || record.ProjectID != "" || record.TaskID != "" {
			return nil, bad("情报记录员改写原始值或任务归属，未入库")
		}
		preserved, e := preserveSubmittedSurface(chunk[i], record)
		if e != nil {
			return nil, e
		}
		if e := validateIntel(&preserved); e != nil {
			return nil, e
		}
		result.Records[i] = preserved
	}
	return result.Records, nil
}
func (rt *RuntimeIntegration) recordRecorderRole(task Task, parent *intelSession, sid, status string) {
	parent.mu.Lock()
	parentID := parent.rootSessionID
	parent.mu.Unlock()
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		current, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		module := task.Module
		if entry, e := get[QueueEntry](tx, moduleQueueKind, parent.queueID); e == nil {
			module = entry.Module
		}
		putCapabilityUse(&current, CapabilityUse{Module: module, ParentThreadID: parentID, ID: "recorder_" + sid, Kind: "agent", CapabilityID: intelRecorderAgentID, Name: "情报记录员", RunID: parent.runID, ThreadID: sid, Status: status, Source: "intel_recorder"})
		return save(tx, "task", task.ID, current)
	})
}
func (rt *RuntimeIntegration) recordModelIntel(ctx context.Context, parent *intelSession, requestID string, items []IntelInput) error {
	valid := []IntelInput{}
	for _, v := range items {
		if strings.TrimSpace(v.Type) != "" && strings.TrimSpace(v.Value) != "" {
			v.ProjectID = ""
			v.TaskID = ""
			valid = append(valid, v)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	_, err := rt.submitIntelObservations(ctx, parent, intelSubmitInput{RequestID: requestID, Observations: valid})
	return err
}

func (rt *RuntimeIntegration) drainIntelSubmissions(ctx context.Context, parent *intelSession) error {
	var jobs []storedIntelSubmission
	err := rt.store.transaction(func(tx *sql.Tx) error {
		all, e := list[storedIntelSubmission](tx, "intel_submission")
		if e != nil {
			return e
		}
		for _, job := range all {
			if job.TaskID == parent.taskID && job.Status != "completed" {
				jobs = append(jobs, job)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	var firstErr error
	for _, job := range jobs {
		var raw string
		if err = rt.store.transaction(func(tx *sql.Tx) error { var e error; raw, e = rt.store.runtimeSecret(tx, job.PayloadRef); return e }); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		var observations []IntelInput
		if err = json.Unmarshal([]byte(raw), &observations); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if _, err = rt.submitIntelObservations(ctx, parent, intelSubmitInput{RequestID: job.RequestID, Observations: observations}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// settlePendingIntel retries leftover recorder batches before the completion gate
// blocks a run, so a transient recorder miss does not force a manual resume.
func (rt *RuntimeIntegration) settlePendingIntel(ctx context.Context, parent *intelSession, taskID string) error {
	pending, err := rt.pendingIntelSubmissions(taskID)
	if err != nil || pending == 0 {
		return err
	}
	if parent != nil {
		if e := rt.drainIntelSubmissions(ctx, parent); e != nil {
			rt.notePendingIntel(taskID, e)
		}
		if pending, err = rt.pendingIntelSubmissions(taskID); err != nil || pending == 0 {
			return err
		}
	}
	return fmt.Errorf("情报记录员仍有%d批观察待处理，原文已加密保留，请恢复任务后继续", pending)
}

func (rt *RuntimeIntegration) notePendingIntel(taskID string, e error) {
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		current, err := get[Task](tx, "task", taskID)
		if err != nil {
			return err
		}
		event(&current, "intel_recorder", "待处理情报保留："+e.Error())
		return save(tx, "task", current.ID, current)
	})
}

func (rt *RuntimeIntegration) pendingIntelSubmissions(taskID string) (int, error) {
	count := 0
	err := rt.store.transaction(func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT count(*) FROM records WHERE kind='intel_submission' AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.status')!='completed'", taskID).Scan(&count)
	})
	return count, err
}

func deleteTaskIntelPayloads(tx *sql.Tx, taskID string) error {
	rows, err := tx.Query("SELECT json_extract(body,'$.payload_ref'),json_extract(body,'$.normalized_ref'),json_extract(body,'$.certificate_ref') FROM records WHERE kind IN ('intel_submission','task_https_preflight') AND json_extract(body,'$.task_id')=?", taskID)
	if err != nil {
		return err
	}
	var refs []string
	for rows.Next() {
		var a, b, c sql.NullString
		if err = rows.Scan(&a, &b, &c); err != nil {
			rows.Close()
			return err
		}
		for _, v := range []sql.NullString{a, b, c} {
			if v.Valid && v.String != "" {
				refs = append(refs, v.String)
			}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if _, err = tx.Exec("DELETE FROM records WHERE kind='runtime_secret' AND id=?", ref); err != nil {
			return err
		}
	}
	return nil
}
