package platform

import (
	"baiz/internal/agent"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
)

// secretSet tracks the current runtime values; it never rewrites user data.
type secretSet struct {
	mu     sync.Mutex
	values []string
	seen   map[string]bool
}

func newSecretSet() *secretSet { return &secretSet{seen: map[string]bool{}} }

func (s *secretSet) add(values ...string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range values {
		if v != "" && !s.seen[v] {
			s.seen[v] = true
			s.values = append(s.values, v)
		}
	}
}

// Kept for compatibility with older call sites. The local owner explicitly
// requires original values, including runtime credentials, without substitution.
func (s *secretSet) redact(value string) string { return value }

type intelSession struct {
	intelWriter   bool
	rootSessionID string
	device        *runtimeDevice
	hash          [sha256.Size]byte
	projectID     string
	taskID        string
	queueID       string
	runID         string
	secrets       *secretSet
	mu            sync.Mutex
	adds          int
	revoked       bool
	context       context.Context
	auditBusy     bool
	auditCount    int
}

func (rt *RuntimeIntegration) RegisterIntelRoutes(mux *http.ServeMux, addr string) {
	rt.registerIntelRecorder(mux)
	rt.registerLoginRoutes(mux)
	rt.registerDiscoveryRoutes(mux)
	rt.registerBlackboardRoutes(mux)
	mux.HandleFunc("POST /api/internal/hypothesis/submit", rt.handleHypothesisSubmit)
	mux.HandleFunc("POST /api/internal/report/analysis", rt.handleReportAnalysis)
	mux.HandleFunc("POST /api/internal/report/generate", func(w http.ResponseWriter, r *http.Request) {
		session := rt.requestIntelSession(w, r)
		if session == nil {
			return
		}
		var input struct {
			StatusOnly bool `json:"status_only"`
		}
		if !jsonBody(w, r, &input) {
			return
		}
		task, err := rt.store.Task(session.taskID)
		if err != nil {
			respond(w, 200, nil, err)
			return
		}
		if input.StatusOnly {
			respond(w, 200, map[string]any{"report_generation": task.ReportGeneration, "report_files": task.ReportFiles}, nil)
			return
		}
		if task.Mode != "native" || task.Status != "completed" {
			respond(w, 409, nil, conflict("任务完成后才能导出正式报告"))
			return
		}
		rt.mu.Lock()
		active := rt.reportJobs[session.taskID] != nil
		rt.mu.Unlock()
		if active {
			respond(w, 409, nil, conflict("报告作业正在进行，不重复启动"))
			return
		}
		if err := r.Context().Err(); err != nil {
			respond(w, 200, nil, err)
			return
		}
		rt.startFinalReport(session.taskID, session.runID, session.secrets, agent.Spec{})
		respond(w, 200, map[string]any{"status": "accepted", "role_id": reportWriterAgentID, "directory": "result/", "detail": "独立作业已请求；通过 report_generate({status_only:true}) 查询 report_generation 状态与 report_files"}, nil)
	})
	rt.registerProbeRoutes(mux)
	rt.registerValidationLogin(mux)
	rt.registerDecompileRoutes(mux)
	rt.registerDeviceRestore(mux)
	rt.registerHTTPSRoutes(mux)
	rt.registerWorkRoutes(mux)
	rt.registerEndpointAgentRoutes(mux)
	rt.registerFlowTools(mux)
	rt.registerUIRoutes(mux)
	mux.HandleFunc("POST /api/internal/context/read", rt.handleTaskContext)
	host, port, e := net.SplitHostPort(addr)
	if e == nil {
		if host == "" || strings.EqualFold(host, "localhost") {
			host = "127.0.0.1"
		}
		rt.intelURL = "http://" + net.JoinHostPort(host, port)
	}
	mux.HandleFunc("POST /api/internal/intel/list", rt.handleIntelList)
	mux.HandleFunc("POST /api/internal/intel/guide", rt.handleIntelGuide)
	mux.HandleFunc("POST /api/internal/intel/get", rt.handleIntelGet)
	mux.HandleFunc("POST /api/internal/knowledge/list", rt.handleKnowledgeList)
	mux.HandleFunc("POST /api/internal/knowledge/guide", rt.handleKnowledgeGuide)
	mux.HandleFunc("POST /api/internal/knowledge/get", rt.handleKnowledgeGet)
	mux.HandleFunc("POST /api/internal/guard/review", rt.handleGuardReview)
	mux.HandleFunc("POST /api/internal/intel/add", rt.handleIntelAdd)
	mux.HandleFunc("POST /api/internal/intel/evaluate", rt.handleResearchEvaluate)
}

