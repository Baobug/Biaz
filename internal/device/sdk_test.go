package device

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"baiz/internal/host"
)

// sdkBinaryName strips a platform executable suffix so fixtures can compare
// the tool name on every OS.
func sdkBinaryName(binary string) string {
	base := filepath.Base(binary)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func sdkFixtureFile(root, dir, name string) string {
	return filepath.Join(root, filepath.FromSlash(dir), host.ExecutableNames(runtime.GOOS, name)[0])
}

type fakeSDK struct {
	mu               sync.Mutex
	root             string
	names            map[string]bool
	running, offline bool
	calls            [][]string
	block            chan struct{}
}

func (f *fakeSDK) Run(_ context.Context, binary string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sdkBinaryName(binary) == "emulator" {
		var names []string
		for n := range f.names {
			names = append(names, n)
		}
		return []byte(strings.Join(names, "\n")), nil
	}
	if len(args) > 0 && args[0] == "devices" {
		if f.offline {
			return []byte("emulator-5554 offline"), nil
		}
		if f.running {
			return []byte("emulator-5554 device"), nil
		}
		return []byte("List of devices attached"), nil
	}
	return []byte("old"), nil
}
func (f *fakeSDK) RunSDK(ctx context.Context, binary string, args, env []string, input string, out io.Writer) error {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string{sdkBinaryName(binary)}, args...))
	block := f.block
	f.mu.Unlock()
	if block != nil {
		close(block)
		<-ctx.Done()
		return ctx.Err()
	}
	if sdkBinaryName(binary) == "sdkmanager" {
		for _, arg := range args {
			if arg == "--list" {
				io.WriteString(out, "Available Packages:\n system-images;android-35;google_apis;arm64-v8a | 2 | ARM image\n system-images;android-35;google_apis;x86_64 | 2 | Intel image\n")
				return nil
			}
		}
		for _, arg := range args {
			if arg == "emulator" || arg == "platform-tools" {
				name := "emulator"
				if arg == "platform-tools" {
					name = "adb"
				}
				writeSDKFile(f.root, filepath.Join(arg, host.ExecutableNames(runtime.GOOS, name)[0]), "tool")
			} else if imagePattern.MatchString(arg) {
				writeImage(f.root, arg)
			}
		}
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if args[0] == "create" {
		f.names[args[3]] = true
	}
	if args[0] == "delete" {
		delete(f.names, args[3])
	}
	if args[0] == "move" {
		delete(f.names, args[3])
		f.names[args[5]] = true
	}
	return nil
}
func writeSDKFile(root, path, body string) {
	p := filepath.Join(root, path)
	_ = os.MkdirAll(filepath.Dir(p), 0755)
	_ = os.WriteFile(p, []byte(body), 0755)
}
func writeImage(root, id string) {
	p := strings.ReplaceAll(id, ";", string(os.PathSeparator))
	writeSDKFile(root, filepath.Join(p, "source.properties"), "Pkg.Revision=1\nPkg.Desc=Test image\n")
	writeSDKFile(root, filepath.Join(p, "system.img"), "synthetic")
	writeSDKFile(root, filepath.Join(p, "package.xml"), "<repository/>")
}
func sdkSetup(t *testing.T) (*Manager, *fakeSDK, string) {
	t.Helper()
	root := t.TempDir()
	for _, fixture := range [][2]string{
		{"cmdline-tools/latest/bin", "sdkmanager"},
		{"cmdline-tools/latest/bin", "avdmanager"},
		{"platform-tools", "adb"},
		{"emulator", "emulator"},
		{"jdk/bin", "java"},
	} {
		writeSDKFile(root, sdkFixtureFile("", fixture[0], fixture[1]), "fake executable")
	}
	f := &fakeSDK{root: root, names: map[string]bool{"old": true}}
	m := NewManager(&memoryRegistry{}, Options{SDKRoot: root, JavaHome: filepath.Join(root, "jdk"), Runner: f, SDKRunner: f})
	t.Cleanup(func() { m.Close() })
	return m, f, root
}
func TestSDKImageInventoryAndMutations(t *testing.T) {
	m, f, root := sdkSetup(t)
	ctx := context.Background()
	id := "system-images;android-35;google_apis;" + m.SDKStatus().ABI
	writeImage(root, id)
	images, e := m.Images(ctx, true)
	if e != nil || len(images) != 2 {
		t.Fatal(images, e)
	}
	if !images[0].Installed || !images[0].Compatible {
		t.Fatal(images)
	}
	for _, op := range []SDKOperation{{Action: "create", Name: "new", Image: id}, {Action: "rename", Name: "new", NewName: "renamed"}, {Action: "delete", Name: "renamed"}} {
		if e = m.RunSDKOperation(ctx, op, nil); e != nil {
			t.Fatal(op, e)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.names) != 1 || !f.names["old"] {
		t.Fatal(f.names)
	}
	for _, call := range f.calls {
		if strings.Contains(strings.Join(call, " "), "--force") {
			t.Fatal("AVD overwrite enabled", call)
		}
	}
}
func TestSDKRejectsInvalidAndRunningAVDChanges(t *testing.T) {
	m, f, _ := sdkSetup(t)
	ctx := context.Background()
	for _, op := range []SDKOperation{{Action: "create", Name: "../escape", Image: "x"}, {Action: "rename", Name: "old", NewName: "-bad"}, {Action: "install_tools"}, {Action: "install_image", Image: "emulator", AcceptLicenses: true}} {
		if e := m.RunSDKOperation(ctx, op, nil); errorStatus(e) != 400 {
			t.Fatal(op, e)
		}
	}
	if e := m.RunSDKOperation(ctx, SDKOperation{Action: "create", Name: "old", Image: "system-images;android-35;google_apis;arm64-v8a"}, nil); errorStatus(e) != 409 {
		t.Fatal(e)
	}
	for _, offline := range []bool{false, true} {
		f.mu.Lock()
		f.running = true
		f.offline = offline
		f.mu.Unlock()
		if e := m.RunSDKOperation(ctx, SDKOperation{Action: "delete", Name: "old"}, nil); errorStatus(e) != 409 {
			t.Fatal(e)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 0 {
		t.Fatal("rejected operation invoked sdk tool", f.calls)
	}
}
func TestSDKInstallOnlyMissingToolsAndVerifyImage(t *testing.T) {
	m, f, root := sdkSetup(t)
	ctx := context.Background()
	if e := m.RunSDKOperation(ctx, SDKOperation{Action: "install_tools", AcceptLicenses: true}, nil); e != nil {
		t.Fatal(e)
	}
	if len(f.calls) != 0 {
		t.Fatal("existing tools updated implicitly", f.calls)
	}
	_ = os.Remove(sdkFixtureFile(root, "emulator", "emulator"))
	if e := m.RunSDKOperation(ctx, SDKOperation{Action: "install_tools", AcceptLicenses: true}, nil); e != nil {
		t.Fatal(e)
	}
	if len(f.calls) != 1 || strings.Join(f.calls[0][3:], " ") != "emulator" {
		t.Fatal(f.calls)
	}
	id := "system-images;android-35;google_apis;" + m.SDKStatus().ABI
	if e := m.RunSDKOperation(ctx, SDKOperation{Action: "install_image", Image: id, AcceptLicenses: true}, nil); e != nil {
		t.Fatal(e)
	}
	if _, ok := m.installedImages()[id]; !ok {
		t.Fatal("image did not install")
	}
}
func TestEnsureEmulatorEnvironmentInstallsMissingPieces(t *testing.T) {
	m, f, root := sdkSetup(t)
	_ = os.Remove(sdkFixtureFile(root, "platform-tools", "adb"))
	_ = os.Remove(sdkFixtureFile(root, "emulator", "emulator"))
	if err := m.EnsureEmulatorEnvironment(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	status := m.SDKStatus()
	if !status.PlatformTools || !status.Emulator {
		t.Fatalf("environment still incomplete: %+v", status)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 1 {
		t.Fatalf("calls = %v", f.calls)
	}
	joined := strings.Join(f.calls[0], " ")
	if !strings.Contains(joined, "platform-tools") || !strings.Contains(joined, "emulator") {
		t.Fatalf("missing packages requested: %v", f.calls[0])
	}
}

func TestEnsureEmulatorEnvironmentSkipsInstalledPieces(t *testing.T) {
	m, f, root := sdkSetup(t)
	_ = os.Remove(sdkFixtureFile(root, "platform-tools", "adb"))
	if err := m.EnsureEmulatorEnvironment(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	joined := strings.Join(f.calls[0], " ")
	if len(f.calls) != 1 || !strings.Contains(joined, "platform-tools") || strings.Contains(joined, " emulator") {
		t.Fatalf("unexpected packages: %v", f.calls)
	}
}

// TestExecSDKRunnerTreatsSuccessWithLingeringPipeAsSuccess reproduces the
// sdkmanager shim behavior where a child inherits stdout/stderr, outlives the
// command, and makes os/exec report ErrWaitDelay for an exit status of 0.
func TestExecSDKRunnerTreatsSuccessWithLingeringPipeAsSuccess(t *testing.T) {
	dir := t.TempDir()
	var script string
	var body string
	if runtime.GOOS == "windows" {
		script = filepath.Join(dir, "sdkmanager-shim.bat")
		body = "@echo off\r\nstart /b \"\" cmd /c \"ping -n 6 127.0.0.1 >nul\"\r\nexit /b 0\r\n"
	} else {
		script = filepath.Join(dir, "sdkmanager-shim")
		body = "#!/bin/sh\nsleep 4 &\nexit 0\n"
	}
	if err := os.WriteFile(script, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := (ExecSDKRunner{}).RunSDK(context.Background(), script, nil, os.Environ(), "", &out); err != nil {
		t.Fatalf("successful command with lingering output pipe reported as failure: %v", err)
	}
}

func TestCommandArchiveArchitectureAndStableSelection(t *testing.T) {
	data := []byte(`<repository><remotePackage path="cmdline-tools;latest"><channelRef ref="channel-0"/><archives><archive><host-os>macosx</host-os><host-arch>x64</host-arch><complete><size>100</size><url>intel.zip</url><checksum type="sha1">a</checksum></complete></archive><archive><host-os>macosx</host-os><host-arch>aarch64</host-arch><complete><size>100</size><url>arm.zip</url><checksum type="sha1">b</checksum></complete></archive></archives></remotePackage></repository>`)
	a, e := commandArchive(data, "darwin", "arm64")
	if e != nil || a.Complete.URL != "arm.zip" {
		t.Fatal(a, e)
	}
	if _, e = commandArchive(data, "linux", "arm64"); e == nil {
		t.Fatal("unsupported archive selected")
	}
	var repo sdkRepository
	if e = xml.Unmarshal(data, &repo); e != nil {
		t.Fatal(e)
	}
	for _, u := range []string{"https://evil.test/android/repository/x.zip", "https://dl.google.com.evil.test/android/repository/x.zip", "http://dl.google.com/android/repository/x.zip"} {
		if officialSDKURL(u) {
			t.Fatal(u)
		}
	}
}
func TestExtractCommandToolsRejectsTraversalAndSymlink(t *testing.T) {
	for _, name := range []string{"cmdline-tools/../../escape", "cmdline-tools/bin/link", "other/bin/sdkmanager"} {
		t.Run(strings.ReplaceAll(name, "/", "_"), func(t *testing.T) {
			root := t.TempDir()
			archive := filepath.Join(root, "tools.zip")
			file, _ := os.Create(archive)
			w := zip.NewWriter(file)
			h := &zip.FileHeader{Name: name}
			h.SetMode(0644)
			if strings.HasSuffix(name, "link") {
				h.SetMode(os.ModeSymlink | 0777)
			}
			f, _ := w.CreateHeader(h)
			_, _ = f.Write([]byte("fake"))
			_ = w.Close()
			_ = file.Close()
			if e := extractCommandTools(context.Background(), archive, filepath.Join(root, "out")); e == nil {
				t.Fatal("unsafe entry extracted")
			}
		})
	}
}
func TestSDKImageArchitectureTracksHost(t *testing.T) {
	m, _, _ := sdkSetup(t)
	want := "x86_64"
	if runtime.GOARCH == "arm64" {
		want = "arm64-v8a"
	}
	if m.SDKStatus().ABI != want {
		t.Fatal(m.SDKStatus())
	}
}
