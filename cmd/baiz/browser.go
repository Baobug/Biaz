package main

import (
	"baiz/internal/host"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"
)

func workbenchURL(addr string) (string, error) {
	hostname, port, e := net.SplitHostPort(addr)
	if e != nil {
		return "", e
	}
	if hostname == "" || hostname == "0.0.0.0" {
		hostname = "127.0.0.1"
	}
	if hostname == "::" {
		hostname = "::1"
	}
	if hostname != "localhost" {
		ip := net.ParseIP(hostname)
		if ip == nil || !ip.IsLoopback() {
			return "", fmt.Errorf("仅支持本机 Web 地址")
		}
	}
	return "http://" + net.JoinHostPort(hostname, port), nil
}
func existingWorkbench(addr, data string) bool {
	url, e := workbenchURL(addr)
	if e != nil {
		return false
	}
	client := &http.Client{Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, e := client.Get(url + "/healthz")
	if e != nil {
		return false
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return false
	}
	var value struct {
		Status, Application string
		DataID              string `json:"data_id"`
	}
	if json.NewDecoder(response.Body).Decode(&value) != nil {
		return false
	}
	return value.Status == "ok" && value.Application == "baiz" && value.DataID == host.DataIdentity(data)
}
func openWorkbench(addr string) error {
	url, e := workbenchURL(addr)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return host.OpenExternal(ctx, url)
}