// Exact references in project digests can be resolved read-only. Mutating and
// evaluating intelligence remain bound to the current task, as before.
func (rt *RuntimeIntegration) handleIntelGet(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	if body.ID == "" {
		respond(w, 400, nil, bad("id 必填"))
		return
	}
	var out Intelligence
	session.mu.Lock()
	revoked := session.revoked
	session.mu.Unlock()
	if revoked {
		respond(w, 401, nil, &Error{401, "情报会话已结束"})
		return
	}
	err := rt.store.transaction(func(tx *sql.Tx) error {
		var stored, sealed []byte
		err := tx.QueryRow("SELECT body,ciphertext FROM intelligence WHERE id=?", body.ID).Scan(&stored, &sealed)
		if err == sql.ErrNoRows {
			return errNotFound
		}
		if err != nil {
			return err
		}
		var owner struct {
			ProjectID string `json:"project_id"`
		}
		if json.Unmarshal(stored, &owner) != nil || owner.ProjectID != session.projectID {
			return errNotFound
		}
		out, err = rt.store.decodeIntel(stored, sealed)
		if err != nil {
			return err
		}
		if out.ProjectID != session.projectID {
			return errNotFound
		}
		return nil
	})
	session.mu.Lock()
	revoked = session.revoked
	session.mu.Unlock()
	if revoked {
		err = &Error{401, "情报会话已结束"}
	}

	respond(w, 200, map[string]any{"item": out, "read_only": true}, err)
}

func (rt *RuntimeIntegration) issueIntelSession(projectID, taskID, queueID, runID string, secrets *secretSet) (string, *intelSession) {
	if rt.intelURL == "" {
		return "", nil
	}
	raw := make([]byte, 32)
	if _, e := rand.Read(raw); e != nil {
		return "", nil
	}
	token := hex.EncodeToString(raw)
	s := &intelSession{hash: sha256.Sum256([]byte(token)), projectID: projectID, taskID: taskID, queueID: queueID, runID: runID, secrets: secrets}
	rt.intelMu.Lock()
	rt.intelSessions[s.hash] = s
	rt.intelMu.Unlock()
	return token, s
}

func (rt *RuntimeIntegration) revokeIntelSession(s *intelSession) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.revoked = true
	s.mu.Unlock()
	rt.intelMu.Lock()
	delete(rt.intelSessions, s.hash)
	rt.intelMu.Unlock()
}

// requestIntelSession enforces loopback transport plus a live per-run bearer
// token; the project/task are always taken from the session, never the body.
func (rt *RuntimeIntegration) requestIntelSession(w http.ResponseWriter, r *http.Request) *intelSession {
	host, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil || !loopbackHost(host) {
		reply(w, 403, map[string]string{"error": "仅允许本机内部访问"})
		return nil
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		reply(w, 401, map[string]string{"error": "缺少情报会话凭证"})
		return nil
	}
	rt.intelMu.Lock()
	s := rt.intelSessions[sha256.Sum256([]byte(token))]
	rt.intelMu.Unlock()
	if s == nil {
		reply(w, 401, map[string]string{"error": "情报会话不存在或已结束"})
		return nil
	}
	s.mu.Lock()
	inactive := s.revoked || s.context != nil && s.context.Err() != nil
	s.mu.Unlock()
	if inactive {
		reply(w, 401, map[string]string{"error": "运行会话已结束"})
		return nil
	}
	if audit, ok := r.Context().Value(auditHTTPContextKey{}).(*auditHTTPContext); ok {
		audit.session = s
	}
	return s
}

func (rt *RuntimeIntegration) handleIntelList(w http.ResponseWriter, r *http.Request) {
	s := rt.requestIntelSession(w, r)
	if s == nil {
		return
	}
	var body intelListQuery
	if !jsonBody(w, r, &body) {
		return
	}
	value, e := rt.listIntelQuery(s, body)
	if expired := knowledgeSessionError(s); expired != nil {
		e = expired
	}
	respond(w, 200, value, e)
}

func (rt *RuntimeIntegration) handleIntelAdd(w http.ResponseWriter, r *http.Request) {
	s := rt.requestIntelSession(w, r)
	if s == nil {
		return
	}
	if !s.intelWriter {
		respond(w, 403, nil, &Error{403, "情报只由intel-recorder写入；请调用intel_submit提交原始观察"})
		return
	}
	var body IntelInput
	if !jsonBody(w, r, &body) {
		return
	}
	if body.ProjectID != "" || body.TaskID != "" {
		reply(w, 400, map[string]string{"error": "任务范围由运行会话确定，不接受 project_id/task_id"})
		return
	}
	value, e := rt.addIntelRecord(s, body)
	respond(w, 200, value, e)
}

type intelListQuery struct {
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
	Scope  string `json:"scope"`
	Query  string `json:"query"`
}

