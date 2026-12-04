// Package traffic records HTTP exchanges made through a run-scoped local proxy.
// It does not provide transparent packet capture or an egress security boundary.
package traffic

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"baiz/internal/localtime"
)

const BodyLimit = 2 << 20

type Message struct {
	Protocol     string      `json:"protocol"`
	Headers      http.Header `json:"headers"`
	Body         []byte      `json:"body_base64"`
	Bytes        int64       `json:"bytes"`
	Truncated    bool        `json:"truncated"`
	SHA256       string      `json:"sha256"`
	Trailers     http.Header `json:"trailers,omitempty"`
	ReadComplete bool        `json:"read_complete"`
}

type Exchange struct {
	ReplayOf    string  `json:"replay_of,omitempty"`
	ReplayActor string  `json:"replay_actor,omitempty"`
	Source      string  `json:"source,omitempty"`
	ID          string  `json:"id"`
	StartedAt   string  `json:"started_at"`
	Method      string  `json:"method"`
	URL         string  `json:"url"`
	Host        string  `json:"host"`
	Path        string  `json:"path"`
	Scheme      string  `json:"scheme"`
	Status      int     `json:"status"`
	State       string  `json:"state"`
	ContentType string  `json:"content_type"`
	DurationMS  int64   `json:"duration_ms"`
	Error       string  `json:"error,omitempty"`
	Request     Message `json:"request"`
	Response    Message `json:"response"`
}

type Config struct {
	RequirePlaintext bool
	Authority        *Authority
	EmulatorGateway  bool // Only after the caller has verified ro.kernel.qemu on the selected device.
	Context          context.Context
	Allow            func(*url.URL) bool
	GuardHTTP        func(*http.Request) error
	Exclude          func(*url.URL) bool // Platform/model endpoints must never be recorded.
	AdditionalCAPEM  []byte              // Explicit host-admin trust for private upstream origins.
	Save             func(Exchange) error
	Transport        *http.Transport // Tests may supply a trusted local origin CA.
}

type Proxy struct {
	URL       string
	CAPEM     []byte
	config    Config
	ctx       context.Context
	cancel    context.CancelFunc
	server    *http.Server
	transport *http.Transport
	ca        *x509.Certificate
	key       *ecdsa.PrivateKey
	token     string
	mu        sync.Mutex
	conns     map[net.Conn]bool
	errors    int
	recorded  int
	closing   bool
	wg        sync.WaitGroup
	once      sync.Once
	done      chan struct{}
}

func Start(config Config) (*Proxy, error) {
	if config.Context == nil || config.Save == nil {
		return nil, fmt.Errorf("capture requires context and storage")
	}
	authority := config.Authority
	var err error
	if authority == nil {
		authority, err = NewAuthority("Baiz task traffic CA")
		if err != nil {
			return nil, err
		}
	}
	if err = authority.Validate(); err != nil {
		return nil, err
	}
	key, ca, der := authority.Key, authority.Certificate, authority.Certificate.Raw
	secret := make([]byte, 32)
	if _, err = rand.Read(secret); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(config.Context)
	transport := config.Transport
	if transport == nil {
		transport = &http.Transport{Proxy: nil, DisableCompression: true, ForceAttemptHTTP2: true, DialContext: (&net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second}).DialContext, TLSHandshakeTimeout: 15 * time.Second, ResponseHeaderTimeout: 45 * time.Second, IdleConnTimeout: 30 * time.Second, MaxIdleConns: 64}
	}
	if len(config.AdditionalCAPEM) > 0 {
		roots, e := x509.SystemCertPool()
		if e != nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(config.AdditionalCAPEM) {
			listener.Close()
			cancel()
			return nil, fmt.Errorf("invalid upstream CA bundle")
		}
		transport = transport.Clone()
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		} else {
			transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		}
		transport.TLSClientConfig.RootCAs = roots
	}
	p := &Proxy{CAPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), config: config, ctx: ctx, cancel: cancel, transport: transport, ca: ca, key: key, token: hex.EncodeToString(secret), conns: map[net.Conn]bool{}, done: make(chan struct{})}
	p.URL = "http://baiz:" + p.token + "@" + listener.Addr().String()
	p.server = &http.Server{Handler: p, ReadHeaderTimeout: 15 * time.Second, WriteTimeout: 120 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 1 << 20, BaseContext: func(net.Listener) context.Context { return ctx }, ConnState: func(c net.Conn, state http.ConnState) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if state == http.StateNew {
			p.conns[c] = true
		}
		if state == http.StateClosed {
			delete(p.conns, c)
		}
	}}
	go p.server.Serve(listener)
	go func() {
		select {
		case <-ctx.Done():
			p.Close()
		case <-p.done:
		}
	}()
	return p, nil
}

