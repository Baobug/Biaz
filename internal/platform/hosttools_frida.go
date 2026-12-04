package platform

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"baiz/internal/downloads"
	"baiz/internal/host"
)

var pythonDistributionClient = &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if len(via) > 5 || !(officialPythonDistributionURL(r.URL) || downloads.AllowedArtifactURL(r.Context(), r.URL)) {
		return fmt.Errorf("Python 工具下载重定向无效")
	}
	return nil
}}

func officialPythonDistributionURL(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && u.Port() == "" && (u.Hostname() == "pypi.org" || u.Hostname() == "files.pythonhosted.org")
}

func managedUV() string {
	if ManagedToolsRoot() == "" {
		return ""
	}
	return findManagedUV()
}
func managedFridaBin() string {
	if ManagedToolsRoot() == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(ManagedToolsRoot(), "frida", "active.json"))
	if err != nil {
		return ""
	}
	var state struct {
		Environment string `json:"environment"`
	}
	if json.Unmarshal(raw, &state) != nil || !strings.HasPrefix(state.Environment, "frida-") || filepath.Base(state.Environment) != state.Environment || strings.ContainsAny(state.Environment, "/\\:") {
		return ""
	}
	bin := "bin"
	if runtime.GOOS == "windows" {
		bin = "Scripts"
	}
	return filepath.Join(ManagedToolsRoot(), "frida", "envs", state.Environment, bin)
}

func uvWheelMatches(name, goos, arch string) bool {
	if !strings.HasPrefix(name, "uv-") || !strings.HasSuffix(name, ".whl") {
		return false
	}
	switch goos {
	case "windows":
		return arch == "amd64" && strings.HasSuffix(name, "-win_amd64.whl")
	case "darwin":
		return strings.Contains(name, "-macosx_") && (strings.HasSuffix(name, "_universal2.whl") || arch == "arm64" && strings.HasSuffix(name, "_arm64.whl") || arch == "amd64" && strings.HasSuffix(name, "_x86_64.whl"))
	case "linux":
		return arch == "amd64" && strings.Contains(name, "-manylinux_") && strings.HasSuffix(name, "_x86_64.whl")
	}
	return false
}

func pythonDistributionGet(ctx context.Context, address string) (*http.Response, error) {
	u, err := url.Parse(address)
	if err != nil || !officialPythonDistributionURL(u) {
		return nil, fmt.Errorf("无效的 Python 官方下载地址")
	}
	request, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, err
	}
	response, err := pythonDistributionClient.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != 200 {
		response.Body.Close()
		return nil, fmt.Errorf("Python 官方下载服务 HTTP %d", response.StatusCode)
	}
	return response, nil
}

func (rt *RuntimeIntegration) ensureFridaUV(ctx context.Context, tc Toolchain, report func(string, int64, int64)) (string, error) {
	uv := tc.UV
	if uv == "" {
		uv = detectUV()
	}
	if uv != "" {
		check, stop := context.WithTimeout(ctx, 5*time.Second)
		out, err := rt.runHostInstall(check, uv, []string{"--version"}, os.Environ(), "核对 uv", report)
		stop()
		if err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "uv ") {
			return uv, nil
		}
	}
	report("读取 uv 官方安装信息", 0, 0)
	metadataCtx, stop := context.WithTimeout(ctx, 15*time.Second)
	response, err := pythonDistributionGet(metadataCtx, "https://pypi.org/pypi/uv/json")
	if err != nil {
		stop()
		return "", fmt.Errorf("自动准备 uv 失败：%w；也可安装 uv 后重试", err)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, (4<<20)+1))
	response.Body.Close()
	stop()
	if err != nil {
		return "", fmt.Errorf("读取 uv 官方版本信息失败：%w", err)
	}
	if len(raw) > 4<<20 {
		return "", fmt.Errorf("uv 官方版本信息响应过大")
	}
	var metadata struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
		URLs []struct {
			Filename string `json:"filename"`
			URL      string `json:"url"`
			Size     int64  `json:"size"`
			Digests  struct {
				SHA256 string `json:"sha256"`
			} `json:"digests"`
		} `json:"urls"`
	}
	if err = json.Unmarshal(raw, &metadata); err != nil {
		return "", err
	}
	for _, asset := range metadata.URLs {
		if !uvWheelMatches(asset.Filename, runtime.GOOS, runtime.GOARCH) {
			continue
		}
		if asset.Size <= 0 || asset.Size > 128<<20 || len(asset.Digests.SHA256) != 64 {
			return "", fmt.Errorf("uv 官方安装包大小或校验信息无效")
		}
		final := filepath.Join(ManagedToolsRoot(), "uv", sanitizeVersion(metadata.Info.Version))
		stage, commit, cleanup, err := prepareInstallDir(final)
		if err != nil {
			return "", err
		}
		defer cleanup()
		archive := filepath.Join(stage, "uv.whl")
		if err = downloads.Artifact(ctx, pythonDistributionClient, asset.URL, archive, asset.Size, sha256.New(), asset.Digests.SHA256, report); err != nil {
			return "", err
		}
		unpacked := filepath.Join(stage, "unpacked")
		if err = extractZip(ctx, archive, unpacked); err != nil {
			return "", err
		}
		name := "uv"
		if runtime.GOOS == "windows" {
			name = "uv.exe"
		}
		binary := findFile(unpacked, name)
		if binary == "" {
			return "", fmt.Errorf("uv 安装包缺少本机可执行文件")
		}
		if err = makeExecutable(binary); err != nil {
			return "", err
		}
		relative, err := filepath.Rel(unpacked, binary)
		if err != nil {
			return "", err
		}
		if err = commit(unpacked); err != nil {
			return "", err
		}
		return filepath.Join(final, relative), nil
	}
	return "", fmt.Errorf("uv 官方仓库没有适配 %s/%s 的安装包", runtime.GOOS, runtime.GOARCH)
}

