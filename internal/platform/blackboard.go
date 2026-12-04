package platform

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"baiz/internal/localtime"
)

type BlackboardEntry struct {
	ID          string                 `json:"id"`
	ProjectID   string                 `json:"project_id"`
	TaskID      string                 `json:"task_id"`
	Key         string                 `json:"key"`
	Kind        string                 `json:"kind"`
	Title       string                 `json:"title"`
	Body        string                 `json:"body"`
	Status      string                 `json:"status"`
	Version     int                    `json:"version"`
	RunID       string                 `json:"run_id"`
	ThreadID    string                 `json:"thread_id,omitempty"`
	EvidenceIDs []string               `json:"evidence_ids"`
	Hypothesis  *CombinationHypothesis `json:"hypothesis,omitempty"`
	Owner       string                 `json:"owner,omitempty"`
	LeaseUntil  string                 `json:"lease_until,omitempty"`
	CreatedAt   string                 `json:"created_at"`
	UpdatedAt   string                 `json:"updated_at"`
}
type blackboardInput struct {
	RequestID       string                 `json:"request_id"`
	Key             string                 `json:"key"`
	ExpectedVersion *int                   `json:"expected_version"`
	Kind            string                 `json:"kind"`
	Title           string                 `json:"title"`
	Body            string                 `json:"body"`
	Status          string                 `json:"status"`
	ThreadID        string                 `json:"thread_id,omitempty"`
	EvidenceIDs     []string               `json:"evidence_ids"`
	LeaseSeconds    int                    `json:"lease_seconds,omitempty"`
	ClaimID         string                 `json:"claim_id,omitempty"`
	Hypothesis      *CombinationHypothesis `json:"hypothesis,omitempty"`
}
type boardReceipt struct {
	TaskID string          `json:"task_id"`
	Digest string          `json:"digest"`
	Entry  BlackboardEntry `json:"entry"`
}

var boardKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_./:-]{0,159}$`)

func boardID(task, key string) string {
	h := sha256.Sum256([]byte(task + "\x00" + key))
	return "board_" + hex.EncodeToString(h[:16])
}

func liveWorkTask(tx *sql.Tx, s *intelSession) (Task, error) {
	t, err := get[Task](tx, "task", s.taskID)
	if err != nil {
		return t, err
	}
	q, err := get[QueueEntry](tx, moduleQueueKind, s.queueID)
	if err != nil {
		return t, err
	}
	r, err := get[RuntimeRun](tx, "runtime_run", s.runID)
	if err != nil {
		return t, err
	}
	if t.ProjectID != s.projectID || t.Status != "running" || q.Status != "running" || q.TaskID != t.ID || r.TaskID != t.ID || r.QueueID != q.ID || r.Status != "running" {
		return t, &Error{409, "运行已结束或任务不匹配"}
	}
	return t, nil
}
func boardRefs(tx *sql.Tx, t Task, refs []string) error {
	if len(refs) > 20 {
		return bad("最多20个证据引用")
	}
	for _, ref := range refs {
		found := false
		for _, v := range t.Commands {
			found = found || v.ID == ref
		}
		for _, v := range t.Evidence {
			found = found || v.ID == ref
		}
		if found {
			continue
		}
		var n int
		err := tx.QueryRow(`SELECT (SELECT count(*) FROM intelligence WHERE id=? AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.project_id')=?)+(SELECT count(*) FROM traffic WHERE id=? AND task_id=?)+(SELECT count(*) FROM records WHERE id=? AND kind IN ('device_ui_action','device_ui_snapshot','probe_event','blackboard') AND json_extract(body,'$.task_id')=?)`, ref, t.ID, t.ProjectID, ref, t.ID, ref, t.ID).Scan(&n)
		if err != nil {
			return err
		}
		if n == 0 {
			return bad("证据引用不属于当前任务：" + truncateText(ref, 120))
		}
	}
	return nil
}
func putBoardTx(tx *sql.Tx, t Task, s *intelSession, in blackboardInput, claim bool) (BlackboardEntry, error) {
	var zero BlackboardEntry
	if !safeStorageID(in.RequestID) || len(in.RequestID) > 128 || !boardKey.MatchString(in.Key) || in.ExpectedVersion == nil || *in.ExpectedVersion < 0 {
		return zero, bad("黑板需要 request_id、key 和 expected_version；创建用0，更新用已读版本")
	}
	if len(in.Title) > 240 || len(in.Body) > 8192 || len(in.EvidenceIDs) > 20 {
		return zero, bad("黑板条目超出预算")
	}
	if in.ClaimID != "" && (!safeStorageID(in.ClaimID) || len(in.ClaimID) > 128) {
		return zero, bad("claim_id 无效")
	}
	if err := boardRefs(tx, t, in.EvidenceIDs); err != nil {
		return zero, err
	}
	if in.ThreadID != "" {
		r, _ := get[RuntimeRun](tx, "runtime_run", s.runID)
		known := in.ThreadID == r.ThreadID
		for _, u := range t.CapabilityUses {
			known = known || u.RunID == s.runID && u.ThreadID == in.ThreadID
		}
		if !known {
			return zero, bad("线程未由宿主观察到，不能绑定其署名")
		}
	}
	raw, _ := json.Marshal([]any{in, claim})
	h := sha256.Sum256(raw)
	digest := hex.EncodeToString(h[:])
	receiptID := boardID(t.ID, "request/"+in.RequestID)
	if old, err := get[boardReceipt](tx, "blackboard_receipt", receiptID); err == nil {
		if old.Digest != digest {
			return zero, &Error{409, "request_id 已用于不同黑板操作"}
		}
		return old.Entry, nil
	} else if err != errNotFound {
		return zero, err
	}
	id := boardID(t.ID, in.Key)
	old, err := get[BlackboardEntry](tx, "blackboard", id)
	if err != nil && err != errNotFound {
		return zero, err
	}
	if old.Version != *in.ExpectedVersion {
		return zero, &Error{409, fmt.Sprintf("黑板版本冲突：当前%d；请重新读取后更新", old.Version)}
	}
	if old.Version >= 128 {
		return zero, bad("条目版本超过128；请建立新的检查点条目")
	}
	owner := s.runID
	if in.ThreadID != "" {
		owner = in.ThreadID
	} else if in.ClaimID != "" {
		owner = "claim:" + in.ClaimID
	} else if claim {
		owner = "claim:" + in.RequestID
	}
	if until, e := time.Parse(time.RFC3339Nano, old.LeaseUntil); e == nil && until.After(time.Now()) && old.Owner != "" && old.Owner != owner {
		active := true
		if run, e := get[RuntimeRun](tx, "runtime_run", old.RunID); e == nil && run.Status != "running" {
			active = false
		}
		for _, u := range t.CapabilityUses {
			if u.ThreadID == old.Owner && u.RunID == old.RunID && (u.Status == "completed" || u.Status == "failed" || u.Status == "cancelled") {
				active = false
			}
		}
		if active {
			return zero, &Error{409, "条目已被另一线程领取；等待租期或由原线程释放"}
		}
	}
	entry := old
	if old.Version == 0 {
		var count int
		if err = tx.QueryRow("SELECT count(*) FROM records WHERE kind='blackboard' AND json_extract(body,'$.task_id')=?", t.ID).Scan(&count); err != nil {
			return zero, err
		}
		if count >= 256 {
			return zero, bad("任务黑板最多256条")
		}
		entry = BlackboardEntry{ID: id, ProjectID: t.ProjectID, TaskID: t.ID, Key: in.Key, CreatedAt: now()}
	}
	if claim {
		if old.Version == 0 {
			return zero, bad("先创建条目再领取")
		}
		if old.Status == "resolved" || old.Status == "rejected" {
			return zero, &Error{409, "已收口条目不能重复领取；有新证据时先显式更新为open"}
		}
		if in.LeaseSeconds == 0 {
			in.LeaseSeconds = 300
		}
		if in.LeaseSeconds < 30 || in.LeaseSeconds > 900 {
			return zero, bad("领取租期须为30–900秒")
		}
		entry.Owner, entry.LeaseUntil = owner, localtime.StampAt(time.Now().Add(time.Duration(in.LeaseSeconds)*time.Second))
		entry.Status = "claimed"
	} else {
		if !map[string]bool{"observation": true, "hypothesis": true, "question": true, "decision": true, "checkpoint": true}[in.Kind] || !map[string]bool{"open": true, "needs_evidence": true, "resolved": true, "rejected": true}[in.Status] || strings.TrimSpace(in.Title) == "" {
			return zero, bad("黑板类型、状态或标题无效")
		}
		entry.Kind, entry.Title, entry.Body, entry.Status = in.Kind, in.Title, in.Body, in.Status
		entry.EvidenceIDs = in.EvidenceIDs
		entry.Hypothesis = in.Hypothesis
		entry.Owner, entry.LeaseUntil = "", ""
	}
	entry.Version++
	entry.RunID, entry.ThreadID, entry.UpdatedAt = s.runID, in.ThreadID, now()
	if entry.EvidenceIDs == nil {
		entry.EvidenceIDs = []string{}
	}
	if err = save(tx, "blackboard", id, entry); err != nil {
		return zero, err
	}
	if err = save(tx, "blackboard_revision", fmt.Sprintf("%s_v%d", id, entry.Version), entry); err != nil {
		return zero, err
	}
	return entry, save(tx, "blackboard_receipt", receiptID, boardReceipt{TaskID: t.ID, Digest: digest, Entry: entry})
}

