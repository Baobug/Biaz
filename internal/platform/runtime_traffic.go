package platform

import (
	"baiz/internal/appidentity"
	"baiz/internal/guard"
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"baiz/internal/traffic"
)

type trafficSaveFailure struct {
	FlowID string
	Detail string
}

type taskTraffic struct {
	records    atomic.Int64
	failures   atomic.Int64
	firstError atomic.Pointer[trafficSaveFailure]
	proxy      *traffic.Proxy
	capture    TrafficCapture
	rt         *RuntimeIntegration
	ctx        context.Context
	config     traffic.Config
	network    bool
	device     atomic.Pointer[runtimeDevice]
}

// Keep the public certificate available from CA selection through capture cleanup,
// including login preparation sessions which have no agent session.
func (rt *RuntimeIntegration) pinCaptureCA(t Task, capture *taskTraffic) (*traffic.Authority, error) {
	rt.captureCAMu.Lock()
	defer rt.captureCAMu.Unlock()
	authority, err := rt.store.taskAuthority(t)
	if err != nil {
		return nil, err
	}
	if rt.captureCAs == nil {
		rt.captureCAs = make(map[*taskTraffic][]byte)
	}
	rt.captureCAs[capture] = authority.PEM()
	return authority, nil
}

func (rt *RuntimeIntegration) releaseCaptureCA(capture *taskTraffic) {
	rt.captureCAMu.Lock()
	defer rt.captureCAMu.Unlock()
	delete(rt.captureCAs, capture)
}

func (rt *RuntimeIntegration) taskCAPEM(t Task) ([]byte, error) {
	rt.captureCAMu.Lock()
	defer rt.captureCAMu.Unlock()
	var certificate []byte
	for capture, pem := range rt.captureCAs {
		if capture.capture.TaskID != t.ID {
			continue
		}
		if certificate != nil && !bytes.Equal(certificate, pem) {
			return nil, conflict("当前任务的活动会话使用不同的 CA，无法确定要下载的证书")
		}
		certificate = pem
	}
	if certificate != nil {
		return certificate, nil
	}
	authority, err := rt.store.taskAuthority(t)
	if err != nil {
		return nil, err
	}
	return authority.PEM(), nil
}

