package traffic

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHTTPAndHTTPSExchanges(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(fmt.Sprint(secure), func(t *testing.T) {
			originHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Proxy-Authorization") != "" {
					t.Error("proxy authentication reached origin")
				}
				raw, _ := io.ReadAll(r.Body)
				if string(raw) != "request-secret" || r.Header.Get("Authorization") != "Bearer target-secret" {
					t.Error("request changed")
				}
				w.Header().Add("Set-Cookie", "one=1")
				w.Header().Add("Set-Cookie", "two=2")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(201)
				io.WriteString(w, `{"token":"response-secret"}`)
			})
			origin := httptest.NewUnstartedServer(originHandler)
			if secure {
				origin.StartTLS()
			} else {
				origin.Start()
			}
			defer origin.Close()
			var mu sync.Mutex
			exchanges := map[string]Exchange{}
			transport := &http.Transport{Proxy: nil, DisableCompression: true}
			if secure {
				roots := x509.NewCertPool()
				roots.AddCert(origin.Certificate())
				transport.TLSClientConfig = &tls.Config{RootCAs: roots}
			}
			p, err := Start(Config{Context: context.Background(), Transport: transport, Allow: func(u *url.URL) bool { return u.Path == "/api/item" }, Save: func(e Exchange) error { mu.Lock(); defer mu.Unlock(); exchanges[e.ID] = e; return nil }})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			proxyURL, _ := url.Parse(p.URL)
			roots := x509.NewCertPool()
			roots.AppendCertsFromPEM(p.CAPEM)
			clientTransport := &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSClientConfig: &tls.Config{RootCAs: roots}}
			defer clientTransport.CloseIdleConnections()
			client := &http.Client{Transport: clientTransport, Timeout: 3 * time.Second}
			request, _ := http.NewRequest("POST", origin.URL+"/api/item?value=raw%20value", strings.NewReader("request-secret"))
			request.Header.Set("Authorization", "Bearer target-secret")
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(response.Body)
			response.Body.Close()
			if response.StatusCode != 201 || !strings.Contains(string(raw), "response-secret") {
				t.Fatal(response.StatusCode, string(raw))
			}
			p.Close()
			mu.Lock()
			defer mu.Unlock()
			if len(exchanges) != 1 {
				t.Fatalf("%d exchanges", len(exchanges))
			}
			for _, e := range exchanges {
				if e.State != "completed" || string(e.Request.Body) != "request-secret" || string(e.Response.Body) != string(raw) || len(e.Response.Headers.Values("Set-Cookie")) != 2 || e.Request.Headers.Get("Proxy-Authorization") != "" || e.Request.Headers.Get("Authorization") != "Bearer target-secret" || e.Path != "/api/item?value=raw%20value" {
					t.Fatalf("bad exchange: %+v", e)
				}
			}
		})
	}
}

func TestCurlUsesRunProxyAndScopedCA(t *testing.T) {
	binary, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl unavailable")
	}
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "synthetic TLS traffic") }))
	defer origin.Close()
	roots := x509.NewCertPool()
	roots.AddCert(origin.Certificate())
	var mu sync.Mutex
	var captured Exchange
	p, err := Start(Config{Context: context.Background(), Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}, Save: func(e Exchange) error { mu.Lock(); captured = e; mu.Unlock(); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ca := filepath.Join(t.TempDir(), "task-ca.pem")
	if err = os.WriteFile(ca, p.CAPEM, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--silent", "--show-error", "--fail", "--max-time", "3"}
	if runtime.GOOS == "windows" {
		// Windows' Schannel curl ignores CURL_CA_BUNDLE. An explicit CA
		// preserves certificate verification without changing the OS store.
		args = append(args, "--cacert", ca, "--ssl-revoke-best-effort")
	}
	args = append(args, origin.URL+"/curl")
	cmd := exec.Command(binary, args...)
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if !strings.Contains(strings.ToLower(key), "proxy") && key != "CURL_CA_BUNDLE" && key != "SSL_CERT_FILE" {
			cmd.Env = append(cmd.Env, item)
		}
	}
	cmd.Env = append(cmd.Env, "https_proxy="+p.URL, "http_proxy="+p.URL, "no_proxy=", "NO_PROXY=", "CURL_CA_BUNDLE="+ca)
	raw, err := cmd.CombinedOutput()
	if err != nil || string(raw) != "synthetic TLS traffic" {
		t.Fatal(err, string(raw))
	}
	p.Close()
	mu.Lock()
	defer mu.Unlock()
	if captured.State != "completed" || captured.Path != "/curl" || captured.Scheme != "https" {
		t.Fatal(captured.State, captured.Path)
	}
}

func TestTLSFailureAndUpgradeCoverageAreVisible(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "test") }))
	defer origin.Close()
	var mu sync.Mutex
	exchanges := map[string]Exchange{}
	p, err := Start(Config{Context: context.Background(), Save: func(e Exchange) error { mu.Lock(); defer mu.Unlock(); exchanges[e.ID] = e; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	u, _ := url.Parse(p.URL)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}, Timeout: 3 * time.Second}
	if response, err := client.Get(origin.URL); err == nil {
		response.Body.Close()
		t.Fatal("untrusted task CA unexpectedly accepted")
	}
	p.Close()
	mu.Lock()
	if len(exchanges) != 1 {
		t.Fatal(len(exchanges))
	}
	for _, e := range exchanges {
		if e.State != "failed" || !strings.Contains(e.Error, "TLS") {
			t.Fatal(e.Error)
		}
	}
	mu.Unlock()
	upgraded := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "websocket" {
			t.Error("upgrade stripped")
		}
		conn, buf, e := w.(http.Hijacker).Hijack()
		if e != nil {
			return
		}
		defer conn.Close()
		buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		buf.Flush()
		value := make([]byte, 4)
		if _, e = io.ReadFull(buf, value); e == nil {
			buf.WriteString("pong")
			buf.Flush()
		}
	}))
	defer upgraded.Close()
	var captured Exchange
	p, err = Start(Config{Context: context.Background(), Save: func(e Exchange) error { mu.Lock(); captured = e; mu.Unlock(); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	u, _ = url.Parse(p.URL)
	client = &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}, Timeout: 3 * time.Second}
	request, _ := http.NewRequest("GET", upgraded.URL, nil)
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Upgrade", "websocket")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	response, err := client.Transport.RoundTrip(request.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	body, ok := response.Body.(io.ReadWriteCloser)
	if !ok {
		t.Fatal("upgrade not passed through")
	}
	if _, err = body.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	value := make([]byte, 4)
	if _, err = io.ReadFull(body, value); err != nil || string(value) != "pong" {
		t.Fatal(err, string(value))
	}
	body.Close()
	p.Close()
	mu.Lock()
	defer mu.Unlock()
	if captured.Status != 101 || !strings.Contains(captured.Error, "数据帧未捕获") {
		t.Fatal("upgrade coverage missing", captured.Status, captured.Error)
	}
}