// UV may be nested in wheel data/scripts. Keep discovery independent of the
// wheel's packaging layout, and never move an installed Python environment.
func findManagedUV() string {
	root := filepath.Join(ManagedToolsRoot(), "uv")
	name := "uv"
	if runtime.GOOS == "windows" {
		name = "uv.exe"
	}
	versions, _ := os.ReadDir(root)
	for _, version := range versions {
		if !version.IsDir() || strings.HasPrefix(version.Name(), ".") {
			continue
		}
		path := findFile(filepath.Join(root, version.Name()), name)
		if host.Executable(path) {
			return path
		}
	}
	return ""

}

type installOutput struct {
	tail   []byte
	last   time.Time
	stage  string
	report func(string, int64, int64)
}

func (w *installOutput) Write(p []byte) (int, error) {
	w.tail = append(w.tail, p...)
	if len(w.tail) > 64<<10 {
		w.tail = append([]byte{}, w.tail[len(w.tail)-(64<<10):]...)
	}
	if w.report != nil && time.Since(w.last) > time.Second {
		text := strings.TrimSpace(strings.ToValidUTF8(string(p), ""))
		if len(text) > 600 {
			text = text[len(text)-600:]
		}
		w.report(w.stage+"："+text, 0, 0)
		w.last = time.Now()
	}
	return len(p), nil
}
func (rt *RuntimeIntegration) runHostInstall(ctx context.Context, binary string, args, env []string, stage string, report func(string, int64, int64)) ([]byte, error) {
	if rt.hostInstallRun != nil {
		return rt.hostInstallRun(ctx, binary, args, env, stage, report)
	}
	output := &installOutput{stage: stage, report: report}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = host.SystemEnvironment(env)
	cmd.Stdout, cmd.Stderr = output, output
	err := host.Run(cmd)
	if err != nil {
		return output.tail, fmt.Errorf("%s失败：%s（%w）", stage, strings.TrimSpace(string(output.tail)), err)
	}
	return output.tail, nil
}

// Existing launchers can survive a broken Python environment. A settings
// check must run them, not infer readiness only from their filenames.
func (rt *RuntimeIntegration) verifyExistingFrida(ctx context.Context, tc Toolchain, report func(string, int64, int64)) Toolchain {
	tc.Tools = append([]ToolStatus(nil), tc.Tools...)
	for i := range tc.Tools {
		tool := &tc.Tools[i]
		if tool.ID != "frida" || !tool.Available {
			continue
		}
		probe, stop := context.WithTimeout(ctx, 10*time.Second)
		out, err := rt.runHostInstall(probe, tool.Path, []string{"--version"}, os.Environ(), "核对现有 Frida", report)
		version := false
		for _, line := range strings.Split(string(out), "\n") {
			if fridaReleaseVersion.MatchString(strings.TrimSpace(line)) {
				version = true
			}
		}
		ps := host.FindExecutable(filepath.Dir(tool.Path), "frida-ps")
		if err == nil && version && ps != "" {
			_, err = rt.runHostInstall(probe, ps, []string{"--help"}, os.Environ(), "核对现有 frida-ps", report)
		} else if err == nil {
			err = fmt.Errorf("Frida 版本输出无效或缺少 frida-ps")
		}
		stop()
		if err != nil {
			tool.Available = false
			tool.Diagnostic = truncateText(err.Error(), 1800)
			report("现有 Frida 不可用，将自动修复："+err.Error(), 0, 0)
		}
	}
	rt.toolchainMu.Lock()
	rt.toolchain = tc
	rt.toolchainMu.Unlock()
	return tc
}

