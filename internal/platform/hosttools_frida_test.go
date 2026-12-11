package platform

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"baiz/internal/downloads"
	"baiz/internal/host"
)

type fridaBootstrapTransport func(*http.Request) (*http.Response, error)

func (f fridaBootstrapTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFridaInstallerRespectsSelectedSourceAndFallsBack(t *testing.T) {
	for _, mode := range []downloads.Mode{downloads.Mirror, downloads.Official} {
		t.Run(string(mode), func(t *testing.T) {
			fail := false
			rt, _ := fixtureFridaInstaller(t, &fail)
			rt.store = testStore(t)
			if _, err := rt.store.SetDownloadSource(mode); err != nil {
				t.Fatal(err)
			}
			t.Setenv("UV_EXTRA_INDEX_URL", "https://inherited.test/")
			t.Setenv("UV_ASTRAL_MIRROR_URL", "https://inherited.test/")
			original := rt.hostInstallRun
			var indexes, stages []string
			rt.hostInstallRun = func(ctx context.Context, binary string, args, env []string, stage string, report func(string, int64, int64)) ([]byte, error) {
				if args[0] == "venv" || args[0] == "pip" {
					joined := strings.Join(env, "\n")
					if strings.Contains(joined, "inherited.test") {
						t.Fatal("inherited index escaped selection", env)
					}
					index := ""
					for _, value := range env {
						if strings.HasPrefix(value, "UV_DEFAULT_INDEX=") {
							index = strings.TrimPrefix(value, "UV_DEFAULT_INDEX=")
						}
					}
					indexes = append(indexes, index)
					if args[0] == "pip" && index == downloads.PyPIMirror {
						return nil, fmt.Errorf("synthetic mirror failure")
					}
				}
				return original(ctx, binary, args, env, stage, report)
			}
			if err := rt.installFridaTools(context.Background(), Toolchain{UV: "fixture-uv"}, func(stage string, _, _ int64) { stages = append(stages, stage) }); err != nil {
				t.Fatal(err)
			}
			if mode == downloads.Official {
				if len(indexes) != 2 || indexes[0] != downloads.PyPIOfficial || indexes[1] != downloads.PyPIOfficial {
					t.Fatal(indexes)
				}
			} else if len(indexes) != 3 || indexes[0] != downloads.PyPIMirror || indexes[1] != downloads.PyPIMirror || indexes[2] != downloads.PyPIOfficial || !strings.Contains(strings.Join(stages, " "), "回退官方") {
				t.Fatal(indexes, stages)
			}
		})
	}
}

func fixtureFridaInstaller(t *testing.T, fail *bool) (*RuntimeIntegration, string) {
	t.Helper()
	old := ManagedToolsRoot()
	t.Cleanup(func() { SetManagedToolsRoot(old) })
	root := filepath.Join(t.TempDir(), "中文 Frida & $HOME")
	SetManagedToolsRoot(root)
	rt := &RuntimeIntegration{}
	rt.hostInstallRun = func(ctx context.Context, _ string, args, env []string, _ string, _ func(string, int64, int64)) ([]byte, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if len(args) == 1 && args[0] == "--version" {
			return []byte("uv 0.10.0\n"), nil
		}
		bin := "bin"
		if runtime.GOOS == "windows" {
			bin = "Scripts"
		}
		if args[0] == "venv" {
			directory := filepath.Join(args[len(args)-1], bin)
			if err := os.MkdirAll(directory, 0700); err != nil {
				return nil, err
			}
			for _, name := range []string{"python", "frida", "frida-ps", "frida-trace", "frida-dexdump"} {
				if err := os.WriteFile(filepath.Join(directory, host.ExecutableNames(runtime.GOOS, name)[0]), []byte("fixture"), 0700); err != nil {
					return nil, err
				}
			}
			return nil, nil
		}
		if args[0] == "pip" && *fail {
			return nil, fmt.Errorf("synthetic package download failure")
		}
		if args[0] == "--version" {
			return []byte("17.10.0\n"), nil
		}
		if args[0] == "-c" {
			return []byte("17.10.0\n"), nil
		}
		return []byte("Frida fixture help\n"), nil
	}
	// Version probes distinguish the uv executable from the Frida executable.
	original := rt.hostInstallRun
	rt.hostInstallRun = func(ctx context.Context, binary string, args, env []string, stage string, report func(string, int64, int64)) ([]byte, error) {
		if stage == "核验 Frida CLI" {
			return []byte("17.10.0\n"), nil
		}
		return original(ctx, binary, args, env, stage, report)
	}
	return rt, root
}
func TestFridaOneClickPublishesVerifiedEnvironmentAndPreservesWorkingInstall(t *testing.T) {
	fail := false
	rt, root := fixtureFridaInstaller(t, &fail)
	progress := func(string, int64, int64) {}
	if err := rt.installFridaTools(context.Background(), Toolchain{UV: "fixture-uv"}, progress); err != nil {
		t.Fatal(err)
	}
	first := managedFridaBin()
	if !strings.HasPrefix(first, root) || host.FindExecutable(first, "frida-ps") == "" {
		t.Fatal(first)
	}
	if !strings.HasPrefix(toolSearchPath(), first+string(os.PathListSeparator)) {
		t.Fatal("agent PATH did not receive Frida")
	}
	found := false
	for _, tool := range detectCLITools("") {
		if tool.ID == "frida" {
			found = tool.Available && tool.Path == host.FindExecutable(first, "frida")
		}
	}
	if !found {
		t.Fatal("runtime toolchain does not discover managed Frida")
	}
	fail = true
	if err := rt.installFridaTools(context.Background(), Toolchain{UV: "fixture-uv"}, progress); err == nil {
		t.Fatal("failed install succeeded")
	}
	if managedFridaBin() != first {
		t.Fatal("failed install replaced working environment")
	}
	entries, err := os.ReadDir(filepath.Join(root, "frida", "envs"))
	if err != nil || len(entries) != 1 {
		t.Fatal("failed environment retained", entries, err)
	}
}
func TestFridaBootstrapUVUsesOfficialDigest(t *testing.T) {
	platform := runtime.GOOS + "/" + runtime.GOARCH
	wheel, ok := bootstrapUVWheels[platform]
	if !ok {
		t.Skipf("uv bootstrap unavailable on %s", platform)
	}
	oldRoot, oldClient := ManagedToolsRoot(), pythonDistributionClient
	t.Cleanup(func() {
		SetManagedToolsRoot(oldRoot)
		pythonDistributionClient = oldClient
		bootstrapUVWheels[platform] = wheel
	})

	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	name := host.ExecutableNames(runtime.GOOS, "uv")[0]
	entry, err := writer.Create("uv.data/scripts/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("synthetic executable")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	archive := buffer.Bytes()
	sum := sha256.Sum256(archive)
	for _, tc := range []struct {
		name    string
		mode    downloads.Mode
		corrupt bool
	}{
		{"official", downloads.Official, false},
		{"mirror", downloads.Mirror, false},
		{"digest mismatch", downloads.Official, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			SetManagedToolsRoot(t.TempDir())
			fixture := wheel
			fixture.size = int64(len(archive))
			fixture.sha256 = hex.EncodeToString(sum[:])
			if tc.corrupt {
				fixture.sha256 = strings.Repeat("0", 64)
			}
			bootstrapUVWheels[platform] = fixture
			expected := fixture.url
			if tc.mode == downloads.Mirror {
				expected = "https://mirrors.tuna.tsinghua.edu.cn/pypi/web/packages/" + strings.TrimPrefix(fixture.url, "https://files.pythonhosted.org/packages/")
			}
			requests := 0
			pythonDistributionClient = &http.Client{Transport: fridaBootstrapTransport(func(r *http.Request) (*http.Response, error) {
				requests++
				if tc.mode == downloads.Mirror && r.UserAgent() != "baiz-host-tools" {
					return nil, fmt.Errorf("missing Baiz installer user agent")
				}
				if r.Method != http.MethodGet || r.URL.String() != expected {
					return nil, fmt.Errorf("unexpected bootstrap request %s %s", r.Method, r.URL)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(archive)), Header: make(http.Header), Request: r}, nil
			})}
			rt := &RuntimeIntegration{hostInstallRun: func(context.Context, string, []string, []string, string, func(string, int64, int64)) ([]byte, error) {
				return nil, fmt.Errorf("unusable existing uv")
			}}
			ctx := downloads.WithPolicy(context.Background(), downloads.Policy{Mode: tc.mode})
			binary, err := rt.ensureFridaUV(ctx, Toolchain{UV: "missing-uv"}, func(string, int64, int64) {})
			if requests != 1 {
				t.Fatalf("bootstrap made %d requests, want only the wheel", requests)
			}
			if tc.corrupt {
				if err == nil || !strings.Contains(err.Error(), "SHA-256") || managedUV() != "" {
					t.Fatal("corrupt wheel was not rejected cleanly", binary, err)
				}
				return
			}
			if err != nil || !host.Executable(binary) || managedUV() != binary {
				t.Fatal(binary, err)
			}
			if !strings.Contains(toolSearchPath(), filepath.Dir(binary)) {
				t.Fatal("managed uv missing from Agent PATH")
			}
		})
	}
}