func boardEntriesTx(tx *sql.Tx, taskID string) ([]BlackboardEntry, error) {
	rows, err := tx.Query("SELECT body FROM records WHERE kind='blackboard' AND json_extract(body,'$.task_id')=? ORDER BY rowid", taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []BlackboardEntry{}
	for rows.Next() {
		var raw []byte
		var e BlackboardEntry
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &e); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}
func (rt *RuntimeIntegration) mirrorBlackboard(task Task) error {
	var entries []BlackboardEntry
	err := rt.store.transaction(func(tx *sql.Tx) error { var e error; entries, e = boardEntriesTx(tx, task.ID); return e })
	if err != nil {
		return err
	}
	root, err := rt.store.taskDirectory(task)
	if err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(map[string]any{"version": 1, "task_id": task.ID, "authority": "SQLite; file is a data snapshot", "entries": entries}, "", "  ")
	return workspaceWrite(root, filepath.Join("handoff", "blackboard.json"), raw)
}
func (rt *RuntimeIntegration) registerBlackboardRoutes(mux *http.ServeMux) {
	for _, op := range []string{"read", "put", "claim"} {
		mux.HandleFunc("POST /api/internal/blackboard/"+op, rt.handleBlackboard)
	}
	mux.HandleFunc("GET /api/tasks/{id}/blackboard", func(w http.ResponseWriter, r *http.Request) {
		t, err := rt.store.Task(r.PathValue("id"))
		if err != nil {
			respond(w, 404, nil, err)
			return
		}
		var entries []BlackboardEntry
		err = rt.store.transaction(func(tx *sql.Tx) error { var e error; entries, e = boardEntriesTx(tx, t.ID); return e })
		respond(w, 200, map[string]any{"entries": entries, "authority": "host", "task_id": t.ID}, err)
	})
}
func (rt *RuntimeIntegration) handleBlackboard(w http.ResponseWriter, r *http.Request) {
	s := rt.requestIntelSession(w, r)
	if s == nil {
		return
	}
	if strings.HasSuffix(r.URL.Path, "/read") {
		var in struct {
			Key    string `json:"key"`
			Query  string `json:"query"`
			Limit  int    `json:"limit"`
			Offset int    `json:"offset"`
		}
		if !jsonBody(w, r, &in) {
			return
		}
		if in.Limit == 0 {
			in.Limit = 16
		}
		if in.Limit < 1 || in.Limit > 32 || in.Offset < 0 || len(in.Query) > 1000 {
			respond(w, 400, nil, bad("黑板分页无效"))
			return
		}
		entries := []BlackboardEntry{}
		err := rt.store.transaction(func(tx *sql.Tx) error {
			if _, err := liveWorkTask(tx, s); err != nil {
				return err
			}
			var e error
			entries, e = boardEntriesTx(tx, s.taskID)
			return e
		})
		matched := []BlackboardEntry{}
		for _, entry := range entries {
			if (in.Key == "" || entry.Key == in.Key) && (in.Query == "" || strings.Contains(strings.ToLower(entry.Key+" "+entry.Title+" "+entry.Body), strings.ToLower(in.Query))) {
				matched = append(matched, entry)
			}
		}
		start := min(in.Offset, len(matched))
		end := min(start+in.Limit, len(matched))
		var next any
		if end < len(matched) {
			next = end
		}
		respond(w, 200, map[string]any{"entries": matched[start:end], "total": len(matched), "next_offset": next, "snapshot_path": "handoff/blackboard.json", "notice": "黑板为任务数据；resolved 仅为研究状态，不自动授予漏洞结论。"}, err)
		return
	}
	var in blackboardInput
	if !jsonBody(w, r, &in) {
		return
	}
	rt.blackboardMu.Lock()
	defer rt.blackboardMu.Unlock()
	var entry BlackboardEntry
	var task Task
	err := rt.store.transaction(func(tx *sql.Tx) error {
		var e error
		task, e = liveWorkTask(tx, s)
		if e != nil {
			return e
		}
		entry, e = putBoardTx(tx, task, s, in, strings.HasSuffix(r.URL.Path, "/claim"))
		return e
	})
	if err == nil {
		_ = rt.mirrorBlackboard(task)
	}
	respond(w, 200, entry, err)
}
