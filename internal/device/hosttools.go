package device

import (
	"baiz/internal/host"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// hostBuildToolsVersion is the SDK build-tools package that still ships the
// complete set of APK inspection binaries (aapt, aapt2, apksigner, dexdump).
const hostBuildToolsVersion = "34.0.0"

// fallbackBuildToolsVersion is only used when a platform archive for the
// current version omits dexdump. 30.0.3 is the last release that is known to
// contain the legacy dexdump binary on every desktop host.
const fallbackBuildToolsVersion = "30.0.3"

// AndroidHostTools reports the SDK executables used by reverse engineering,
// report enrichment and APK metadata inspection.
type AndroidHostTools struct {
	BuildTools   string `json:"build_tools,omitempty"`
	CmdlineTools string `json:"cmdline_tools,omitempty"`
	Aapt         bool   `json:"aapt"`
	Aapt2        bool   `json:"aapt2"`
	Apksigner    bool   `json:"apksigner"`
	Dexdump      bool   `json:"dexdump"`
	Apkanalyzer  bool   `json:"apkanalyzer"`
}

// Complete reports whether every executable Baiz depends on is present.
func (t AndroidHostTools) Complete() bool {
	return t.Aapt && t.Aapt2 && t.Apksigner && t.Dexdump && t.Apkanalyzer
}

func (m *Manager) buildToolsVersions() []string {
	entries, err := os.ReadDir(filepath.Join(m.sdkRoot(), "build-tools"))
	if err != nil {
		return nil
	}
	versions := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			versions = append(versions, entry.Name())
		}
	}
	sort.Slice(versions, func(i, j int) bool {
		a, b := strings.Split(versions[i], "."), strings.Split(versions[j], ".")
		for k := 0; k < min(len(a), len(b)); k++ {
			x, _ := strconv.Atoi(a[k])
			y, _ := strconv.Atoi(b[k])
			if x != y {
				return x > y
			}
		}
		return versions[i] > versions[j]
	})
	return versions
}

// findBuildTool looks in every installed build-tools version, newest first.
// Mixed installations (an older version that still carries dexdump) stay
// usable instead of being hidden by the newest aapt2 directory.
func (m *Manager) findBuildTool(name string) string {
	for _, version := range m.buildToolsVersions() {
		if path := host.FindExecutable(filepath.Join(m.sdkRoot(), "build-tools", version), name); path != "" {
			return path
		}
	}
	return ""
}