func (rt *RuntimeIntegration) startTraffic(ctx context.Context, t Task, q QueueEntry, run RuntimeRun, protected ...string) (*taskTraffic, error) {
	if q.Module != "backend" && q.Module != "reverse" && q.Module != validationModule {
		return nil, nil
	}
	var project Project
	e := rt.store.transaction(func(tx *sql.Tx) error { var e error; project, e = get[Project](tx, "project", t.ProjectID); return e })
	if e != nil {
		return nil, e
	}
	c := TrafficCapture{ID: id("traffic_capture"), ProjectID: t.ProjectID, TaskID: t.ID, QueueID: q.ID, RunID: run.ID, Module: q.Module, Status: "running", CreatedAt: now(), UpdatedAt: now()}
	b := runtimeForModule(t, q.Module)
	if b == nil {
		return nil, fmt.Errorf("缺少当前方向的运行快照")
	}
	provider, _ := url.Parse(b.Provider.BaseURL)
	control, _ := url.Parse(rt.intelURL)
	var extraCA []byte
	if path := appidentity.Env("BAIZ_TRAFFIC_UPSTREAM_CA"); path != "" {
		var err error
		extraCA, err = os.ReadFile(path)
		if err != nil || len(extraCA) > 1<<20 {
			return nil, fmt.Errorf("无法读取上游 CA 配置，必须为不超过 1 MiB 的 PEM 证书包")
		}
	}
	result := &taskTraffic{capture: c, rt: rt, ctx: ctx, network: b.Selection.Network}
	var loginCredentials *loginCredentialCollector
	if t.Login != nil && t.Login.Mode == "install" && t.Login.RunID == run.ID {
		loginCredentials = &loginCredentialCollector{}
	}
	authority, e := rt.pinCaptureCA(t, result)
	if e != nil {
		return nil, e
	}
	defer func() {
		if result.proxy == nil {
			rt.releaseCaptureCA(result)
		}
	}()
	config := traffic.Config{Authority: authority, Context: ctx, Allow: func(u *url.URL) bool {
		if !b.Selection.Network || !targetInScope(u.String(), project.Scope) {
			return false
		}
		return true
	}, AdditionalCAPEM: extraCA, Exclude: func(u *url.URL) bool {
		if trafficSameEndpoint(u, provider) || trafficSameEndpoint(u, control) {
			return true
		}
		for _, value := range protected {
			endpoint, _ := url.Parse(value)
			if trafficSameEndpoint(u, endpoint) {
				return true
			}
		}
		return false
	}, Save: func(exchange traffic.Exchange) error {
		if t.Discovery != nil {
			err := rt.store.observeAPI(t.ID, run.ID, exchange)
			if err != nil {
				result.failures.Add(1)
			}
			return err
		}
		e := rt.store.saveTraffic(c, exchange)
		if e == nil {
			e = rt.store.recordLoginObservation(t.ID, run.ID, exchange)
		}
		if e == nil && loginCredentials != nil {
			e = loginCredentials.save(rt.store, t, run.ID, exchange)
		}
		if e == nil && exchange.Source == "device" && exchange.Scheme == "https" && exchange.State != "running" && result.device.Load() != nil {
			result.device.Load().update(func(s *DeviceCaptureState) {
				s.HTTPS.observeExchange(exchange)
			})
		}
		if e != nil {
			result.failures.Add(1)
			failure := &trafficSaveFailure{FlowID: exchange.ID, Detail: truncateText(e.Error(), 1200)}
			if result.firstError.CompareAndSwap(nil, failure) {
				log.Printf("流量保存失败 task=%s run=%s flow=%s: %s", t.ID, run.ID, exchange.ID, failure.Detail)
			}
		} else if exchange.State != "running" {
			result.records.Add(1)
		}
		return e
	}}
	workspace, err := rt.store.taskDirectory(t)
	if err != nil {
		return nil, err
	}
	if audit := rt.serverRequestGuard(t, q.Module, run.ID, q.ID, workspace); audit != nil {
		config.GuardHTTP = func(request *http.Request) error {
			decision := audit.engine.CheckHTTPMethods(request.Method, request.URL.String(), request.Header)
			if err := audit.record(guardAuditEntry{Kind: "http_request", Domain: "server_http", ItemID: id("http_guard"), Command: request.Method + " " + request.URL.String(), Allowed: decision.Allow, Rule: decision.Rule, Reason: decision.Reason}); err != nil {
				return fmt.Errorf("护栏审计不可用，未转发请求：%w", err)
			}
			if !decision.Allow {
				return fmt.Errorf("%s", guard.DecisionMessage(decision))
			}
			return nil
		}
	}
	proxy, e := traffic.Start(config)
	if e != nil {
		return nil, e
	}
	e = rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "traffic_capture", c.ID, c) })
	if e != nil {
		proxy.Close()
		return nil, e
	}
	result.proxy = proxy
	result.config = config
	return result, nil
}

func (s *HTTPSState) observeExchange(exchange traffic.Exchange) {
	s.ObservationVersion = 1
	switch {
	case trafficPayloadKind(exchange) == "http_plaintext":
		s.Decrypted++
		if s.Failures > 0 {
			s.Decryption = "partial"
		} else {
			s.Decryption, s.Error = "decrypted", ""
		}
	case exchange.State == "decryption_pending":
		s.PreparationBlocked++
		// A connection held before trust verification is not a failed App handshake.
		// Late completion of its audit record must not regress verified readiness.
		if s.Trust != "verified" && s.Trust != "manual_declared" && s.Decrypted == 0 {
			s.Decryption, s.Error = "blocked", exchange.Error
		}
	case exchange.State == "failed" && strings.Contains(exchange.Error, "TLS"):
		s.Failures++
		s.Decryption = "app_rejected"
		if s.Decrypted > 0 {
			s.Decryption = "partial"
		}
		s.Error = exchange.Error
	}
}