func (rt *RuntimeIntegration) installFridaTools(parent context.Context, tc Toolchain, report func(string, int64, int64)) error {
	if ManagedToolsRoot() == "" {
		return fmt.Errorf("未配置 Baiz 工具目录")
	}
	var policyErr error
	parent, policyErr = rt.downloadContext(parent)
	if policyErr != nil {
		return policyErr
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Minute)
	defer cancel()
	uv, err := rt.ensureFridaUV(ctx, tc, report)
	if err != nil {
		return err
	}
	root := filepath.Join(ManagedToolsRoot(), "frida")
	envs := filepath.Join(root, "envs")
	if err = os.MkdirAll(envs, 0700); err != nil {
		return err
	}
	environment, err := os.MkdirTemp(envs, "frida-")
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(environment)
		}
	}()
	policy, ok := downloads.FromContext(ctx)
	if !ok {
		policy = downloads.Policy{Mode: downloads.Official}
	}
	makeEnv := func(p downloads.Policy) []string {
		mirror := ""
		if mirrors := githubMirrorsContext(downloads.WithPolicy(ctx, p)); len(mirrors) > 0 {
			mirror = mirrors[0]
		}
		env := p.PythonEnv(os.Environ(), mirror)
		env = host.SetEnv(env, "UV_PYTHON_INSTALL_DIR", filepath.Join(ManagedToolsRoot(), "python"))
		return host.SetEnv(env, "UV_CACHE_DIR", filepath.Join(ManagedToolsRoot(), "cache", "uv"))
	}
	env := makeEnv(policy)
	// Retry only these idempotent operations in our unpublished environment.
	// Never replay task commands, and never modify the working active env.
	install := func(args []string, stage string) error {
		attempt, stop := context.WithCancel(ctx)
		if policy.Mode == downloads.Mirror {
			stop()
			attempt, stop = context.WithTimeout(ctx, 2*time.Minute)
		}
		_, err := rt.runHostInstall(attempt, uv, args, env, stage, report)
		stop()
		if err != nil && policy.Mode == downloads.Mirror && ctx.Err() == nil {
			report("镜像安装失败，回退官方源", 0, 0)
			policy.Mode = downloads.Official
			env = makeEnv(policy)
			_, err = rt.runHostInstall(ctx, uv, args, env, stage+"（官方源）", report)
		}
		return err
	}
	report("准备 Frida 专用 Python 3.12 环境", 0, 0)
	if err = install([]string{"venv", "--clear", "--python", "3.12", environment}, "准备 Frida Python 环境"); err != nil {
		return err
	}
	bin := "bin"
	if runtime.GOOS == "windows" {
		bin = "Scripts"
	}
	bin = filepath.Join(environment, bin)
	python := host.FindExecutable(bin, "python")
	if python == "" {
		return fmt.Errorf("Frida 环境创建后没有可用 Python")
	}
	report("安装 frida-tools 与匹配的 Frida 核心库", 0, 0)
	if err = install([]string{"pip", "install", "--python", python, "frida-tools", "frida-dexdump"}, "安装 Frida 工具"); err != nil {
		return err
	}
	for _, name := range []string{"frida", "frida-ps", "frida-trace", "frida-dexdump"} {
		if host.FindExecutable(bin, name) == "" {
			return fmt.Errorf("Frida 安装缺少 %s", name)
		}
	}
	report("核验 Frida 导入、版本和 CLI", 0, 0)
	if _, err = rt.runHostInstall(ctx, python, []string{"-c", "import frida, frida_tools; print(frida.__version__)"}, env, "核验 Frida Python 模块", report); err != nil {
		return err
	}
	check, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	out, err := rt.runHostInstall(check, host.FindExecutable(bin, "frida"), []string{"--version"}, env, "核验 Frida CLI", report)
	version := ""
	for _, line := range strings.Split(string(out), "\n") {
		if fridaReleaseVersion.MatchString(strings.TrimSpace(line)) {
			version = strings.TrimSpace(line)
			break
		}
	}
	if err != nil || version == "" {
		return fmt.Errorf("Frida CLI 版本核验失败：%s（%v）", strings.TrimSpace(string(out)), err)
	}
	if _, err = rt.runHostInstall(check, host.FindExecutable(bin, "frida-ps"), []string{"--help"}, env, "核验 frida-ps", report); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	data, _ := json.Marshal(map[string]string{"environment": filepath.Base(environment)})
	file, err := os.CreateTemp(root, "active-*.json")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(temporary, filepath.Join(root, "active.json")); err != nil {
		return err
	}
	published = true
	return nil
}