func (p *Proxy) Close() {
	p.once.Do(func() {
		p.mu.Lock()
		p.closing = true
		p.mu.Unlock()
		p.cancel()
		p.server.Close()
		p.mu.Lock()
		conns := []net.Conn{}
		for c := range p.conns {
			conns = append(conns, c)
		}
		p.mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
		p.wg.Wait()
		p.transport.CloseIdleConnections()
		close(p.done)
	})
}

func (p *Proxy) Stats() (recorded, failures int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.recorded, p.errors
}

func (p *Proxy) save(e Exchange) bool {
	if err := p.config.Save(e); err != nil {
		p.mu.Lock()
		p.errors++
		p.mu.Unlock()
		return false
	}
	if e.State != "running" {
		p.mu.Lock()
		p.recorded++
		p.mu.Unlock()
	}
	return true
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Proxy credentials never enter an origin request or a saved exchange.
	expected := "Basic " + base64.StdEncoding.EncodeToString([]byte("baiz:"+p.token))
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Proxy-Authorization")), []byte(expected)) != 1 {
		w.Header().Set("Proxy-Authenticate", `Basic realm="Baiz task"`)
		http.Error(w, "task proxy authentication required", http.StatusProxyAuthRequired)
		return
	}
	p.mu.Lock()
	if p.closing {
		p.mu.Unlock()
		http.Error(w, "capture stopped", 503)
		return
	}
	p.wg.Add(1)
	p.mu.Unlock()
	defer p.wg.Done()
	if r.Method == http.MethodConnect {
		p.connect(w, r)
		return
	}
	p.forward(w, r)
}

func (p *Proxy) certificate(host string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	t := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: host}, NotBefore: time.Now().Add(-time.Hour), NotAfter: p.ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ip := net.ParseIP(host); ip != nil {
		t.IPAddresses = []net.IP{ip}
	} else {
		t.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, t, p.ca, &key.PublicKey, p.key)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, err
}

// tlsHandshakeFailure separates a protocol mismatch from a trust failure so the
// recorded reason points at the actual cause instead of always blaming the CA.
func tlsHandshakeFailure(err error) string {
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "application protocol"):
		return "TLS 握手失败：客户端要求 HTTP/2（gRPC）等当前通道未提供的 ALPN 协议，仅支持 HTTP/1.1"
	case strings.Contains(text, "unknown certificate") || strings.Contains(text, "bad certificate") || strings.Contains(text, "certificate unknown") || strings.Contains(text, "unknown ca"):
		return "TLS 握手失败：客户端未信任任务 CA 或存在固定证书校验（" + err.Error() + "）"
	default:
		return "TLS 握手失败：客户端可能未信任任务 CA 或存在固定证书校验（" + err.Error() + "）"
	}
}

func (p *Proxy) connect(w http.ResponseWriter, r *http.Request) {
	u := &url.URL{Scheme: "https", Host: r.Host, Path: "/"}
	if u.Hostname() == "" || u.User != nil {
		http.Error(w, "invalid CONNECT authority", 400)
		return
	}
	if p.config.Exclude != nil && p.config.Exclude(u) {
		http.Error(w, "platform endpoint excluded from target capture", 403)
		return
	}
	// No upstream connection is made for CONNECT itself. Check the full URL
	// (including scoped path) on each decrypted HTTP request before forwarding.
	cert, err := p.certificate(u.Hostname())
	if err != nil {
		http.Error(w, "certificate generation failed", 502)
		return
	}
	conn, buffered, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer func() { conn.Close(); p.mu.Lock(); delete(p.conns, conn); p.mu.Unlock() }()
	if _, err = buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err = buffered.Flush(); err != nil {
		return
	}
	tlsConn := tls.Server(&bufferedConn{Conn: conn, reader: buffered.Reader}, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}})
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	if err = tlsConn.HandshakeContext(p.ctx); err != nil {
		p.failure(r, u, tlsHandshakeFailure(err), "")
		return
	}
	conn.SetDeadline(time.Time{})
	// Let net/http handle keepalive, chunking, 100-continue and upgrades inside
	// the decrypted tunnel; the CONNECT authority remains the destination.
	observed := &observedConn{Conn: tlsConn, done: make(chan struct{})}
	inner := &http.Server{ReadHeaderTimeout: 15 * time.Second, WriteTimeout: 120 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20, BaseContext: func(net.Listener) context.Context { return p.ctx }, Handler: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		p.mu.Lock()
		if p.closing {
			p.mu.Unlock()
			http.Error(w, "capture stopped", 503)
			return
		}
		p.wg.Add(1)
		p.mu.Unlock()
		defer p.wg.Done()
		request.URL.Scheme, request.URL.Host = "https", r.Host
		p.forward(w, request)
	})}
	inner.Serve(&singleConnListener{conn: observed})
	inner.Close()
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(b []byte) (int, error) { return c.reader.Read(b) }

