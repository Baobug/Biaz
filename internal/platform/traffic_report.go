package platform

import (
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"

	"baiz/internal/localtime"
)

type ReportTrafficRef struct {
	ID   string `json:"id"`
	Note string `json:"note,omitempty"`
}

func (s *Store) attachTraffic(pid, tid, flowID, note string) (Task, error) {
	var task Task
	if len(note) > 2000 {
		return task, bad("报文证据说明最多 2000 字节")
	}
	detail, err := s.trafficDetail(pid, tid, flowID)
	if err != nil {
		return task, err
	}
	if detail.PayloadKind != "http_plaintext" {
		return task, &Error{409, "报告报文证据需要已解析的 HTTP 请求与响应"}
	}
	returnTaskErr := s.transaction(func(tx *sql.Tx) error {
		var err error
		task, err = get[Task](tx, "task", detail.TaskID)
		if err != nil {
			return err
		}
		found := false
		for i, ref := range task.ReportTraffic {
			if ref.ID == flowID {
				task.ReportTraffic[i].Note = note
				found = true
				break
			}
		}
		if !found {
			if len(task.ReportTraffic) >= 50 {
				return bad("每份报告最多关联 50 条报文证据")
			}
			task.ReportTraffic = append(task.ReportTraffic, ReportTrafficRef{ID: flowID, Note: note})
		}
		task.UpdatedAt = now()
		return save(tx, "task", task.ID, task)
	})
	return task, returnTaskErr
}

func packetFence(raw, language string) string {
	longest, run := 0, 0
	for _, c := range raw {
		if c == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + language + "\n" + raw + "\n" + fence + "\n"
}

// Structured reconstruction preserves every captured header value and body byte.
// Binary / compressed content uses Base64, never a lossy replacement string.
func reportPacket(d TrafficDetail, request bool) string {
	message := d.Response
	line := fmt.Sprintf("%s %d %s", message.Protocol, d.Status, http.StatusText(d.Status))
	if request {
		message = d.Request
		path := d.Path
		if u, err := url.Parse(d.URL); err == nil {
			path = u.RequestURI()
		}
		line = d.Method + " " + path + " " + message.Protocol
	}
	headers := message.Headers.Clone()
	if headers == nil {
		headers = http.Header{}
	}
	if request && headers.Get("Host") == "" {
		headers.Set("Host", d.Host)
	}
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	raw := line + "\r\n"
	for _, key := range keys {
		for _, value := range headers[key] {
			raw += key + ": " + value + "\r\n"
		}
	}
	raw += "\r\n"
	encoding := strings.ToLower(message.Headers.Get("Content-Encoding"))
	binary := !utf8.Valid(message.Body) || (encoding != "" && encoding != "identity")
	if binary {
		raw += "[正文编码：Base64，完整捕获字节]\r\n" + base64.StdEncoding.EncodeToString(message.Body)
	} else {
		raw += string(message.Body)
	}
	text := packetFence(raw, "http")
	if len(message.Trailers) > 0 {
		text += "Trailers：\n"
		for _, key := range sortedHeaderKeys(message.Trailers) {
			for _, value := range message.Trailers[key] {
				text += packetFence(key+": "+value, "text")
			}
		}
	}
	text += fmt.Sprintf("正文：捕获 %d / 已读取 %d 字节；SHA256 `%s`；完整读取 %t；截断 %t。\n", len(message.Body), message.Bytes, message.SHA256, message.ReadComplete, message.Truncated)
	if message.Truncated || !message.ReadComplete {
		text += "**该报文不完整，仅包含已捕获内容；不能作为完整包重放或声称完整交付。**\n"
	}
	return text
}
func sortedHeaderKeys(h http.Header) []string {
	keys := []string{}
	for key := range h {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (s *Store) reportWithTraffic(task Task) (string, error) {
	if task.ReportGeneration != nil && len(task.ReportGeneration.FileIDs) > 0 {
		return task.Report, nil
	}
	if len(task.ReportTraffic) == 0 {
		return task.Report, nil
	}
	s.mu.Lock()
	origin := s.reportOrigin
	s.mu.Unlock()
	if origin == "" {
		origin = "http://127.0.0.1:39190"
	}
	out := task.Report + "\n\n## HTTP 请求与响应证据\n\n以下内容由平台读取本任务流量生成，保留目标 Header、Cookie、参数及捕获正文原文。报文为结构化还原，不代表原始 TCP/TLS 字节；二进制 / 压缩正文用 Base64 无损保存。重放始终需要主动发送，下载报告不会执行请求。\n"
	for _, ref := range task.ReportTraffic {
		detail, err := s.trafficDetail(task.ProjectID, task.ID, ref.ID)
		if err != nil {
			return "", err
		}
		out += "\n### 流量证据 " + ref.ID + "\n\n"
		if ref.Note != "" {
			out += packetFence(ref.Note, "text")
		}
		out += packetFence(detail.Method+" "+detail.URL+"\n采集时间："+localtime.Display(detail.StartedAt)+"\n运行："+detail.RunID+"\n来源："+detail.Source, "text")
		if detail.ReplayOf != "" {
			out += "重放原始流量：`" + detail.ReplayOf + "`。\n\n"
		}
		link := origin + "/?" + url.Values{"project": {task.ProjectID}, "task": {task.ID}, "flow": {ref.ID}}.Encode() + "#traffic"
		requestTitle, responseTitle := "完整请求", "完整响应"
		if detail.Request.Truncated || !detail.Request.ReadComplete {
			requestTitle = "请求报文（捕获不完整）"
		}
		if detail.Response.Truncated || !detail.Response.ReadComplete {
			responseTitle = "响应报文（捕获不完整）"
		}
		out += "[查看与重放此报文](" + link + ")（打开流量审计后手动发送）\n\n#### " + requestTitle + "\n\n" + reportPacket(detail, true) + "\n#### " + responseTitle + "\n\n" + reportPacket(detail, false)
	}
	return out, nil
}

func (s *Store) registerTrafficReportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/traffic/{id}/report", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ProjectID string `json:"project_id"`
			TaskID    string `json:"task_id"`
			Note      string `json:"note"`
		}
		if !jsonBody(w, r, &body) {
			return
		}
		task, err := s.attachTraffic(body.ProjectID, body.TaskID, r.PathValue("id"), body.Note)
		respond(w, 200, task, err)
	})
}

func (rt *RuntimeIntegration) handleTrafficAttach(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	var body struct {
		ID   string `json:"id"`
		Note string `json:"note"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	if err := knowledgeSessionError(session); err != nil {
		respond(w, 401, nil, err)
		return
	}
	task, err := rt.store.attachTraffic(session.projectID, session.taskID, body.ID, body.Note)
	respond(w, 200, map[string]any{"reference": ReportTrafficRef{ID: body.ID, Note: body.Note}, "report_traffic_count": len(task.ReportTraffic), "notice": "报文原文由宿主在报告导出及工作目录报告中生成；关联本身不授予漏洞验证结论"}, err)
}
