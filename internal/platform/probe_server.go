package platform

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ProbeRecord struct {
	ID            string      `json:"id"`
	ProjectID     string      `json:"project_id"`
	TaskID        string      `json:"task_id"`
	RunID         string      `json:"run_id"`
	RequestID     string      `json:"request_id"`
	ArgumentsHash string      `json:"arguments_hash"`
	AttemptID     string      `json:"attempt_id,omitempty"`
	Status        string      `json:"status"`
	URL           string      `json:"url"`
	HarmToken     string      `json:"harm_token"`
	Directory     string      `json:"directory"`
	LogPath       string      `json:"log_path"`
	Bridges       []string    `json:"bridges"`
	Cases         []ProbeCase `json:"cases,omitempty"`
	Listen        string      `json:"listen"`
	WaitSeconds   int         `json:"wait_seconds"`
	DeviceMapped  bool        `json:"device_mapped"`
	CreatedAt     string      `json:"created_at"`
	StoppedAt     string      `json:"stopped_at,omitempty"`
	Error         string      `json:"error,omitempty"`
}
type ProbeEvent struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	TaskID    string `json:"task_id"`
	RunID     string `json:"run_id"`
	ProbeID   string `json:"probe_id"`
	AttemptID string `json:"attempt_id,omitempty"`
	CaseID    string `json:"case_id,omitempty"`
	PageID    string `json:"page_id,omitempty"`
	Kind      string `json:"kind"`
	Bridge    string `json:"bridge,omitempty"`
	Status    string `json:"status"`
	Proof     string `json:"proof"`
	Data      string `json:"data,omitempty"`
	CreatedAt string `json:"created_at"`
}
type probeMapping struct {
	ProbeID     string
	Remote      string
	Local       string
	Established bool
}
type probeServer struct {
	mu           sync.Mutex
	once         sync.Once
	rt           *RuntimeIntegration
	record       ProbeRecord
	server       *http.Server
	listener     net.Listener
	log          *os.File
	device       *runtimeDevice
	nonces       map[string]string
	seen         map[string]bool
	events       int
	closed       bool
	lastActivity time.Time
	cancel       context.CancelFunc
}
type probeStartInput struct {
	RequestID string      `json:"request_id"`
	AttemptID string      `json:"attempt_id"`
	Bridges   []string    `json:"bridges"`
	Listen    string      `json:"listen"`
	MapDevice bool        `json:"map_device"`
	Cases     []ProbeCase `json:"cases"`
}