func (rt *RuntimeIntegration) listIntel(s *intelSession, limit int) (map[string]any, error) {
	return rt.listIntelQuery(s, intelListQuery{Limit: limit})
}
func (rt *RuntimeIntegration) listIntelQuery(s *intelSession, query intelListQuery) (map[string]any, error) {
	if s == nil {
		return nil, bad("情报会话已结束")
	}
	if query.Scope == "" {
		query.Scope = "task"
	}
	if (query.Scope != "task" && query.Scope != "project") || query.Offset < 0 || len(query.Query) > 1000 {
		return nil, bad("情报检索范围或分页无效")
	}
	if query.Limit <= 0 {
		query.Limit = 50
	}
	if query.Limit > 100 {
		query.Limit = 100
	}
	items := []Intelligence{}
	e := rt.store.transaction(func(tx *sql.Tx) error {
		where, args := "json_extract(body,'$.project_id')=?", []any{s.projectID}
		if query.Scope == "task" {
			where += " AND json_extract(body,'$.task_id')=?"
			args = append(args, s.taskID)
		}
		rows, e := tx.Query("SELECT body,ciphertext FROM intelligence WHERE "+where+" ORDER BY rowid DESC", args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var body, sealed []byte
			if e = rows.Scan(&body, &sealed); e != nil {
				return e
			}
			item, e := rt.store.decodeIntel(body, sealed)
			if e != nil {
				return e
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	if e != nil {
		return nil, e
	}
	out := []map[string]any{}
	total := 0
	search := strings.ToLower(strings.TrimSpace(query.Query))
	for _, item := range items {
		detailText := intelMetadataSearchText(item.Details, item.Research)
		if search != "" && !strings.Contains(strings.ToLower(item.Name+"\n"+item.Type+"\n"+item.Version+"\n"+item.Asset+"\n"+item.Value+"\n"+item.Source+"\n"+item.Notes+"\n"+detailText), search) {
			continue
		}
		index := total
		total++
		if index < query.Offset || len(out) >= query.Limit {
			continue
		}
		out = append(out, map[string]any{"project_id": item.ProjectID, "task_id": item.TaskID, "source_task_id": item.TaskID, "details": item.Details, "research": item.Research, "id": item.ID, "type": item.Type, "name": item.Name, "version": item.Version, "asset": item.Asset, "method": item.Method, "notes": item.Notes, "value": item.Value, "masked": false, "source": item.Source, "scope_status": item.ScopeStatus, "created_at": item.CreatedAt, "truncated": false})
	}
	s.mu.Lock()
	remaining := intelWriteRemaining(s)
	s.mu.Unlock()
	return map[string]any{"items": out, "total": total, "scope": query.Scope, "limit": query.Limit, "offset": query.Offset, "remaining": remaining, "read_only": true, "notice": "本项目情报可检索；其他任务的身份、会话、版本与能力不是当前任务已满足的前提，unknown 不提升为 true。"}, nil
}

// Runtime MCP and final JSON share validation and per-task deduplication.
// Target and runtime credential values are preserved with their original source.
func (rt *RuntimeIntegration) addIntel(s *intelSession, kind, value, source string) (map[string]any, error) {
	return rt.addIntelRecord(s, IntelInput{Type: kind, Value: value, Source: source})
}
func (rt *RuntimeIntegration) addIntelRecord(s *intelSession, in IntelInput) (map[string]any, error) {
	if s == nil {
		return nil, bad("情报会话已结束")
	}
	if e := validateIntel(&in); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revoked {
		return nil, bad("本次运行的情报会话已结束")
	}
	existing, e := rt.store.TaskIntelligence(s.projectID, s.taskID)
	if e != nil {
		return nil, e
	}
	for _, item := range existing {
		if sameIntelFact(item, in) {
			details, changed, conflict := mergeIntelDetails(item.Details, in.Details)
			if conflict {
				continue
			}
			if changed {
				if s.adds >= 100 && !s.intelWriter {
					return nil, bad("本次运行情报写入已达 100 条上限")
				}
				updated, e := rt.store.UpdateIntel(item.ID, IntelInput{ProjectID: s.projectID, TaskID: s.taskID, Type: item.Type, Name: item.Name, Value: item.Value, Version: item.Version, Asset: item.Asset, Method: item.Method, Notes: item.Notes, Source: item.Source, Research: item.Research, Details: details})
				if e != nil {
					return nil, e
				}
				s.adds++
				return map[string]any{"item": updated, "duplicate": true, "updated": true, "remaining": intelWriteRemaining(s)}, nil
			}
			return map[string]any{"item": item, "duplicate": true, "remaining": intelWriteRemaining(s)}, nil
		}
	}
	if s.adds >= 100 && !s.intelWriter {
		return nil, bad("本次运行情报登记已达 100 条上限")
	}
	in.ProjectID = s.projectID
	in.TaskID = s.taskID
	item, e := rt.store.CreateIntelRecord(in)
	if e != nil {
		return nil, e
	}
	s.adds++
	return map[string]any{"item": item, "duplicate": false, "remaining": intelWriteRemaining(s)}, nil
}

func (s *Store) TaskIntelligence(projectID, taskID string) ([]Intelligence, error) {
	out := []Intelligence{}
	e := s.transaction(func(tx *sql.Tx) error {
		items, e := s.intelRecords(tx)
		if e != nil {
			return e
		}
		for _, item := range items {
			if item.ProjectID == projectID && item.TaskID == taskID {
				out = append(out, item)
			}
		}
		return nil
	})
	return out, e
}

func intelWriteRemaining(s *intelSession) int {
	if s.intelWriter {
		return -1
	}
	return max(0, 100-s.adds)
}