func TestTLSHandshakeFailureReasonsNameTheRealCause(t *testing.T) {
	h2 := tlsHandshakeFailure(errors.New(`tls: client requested unsupported application protocols (["h2"])`))
	if !strings.Contains(h2, "HTTP/2") || strings.Contains(h2, "未信任任务 CA") {
		t.Fatal(h2)
	}
	trust := tlsHandshakeFailure(errors.New("remote error: tls: unknown certificate authority"))
	if !strings.Contains(trust, "固定证书校验") || !strings.Contains(trust, "unknown certificate authority") {
		t.Fatal(trust)
	}
	other := tlsHandshakeFailure(errors.New("EOF"))
	if !strings.Contains(other, "TLS 握手失败") || !strings.Contains(other, "EOF") {
		t.Fatal(other)
	}
}

func TestCaptureLimitsFailuresAndAuthorization(t *testing.T) {
	var hits atomic.Int32
	body := strings.Repeat("x", BodyLimit+500)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); io.WriteString(w, body) }))
	defer origin.Close()
	var mu sync.Mutex
	exchanges := map[string]Exchange{}
	p, err := Start(Config{Context: context.Background(), Allow: func(u *url.URL) bool { return u.Path != "/blocked" }, Save: func(e Exchange) error { mu.Lock(); defer mu.Unlock(); exchanges[e.ID] = e; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	proxyURL, _ := url.Parse(p.URL)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}, Timeout: 5 * time.Second}
	response, err := client.Get(origin.URL + "/large")
	if err != nil {
		t.Fatal(err)
	}
	received, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if string(received) != body {
		t.Fatal("origin body was truncated during forwarding")
	}
	response, err = client.Get(origin.URL + "/blocked")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 403 || hits.Load() != 1 {
		t.Fatal("blocked target reached")
	}
	unauth := *proxyURL
	unauth.User = nil
	response, err = (&http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(&unauth)}}).Get(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 407 || hits.Load() != 1 {
		t.Fatal("proxy not isolated")
	}
	p.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(exchanges) != 2 {
		t.Fatal(len(exchanges))
	}
	for _, e := range exchanges {
		if e.Path == "/large" && (len(e.Response.Body) != BodyLimit || !e.Response.Truncated || e.Response.Bytes != int64(len(body)) || e.Response.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(body)))) {
			t.Fatal("incorrect body coverage", len(e.Response.Body), e.Response.Bytes)
		}
	}
}

func TestStorageFailureBlocksForwardAndCancellationClosesRequests(t *testing.T) {
	var hits atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); <-r.Context().Done() }))
	defer origin.Close()
	p, err := Start(Config{Context: context.Background(), Save: func(Exchange) error { return fmt.Errorf("synthetic disk failure") }})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(p.URL)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}, Timeout: 3 * time.Second}
	r, err := client.Get(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 503 || hits.Load() != 0 {
		t.Fatal("forwarded without storage")
	}
	p.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err = Start(Config{Context: ctx, Save: func(Exchange) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	u, _ = url.Parse(p.URL)
	client = &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}, Timeout: 3 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		r, e := client.Get(origin.URL)
		if e == nil {
			r.Body.Close()
		}
	}()
	deadline := time.Now().Add(time.Second)
	for hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	p.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("in-flight request survived cancellation")
	}
}