func (m *Manager) cmdlineToolsDirs() []string {
	root := filepath.Join(m.sdkRoot(), "cmdline-tools")
	dirs := []string{filepath.Join(root, "latest", "bin")}
	entries, err := os.ReadDir(root)
	if err != nil {
		return dirs
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && entry.Name() != "latest" {
			names = append(names, entry.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, name := range names {
		dirs = append(dirs, filepath.Join(root, name, "bin"))
	}
	return dirs
}

func (m *Manager) HostTools() AndroidHostTools {
	out := AndroidHostTools{}
	for _, dir := range m.cmdlineToolsDirs() {
		if out.Apkanalyzer && out.CmdlineTools != "" {
			break
		}
		if path := host.FindExecutable(dir, "apkanalyzer"); path != "" {
			out.Apkanalyzer = true
			out.CmdlineTools = dir
		}
	}
	if out.CmdlineTools == "" {
		if info, err := os.Stat(filepath.Join(m.sdkRoot(), "cmdline-tools", "latest")); err == nil && info.IsDir() {
			out.CmdlineTools = filepath.Join(m.sdkRoot(), "cmdline-tools", "latest", "bin")
		}
	}
	for _, version := range m.buildToolsVersions() {
		dir := filepath.Join(m.sdkRoot(), "build-tools", version)
		if out.BuildTools == "" && host.FindExecutable(dir, "aapt2") != "" {
			out.BuildTools = dir
		}
	}
	out.Aapt = m.findBuildTool("aapt") != ""
	out.Aapt2 = m.findBuildTool("aapt2") != ""
	out.Apksigner = m.findBuildTool("apksigner") != ""
	out.Dexdump = m.findBuildTool("dexdump") != ""
	return out
}

// EnsureAndroidHostTools installs the SDK pieces Baiz needs at runtime:
// cmdline-tools (apkanalyzer) and build-tools (aapt, aapt2, apksigner,
// dexdump). It never overwrites an existing complete installation.
func (m *Manager) EnsureAndroidHostTools(ctx context.Context, progress ProgressFunc) error {
	var policyErr error
	ctx, policyErr = m.downloadContext(ctx)
	if policyErr != nil {
		return policyErr
	}

	if !m.SDKStatus().Supported {
		return failure(400, "一键安装支持 macOS ARM/Intel、Windows x64 与 Linux x86_64")
	}
	if !m.SDKStatus().Java {
		return failure(503, "未找到可用 JDK；请先安装 JDK 17 或更新版本，或配置 JAVA_HOME 后重启 Baiz")
	}
	if m.HostTools().Complete() {
		return nil
	}
	if m.sdkTool("sdkmanager") == "" {
		if err := m.installCommandTools(ctx, progress); err != nil {
			return err
		}
	}
	status := m.HostTools()
	if !status.Apkanalyzer {
		if _, err := m.sdkCommand(ctx, "sdkmanager", []string{"--sdk_root=" + m.sdkRoot(), "--channel=0", "cmdline-tools;latest"}, strings.Repeat("y\n", 100), progress, "安装 Android 命令行工具"); err != nil {
			return err
		}
		status = m.HostTools()
	}
	if !(status.Aapt && status.Aapt2 && status.Apksigner && status.Dexdump) {
		for _, version := range []string{hostBuildToolsVersion, fallbackBuildToolsVersion} {
			if _, err := m.sdkCommand(ctx, "sdkmanager", []string{"--sdk_root=" + m.sdkRoot(), "--channel=0", "build-tools;" + version}, strings.Repeat("y\n", 100), progress, "安装 Android build-tools "+version); err != nil {
				return err
			}
			status = m.HostTools()
			if status.Aapt && status.Aapt2 && status.Apksigner && status.Dexdump {
				break
			}
		}
	}
	if !m.HostTools().Complete() {
		return failure(502, "Android 工具安装命令已结束，但 aapt/aapt2/apksigner/dexdump/apkanalyzer 完整性检查未通过；请查看安装日志后重试")
	}
	return nil
}

// EnsureEmulatorEnvironment installs the SDK pieces needed to run local AVDs:
// platform-tools (ADB) and the Android Emulator package. The emulator panel
// and the settings one-click share this path so both provision the same set.
func (m *Manager) EnsureEmulatorEnvironment(parent context.Context, progress ProgressFunc) error {
	var policyErr error
	parent, policyErr = m.downloadContext(parent)
	if policyErr != nil {
		return policyErr
	}

	status := m.SDKStatus()
	if !status.Supported {
		return failure(400, "一键安装支持 macOS ARM/Intel、Windows x64 与 Linux x86_64")
	}
	if !status.Java {
		return failure(503, "未找到可用 JDK；请先安装 JDK 17 或更新版本，或配置 JAVA_HOME 后重启 Baiz")
	}
	if status.PlatformTools && status.Emulator {
		return nil
	}
	ctx, cancel := m.operationContext(parent, 45*time.Minute)
	defer cancel()
	if m.sdkTool("sdkmanager") == "" || m.sdkTool("avdmanager") == "" {
		if err := m.installCommandTools(ctx, progress); err != nil {
			return err
		}
	}
	args := []string{"--sdk_root=" + m.sdkRoot(), "--channel=0"}
	if !status.PlatformTools {
		args = append(args, "platform-tools")
	}
	if !status.Emulator {
		args = append(args, "emulator")
	}
	if _, err := m.sdkCommand(ctx, "sdkmanager", args, strings.Repeat("y\n", 100), progress, "安装 Android Emulator 与 ADB"); err != nil {
		return err
	}
	status = m.SDKStatus()
	if !status.PlatformTools || !status.Emulator {
		return failure(502, "安装命令结束，但 Android Emulator 或 ADB 完整性检查未通过；请查看安装日志")
	}
	return nil
}
