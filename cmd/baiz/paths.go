package main

import (
	"os"
	"path/filepath"
	"strings"
)

type runtimePaths struct{ Root, Data, Web string }

// Defaults follow the application, not the terminal's current directory. In
// development go run places its executable in the build cache, so use source.
func resolveRuntimePaths(cwd, executable, source, data, web string) (runtimePaths, error) {
	executable, err := filepath.Abs(executable)
	if err != nil {
		return runtimePaths{}, err
	}
	if resolved, e := filepath.EvalSymlinks(executable); e == nil {
		executable = resolved
	}
	root := applicationRoot(filepath.Dir(executable))
	if root == "" && strings.Contains(filepath.ToSlash(executable), "/go-build") {
		if filepath.IsAbs(source) {
			root = applicationRoot(filepath.Dir(source))
		}
		if root == "" {
			root = applicationRoot(cwd)
		}
	}
	if root == "" {
		root = filepath.Dir(executable)
		if filepath.Base(root) == "bin" {
			root = filepath.Dir(root)
		}
	}
	resolve := func(value, fallback string) string {
		if value == "" {
			return filepath.Join(root, fallback)
		}
		if !filepath.IsAbs(value) {
			return filepath.Join(cwd, value)
		}
		return filepath.Clean(value)
	}
	return runtimePaths{Root: root, Data: resolve(data, "work"), Web: resolve(web, filepath.Join("web", "dist"))}, nil
}

func applicationRoot(start string) string {
	for dir := filepath.Clean(start); ; dir = filepath.Dir(dir) {
		if raw, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
			fields := strings.Fields(string(raw))
			if len(fields) >= 2 && fields[0] == "module" && (strings.Trim(fields[1], "\"") == "baiz" || strings.Trim(fields[1], "\"") == "baiz2") {
				return dir
			}
		}
		if info, err := os.Stat(filepath.Join(dir, "web", "dist", "index.html")); err == nil && info.Mode().IsRegular() {
			return dir
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return ""
}
