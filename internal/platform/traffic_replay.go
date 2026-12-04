package platform

import (
	"baiz/internal/appidentity"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"baiz/internal/guard"
	"baiz/internal/traffic"
)

type TrafficReplayInput struct {
	ProjectID  string       `json:"project_id,omitempty"`
	TaskID     string       `json:"task_id,omitempty"`
	Method     *string      `json:"method,omitempty"`
	URL        *string      `json:"url,omitempty"`
	Headers    *http.Header `json:"headers,omitempty"`
	BodyBase64 *string      `json:"body_base64,omitempty"`
}

func completeReplayRequest(d TrafficDetail) bool {
	return d.PayloadKind == "http_plaintext" && d.Status != 101 && !d.Request.Truncated && d.Request.ReadComplete && int64(len(d.Request.Body)) == d.Request.Bytes && strings.EqualFold(d.Request.SHA256, fmt.Sprintf("%x", sha256.Sum256(d.Request.Body)))
}

func replayRequest(ctx context.Context, d TrafficDetail, in TrafficReplayInput) (*http.Request, error) {
	if !completeReplayRequest(d) {
		return nil, &Error{409, "仅支持请求正文完整的 HTTP 明文；TLS 密文、升级连接、Hook、原始包及截断请求不可重放"}
	}
	method, rawURL, headers, body := d.Method, d.URL, d.Request.Headers.Clone(), d.Request.Body
	if in.Method != nil {
		method = strings.ToUpper(strings.TrimSpace(*in.Method))
	}
	if method == "CONNECT" || method == "" || len(method) > 20 {
		return nil, bad("重放方法无效")
	}
	for _, c := range method {
		if c < 'A' || c > 'Z' {
			return nil, bad("重放方法无效")
		}
	}
	if in.URL != nil {
		rawURL = *in.URL
	}
	target, err := url.Parse(rawURL)
	if len(rawURL) > 16384 {
		return nil, bad("重放 URL 超过 16 KiB")
	}
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" || target.User != nil || target.Fragment != "" {
		return nil, bad("重放 URL 必须是无用户信息和片段的 HTTP(S) 地址")
	}
	if in.Headers != nil {
		headers = in.Headers.Clone()
	}
	if in.BodyBase64 != nil {
		if len(*in.BodyBase64) > base64.StdEncoding.EncodedLen(traffic.BodyLimit) {
			return nil, bad("重放正文超过 2 MiB")
		}
		body, err = base64.StdEncoding.DecodeString(*in.BodyBase64)
		if err != nil {
			return nil, bad("重放正文 Base64 无效")
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, bad("重放请求格式无效")
	}
	total := 0
	for name, values := range headers {
		for _, c := range name {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", c)) {
				return nil, bad("Header 名称无效")
			}
		}
		if name == "" {
			return nil, bad("Header 名称为空")
		}
		for _, value := range values {
			total += len(name) + len(value)
			if strings.ContainsAny(value, "\r\n\x00") {
				return nil, bad("Header 值不能含换行或 NUL")
			}
		}
		if total > 128<<10 {
			return nil, bad("Headers 超过 128 KiB")
		}
		if strings.EqualFold(name, "Host") {
			for _, host := range values {
				if !strings.EqualFold(host, target.Host) {
					return nil, bad("Host 必须与重放 URL 一致，请同时修改 URL 与 Host")
				}
			}
			continue
		}
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	// Recalculate framing, and never forward proxy authentication or upgrades.
	for _, connection := range request.Header.Values("Connection") {
		for _, name := range strings.Split(connection, ",") {
			request.Header.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range []string{"Connection", "Proxy-Connection", "Proxy-Authorization", "Keep-Alive", "Transfer-Encoding", "TE", "Trailer", "Upgrade", "Content-Length"} {
		request.Header.Del(name)
	}
	request.Host = target.Host
	return request, nil
}

func replayCommand(r *http.Request, body []byte) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	command := "curl --request " + r.Method + " --url " + quote(r.URL.String())
	keys := make([]string, 0, len(r.Header))
	for key := range r.Header {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		for _, value := range r.Header[key] {
			command += " --header " + quote(key+": "+value)
		}
	}
	if len(body) > 0 {
		command += " --data-binary " + quote(string(body))
	}
	return command
}

func (rt *RuntimeIntegration) replayTraffic(ctx context.Context, flowID string, in TrafficReplayInput, session *intelSession) (TrafficDetail, error) {
	var zero TrafficDetail
	actor := "user"
	if session != nil {
		in.ProjectID, in.TaskID = session.projectID, session.taskID
		actor = "ai"
		if err := knowledgeSessionError(session); err != nil {
			return zero, err
		}
	}
	original, err := rt.store.trafficDetail(in.ProjectID, in.TaskID, flowID)
	if err != nil {
		return zero, err
	}
	in.TaskID = original.TaskID

	err = rt.store.transaction(func(tx *sql.Tx) error {
		task, err := get[Task](tx, "task", in.TaskID)
		if err != nil {
			return err
		}
		if task.Status == "deleting" {
			return &Error{409, "任务正在删除，不能重放流量"}
		}
		if rt.store.replayActive == nil {
			rt.store.replayActive = map[string]bool{}
		}
		if rt.store.replayActive[in.TaskID] {
			return &Error{409, "该任务已有重放请求，请等待完成"}
		}
		rt.store.replayActive[in.TaskID] = true
		return nil
	})
	if err != nil {
		return zero, err
	}
	defer func() { rt.store.mu.Lock(); delete(rt.store.replayActive, in.TaskID); rt.store.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	if session != nil {
		session.mu.Lock()
		root := session.context
		session.mu.Unlock()
		if root != nil {
			stop := context.AfterFunc(root, cancel)
			defer stop()
		}
	}
	request, err := replayRequest(ctx, original, in)
	if err != nil {
		return zero, err
	}
	var task Task
	var project Project
	var providers []RuntimeItem
	err = rt.store.transaction(func(tx *sql.Tx) error {
		var err error
		task, err = get[Task](tx, "task", original.TaskID)
		if err != nil {
			return err
		}
		project, err = get[Project](tx, "project", original.ProjectID)
		if err != nil {
			return err
		}
		providers, err = list[RuntimeItem](tx, "runtime_providers")
		return err
	})
	if err != nil {
		return zero, err
	}
	module, queueID := original.Module, original.QueueID
	if session != nil {
		err = rt.store.transaction(func(tx *sql.Tx) error {
			q, err := get[QueueEntry](tx, moduleQueueKind, session.queueID)
			if err != nil {
				return err
			}
			if q.TaskID != task.ID {
				return errNotFound
			}
			module, queueID = q.Module, q.ID
			return nil
		})
		if err != nil {
			return zero, err
		}
	}
	bundle := runtimeForModule(task, module)
	if bundle == nil || !bundle.Selection.Network {
		return zero, &Error{403, "任务未启用联网，不能重放"}
	}
	for _, snapshot := range []*RuntimeBundle{task.Runtime, task.ClientRuntime, task.ValidationRuntime} {
		if snapshot != nil {
			providers = append(providers, snapshot.Provider)
		}
	}
	excluded := func(u *url.URL) bool {
		control, _ := url.Parse(rt.intelURL)
		if trafficSameEndpoint(u, control) {
			return true
		}
		for _, provider := range append(providers, bundle.Provider) {
			endpoint, _ := url.Parse(provider.BaseURL)
			if trafficSameEndpoint(u, endpoint) {
				return true
			}
		}
		return false
	}
	if !targetInScope(request.URL.String(), project.Scope) || excluded(request.URL) {
		return zero, &Error{403, "重放目标超出项目范围或属于平台 / 模型接口"}
	}
	body, _ := io.ReadAll(request.Body)
	request.Body.Close()
	request.Body = io.NopCloser(bytes.NewReader(body))
	runID := id("replay")
	if session != nil {
		runID = session.runID
	}
	directory, err := rt.store.taskDirectory(task)
	if err != nil {
		return zero, err
	}
	if bundle.Selection.GuardEnabled == nil || *bundle.Selection.GuardEnabled {
		var token string
		err = rt.store.transaction(func(tx *sql.Tx) error {
			var err error
			token, err = rt.store.currentProviderToken(tx, bundle.Provider)
			return err
		})
		if err != nil {
			return zero, &Error{403, "无法读取护栏复核配置"}
		}
		judge := guard.NewResponsesJudge(guard.JudgeConfig{ObserveUsage: func(response map[string]any) { rt.store.recordAuxiliaryUsage(task.ID, response) }, AuthMode: bundle.Provider.AuthMode, APIFormat: bundle.Provider.APIFormat, BaseURL: bundle.Provider.BaseURL, Model: bundle.Provider.Model, Token: token})
		audit := newTaskGuard(ctx, rt, task, QueueEntry{ID: queueID, Module: module}, runID, directory, newSecretSet(), judge)
		audit.secrets.add(token)
		command := replayCommand(request, body)
		decision := audit.engine.EvaluateHTTP(ctx, request.Method, request.URL.String(), request.Header)
		err = audit.record(guardAuditEntry{Kind: "traffic_replay", Command: command, CommandSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(command))), CommandBytes: len(command), Allowed: decision.Allow, Category: decision.Category, Rule: decision.Rule, Reason: decision.Reason, Reviewed: decision.Reviewed, ReviewCount: decision.ReviewCount, JudgeReason: decision.JudgeReason})
		if err != nil {
			return zero, &Error{503, "护栏审计保存失败，重放未发送"}
		}
		if !decision.Allow {
			return zero, &Error{403, "护栏拦截重放：" + guard.DecisionMessage(decision)}
		}
	}
	authority, err := rt.store.taskAuthority(task)
	if err != nil {
		return zero, err
	}
	var extraCA []byte
	if path := appidentity.Env("BAIZ_TRAFFIC_UPSTREAM_CA"); path != "" {
		extraCA, err = os.ReadFile(path)
		if err != nil || len(extraCA) > 1<<20 {
			return zero, bad("上游 CA 配置不可用")
		}
	}
	capture := TrafficCapture{ID: id("traffic_capture"), ProjectID: task.ProjectID, TaskID: task.ID, QueueID: queueID, RunID: runID, Module: module, Status: "running", CreatedAt: now(), UpdatedAt: now()}
	if err = rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "traffic_capture", capture.ID, capture) }); err != nil {
		return zero, err
	}
	var mu sync.Mutex
	newID := ""
	finalState := ""
	var storageErr error
	proxy, err := traffic.Start(traffic.Config{Context: ctx, Authority: authority, AdditionalCAPEM: extraCA, Allow: func(u *url.URL) bool {
		return ctx.Err() == nil && targetInScope(u.String(), project.Scope) && (session == nil || knowledgeSessionError(session) == nil)
	}, Exclude: excluded, Save: func(exchange traffic.Exchange) error {
		exchange.Source, exchange.ReplayOf, exchange.ReplayActor = "replay", original.ID, actor
		err := rt.store.saveTraffic(capture, exchange)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			storageErr = err
		}
		if exchange.State != "running" {
			newID = exchange.ID
			finalState = exchange.State
		}
		return err
	}})
	if err != nil {
		capture.Status = "failed"
		capture.Error = "无法初始化重放代理"
		_ = rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "traffic_capture", capture.ID, capture) })
		return zero, err
	}
	proxyURL, _ := url.Parse(proxy.URL)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(proxy.CAPEM)
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableCompression: true, DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}, ResponseHeaderTimeout: 30 * time.Second}
	client := http.Client{Transport: transport, Timeout: 35 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, sendErr := client.Do(request)
	if sendErr == nil {
		_, sendErr = io.Copy(io.Discard, response.Body)
		response.Body.Close()
	}
	transport.CloseIdleConnections()
	proxy.Close()
	mu.Lock()
	resultID, saveErr, capturedState := newID, storageErr, finalState
	mu.Unlock()
	capture.Status, capture.UpdatedAt = "completed", now()
	if resultID != "" {
		capture.Recorded = 1
	}
	if sendErr != nil || saveErr != nil || capturedState == "failed" || capturedState == "interrupted" {
		capture.Status = "failed"
		capture.Error = "重放连接或流量保存失败"
		capture.Failures = 1
	}
	persistErr := rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "traffic_capture", capture.ID, capture) })
	if saveErr != nil || persistErr != nil {
		return zero, &Error{503, "重放流量保存失败，请检查审计记录"}
	}
	if resultID == "" {
		return zero, &Error{502, "重放未获得可保存的请求记录"}
	}
	stamp := now()
	_ = rt.store.recordOperation(OperationAudit{Time: stamp, FinishedAt: stamp, Actor: actor, Source: "traffic_replay", Action: "traffic_replay", Summary: "重放 HTTP 请求并保存独立请求 / 响应", Status: capture.Status, ProjectID: task.ProjectID, TaskID: task.ID, RunID: runID, Details: map[string]any{"original_flow_id": original.ID, "replay_flow_id": resultID, "method": request.Method, "url": request.URL.String()}})
	return rt.store.trafficDetail(task.ProjectID, task.ID, resultID)
}

func (rt *RuntimeIntegration) handleTrafficReplay(w http.ResponseWriter, r *http.Request) {
	var session *intelSession
	if strings.HasPrefix(r.URL.Path, "/api/internal/") {
		session = rt.requestIntelSession(w, r)
		if session == nil {
			return
		}
	}
	var body struct {
		TrafficReplayInput
		ID string `json:"id,omitempty"`
	}
	if !jsonBodyLimit(w, r, &body, 4<<20) {
		return
	}
	flowID := r.PathValue("id")
	if session != nil {
		flowID = body.ID
	}
	if flowID == "" || len(flowID) > 256 {
		respond(w, 400, nil, bad("需要有效的流量 ID"))
		return
	}
	result, err := rt.replayTraffic(r.Context(), flowID, body.TrafficReplayInput, session)
	if session != nil {
		respond(w, 201, map[string]any{"id": result.ID, "entry": result.TrafficEntry, "request": trafficToolMessage(result.Request, 0, 16384), "response": trafficToolMessage(result.Response, 0, 16384), "notice": "新记录保留 replay_of；正文按每侧 16 KiB 返回，用 traffic_get 的 next_offset 续读，traffic_attach 关联宿主完整报文"}, err)
		return
	}
	respond(w, 201, result, err)
}
