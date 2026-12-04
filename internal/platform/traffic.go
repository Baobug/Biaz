package platform

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"baiz/internal/traffic"
)

type TrafficEntry struct {
	EndpointRegistrationError string `json:"endpoint_registration_error,omitempty"`
	ReplayOf                  string `json:"replay_of,omitempty"`
	ReplayActor               string `json:"replay_actor,omitempty"`
	PayloadKind               string `json:"payload_kind"`
	Source                    string `json:"source"`
	ID                        string `json:"id"`
	ProjectID                 string `json:"project_id"`
	TaskID                    string `json:"task_id"`
	QueueID                   string `json:"queue_id"`
	RunID                     string `json:"run_id"`
	Module                    string `json:"module"`
	StartedAt                 string `json:"started_at"`
	Method                    string `json:"method"`
	URL                       string `json:"url"`
	Host                      string `json:"host"`
	Path                      string `json:"path"`
	Scheme                    string `json:"scheme"`
	Status                    int    `json:"status"`
	State                     string `json:"state"`
	ContentType               string `json:"content_type"`
	DurationMS                int64  `json:"duration_ms"`
	Error                     string `json:"error,omitempty"`
	RequestBytes              int64  `json:"request_bytes"`
	ResponseBytes             int64  `json:"response_bytes"`
	RequestTruncated          bool   `json:"request_truncated"`
	ResponseTruncated         bool   `json:"response_truncated"`
}

type TrafficMessage struct {
	traffic.Message
	Text          string `json:"text"`
	TextAvailable bool   `json:"text_available"`
	DecodeNote    string `json:"decode_note,omitempty"`
}

type TrafficDetail struct {
	TrafficEntry
	Request        TrafficMessage `json:"request"`
	Response       TrafficMessage `json:"response"`
	Representation string         `json:"representation"`
}