func TestUVWheelPlatformSelection(t *testing.T) {
	for platform, tags := range map[string][2]string{
		"windows/amd64": {"win", "_amd64.whl"},
		"darwin/amd64":  {"macosx", "_x86_64.whl"},
		"darwin/arm64":  {"macosx", "_arm64.whl"},
		"linux/amd64":   {"manylinux", "_x86_64.whl"},
	} {
		wheel, ok := bootstrapUVWheels[platform]
		if !ok {
			t.Errorf("missing uv wheel for %s", platform)
			continue
		}
		filename := path.Base(wheel.url)
		if !strings.HasPrefix(wheel.url, "https://files.pythonhosted.org/packages/") ||
			!strings.HasPrefix(filename, "uv-"+bootstrapUVVersion+"-py3-none-"+tags[0]) ||
			!strings.HasSuffix(filename, tags[1]) {
			t.Errorf("unexpected wheel for %s: %s", platform, wheel.url)
		}
		digest, err := hex.DecodeString(wheel.sha256)
		if err != nil || len(digest) != sha256.Size || wheel.size <= 0 {
			t.Errorf("invalid uv wheel size or checksum for %s", platform)
		}
	}
	if !installableHostTool("frida") {
		t.Fatal("Frida is excluded from one-click setup")
	}
}

