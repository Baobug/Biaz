package traffic

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestHostHTTPGuardBlocksBeforeOriginAndPreservesDecisionProvenance(t *testing.T) {
	var requests atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte("actual response"))
	}))
	defer origin.Close()
	var mu sync.Mutex
	var captured []Exchange
	p, err := Start(Config{Context: context.Background(), GuardHTTP: func(r *http.Request) error {
		if r.Method == "PATCH" {
			return errors.New("platform_guard: policy.v2 not_executed")
		}
		return nil
	}, Save: func(e Exchange) error { mu.Lock(); captured = append(captured, e); mu.Unlock(); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	proxy, _ := url.Parse(p.URL)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	request, _ := http.NewRequest("PATCH", origin.URL+"/profile", strings.NewReader("fixture"))
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != 403 || response.Header.Get("X-Baiz-Decision-Origin") != "platform_guard" || requests.Load() != 0 {
		t.Fatal("blocked request reached origin", response.StatusCode, requests.Load())
	}
	response, err = client.Get(origin.URL + "/profile")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	p.Close()
	if requests.Load() != 1 {
		t.Fatal("ordinary read blocked")
	}
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, e := range captured {
		if e.Method == "PATCH" {
			found = true
			if e.Status != 0 || !strings.Contains(e.Error, "not_executed") {
				t.Fatal("platform refusal claimed a target response", e)
			}
		}
	}
	if !found {
		t.Fatal("blocked host observation missing")
	}
}

func TestDeviceBaselineKeepsScopeButDoesNotUseActiveServerMethodGuard(t *testing.T) {
	var calls atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(204) }))
	defer origin.Close()
	relay, err := StartDevice(Config{Context: context.Background(), Allow: func(u *url.URL) bool { return u.String() == origin.URL+"/normal-business" }, GuardHTTP: func(*http.Request) error { return errors.New("active server test guard") }, Save: func(Exchange) error { return nil }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	proxy, _ := url.Parse(relay.proxy.URL)
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	request, _ := http.NewRequest("PATCH", origin.URL+"/normal-business", nil)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 204 || calls.Load() != 1 {
		t.Fatal("normal device activity was blanket-blocked", response.StatusCode)
	}
	response, err = client.Get(origin.URL + "/outside-scope")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 403 || calls.Load() != 1 {
		t.Fatal("device scope protection was bypassed")
	}
}
