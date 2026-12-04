package device

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsSDKExeAndBatDiscovery(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"cmdline-tools/latest/bin/sdkmanager.bat", "cmdline-tools/latest/bin/avdmanager.bat", "platform-tools/adb.exe", "emulator/emulator.exe", "jdk/bin/java.exe"} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	m := NewManager(&memoryRegistry{}, Options{SDKRoot: root, JavaHome: filepath.Join(root, "jdk")})
	defer m.Close()
	status := m.SDKStatus()
	if !status.Ready || !status.Supported {
		t.Fatal(status)
	}
	if filepath.Ext(m.sdkTool("sdkmanager")) != ".bat" {
		t.Fatal("SDK batch entrypoint missing")
	}
}

func TestWindowsSDKEnvironmentUsesOneCanonicalValue(t *testing.T) {
	t.Setenv("Java_Home", "wrong-java")
	t.Setenv("Android_Home", "wrong-sdk")
	t.Setenv("Android_SDK_Root", "wrong-sdk-root")
	t.Setenv("Repo_OS_Override", "linux")
	root := t.TempDir()
	m := NewManager(&memoryRegistry{}, Options{SDKRoot: root, JavaHome: filepath.Join(root, "jdk")})
	defer m.Close()
	values := map[string][]string{}
	for _, entry := range m.sdkEnv() {
		key, value, _ := strings.Cut(entry, "=")
		values[strings.ToUpper(key)] = append(values[strings.ToUpper(key)], value)
	}
	for key, expected := range map[string]string{"JAVA_HOME": filepath.Join(root, "jdk"), "ANDROID_HOME": root, "ANDROID_SDK_ROOT": root} {
		if len(values[key]) != 1 || values[key][0] != expected {
			t.Fatalf("%s: %v", key, values[key])
		}
	}
	if len(values["REPO_OS_OVERRIDE"]) != 0 {
		t.Fatal("inherited OS override")
	}
}