var probeBridgeName = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]{0,79}$`)

func (rt *RuntimeIntegration) registerProbeRoutes(mux *http.ServeMux) {
	for _, op := range []string{"start", "status", "stop"} {
		mux.HandleFunc("POST /api/internal/probe/"+op, rt.handleProbe)
	}
}
func (rt *RuntimeIntegration) handleProbe(w http.ResponseWriter, r *http.Request) {
	s := rt.requestIntelSession(w, r)
	if s == nil {
		return
	}
	if strings.HasSuffix(r.URL.Path, "/start") {
		var in probeStartInput
		if !jsonBody(w, r, &in) {
			return
		}
		value, err := rt.startProbe(s, in)
		respond(w, 200, value, err)
		return
	}
	var in struct {
		ID string `json:"id"`
	}
	if !jsonBody(w, r, &in) {
		return
	}
	var value ProbeRecord
	err := rt.store.transaction(func(tx *sql.Tx) error {
		if _, e := liveWorkTask(tx, s); e != nil {
			return e
		}
		var e error
		value, e = get[ProbeRecord](tx, "probe_server", in.ID)
		if e != nil {
			return e
		}
		if value.TaskID != s.taskID || value.RunID != s.runID {
			return errNotFound
		}
		return nil
	})
	if err != nil {
		respond(w, 404, nil, err)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/stop") {
		rt.probeMu.Lock()
		p := rt.probes[value.ID]
		rt.probeMu.Unlock()
		if p != nil {
			p.Close()
		}
		_ = rt.store.transaction(func(tx *sql.Tx) error { var e error; value, e = get[ProbeRecord](tx, "probe_server", in.ID); return e })
	}
	events := []ProbeEvent{}
	err = rt.store.transaction(func(tx *sql.Tx) error {
		rows, e := tx.Query("SELECT body FROM records WHERE kind='probe_event' AND json_extract(body,'$.probe_id')=? ORDER BY rowid DESC LIMIT 32", value.ID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			var event ProbeEvent
			if e = rows.Scan(&raw); e != nil {
				return e
			}
			if e = json.Unmarshal(raw, &event); e != nil {
				return e
			}
			events = append(events, event)
		}
		return rows.Err()
	})
	if err != nil {
		respond(w, 500, nil, err)
		return
	}
	progress := []map[string]any{}
	err = rt.store.transaction(func(tx *sql.Tx) error {
		for _, c := range value.Cases {
			var completed, loaded int
			if e := tx.QueryRow("SELECT count(*) FROM records WHERE kind='probe_event' AND json_extract(body,'$.probe_id')=? AND json_extract(body,'$.case_id')=? AND json_extract(body,'$.kind')='case_complete'", value.ID, c.ID).Scan(&completed); e != nil {
				return e
			}
			if e := tx.QueryRow("SELECT count(*) FROM records WHERE kind='probe_event' AND json_extract(body,'$.probe_id')=? AND json_extract(body,'$.case_id')=? AND json_extract(body,'$.kind')='page_loaded'", value.ID, c.ID).Scan(&loaded); e != nil {
				return e
			}
			callbackID, callbackStatus := "", ""
			e := tx.QueryRow("SELECT id,json_extract(body,'$.status') FROM records WHERE kind='probe_event' AND json_extract(body,'$.probe_id')=? AND json_extract(body,'$.case_id')=? AND json_extract(body,'$.kind')='jsapi_callback' ORDER BY rowid DESC LIMIT 1", value.ID, c.ID).Scan(&callbackID, &callbackStatus)
			if e != nil && e != sql.ErrNoRows {
				return e
			}
			progress = append(progress, map[string]any{"case_id": c.ID, "loaded": loaded > 0, "complete": completed > 0, "url": c.URL, "callback_evidence_id": callbackID, "callback_status": callbackStatus})
		}
		return nil
	})
	respond(w, 200, map[string]any{"probe": value, "case_progress": progress, "events": events, "notice": "page_loaded/canary_echo 为传输基线；bridge_inventory 是客户端报告，不是敏感影响或漏洞证明。"}, err)
}

// Ground truth for host-side probe availability. The goal acceptance loop
// cross-checks these records against quota claims made in reviews.
type ProbeReject struct {
	ID        string `json:"id"`
	TaskID    string `json:"task_id"`
	ProjectID string `json:"project_id"`
	RunID     string `json:"run_id"`
	Reason    string `json:"reason"`
	CreatedAt string `json:"created_at"`
}

func (rt *RuntimeIntegration) recordProbeReject(taskID, projectID, runID, reason string) error {
	reject := ProbeReject{ID: id("probe_reject"), TaskID: taskID, ProjectID: projectID, RunID: runID, Reason: truncateText(reason, 400), CreatedAt: now()}
	return rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "probe_reject", reject.ID, reject) })
}

func (rt *RuntimeIntegration) startProbe(s *intelSession, in probeStartInput) (ProbeRecord, error) {
	var zero ProbeRecord
	if !safeStorageID(in.RequestID) || len(in.RequestID) > 80 || len(in.Bridges) > 8 {
		return zero, bad("探针 request_id 或桥列表无效")
	}
	if len(in.Bridges) == 0 {
		in.Bridges = []string{"biliInject", "biliInjectV2", "biliSpInject"}
	}
	for _, name := range in.Bridges {
		if !probeBridgeName.MatchString(name) {
			return zero, bad("桥名须为单个JavaScript标识符")
		}
	}
	if err := normalizeProbeCases(&in); err != nil {
		return zero, err
	}
	if err := normalizeProbeListen(&in); err != nil {
		return zero, err
	}
	raw, _ := json.Marshal(in)
	h := sha256.Sum256(raw)
	digest := hex.EncodeToString(h[:])
	probeID := boardID(s.taskID, s.runID+"/probe/"+in.RequestID)
	rt.reapIdleProbes(time.Now())
	rt.probeMu.Lock()
	defer rt.probeMu.Unlock()
	rt.mu.Lock()
	closed := rt.closed
	rt.mu.Unlock()
	if closed {
		return zero, bad("宿主正在关闭")
	}
	var task Task
	var previous ProbeRecord
	err := rt.store.transaction(func(tx *sql.Tx) error {
		var e error
		task, e = liveWorkTask(tx, s)
		if e != nil {
			return e
		}
		previous, e = get[ProbeRecord](tx, "probe_server", probeID)
		if e != nil && e != errNotFound {
			return e
		}
		if in.AttemptID != "" {
			a := findAttempt(&task, in.AttemptID)
			if a == nil || a.RunID != s.runID || a.Status != "running" {
				return bad("探针必须绑定本运行的进行中验证尝试")
			}
		}
		return nil
	})
	if err != nil {
		return zero, err
	}
	if previous.ID != "" {
		if previous.ArgumentsHash != digest {
			if err := rt.recordProbeReject(task.ID, task.ProjectID, s.runID, "request_id 已用于另一探针配置：需换新 request_id 或复用原参数"); err != nil {
				return zero, err
			}
			return zero, &Error{409, "request_id 已用于另一探针配置"}
		}
		return previous, nil
	}
	active := 0
	for _, p := range rt.probes {
		p.mu.Lock()
		if !p.closed {
			active++
		}
		p.mu.Unlock()
	}
	if active >= 32 {
		if err := rt.recordProbeReject(task.ID, task.ProjectID, s.runID, "探针并发上限429：active="+strconv.Itoa(active)); err != nil {
			return zero, err
		}
		return zero, &Error{429, "同时运行的探针服务最多32个；闲置超过15分钟的探针已自动回收，也可用 probe_server_stop 主动释放"}
	}
	bind, err := probeBindAddress(in.Listen)
	if err != nil {
		return zero, err
	}
	root, err := rt.store.taskDirectory(task)
	if err != nil {
		return zero, err
	}
	dir := filepath.Join("artifacts", "probes", probeID)
	if _, err = workspaceDir(root, dir); err != nil {
		return zero, err
	}
	fileRoot, err := os.OpenRoot(root)
	if err != nil {
		return zero, err
	}
	log, err := fileRoot.OpenFile(filepath.Join(dir, "req.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	fileRoot.Close()
	if err != nil {
		return zero, err
	}
	listener, err := net.Listen("tcp", bind)
	if err != nil {
		log.Close()
		return zero, err
	}
	token := id("harm")
	path := id("route")
	value := ProbeRecord{ID: probeID, ProjectID: task.ProjectID, TaskID: task.ID, RunID: s.runID, RequestID: in.RequestID, ArgumentsHash: digest, AttemptID: in.AttemptID, Status: "running", URL: "http://" + listener.Addr().String() + "/" + path + "/page", HarmToken: token, Directory: dir, LogPath: filepath.Join(dir, "req.log"), Bridges: in.Bridges, Listen: in.Listen, CreatedAt: now()}
	value.WaitSeconds = 45
	for _, c := range in.Cases {
		c.URL = "http://" + listener.Addr().String() + "/" + path + "/case/" + c.ID + c.Path
		value.Cases = append(value.Cases, c)
	}
	s.mu.Lock()
	parent := s.context
	s.mu.Unlock()
	if parent == nil {
		listener.Close()
		log.Close()
		return zero, bad("运行上下文不可用")
	}
	ctx, cancel := context.WithCancel(parent)
	p := &probeServer{lastActivity: time.Now(), rt: rt, record: value, log: log, listener: listener, nonces: map[string]string{}, seen: map[string]bool{}, cancel: cancel}
	if err = rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "probe_server", probeID, value) }); err != nil {
		listener.Close()
		log.Close()
		cancel()
		return zero, err
	}
	if in.MapDevice {
		s.mu.Lock()
		d := s.device
		s.mu.Unlock()
		if d == nil {
			listener.Close()
			log.Close()
			cancel()
			value.Status, value.Error = "failed", "当前运行没有设备采集环境"
			_ = rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "probe_server", probeID, value) })
			return value, bad(value.Error)
		}
		p.device = d
		if err = p.mapDevice(ctx); err != nil {
			listener.Close()
			log.Close()
			cancel()
			value.Status, value.Error = "failed", err.Error()
			_ = rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "probe_server", probeID, value) })
			return value, err
		}
		p.record.DeviceMapped = true
	}
	p.server = &http.Server{Handler: p, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	if rt.probes == nil {
		rt.probes = map[string]*probeServer{}
	}
	rt.probes[probeID] = p
	_ = rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "probe_server", probeID, p.record) })
	go func() { _ = p.server.Serve(listener) }()
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				p.Close()
				return
			case at := <-ticker.C:
				p.mu.Lock()
				idle := at.Sub(p.lastActivity) >= 15*time.Minute
				p.mu.Unlock()
				if idle {
					p.Close()
					return
				}
			}
		}
	}()
	p.mu.Lock()
	result := p.record
	p.mu.Unlock()
	return result, nil
}
func (p *probeServer) mapDevice(ctx context.Context) error {
	d := p.device
	if err := d.waitPrepared(ctx); err != nil {
		return err
	}
	d.uiMu.Lock()
	defer d.uiMu.Unlock()
	if d.ctx.Err() != nil || d.lab == nil {
		return bad("设备运行已结束")
	}
	port := fmt.Sprint(p.listener.Addr().(*net.TCPAddr).Port)
	mapping := probeMapping{ProbeID: p.record.ID, Remote: "tcp:" + port, Local: "tcp:" + port}
	d.journal.ProbeServers = append(d.journal.ProbeServers, mapping)
	if err := d.rt.journal(d.lab.Serial, &d.journal); err != nil {
		return err
	}
	if _, err := d.lab.Command(ctx, "reverse", "--no-rebind", mapping.Remote, mapping.Local); err != nil {
		return fmt.Errorf("探针转发冲突，未覆盖已有映射")
	}
	d.journal.ProbeServers[len(d.journal.ProbeServers)-1].Established = true
	return d.rt.journal(d.lab.Serial, &d.journal)
}
func (p *probeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	base := strings.TrimSuffix(strings.TrimPrefix(p.record.URL, "http://"+p.listener.Addr().String()), "/page")
	if r.Host != p.listener.Addr().String() {
		http.Error(w, "host", 403)
		return
	}
	var currentCase *ProbeCase
	for i := range p.record.Cases {
		u, _ := url.Parse(p.record.Cases[i].URL)
		if r.URL.EscapedPath() == u.EscapedPath() {
			currentCase = &p.record.Cases[i]
			break
		}
	}
	legacy := len(p.record.Cases) == 0 && r.URL.Path == base+"/page"
	if r.Method == "GET" && (currentCase != nil || legacy) {
		p.mu.Lock()
		if p.closed || p.events >= 4096 {
			p.mu.Unlock()
			if err := p.rt.recordProbeReject(p.record.TaskID, p.record.ProjectID, p.record.RunID, "探针已关闭或事件预算耗尽"); err != nil {
				http.Error(w, "rejection audit unavailable", 500)
				return
			}
			http.Error(w, "closed or event budget", 429)
			return
		}
		nonce := id("page")
		caseID := ""
		if currentCase != nil {
			caseID = currentCase.ID
		}
		p.nonces[nonce] = caseID
		p.mu.Unlock()
		if err := p.event(caseID, nonce, "page_loaded", "", "loaded", "server_observed"); err != nil {
			http.Error(w, "log unavailable", 503)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if currentCase != nil && currentCase.HTML != "" {
			_, _ = io.WriteString(w, strings.ReplaceAll(currentCase.HTML, "__BAIZ_HARM_TOKEN__", p.record.HarmToken))
			return
		}
		data := map[string]any{"Marker": p.record.HarmToken, "Nonce": nonce, "Beacon": base + "/beacon", "Bridges": p.record.Bridges, "Case": currentCase, "CaseID": caseID}
		_ = probePage.Execute(w, data)
		return
	}
	if r.Method != "POST" || r.URL.Path != base+"/beacon" {
		// Custom (model-authored) pages beacon to arbitrary paths, exactly like
		// an attacker page would. This proves receipt only; delivery and
		// impact attribution are checked separately, so record it verbatim.
		body := ""
		if r.Body != nil {
			raw, _ := io.ReadAll(io.LimitReader(r.Body, 20001))
			body = string(raw)
		}
		data := r.Method + " " + r.URL.RequestURI()
		if body != "" {
			data += "\n" + body
		}
		caseID := ""
		if currentCase != nil {
			caseID = currentCase.ID
		}
		if err := p.event(caseID, "", "page_request", "", r.Method, "server_observed", data); err != nil {
			http.Error(w, "log unavailable", 503)
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	var in struct {
		CaseID string `json:"case_id"`
		Nonce  string `json:"nonce"`
		Marker string `json:"marker"`
		Kind   string `json:"kind"`
		Bridge string `json:"bridge"`
		Status string `json:"status"`
		Data   string `json:"data"`
	}
	d := json.NewDecoder(io.LimitReader(r.Body, 65537))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		http.Error(w, "invalid beacon", 400)
		return
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		http.Error(w, "invalid trailing data", 400)
		return
	}
	if in.Marker != p.record.HarmToken || len(in.Nonce) > 80 {
		http.Error(w, "marker", 403)
		return
	}
	if in.Data != "" && len(in.Data) > 20000 {
		http.Error(w, "data too long", 400)
		return
	}
	if in.Data != "" && in.Kind != "jsapi_callback" && in.Kind != "jsapi_result" {
		http.Error(w, "schema", 400)
		return
	}
	valid := in.Kind == "canary_echo" && in.Bridge == "" && in.Status == "received"
	if in.Kind == "bridge_inventory" && (in.Status == "present" || in.Status == "absent") {
		for _, b := range p.record.Bridges {
			valid = valid || b == in.Bridge
		}
	}
	if currentCase == nil {
		for i := range p.record.Cases {
			if p.record.Cases[i].ID == in.CaseID {
				currentCase = &p.record.Cases[i]
				break
			}
		}
	}
	if currentCase != nil && currentCase.Call != nil && in.Bridge == currentCase.Call.Bridge {
		valid = valid || in.Kind == "jsapi_call" && in.Status == "started" || in.Kind == "jsapi_callback" && (in.Status == "matched" || in.Status == "unmatched" || in.Status == "observed" || in.Status == "support_list" || in.Status == "error_response" || in.Status == "unexpected_shape") || in.Kind == "jsapi_result" && (in.Status == "callback_timeout" || in.Status == "method_absent" || in.Status == "call_error" || in.Status == "callback_unavailable")
	}
	valid = valid || in.Kind == "case_complete" && in.Bridge == "" && in.Status == "finished"
	if !valid {
		http.Error(w, "schema", 400)
		return
	}
	p.mu.Lock()
	nonceCase, known := p.nonces[in.Nonce]
	known = known && nonceCase == in.CaseID
	if currentCase != nil && currentCase.Call != nil && (in.Kind == "jsapi_callback" || in.Kind == "jsapi_result" && in.Status == "callback_timeout") {
		known = known && p.seen[in.Nonce+"/jsapi_call/"+in.Bridge]
	}
	key := in.Nonce + "/" + in.Kind + "/" + in.Bridge
	if p.seen[key] {
		p.mu.Unlock()
		w.WriteHeader(204)
		return
	}
	if _, pending := p.seen[key]; pending {
		p.mu.Unlock()
		if err := p.rt.recordProbeReject(p.record.TaskID, p.record.ProjectID, p.record.RunID, "beacon pending 409"); err != nil {
			http.Error(w, "rejection audit unavailable", 500)
			return
		}
		http.Error(w, "beacon pending", 409)
		return
	}
	if known {
		p.seen[key] = false
	}
	p.mu.Unlock()
	if !known {
		http.Error(w, "nonce", 403)
		return
	}
	proof := "client_claim"
	if in.Kind == "canary_echo" {
		proof = "transport_baseline"
	}
	if err := p.event(in.CaseID, in.Nonce, in.Kind, in.Bridge, in.Status, proof, in.Data); err != nil {
		p.mu.Lock()
		delete(p.seen, key)
		p.mu.Unlock()
		http.Error(w, "log unavailable", 503)
		return
	}
	p.mu.Lock()
	p.seen[key] = true
	p.mu.Unlock()
	w.WriteHeader(204)
}

func (p *probeServer) event(caseID, pageID, kind, bridge, status, proof string, data ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.events >= 4096 {
		return bad("探针已关闭或事件预算耗尽")
	}
	e := ProbeEvent{ID: id("probe_event"), ProjectID: p.record.ProjectID, TaskID: p.record.TaskID, RunID: p.record.RunID, ProbeID: p.record.ID, AttemptID: p.record.AttemptID, CaseID: caseID, PageID: pageID, Kind: kind, Bridge: bridge, Status: status, Proof: proof, CreatedAt: now()}
	if len(data) > 0 && data[0] != "" {
		e.Data = truncateText(data[0], 20000)
	}
	raw, _ := json.Marshal(e)
	if _, err := p.log.Write(append(raw, '\n')); err != nil {
		return err
	}
	if err := p.log.Sync(); err != nil {
		return err
	}
	if err := p.rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "probe_event", e.ID, e) }); err != nil {
		return err
	}
	p.events++
	p.lastActivity = time.Now()
	if p.events >= 4096 {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if p.server != nil {
				_ = p.server.Shutdown(ctx)
			}
			p.Close()
		}()
	}
	return nil
}
func (p *probeServer) Close() {
	p.once.Do(func() {
		p.cancel()
		if p.server != nil {
			_ = p.server.Close()
		} else {
			_ = p.listener.Close()
		}
		p.mu.Lock()
		p.closed = true
		p.record.Status, p.record.StoppedAt = "stopped", now()
		_ = p.log.Close()
		p.mu.Unlock()
		if d := p.device; d != nil {
			d.uiMu.Lock()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			j, err := d.rt.loadJournal(d.lab.Serial)
			if err == nil && j != nil && j.RunID == d.run.ID {
				for i, m := range j.ProbeServers {
					if m.ProbeID == p.record.ID {
						err = removeProbeMapping(ctx, d, m)
						if err == nil {
							j.ProbeServers = append(j.ProbeServers[:i], j.ProbeServers[i+1:]...)
							d.journal.ProbeServers = j.ProbeServers
							err = d.rt.journal(d.lab.Serial, j)
						}
						break
					}
				}
			}
			cancel()
			d.uiMu.Unlock()
			if err != nil {
				p.record.Error = "探针转发恢复失败；保留设备恢复日志"
			}
		}
		_ = p.rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "probe_server", p.record.ID, p.record) })
		p.rt.probeMu.Lock()
		delete(p.rt.probes, p.record.ID)
		p.rt.probeMu.Unlock()
	})
}
func removeProbeMapping(ctx context.Context, d *runtimeDevice, m probeMapping) error {
	out, err := d.lab.Command(ctx, "reverse", "--list")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 && f[len(f)-2] == m.Remote {
			if !m.Established || f[len(f)-1] != m.Local {
				return bad("探针转发归属已改变，未移除")
			}
			_, err = d.lab.Command(ctx, "reverse", "--remove", m.Remote)
			return err
		}
	}
	return nil
}
func (rt *RuntimeIntegration) stopRunProbes(runID string) {
	rt.probeMu.Lock()
	ps := []*probeServer{}
	for _, p := range rt.probes {
		if runID == "" || p.record.RunID == runID {
			ps = append(ps, p)
		}
	}
	rt.probeMu.Unlock()
	for _, p := range ps {
		p.Close()
	}
}
func (rt *RuntimeIntegration) recoverProbeServers() {
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		rows, err := list[ProbeRecord](tx, "probe_server")
		if err != nil {
			return err
		}
		for _, p := range rows {
			if p.Status == "running" {
				p.Status, p.StoppedAt, p.Error = "interrupted", now(), "宿主重启；原服务不再在线，转发由设备恢复日志处理"
				if err = save(tx, "probe_server", p.ID, p); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Close must run outside probeMu: it deregisters itself under the same lock.
func (rt *RuntimeIntegration) reapIdleProbes(at time.Time) {
	rt.probeMu.Lock()
	var stale []*probeServer
	for _, p := range rt.probes {
		p.mu.Lock()
		last := p.lastActivity
		if last.IsZero() {
			last, _ = time.Parse(time.RFC3339Nano, p.record.CreatedAt)
		}
		idle := !p.closed && !last.IsZero() && at.Sub(last) >= 15*time.Minute
		p.mu.Unlock()
		if idle {
			stale = append(stale, p)
		}
	}
	rt.probeMu.Unlock()
	for _, p := range stale {
		p.Close()
	}
}