func trafficSameEndpoint(a, b *url.URL) bool {
	if a == nil || b == nil || b.Host == "" {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	if port(a) != port(b) {
		return false
	}
	loopback := func(host string) bool {
		ip := net.ParseIP(host)
		return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
	}
	return strings.EqualFold(a.Hostname(), b.Hostname()) || (loopback(a.Hostname()) && loopback(b.Hostname()))
}

func (c *taskTraffic) secretValues() []string {
	u, _ := url.Parse(c.proxy.URL)
	password, _ := u.User.Password()
	return []string{c.proxy.URL, password, base64.StdEncoding.EncodeToString([]byte("baiz:" + password))}
}

func (c *taskTraffic) environment(workspace string) map[string]string {
	ca := filepath.Join(appidentity.AgentHome(workspace), "traffic-"+c.capture.RunID+".pem")
	return map[string]string{"HTTP_PROXY": c.proxy.URL, "HTTPS_PROXY": c.proxy.URL, "ALL_PROXY": c.proxy.URL, "http_proxy": c.proxy.URL, "https_proxy": c.proxy.URL, "all_proxy": c.proxy.URL, "NO_PROXY": "", "no_proxy": "", "SSL_CERT_FILE": ca, "CURL_CA_BUNDLE": ca, "REQUESTS_CA_BUNDLE": ca, "NODE_EXTRA_CA_CERTS": ca, "NODE_USE_ENV_PROXY": "1"}
}

func (c *taskTraffic) finish() error {
	defer c.rt.releaseCaptureCA(c)
	c.proxy.Close()
	c.capture.Recorded, c.capture.Failures = int(c.records.Load()), int(c.failures.Load())
	c.capture.Status, c.capture.UpdatedAt = "completed", now()
	if c.ctx.Err() != nil {
		c.capture.Status = "cancelled"
		c.capture.Error = "任务取消或超时，已关闭代理并保存可用流量；未完成报文保留中断状态"
	}
	if c.capture.Failures > 0 {
		c.capture.Status = "failed"
		c.capture.Error = "流量持久化失败，采集覆盖不完整"
		if first := c.firstError.Load(); first != nil {
			c.capture.Error += "；首个记录 " + first.FlowID + "：" + first.Detail
		}
	}
	e := c.rt.store.transaction(func(tx *sql.Tx) error {
		if e := save(tx, "traffic_capture", c.capture.ID, c.capture); e != nil {
			return e
		}
		t, e := get[Task](tx, "task", c.capture.TaskID)
		if e != nil {
			return e
		}
		if t.Discovery != nil {
			event(&t, "discovery", fmt.Sprintf("采集结束：累计 %d 条候选记录，本轮 %d 次保存失败。", len(t.Discovery.Candidates), c.capture.Failures))
		} else {
			event(&t, "traffic", fmt.Sprintf("任务流量采集结束：%d 条流量记录，%d 次保存失败；可在流量审计查看请求与响应。", c.capture.Recorded, c.capture.Failures))
		}
		return save(tx, "task", t.ID, t)
	})
	if e != nil {
		return e
	}
	if c.capture.Failures > 0 {
		return fmt.Errorf("%s", c.capture.Error)
	}
	return nil
}

func trafficPolicy() string {
	return `

## HTTP/HTTPS 流量审计
当前模块已启用任务独立代理（服务端、客户端及动态验证共用此能力）。Shell 和本地 stdio MCP 工具使用预配置的 HTTP(S)_PROXY 与任务 CA，保留这些配置；不要使用 --noproxy、trust_env=False、清空代理或直接 Socket 绕过记录。无需在命令中复制代理凭证，也不要把代理凭证作为目标情报。
Windows PowerShell 的 curl.exe 如使用 Schannel，可能忽略 CURL_CA_BUNDLE；HTTPS 请求使用 curl.exe --cacert "$env:CURL_CA_BUNDLE" --ssl-revoke-best-effort。该选项仅在证书吊销信息不可用时继续，仍验证证书链和主机名；保留现有代理，不使用 --insecure 或修改系统证书库。任务代理另外验证上游服务证书。
先用 traffic_list（默认 plaintext）检索、traffic_get 读取解密后的 HTTP 原文，再制定并执行网络测试。使用 traffic_replay 最小重放或构造身份/对象差分；traffic_attach 绑定基线与验证流量到报告，宿主生成完整捕获请求/响应。HTTPS 未解密的连接不能当作业务报文或已测试证据。Hook 与原始包使用 diagnostics 视图独立查询。
请求/响应由平台记录到当前项目、任务及运行批次。Provider 与平台内部会话不在采集范围。远程 MCP、固定证书校验、自定义协议、忽略代理的工具和未接入专用通道的设备流量不保证覆盖；遇到这些情况明确记录采集缺口，不以空流量或日志条数推断没有网络活动。每侧正文最多保存 2 MiB，超出标注截断；流量记录不自动成为已验证漏洞。
`
}