// Closing either side of the observed connection also releases Accept, so
// the per-CONNECT HTTP server and its parent handler finish together.
type observedConn struct {
	net.Conn
	done chan struct{}
	once sync.Once
}

func (c *observedConn) Close() error {
	var err error
	c.once.Do(func() { err = c.Conn.Close(); close(c.done) })
	return err
}

type singleConnListener struct {
	conn     *observedConn
	accepted bool
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	if !l.accepted {
		l.accepted = true
		return l.conn, nil
	}
	<-l.conn.done
	return nil, net.ErrClosed
}
func (l *singleConnListener) Close() error   { return l.conn.Close() }
func (l *singleConnListener) Addr() net.Addr { return l.conn.LocalAddr() }

type bodyRecorder struct {
	io.ReadCloser
	mu   sync.Mutex
	data []byte
	size int64
	hash hashWriter
	eof  bool
}
type hashWriter interface {
	io.Writer
	Sum([]byte) []byte
}

func recordBody(body io.ReadCloser) *bodyRecorder {
	if body == nil {
		body = http.NoBody
	}
	return &bodyRecorder{ReadCloser: body, hash: sha256.New()}
}
func (b *bodyRecorder) Read(out []byte) (int, error) {
	n, err := b.ReadCloser.Read(out)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.size += int64(n)
	if err == io.EOF {
		b.eof = true
	}
	b.hash.Write(out[:n])
	if len(b.data) < BodyLimit {
		b.data = append(b.data, out[:min(n, BodyLimit-len(b.data))]...)
	}
	return n, err
}
func (b *bodyRecorder) message(proto string, headers http.Header) Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Message{Protocol: proto, Headers: headers, Body: append([]byte{}, b.data...), Bytes: b.size, Truncated: b.size > int64(len(b.data)), SHA256: hex.EncodeToString(b.hash.Sum(nil)), ReadComplete: b.eof}
}

func headers(h http.Header) http.Header {
	out := h.Clone()
	out.Del("Proxy-Authorization")
	out.Del("Proxy-Connection")
	return out
}
func stripHop(h http.Header) {
	for _, token := range strings.Split(h.Get("Connection"), ",") {
		h.Del(strings.TrimSpace(token))
	}
	for _, key := range []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Proxy-Connection", "TE", "Trailer", "Transfer-Encoding", "Upgrade"} {
		h.Del(key)
	}
}

func (p *Proxy) failure(r *http.Request, u *url.URL, reason, protocol string) {
	raw := make([]byte, 12)
	rand.Read(raw)
	e := Exchange{ID: "flow_" + hex.EncodeToString(raw), StartedAt: localtime.Stamp(), Method: r.Method, URL: u.String(), Host: u.Host, Path: u.RequestURI(), Scheme: u.Scheme, State: "failed", Error: reason, Request: Message{Protocol: r.Proto, Headers: headers(r.Header)}, Response: Message{Protocol: protocol, Headers: http.Header{}}}
	p.save(e)
}

