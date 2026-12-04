package platform

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

type scopeTarget struct {
	host, port, scheme, path string
	wildcard                 bool
}

func parseTarget(raw string, scope bool) (scopeTarget, error) {
	raw = strings.TrimSpace(raw)
	var t scopeTarget
	if raw == "" || strings.ContainsAny(raw, "\r\n\t ") {
		return t, fmt.Errorf("授权范围或入口不能为空且不能包含空白")
	}
	hasScheme := strings.Contains(raw, "://")
	if !hasScheme && !scope {
		return t, fmt.Errorf("任务入口必须是 HTTP(S) URL 或有效 sample:<id>")
	}
	input := raw
	if !hasScheme {
		input = "https://" + input
	}
	u, err := url.Parse(input)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Fragment != "" {
		return t, fmt.Errorf("仅支持不包含用户信息或片段的 HTTP(S) URL/主机授权范围")
	}
	if scope && u.RawQuery != "" {
		return t, fmt.Errorf("授权范围不能包含查询参数")
	}
	t.host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if strings.HasPrefix(t.host, "*.") {
		if !scope {
			return t, fmt.Errorf("任务入口不能包含通配符")
		}
		t.wildcard = true
		t.host = strings.TrimPrefix(t.host, "*.")
	}
	if strings.Contains(t.host, "*") || t.host == "" || strings.ContainsAny(t.host, "\\/%") {
		return t, fmt.Errorf("授权主机无效")
	}
	if net.ParseIP(t.host) == nil {
		for _, label := range strings.Split(t.host, ".") {
			if label == "" || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
				return t, fmt.Errorf("授权主机无效")
			}
			for _, c := range label {
				if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
					return t, fmt.Errorf("授权主机无效")
				}
			}
		}
	}
	t.port = u.Port()
	if t.port != "" {
		if _, e := net.LookupPort("tcp", t.port); e != nil {
			return t, fmt.Errorf("端口无效")
		}
	}
	if hasScheme {
		t.scheme = u.Scheme
	}
	// Reject encoded path separators and dot segments rather than silently broaden scope.
	decoded, e := url.PathUnescape(u.EscapedPath())
	if e != nil {
		return t, fmt.Errorf("路径无效")
	}
	if strings.ContainsAny(decoded, "\\") || strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") || strings.Contains(strings.ToLower(u.EscapedPath()), "%5c") {
		return t, fmt.Errorf("路径包含歧义编码")
	}
	for _, p := range strings.Split(decoded, "/") {
		if p == "." || p == ".." {
			return t, fmt.Errorf("路径不能包含相对段")
		}
	}
	t.path = strings.TrimSuffix(decoded, "/")
	return t, nil
}
func targetInScope(raw string, scopes []string) bool {
	target, err := parseTarget(raw, false)
	if err != nil {
		return false
	}
	if len(scopes) == 0 {
		return true
	}
	for _, rawScope := range scopes {
		s, e := parseTarget(rawScope, true)
		if e != nil {
			continue
		}
		hostMatch := target.host == s.host
		if s.wildcard {
			hostMatch = target.host != s.host && strings.HasSuffix(target.host, "."+s.host)
		}
		if !hostMatch || (s.scheme != "" && target.scheme != s.scheme) {
			continue
		}
		effectivePort := target.port
		if effectivePort == "" {
			if target.scheme == "https" {
				effectivePort = "443"
			} else {
				effectivePort = "80"
			}
		}
		if s.port != "" && effectivePort != s.port {
			continue
		}
		if s.scheme != "" && s.port == "" {
			expected := "443"
			if s.scheme == "http" {
				expected = "80"
			}
			if effectivePort != expected {
				continue
			}
		}
		if s.path != "" && target.path != s.path && !strings.HasPrefix(target.path, s.path+"/") {
			continue
		}
		return true
	}
	return false
}
