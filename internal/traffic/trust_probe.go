package traffic

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"
)

// TrustProbe is a loopback-only TLS origin. It never forwards or records target data.
type TrustProbe struct {
	mu     sync.Mutex
	Port   int
	Nonce  string
	server *http.Server
}

func (d *DeviceRelay) StartTrustProbe() (*TrustProbe, error) {
	cert, e := d.proxy.certificate("127.0.0.1")
	if e != nil {
		return nil, e
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	nonce := make([]byte, 16)
	if _, e = rand.Read(nonce); e != nil {
		listener.Close()
		return nil, e
	}
	p := &TrustProbe{Port: listener.Addr().(*net.TCPAddr).Port, Nonce: hex.EncodeToString(nonce)}
	p.server = &http.Server{ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8192, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		nonce := p.Nonce
		p.mu.Unlock()
		if r.URL.Path != "/baiz-trust/"+nonce {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Connection", "close")
		fmt.Fprint(w, nonce)
	})}
	go p.server.Serve(tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}))
	return p, nil
}
func (p *TrustProbe) Close() {
	if p != nil {
		p.server.Close()
	}
}

func (p *TrustProbe) NewChallenge() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Nonce = hex.EncodeToString(b)
	return p.Nonce
}