func (p *Proxy) forward(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	u := *r.URL
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		http.Error(w, "absolute HTTP(S) URL required", 400)
		return
	}
	if p.config.Exclude != nil && p.config.Exclude(&u) {
		http.Error(w, "platform endpoint excluded from target capture", 403)
		return
	}
	if p.config.Allow != nil && !p.config.Allow(&u) {
		p.failure(r, &u, "目标超出项目范围、联网未启用或属于平台控制面", "")
		http.Error(w, "target unavailable", 403)
		return
	}
	if p.config.GuardHTTP != nil {
		if err := p.config.GuardHTTP(r); err != nil {
			p.failure(r, &u, "platform_guard/not_executed: "+err.Error(), "")
			w.Header().Set("X-Baiz-Decision-Origin", "platform_guard")
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
	}
	raw := make([]byte, 12)
	rand.Read(raw)
	requestBody := recordBody(r.Body)
	e := Exchange{ID: "flow_" + hex.EncodeToString(raw), StartedAt: localtime.StampAt(started), Method: r.Method, URL: u.String(), Host: u.Host, Path: u.RequestURI(), Scheme: u.Scheme, State: "running", Request: Message{Protocol: r.Proto, Headers: headers(r.Header)}, Response: Message{Headers: http.Header{}}}
	e.Request.Headers.Set("Host", r.Host)
	if !p.save(e) {
		http.Error(w, "traffic storage unavailable; request not forwarded", 503)
		return
	}
	out := r.Clone(p.ctx)
	out.URL, out.RequestURI, out.Body = &u, "", requestBody
	out.Trailer = r.Trailer
	out.Header = headers(r.Header)
	stripHop(out.Header)
	if upgrade := r.Header.Get("Upgrade"); upgrade != "" {
		out.Header.Set("Upgrade", upgrade)
		out.Header.Set("Connection", "Upgrade")
	}
	response, err := p.transport.RoundTrip(out)
	defer func() {
		requestBody.Close()
		e.Request = requestBody.message(r.Proto, e.Request.Headers)
		if r.ContentLength >= 0 && e.Request.Bytes == r.ContentLength {
			e.Request.ReadComplete = true
		}
		if !e.Request.ReadComplete && e.Error == "" {
			e.Error = "请求正文未完整读取，长度和指纹仅对应已读部分"
		}
		e.Request.Trailers = r.Trailer.Clone()
		e.DurationMS = time.Since(started).Milliseconds()
		p.save(e)
	}()
	if err != nil {
		e.State, e.Error = "failed", "上游请求失败："+err.Error()
		http.Error(w, "upstream request failed", 502)
		return
	}
	defer response.Body.Close()
	e.Status, e.ContentType = response.StatusCode, response.Header.Get("Content-Type")
	responseBody := recordBody(response.Body)
	defer func() {
		e.Response = responseBody.message(response.Proto, headers(response.Header))
		e.Response.Trailers = response.Trailer.Clone()
	}()
	if response.StatusCode == http.StatusSwitchingProtocols {
		e.State, e.Error = "running", "协议已升级，仅记录 HTTP 握手；WebSocket/升级后的数据帧未捕获"
		e.Response = Message{Protocol: response.Proto, Headers: headers(response.Header), ReadComplete: true}
		if !p.save(e) {
			e.State = "failed"
			http.Error(w, "traffic storage unavailable", 503)
			return
		}
		e.State = "completed"
		if err = p.upgrade(w, response); err != nil {
			e.State, e.Error = "failed", "协议升级传输失败："+err.Error()
		}
		return
	}
	h := headers(response.Header)
	stripHop(h)
	for key, values := range h {
		w.Header()[key] = values
	}
	for key := range response.Trailer {
		w.Header().Add("Trailer", key)
	}
	w.WriteHeader(response.StatusCode)
	if _, err = io.Copy(w, responseBody); err != nil {
		e.State, e.Error = "failed", "报文传输中断："+err.Error()
	} else {
		e.State = "completed"
	}
	for key, values := range response.Trailer {
		w.Header()[key] = values
	}
}

func (p *Proxy) upgrade(w http.ResponseWriter, response *http.Response) error {
	origin, ok := response.Body.(io.ReadWriteCloser)
	if !ok {
		return fmt.Errorf("上游不支持双向流")
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		return fmt.Errorf("客户端不支持协议升级")
	}
	client, buffer, err := hijacker.Hijack()
	if err != nil {
		return err
	}
	defer func() { client.Close(); p.mu.Lock(); delete(p.conns, client); p.mu.Unlock() }()
	if _, err = fmt.Fprintf(buffer, "HTTP/1.1 101 Switching Protocols\r\n"); err != nil {
		return err
	}
	if err = response.Header.Write(buffer); err != nil {
		return err
	}
	if _, err = buffer.WriteString("\r\n"); err != nil {
		return err
	}
	if err = buffer.Flush(); err != nil {
		return err
	}
	done := make(chan struct{}, 2)
	go func() { io.Copy(origin, buffer); done <- struct{}{} }()
	go func() { io.Copy(client, origin); done <- struct{}{} }()
	received := 0
	select {
	case <-done:
		received = 1
	case <-p.ctx.Done():
	}
	client.Close()
	origin.Close()
	// Both copies must release before the task's capture is finalized.
	for received < 2 {
		<-done
		received++
	}
	return nil
}
