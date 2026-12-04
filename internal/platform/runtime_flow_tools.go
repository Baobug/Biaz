package platform

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"
)

func (rt *RuntimeIntegration) registerFlowTools(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/traffic/{id}/replay", rt.handleTrafficReplay)
	mux.HandleFunc("POST /api/internal/traffic/replay", rt.handleTrafficReplay)
	mux.HandleFunc("POST /api/internal/traffic/attach", rt.handleTrafficAttach)
	mux.HandleFunc("POST /api/internal/traffic/list", rt.handleTrafficList)
	mux.HandleFunc("POST /api/internal/traffic/get", rt.handleTrafficGet)
}
func (rt *RuntimeIntegration) handleTrafficList(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	var body struct {
		View   string `json:"view"`
		Query  string `json:"query"`
		Source string `json:"source"`
		Method string `json:"method"`
		Status string `json:"status"`
		RunID  string `json:"run_id"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	if body.View == "" {
		body.View = "plaintext"
	}
	if body.Limit == 0 {
		body.Limit = 30
	}
	if body.Limit < 1 || body.Limit > 100 || body.Offset < 0 {
		respond(w, 400, nil, bad("流量工具分页参数无效"))
		return
	}
	query := url.Values{"project_id": {session.projectID}, "task_id": {session.taskID}, "view": {body.View}, "q": {body.Query}, "source": {body.Source}, "method": {body.Method}, "status": {body.Status}, "run_id": {body.RunID}, "limit": {strconv.Itoa(body.Limit)}, "offset": {strconv.Itoa(body.Offset)}}
	value, e := rt.store.trafficPage(query)
	if expired := knowledgeSessionError(session); expired != nil {
		e = expired
	}
	if value != nil {
		delete(value, "captures")
		if task, taskErr := rt.store.Task(session.taskID); taskErr == nil {
			value["report_traffic"] = task.ReportTraffic
		}
		value["read_only"] = true
		value["project_id"] = session.projectID
		value["task_id"] = session.taskID
		value["notice"] = "仅当前任务；跨运行历史用于参考，当前验证需新证据。plaintext 是已解析完成的 HTTP，诊断/Hook/密文不是解密成功。"
	}
	respond(w, 200, value, e)
}
func trafficToolMessage(message TrafficMessage, offset, limit int) map[string]any {
	data := message.Body
	encoding := "base64"
	if message.TextAvailable {
		data = []byte(message.Text)
		encoding = "utf-8"
	}
	start := min(offset, len(data))
	end := min(start+limit, len(data))
	if encoding == "utf-8" {
		for start < len(data) && !utf8.RuneStart(data[start]) {
			start++
		}
		if end < start {
			end = start
		}
		for end > start && end < len(data) && !utf8.RuneStart(data[end]) {
			end--
		}
	}
	window := data[start:end]
	out := map[string]any{"protocol": message.Protocol, "headers": message.Headers, "trailers": message.Trailers, "bytes": message.Bytes, "sha256": message.SHA256, "capture_truncated": message.Truncated, "read_complete": message.ReadComplete, "decode_note": message.DecodeNote, "encoding": encoding, "offset": start, "returned_bytes": len(window), "available_bytes": len(data), "has_more": end < len(data), "next_offset": end}
	if encoding == "utf-8" {
		out["text"] = string(window)
	} else {
		out["body_base64"] = base64.StdEncoding.EncodeToString(window)
	}
	return out
}
func (rt *RuntimeIntegration) handleTrafficGet(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	var body struct {
		ID     string `json:"id"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	if body.Limit == 0 {
		body.Limit = 16384
	}
	if body.ID == "" || len(body.ID) > 256 || body.Offset < 0 || body.Offset > 2<<20 || body.Limit < 256 || body.Limit > 65536 {
		respond(w, 400, nil, bad("流量 ID 或正文分页参数无效；limit 为 256–65536 字节"))
		return
	}
	detail, e := rt.store.trafficDetail(session.projectID, session.taskID, body.ID)
	if expired := knowledgeSessionError(session); expired != nil {
		e = expired
	}
	value := map[string]any{"entry": detail.TrafficEntry, "request": trafficToolMessage(detail.Request, body.Offset, body.Limit), "response": trafficToolMessage(detail.Response, body.Offset, body.Limit), "representation": detail.Representation, "read_only": true, "notice": "Header/Cookie/参数保留原文；正文按每侧 offset/next_offset 分页。UTF-8 为可读解码正文，base64 为原始捕获片段；二进制或应用层密文不自动视为可读业务数据。"}
	respond(w, 200, value, e)
}
