package host

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func ExecutableNames(goos, name string) []string {
	if goos != "windows" || filepath.Ext(name) != "" {
		return []string{name}
	}
	return []string{name + ".exe", name + ".bat", name + ".cmd", name}
}
func Executable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Ext(path), ".exe") || strings.EqualFold(filepath.Ext(path), ".com") || strings.EqualFold(filepath.Ext(path), ".bat") || strings.EqualFold(filepath.Ext(path), ".cmd")
	}
	return info.Mode()&0111 != 0
}
func FindExecutable(dir, name string) string {
	for _, candidate := range ExecutableNames(runtime.GOOS, name) {
		path := filepath.Join(dir, candidate)
		if Executable(path) {
			return path
		}
	}
	return ""
}
func LookPath(name string) (string, error) { return exec.LookPath(name) }
func SetEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		k, _, _ := strings.Cut(entry, "=")
		if runtime.GOOS == "windows" && strings.EqualFold(k, key) || runtime.GOOS != "windows" && k == key {
			continue
		}
		out = append(out, entry)
	}
	return append(out, key+"="+value)
}
func SystemEnvironment(env []string) []string {
	if runtime.GOOS != "windows" {
		return env
	}
	out := append([]string{}, env...)
	for _, name := range []string{"SystemRoot", "WINDIR", "COMSPEC", "PATHEXT", "APPDATA", "LOCALAPPDATA", "USERPROFILE", "TEMP", "TMP"} {
		found := false
		for _, entry := range out {
			k, _, _ := strings.Cut(entry, "=")
			if strings.EqualFold(k, name) {
				found = true
				break
			}
		}
		if !found {
			if value, ok := os.LookupEnv(name); ok {
				out = append(out, name+"="+value)
			}
		}
	}
	for name, value := range map[string]string{"PYTHONUTF8": "1", "PYTHONIOENCODING": "utf-8"} {
		found := false
		for _, entry := range out {
			k, _, _ := strings.Cut(entry, "=")
			if strings.EqualFold(k, name) {
				found = true
				break
			}
		}
		if !found {
			out = append(out, name+"="+value)
		}
	}
	return out
}

func SDKDefaultRoot(goos, home, localAppData string) string {
	if goos == "darwin" {
		return filepath.Join(home, "Library", "Android", "sdk")
	}
	if goos == "windows" && localAppData != "" {
		return filepath.Join(localAppData, "Android", "Sdk")
	}
	return filepath.Join(home, "Android", "Sdk")
}
func AndroidSDKRoots() []string {
	home, _ := os.UserHomeDir()
	return []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"), SDKDefaultRoot(runtime.GOOS, home, os.Getenv("LOCALAPPDATA"))}
}