func TestFridaOneClickCancelledSetupDoesNotPublish(t *testing.T) {
	fail := false
	rt, root := fixtureFridaInstaller(t, &fail)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := rt.installFridaTools(ctx, Toolchain{UV: "fixture-uv"}, func(string, int64, int64) {}); err == nil {
		t.Fatal("cancelled setup succeeded")
	}
	if _, err := os.Stat(filepath.Join(root, "frida", "active.json")); !os.IsNotExist(err) {
		t.Fatal("cancelled environment published", err)
	}
}

func TestFridaOneClickProbeKeepsCallerToolchainImmutable(t *testing.T) {
	fail := false
	rt, root := fixtureFridaInstaller(t, &fail)
	initial := Toolchain{Tools: []ToolStatus{{ID: "frida", Path: filepath.Join(root, "broken-frida"), Available: true}}}
	rt.toolchain = initial
	rt.hostInstallRun = func(context.Context, string, []string, []string, string, func(string, int64, int64)) ([]byte, error) {
		return nil, fmt.Errorf("synthetic missing DLL")
	}
	checked := rt.verifyExistingFrida(context.Background(), initial, func(string, int64, int64) {})
	if !initial.Tools[0].Available || checked.Tools[0].Available || !strings.Contains(checked.Tools[0].Diagnostic, "missing DLL") {
		t.Fatal("probe mutated an existing snapshot or lost the failure", initial, checked)
	}
}
func TestFridaBootstrapIgnoresUncommittedUVStage(t *testing.T) {
	old := ManagedToolsRoot()
	t.Cleanup(func() { SetManagedToolsRoot(old) })
	root := t.TempDir()
	SetManagedToolsRoot(root)
	stage := filepath.Join(root, "uv", ".baiz-install-uncommitted", "unpacked")
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, host.ExecutableNames(runtime.GOOS, "uv")[0]), []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if managedUV() != "" {
		t.Fatal("uncommitted uv exposed to tasks")
	}
}
