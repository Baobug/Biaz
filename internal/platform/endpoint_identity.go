package platform

import (
	"net"
	"net/url"
	"slices"
	"strings"
)

// Identity excludes query values, but URL retains the original request example.
// Paths are not cleaned/unescaped: /a%2Fb and /a/b may be different resources.
func normalizeEndpointInput(in EndpointInput) (EndpointInput, error) {
	in.Host = strings.TrimSpace(in.Host)
	in.Method = strings.ToUpper(strings.TrimSpace(in.Method))
	in.Scheme = strings.ToLower(strings.TrimSpace(in.Scheme))
	in.Path = strings.TrimSpace(in.Path)
	in.URL = strings.TrimSpace(in.URL)
	in.Source = strings.TrimSpace(in.Source)
	if in.Path == "" && in.URL != "" {
		if u, err := url.Parse(in.URL); err == nil {
			in.Path = u.RequestURI()
		}
	}
	if in.Path == "" {
		in.Path = "/"
	}
	if in.Source == "" {
		in.Source = "manual"
	}
	in.Title, in.Notes, in.ContentType = strings.TrimSpace(in.Title), strings.TrimSpace(in.Notes), strings.TrimSpace(in.ContentType)
	if in.Host == "" || len(in.Host) > 500 {
		return in, bad("端点 host 缺失或过长")
	}
	if in.Method == "" || len(in.Method) > 20 {
		return in, bad("端点 method 缺失或过长")
	}
	for _, c := range in.Method {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!#$%&'*+-.^_`|~", c) {
			return in, bad("端点 method 不是有效 HTTP token")
		}
	}
	if in.Scheme != "" && in.Scheme != "http" && in.Scheme != "https" {
		return in, bad("端点只接受 HTTP(S)")
	}
	if len(in.Title) > 300 || len(in.Notes) > 4000 || len(in.ContentType) > 200 {
		return in, bad("端点字段超长")
	}
	if !slices.Contains(endpointSources, in.Source) {
		return in, bad("端点来源必须是 traffic/decompile/gui/manual")
	}
	if in.StatusCode < 0 || in.StatusCode > 599 || len(in.EvidenceIDs) > 20 {
		return in, bad("端点状态码或证据数量无效")
	}
	rawPath := in.Path
	if !strings.HasPrefix(rawPath, "/") || strings.HasPrefix(rawPath, "//") || strings.ContainsAny(rawPath, "\r\n\t #") {
		return in, bad("端点 path 必须是无片段的请求路径")
	}
	path, e := url.ParseRequestURI(rawPath)
	if e != nil || path.Host != "" {
		return in, bad("端点 path 无效")
	}
	in.Path = path.EscapedPath()
	if in.Path == "" && in.URL != "" {
		if u, err := url.Parse(in.URL); err == nil {
			in.Path = u.RequestURI()
		}
	}
	if in.Path == "" {
		in.Path = "/"
	}
	var full *url.URL
	if in.URL != "" {
		full, e = url.Parse(in.URL)
		if e != nil || full.User != nil || full.Fragment != "" || full.Host == "" || (full.Scheme != "http" && full.Scheme != "https") {
			return in, bad("端点 URL 无效")
		}
		if in.Scheme != "" && in.Scheme != full.Scheme {
			return in, bad("端点 URL 与 scheme 不一致")
		}
		in.Scheme = full.Scheme
	}
	host, e := endpointHost(in.Host, in.Scheme)
	if e != nil {
		return in, e
	}
	in.Host = host
	if full != nil {
		host, e = endpointHost(full.Host, full.Scheme)
		if e != nil {
			return in, e
		}
		p := full.EscapedPath()
		if p == "" {
			p = "/"
		}
		if host != in.Host || p != in.Path {
			return in, bad("端点 URL 与 host/path 不一致")
		}
	} else if in.Scheme != "" {
		in.URL = in.Scheme + "://" + in.Host + rawPath
	}
	return in, nil
}
func endpointHost(authority, scheme string) (string, error) {
	if strings.ContainsAny(authority, "/\\?#@ \r\n\t") {
		return "", bad("端点 host 必须是主机和可选端口")
	}
	u, e := url.Parse("https://" + authority)
	if e != nil || u.Hostname() == "" {
		return "", bad("端点 host 无效")
	}
	if _, e = parseTarget("https://"+authority, false); e != nil {
		return "", bad("端点 host 无效")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	port := u.Port()
	if scheme == "https" && port == "443" || scheme == "http" && port == "80" {
		port = ""
	}
	if port != "" {
		return net.JoinHostPort(host, port), nil
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return host, nil
}
func scopedEndpoint(in EndpointInput, scope []string) (EndpointInput, error) {
	norm, e := normalizeEndpointInput(in)
	if e != nil {
		return norm, e
	}
	schemes := []string{norm.Scheme}
	if norm.Scheme == "" {
		schemes = []string{"https", "http"}
	}
	for _, scheme := range schemes {
		target := scheme + "://" + norm.Host + norm.Path
		if targetInScope(target, scope) {
			norm.Scheme = scheme
			return normalizeEndpointInput(norm)
		}
	}
	return norm, bad("端点超出项目范围：" + norm.Host + norm.Path)
}
func endpointSourceRank(source string) int {
	switch source {
	case "traffic":
		return 3
	case "gui":
		return 2
	case "decompile":
		return 1
	}
	return 0
}
