package platform

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"baiz/internal/traffic"
)

type loginCredentialCollector struct {
	mu    sync.Mutex
	seen  map[[32]byte]bool
	count int
}

func loginCredentialKey(k string) bool {
	switch strings.ToLower(k) {
	case "access_token", "refresh_token", "access_key", "session", "sessionid", "session_id", "sessdata", "bili_jct", "token", "ticket", "x-bili-ticket", "authorization":
		return true
	}
	k = strings.ToLower(k)
	return strings.HasSuffix(k, "sessionid") || strings.HasSuffix(k, "session_id") || strings.HasSuffix(k, "_session") || strings.HasSuffix(k, "-session") || strings.HasSuffix(k, "-token") || k == "phpsessid" || k == "sid" || k == "jwt"
}

func (c *loginCredentialCollector) save(s *Store, t Task, runID string, x traffic.Exchange) error {
	if t.Login == nil || t.Login.Mode != "install" || t.Login.RunID != runID {
		return nil
	}
	if x.Source != "device" || x.State != "completed" || trafficPayloadKind(x) != "http_plaintext" {
		return nil
	}
	values := map[string]string{}
	put := func(name, value string) {
		if value != "" && value != "null" && value != "0" && len(value) <= 8192 {
			values[name] = value
		}
	}
	for name, vs := range x.Request.Headers {
		if loginCredentialKey(name) {
			for _, v := range vs {
				put(name, v)
			}
		}
	}
	for _, cookie := range (&http.Request{Header: x.Request.Headers}).Cookies() {
		if loginCredentialKey(cookie.Name) {
			put("Cookie:"+cookie.Name, cookie.Value)
		}
	}
	for _, cookie := range (&http.Response{Header: x.Response.Headers}).Cookies() {
		if loginCredentialKey(cookie.Name) {
			put("Set-Cookie:"+cookie.Name, cookie.Value)
		}
	}
	u, _ := url.Parse(x.URL)
	if u != nil {
		for k, vs := range u.Query() {
			if loginCredentialKey(k) {
				for _, v := range vs {
					put(k, v)
				}
			}
		}
	}
	if len(x.Response.Body) <= traffic.BodyLimit {
		var body any
		if json.Unmarshal(x.Response.Body, &body) == nil {
			var walk func(any, int)
			walk = func(v any, depth int) {
				if depth > 8 {
					return
				}
				switch v := v.(type) {
				case map[string]any:
					for k, value := range v {
						if loginCredentialKey(k) {
							if text, ok := value.(string); ok {
								put(k, text)
							}
						}
						walk(value, depth+1)
					}
				case []any:
					for i, value := range v {
						if i >= 32 {
							break
						}
						walk(value, depth+1)
					}
				}
			}
			walk(body, 0)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil {
		c.seen = map[[32]byte]bool{}
	}
	for name, value := range values {
		if c.count >= 32 {
			break
		}
		hash := sha256.Sum256([]byte(name + "\x00" + value))
		if c.seen[hash] {
			continue
		}
		host := ""
		if u != nil {
			host = u.Hostname()
		}
		item, err := s.CreateIntelRecord(IntelInput{ProjectID: t.ProjectID, TaskID: t.ID, Type: "session", Name: "人工登录观察 · " + truncateText(name, 160), Value: value, Source: "登录准备 " + runID + "；设备 " + t.DeviceSerial + "；流量 " + x.ID + "；主机 " + host, Notes: "仅在用户选择安装并人工登录时，从本任务 App 的实际流量观察；可能是登录前或临时会话，不保证身份或有效性，后续只读核实。"})
		if err != nil {
			return err
		}
		c.seen[hash] = true
		c.count++
		if err = s.transaction(func(tx *sql.Tx) error {
			current, e := get[Task](tx, "task", t.ID)
			if e != nil {
				return e
			}
			if current.Login == nil || current.Login.RunID != runID {
				return nil
			}
			current.Login.CredentialIDs = append(current.Login.CredentialIDs, item.ID)
			return save(tx, "task", current.ID, current)
		}); err != nil {
			return err
		}
	}
	return nil
}
