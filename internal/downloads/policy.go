// Package downloads scopes Baiz-managed installation sources to one operation.
// It never rewrites application traffic, model URLs or arbitrary user URLs.
package downloads

import (
	"context"
	"net/url"
	"strings"
)

type Mode string

const (
	Mirror          Mode = "mirror"
	Official        Mode = "official"
	AndroidOfficial      = "https://dl.google.com/android/repository/"
	AndroidMirror        = "https://mirrors.huaweicloud.com/android/repository/"
	PyPIOfficial         = "https://pypi.org/simple/"
	PyPIMirror           = "https://mirrors.tuna.tsinghua.edu.cn/pypi/web/simple/"
	PythonOfficial       = "https://github.com/astral-sh/python-build-standalone/releases/download"
)

type Policy struct{ Mode Mode }
type contextKey struct{}
type reporterKey struct{}

func WithReporter(ctx context.Context, report func(string, int64, int64)) context.Context {
	return context.WithValue(ctx, reporterKey{}, report)
}

func Report(ctx context.Context, stage string) {
	if report, ok := ctx.Value(reporterKey{}).(func(string, int64, int64)); ok && report != nil {
		report(stage, 0, 0)
	}
}

func Valid(mode Mode) bool { return mode == Mirror || mode == Official }
func WithPolicy(ctx context.Context, p Policy) context.Context {
	return context.WithValue(ctx, contextKey{}, p)
}
func FromContext(ctx context.Context) (Policy, bool) {
	p, ok := ctx.Value(contextKey{}).(Policy)
	return p, ok
}

// Candidates accepts only known vendor artifacts. Metadata stays authoritative
// at its original URL; unsupported resources also retain their origin.
func (p Policy) Candidates(address string) []string {
	if p.Mode != Mirror {
		return []string{address}
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return []string{address}
	}
	switch {
	case strings.HasPrefix(address, AndroidOfficial):
		return []string{AndroidMirror + strings.TrimPrefix(address, AndroidOfficial), address}
	case u.Host == "files.pythonhosted.org" && strings.HasPrefix(u.Path, "/packages/"):
		return []string{"https://mirrors.tuna.tsinghua.edu.cn/pypi/web" + u.EscapedPath(), address}
	}
	return []string{address}
}

func AllowedArtifactURL(ctx context.Context, u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	p, ok := FromContext(ctx)
	if !ok || p.Mode != Mirror {
		return false
	}
	return u.Host == "mirrors.tuna.tsinghua.edu.cn" && strings.HasPrefix(u.Path, "/pypi/web/packages/") ||
		u.Host == "mirrors.huaweicloud.com" && strings.HasPrefix(u.Path, "/android/repository/")
}

// PythonEnv affects only a managed installer subprocess, never the user's
// global pip/uv configuration. Explicit selection overrides inherited indexes.
func (p Policy) PythonEnv(base []string, githubMirror string) []string {
	env := make([]string, 0, len(base)+6)
	for _, value := range base {
		key, _, _ := strings.Cut(value, "=")
		key = strings.ToUpper(key)
		if strings.HasPrefix(key, "UV_") || strings.HasPrefix(key, "PIP_") {
			continue
		}
		env = append(env, value)
	}
	index, python := PyPIOfficial, PythonOfficial
	if p.Mode == Mirror {
		index = PyPIMirror
		if githubMirror != "" {
			python = githubMirror + PythonOfficial
		}
	}
	return append(env, "UV_NO_CONFIG=true", "UV_DEFAULT_INDEX="+index, "UV_INDEX_URL="+index,
		"UV_PYTHON_INSTALL_MIRROR="+python, "UV_PYTHON_DOWNLOADS=automatic")
}