type TrafficCapture struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	TaskID    string `json:"task_id"`
	QueueID   string `json:"queue_id"`
	RunID     string `json:"run_id"`
	Module    string `json:"module"`
	Status    string `json:"status"`
	Recorded  int    `json:"recorded"`
	Failures  int    `json:"failures"`
	Error     string `json:"error,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func (s *Store) initTraffic() error {
	_, e := s.db.Exec(`CREATE TABLE IF NOT EXISTS traffic (
	 id TEXT PRIMARY KEY, project_id TEXT NOT NULL, task_id TEXT NOT NULL, run_id TEXT NOT NULL,
	 started_at TEXT NOT NULL, method TEXT NOT NULL, host TEXT NOT NULL, url TEXT NOT NULL, path TEXT NOT NULL,
	 status INTEGER NOT NULL, state TEXT NOT NULL, content_type TEXT NOT NULL, metadata BLOB NOT NULL, sealed BLOB NOT NULL);
	 CREATE INDEX IF NOT EXISTS traffic_context_time ON traffic(project_id,task_id,started_at DESC,id DESC);
	 CREATE INDEX IF NOT EXISTS traffic_run ON traffic(run_id);`)
	return e
}

func (s *Store) saveTraffic(c TrafficCapture, exchange traffic.Exchange) error {
	if exchange.Source == "" {
		exchange.Source = "agent"
	}
	entry := TrafficEntry{ReplayOf: exchange.ReplayOf, ReplayActor: exchange.ReplayActor, PayloadKind: trafficPayloadKind(exchange), Source: exchange.Source, ID: exchange.ID, ProjectID: c.ProjectID, TaskID: c.TaskID, QueueID: c.QueueID, RunID: c.RunID, Module: c.Module, StartedAt: exchange.StartedAt, Method: exchange.Method, URL: exchange.URL, Host: exchange.Host, Path: exchange.Path, Scheme: exchange.Scheme, Status: exchange.Status, State: exchange.State, ContentType: exchange.ContentType, DurationMS: exchange.DurationMS, Error: exchange.Error, RequestBytes: exchange.Request.Bytes, ResponseBytes: exchange.Response.Bytes, RequestTruncated: exchange.Request.Truncated, ResponseTruncated: exchange.Response.Truncated}
	raw, e := json.Marshal(exchange)
	if e != nil {
		return e
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, e = rand.Read(nonce); e != nil {
		return e
	}
	sealed := s.aead.Seal(nonce, nonce, raw, []byte(entry.ID+":"+entry.ProjectID+":"+entry.TaskID+":"+entry.RunID))
	candidateScheme := entry.Scheme
	if candidateScheme == "" {
		if u, err := url.Parse(entry.URL); err == nil {
			candidateScheme = u.Scheme
		}
	}
	var endpoint *EndpointInput
	if entry.Method != "" && entry.Host != "" && !slices.Contains([]string{"CONNECT", "TCP", "PACKET"}, strings.ToUpper(entry.Method)) && (candidateScheme == "http" || candidateScheme == "https") {
		norm, err := normalizeEndpointInput(EndpointInput{Host: entry.Host, Method: entry.Method, Path: entry.Path, Scheme: entry.Scheme, URL: entry.URL, Source: "traffic", StatusCode: entry.Status, ContentType: entry.ContentType, EvidenceIDs: []string{entry.ID}})
		if err != nil {
			entry.EndpointRegistrationError = err.Error()
		} else {
			endpoint = &norm
		}
	}
	metadata, e := json.Marshal(entry)
	if e != nil {
		return e
	}
	e = s.transaction(func(tx *sql.Tx) error {
		if _, _, e := contextInTx(tx, c.ProjectID, c.TaskID, false); e != nil {
			return e
		}
		_, e := tx.Exec(`INSERT INTO traffic(id,project_id,task_id,run_id,started_at,method,host,url,path,status,state,content_type,metadata,sealed)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status,state=excluded.state,content_type=excluded.content_type,metadata=excluded.metadata,sealed=excluded.sealed
		 WHERE traffic.project_id=excluded.project_id AND traffic.task_id=excluded.task_id AND traffic.run_id=excluded.run_id`, entry.ID, entry.ProjectID, entry.TaskID, entry.RunID, entry.StartedAt, entry.Method, entry.Host, entry.URL, entry.Path, entry.Status, entry.State, entry.ContentType, metadata, sealed)
		if e != nil {
			return e
		}
		// Validation failures stay visible in metadata; original encrypted traffic is never discarded.
		if endpoint != nil {
			_, e = upsertEndpointTx(tx, entry.ProjectID, *endpoint, entry.TaskID, "", "", "")
		}
		return e
	})
	if e != nil {
		return e
	}
	return s.exportTrafficFile(c, raw, entry.ID)
}

func trafficMessage(m traffic.Message) TrafficMessage {
	out := TrafficMessage{Message: m}
	body := m.Body
	encoding := strings.ToLower(strings.TrimSpace(m.Headers.Get("Content-Encoding")))
	if encoding == "gzip" {
		reader, e := gzip.NewReader(bytes.NewReader(body))
		if e != nil {
			out.DecodeNote = "gzip 正文不完整，查看 Hex 或下载捕获内容"
			return out
		}
		decoded, e := io.ReadAll(io.LimitReader(reader, traffic.BodyLimit+1))
		reader.Close()
		if e != nil {
			out.DecodeNote = "gzip 解码未完成，查看 Hex 或下载捕获内容"
			return out
		}
		if len(decoded) > traffic.BodyLimit {
			decoded = decoded[:traffic.BodyLimit]
			out.DecodeNote = "解码预览达到 2 MiB 上限；原始捕获内容仍可下载"
		}
		body = decoded
	} else if encoding != "" && encoding != "identity" {
		out.DecodeNote = "该内容编码未解码，查看 Hex 或下载捕获内容"
		return out
	}
	if utf8.Valid(body) {
		out.Text, out.TextAvailable = string(body), true
	} else {
		out.DecodeNote = "二进制正文，查看 Hex 或下载捕获内容"
	}
	return out
}

func (s *Store) registerTrafficRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/traffic/export", s.exportTraffic)
	s.registerTrafficReportRoutes(mux)
	mux.HandleFunc("GET /api/traffic", func(w http.ResponseWriter, r *http.Request) {
		value, e := s.trafficPage(r.URL.Query())
		respond(w, 200, value, e)
	})
	mux.HandleFunc("GET /api/traffic/{id}", func(w http.ResponseWriter, r *http.Request) {
		value, e := s.trafficDetail(r.URL.Query().Get("project_id"), r.URL.Query().Get("task_id"), r.PathValue("id"))
		respond(w, 200, value, e)
	})
}
func (s *Store) trafficPage(query url.Values) (map[string]any, error) {
	limit, offset := 100, 0
	for key, target := range map[string]*int{"limit": &limit, "offset": &offset} {
		if raw := query.Get(key); raw != "" {
			n, e := strconv.Atoi(raw)
			if e != nil || n < 0 || (key == "limit" && (n < 1 || n > 200)) {
				return nil, bad("分页参数不合法")
			}
			*target = n
		}
	}
	method, status, search, runID := query.Get("method"), query.Get("status"), query.Get("q"), query.Get("run_id")
	if len(search) > 1000 || len(runID) > 200 || len(method) > 30 {
		return nil, bad("筛选参数过长")
	}
	if status != "" && status != "all" && status != "failed" && status != "running" && status != "2xx" && status != "3xx" && status != "4xx" && status != "5xx" {
		return nil, bad("状态筛选不合法")
	}
	view := query.Get("view")
	if view == "" {
		view = "all"
	}
	if view != "all" && view != "plaintext" && view != "issues" && view != "diagnostics" {
		return nil, bad("流量视图不合法")
	}
	entries, captures := []TrafficEntry{}, []TrafficCapture{}
	total, requests, failed, truncated := 0, 0, 0, 0
	plaintext, issues, diagnostics := 0, 0, 0
	e := s.transaction(func(tx *sql.Tx) error {
		pid, tid := query.Get("project_id"), query.Get("task_id")
		if pid == "" {
			return bad("请先选择项目")
		}
		_, _, e := contextInTx(tx, pid, tid, false)
		if e != nil {
			return e
		}
		where, args := "project_id=?", []any{pid}
		if tid != "" {
			where += " AND task_id=?"
			args = append(args, tid)
		}
		if runID != "" {
			where += " AND run_id=?"
			args = append(args, runID)
		}
		if e = tx.QueryRow("SELECT COUNT(*),COALESCE(SUM(state='failed' OR state='interrupted'),0) FROM traffic WHERE "+where, args...).Scan(&requests, &failed); e != nil {
			return e
		}
		expression := trafficPayloadSQL()
		if e = tx.QueryRow("SELECT COALESCE(SUM(("+expression+")='http_plaintext'),0),COALESCE(SUM(("+expression+") IN ('capture_failure','http_incomplete')),0),COALESCE(SUM(("+expression+") NOT IN ('http_plaintext','capture_failure','http_incomplete')),0) FROM traffic WHERE "+where, args...).Scan(&plaintext, &issues, &diagnostics); e != nil {
			return e
		}
		switch view {
		case "plaintext":
			where += " AND (" + expression + ")='http_plaintext'"
		case "issues":
			where += " AND (" + expression + ") IN ('capture_failure','http_incomplete')"
		case "diagnostics":
			where += " AND (" + expression + ") NOT IN ('http_plaintext','capture_failure','http_incomplete')"
		}
		source := query.Get("source")
		if source != "" {
			if source != "agent" && source != "device" && source != "device_hook" && source != "device_packet" && source != "replay" {
				return bad("流量来源筛选不合法")
			}
			where += " AND COALESCE(NULLIF(json_extract(metadata,'$.source'),''),'agent')=?"
			args = append(args, source)
		}
		if method != "" {
			where += " AND method=?"
			args = append(args, strings.ToUpper(method))
		}
		if search != "" {
			where += " AND (instr(lower(url),lower(?))>0 OR instr(lower(host),lower(?))>0 OR instr(lower(path),lower(?))>0)"
			args = append(args, search, search, search)
		}
		if status == "failed" {
			where += " AND state IN ('failed','interrupted')"
		} else if status == "running" {
			where += " AND state='running'"
		} else if len(status) == 3 && status[1:] == "xx" {
			low := int(status[0]-'0') * 100
			where += " AND status>=? AND status<?"
			args = append(args, low, low+100)
		}
		if e = tx.QueryRow("SELECT COUNT(*) FROM traffic WHERE "+where, args...).Scan(&total); e != nil {
			return e
		}
		rows, e := tx.Query("SELECT metadata,state FROM traffic WHERE "+where+" ORDER BY started_at DESC,id DESC LIMIT ? OFFSET ?", append(append([]any{}, args...), limit, offset)...)
		if e != nil {
			return e
		}
		for rows.Next() {
			var raw []byte
			var state string
			if e = rows.Scan(&raw, &state); e != nil {
				rows.Close()
				return e
			}
			var entry TrafficEntry
			if e = json.Unmarshal(raw, &entry); e != nil {
				rows.Close()
				return e
			}
			entry.State = state
			if entry.PayloadKind == "" {
				entry.PayloadKind = legacyPayloadKind(entry)
			}
			if entry.Source == "" {
				entry.Source = "agent"
			}
			if entry.RequestTruncated || entry.ResponseTruncated {
				truncated++
			}
			entries = append(entries, entry)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		all, e := list[TrafficCapture](tx, "traffic_capture")
		if e != nil {
			return e
		}
		for _, c := range all {
			if c.ProjectID == pid && (tid == "" || c.TaskID == tid) && (runID == "" || c.RunID == runID) {
				captures = append(captures, c)
				if len(captures) == 200 {
					break
				}
			}
		}
		return nil
	})
	return map[string]any{"view": view, "plaintext": plaintext, "issues": issues, "diagnostics": diagnostics, "entries": entries, "captures": captures, "total": total, "requests": requests, "failed": failed, "page_truncated": truncated, "limit": limit, "offset": offset, "body_limit": traffic.BodyLimit}, e
}
func (s *Store) trafficDetail(pid, tid, flowID string) (TrafficDetail, error) {
	var detail TrafficDetail
	e := s.transaction(func(tx *sql.Tx) error {
		if pid == "" {
			return bad("请先选择项目")
		}
		_, _, e := contextInTx(tx, pid, tid, false)
		if e != nil {
			return e
		}
		var metadata, sealed []byte
		var rowPID, rowTID, state string
		e = tx.QueryRow("SELECT project_id,task_id,metadata,sealed,state FROM traffic WHERE id=?", flowID).Scan(&rowPID, &rowTID, &metadata, &sealed, &state)
		if e == sql.ErrNoRows {
			return errNotFound
		}
		if e != nil {
			return e
		}
		if rowPID != pid || (tid != "" && rowTID != tid) {
			return errNotFound
		}
		if e = json.Unmarshal(metadata, &detail.TrafficEntry); e != nil {
			return e
		}
		detail.State = state
		if detail.Source == "" {
			detail.Source = "agent"
		}
		n := s.aead.NonceSize()
		if len(sealed) < n {
			return fmt.Errorf("流量记录损坏")
		}
		raw, e := s.aead.Open(nil, sealed[:n], sealed[n:], []byte(detail.ID+":"+pid+":"+rowTID+":"+detail.RunID))
		if e != nil {
			return fmt.Errorf("流量记录解密失败")
		}
		var exchange traffic.Exchange
		if e = json.Unmarshal(raw, &exchange); e != nil {
			return e
		}
		detail.Request, detail.Response = trafficMessage(exchange.Request), trafficMessage(exchange.Response)
		exchange.State = state
		detail.PayloadKind = trafficPayloadKind(exchange)
		detail.Representation = "采集诊断；尚无完整 HTTP 明文请求与响应"
		if detail.PayloadKind == "http_plaintext" {
			detail.Representation = "HTTP 明文请求 / 响应；保留原始 Header、Cookie、参数与捕获正文"
			if exchange.Scheme == "https" {
				detail.Representation = "HTTPS 已解除 TLS 层加密；原始 HTTP Header、Cookie、参数与捕获正文"
			}
		} else if detail.PayloadKind == "http_incomplete" {
			detail.Representation = "HTTP 明文已部分解析；请求尚未完成或响应不完整，请查看连接状态"
		}
		if detail.State == "opaque" {
			detail.Representation = "TLS 密文流；捕获原始双向 TLS 字节，未解密 HTTP"
		}
		if detail.Source == "device_hook" {
			detail.Representation = "被动 Hook 观察事件；不代表已发送请求或完整 HTTP 报文"
		}
		if detail.Source == "device_packet" {
			detail.Representation = "设备 IP 数据包事件；JSON 含方向、长度与包内容 Base64，不是 HTTP 报文"
		}
		return nil
	})
	return detail, e
}
