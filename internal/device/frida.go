package device

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"
	"strings"
)

type FridaLease struct {
	Directory  string `json:"directory"`
	Owner      string `json:"owner"`
	SHA256     string `json:"sha256"`
	Version    string `json:"version"`
	DevicePort int    `json:"device_port"`
	HostPort   int    `json:"host_port"`
}

var fridaDirectory = regexp.MustCompile(`^/data/local/tmp/baiz-frida-[a-f0-9]{32}$`)
var fridaVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

func PlanFrida(version, sha string, hostPort int) (*FridaLease, error) {
	if !fridaVersion.MatchString(version) || len(sha) != 64 || hostPort < 1024 || hostPort > 65535 {
		return nil, fmt.Errorf("Frida 版本、文件或端口无效")
	}
	if _, err := hex.DecodeString(sha); err != nil {
		return nil, fmt.Errorf("Frida 文件指纹无效")
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	owner := hex.EncodeToString(nonce)
	return &FridaLease{Directory: "/data/local/tmp/baiz-frida-" + owner, Owner: owner, SHA256: sha, Version: version, HostPort: hostPort, DevicePort: 30000 + (int(nonce[0])*256+int(nonce[1]))%20000}, nil
}

func validFridaLease(f *FridaLease) bool {
	if f == nil || !fridaDirectory.MatchString(f.Directory) || strings.TrimPrefix(f.Directory, "/data/local/tmp/baiz-frida-") != f.Owner || !fridaVersion.MatchString(f.Version) || len(f.SHA256) != 64 || f.HostPort < 1024 || f.HostPort > 65535 || f.DevicePort < 30000 || f.DevicePort >= 50000 {
		return false
	}
	_, err := hex.DecodeString(f.SHA256)
	return err == nil
}

func shellLiteral(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }

// Root-executed steps are pushed as scripts instead of quoted inline commands:
// adb forwards shell arguments through the device shell, which consumes any
// inline quoting before su sees it. Only the script path is passed along.
func (l *Lab) pushFridaScript(ctx context.Context, path, content string) error {
	file, err := os.CreateTemp("", "baiz-frida-*.sh")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.WriteString(content); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if _, err = l.Command(ctx, "push", file.Name(), path); err != nil {
		return err
	}
	return nil
}

// InstallFrida must follow durable persistence of the lease. It uses a private
// loopback listener and never replaces a user's frida-server on port 27042.
func (l *Lab) InstallFrida(ctx context.Context, f *FridaLease, local string) error {
	if !validFridaLease(f) {
		return fmt.Errorf("Frida 恢复记录无效")
	}
	// Rooted test emulators run adbd as uid 0; a rooted physical device keeps
	// the shell identity and reaches root through su.
	if !l.RootAvailable(ctx) {
		return fmt.Errorf("动态调试需要可用的 Root 权限：模拟器需开启自动 Root，已 Root 真机需在设备上允许 su 授权")
	}
	if _, err := l.Command(ctx, "shell", "mkdir", "-m", "700", f.Directory); err != nil {
		return fmt.Errorf("创建任务 Frida 私有目录失败，未覆盖已有文件")
	}
	if _, err := l.Command(ctx, "shell", "sh", "-c", shellLiteral("printf %s "+f.Owner+" > "+f.Directory+"/owner")); err != nil {
		return fmt.Errorf("保存 Frida 归属标记失败")
	}
	binary := f.Directory + "/frida-server"
	if _, err := l.Command(ctx, "push", local, binary); err != nil {
		return fmt.Errorf("部署任务 Frida 服务失败")
	}
	out, err := l.Command(ctx, "shell", "sha256sum", binary)
	fields := strings.Fields(string(out))
	if err != nil || len(fields) != 2 || fields[0] != f.SHA256 {
		return fmt.Errorf("设备 Frida 文件指纹不符，未启动")
	}
	if _, err = l.Command(ctx, "shell", "chmod", "700", binary); err != nil {
		return err
	}
	out, err = l.Command(ctx, "shell", binary, "--version")
	actual := strings.TrimSpace(string(out))
	if err != nil || !fridaVersion.MatchString(actual) {
		return fmt.Errorf("设备 Frida Server 版本无法核验（本机 %s），未启动", f.Version)
	}
	if actual != f.Version {
		return fmt.Errorf("设备 Frida 版本不匹配：本机 %s，Server %s，未启动", f.Version, actual)
	}
	// The server itself must run as root; the staging files above stay owned by
	// the adb shell user so push and hash checks need no su round trip. The pid
	// is recorded on-device BEFORE exec; a host crash cannot leave a started
	// server without its private recovery pid file.
	launch := fmt.Sprintf("nohup sh -c 'echo $$ > %s/pid; exec %s -l 127.0.0.1:%d' > %s/server.log 2>&1 < /dev/null &\n", f.Directory, binary, f.DevicePort, f.Directory)
	if err = l.pushFridaScript(ctx, f.Directory+"/launch.sh", launch); err != nil {
		return fmt.Errorf("写入任务 Frida 启动脚本失败")
	}
	if _, err = l.privilegedScript(ctx, f.Directory+"/launch.sh"); err != nil {
		return fmt.Errorf("启动任务 Frida 服务失败")
	}
	if _, err = l.Command(ctx, "forward", "--no-rebind", fmt.Sprint("tcp:", f.HostPort), fmt.Sprint("tcp:", f.DevicePort)); err != nil {
		return fmt.Errorf("Frida 专用转发冲突，未覆盖已有映射")
	}
	return nil
}

func (l *Lab) RestoreFrida(ctx context.Context, f *FridaLease) error {
	if !validFridaLease(f) {
		return fmt.Errorf("Frida 恢复记录无效")
	}
	out, err := l.Command(ctx, "forward", "--list")
	if err != nil {
		return fmt.Errorf("无法核对 Frida 转发，保留恢复日志")
	}
	local, remote := fmt.Sprint("tcp:", f.HostPort), fmt.Sprint("tcp:", f.DevicePort)
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[1] == local {
			if fields[0] != l.Serial || fields[2] != remote {
				return fmt.Errorf("Frida 转发已被其他操作修改，未移除")
			}
			if _, err = l.Command(ctx, "forward", "--remove", local); err != nil {
				return fmt.Errorf("移除 Frida 任务转发失败")
			}
		}
	}
	// Refuse a reused pid/modified directory. Never use killall, pkill, a
	// default server path, or an unverified process name. The script sits
	// beside the private directory so cleanup stays possible when it is
	// already gone, and removes itself after a successful restore.
	script := fmt.Sprintf(`d=%s
if [ ! -e "$d" ]; then rm -f "$0"; echo BAIZ_FRIDA_RESTORED; exit 0; fi
[ "$(cat "$d/owner" 2>/dev/null)" = %s ] || exit 71
if [ -f "$d/pid" ]; then
 p=$(cat "$d/pid"); case "$p" in ''|*[!0-9]*) exit 72;; esac
 if [ -d /proc/$p ]; then
  [ "$(readlink /proc/$p/exe)" = "$d/frida-server" ] || exit 73
  [ "$(sha256sum "$d/frida-server" | cut -d ' ' -f 1)" = %s ] || exit 74
  kill -TERM "$p" || exit 75
  i=0; while [ -d /proc/$p ] && [ "$i" -lt 30 ]; do sleep 0.1; i=$((i+1)); done
  [ ! -d /proc/$p ] || exit 76
 fi
fi
rm -f "$d/frida-server" "$d/owner" "$d/pid" "$d/server.log" "$d/launch.sh" || exit 77
rmdir "$d" || exit 78
rm -f "$0"
echo BAIZ_FRIDA_RESTORED`, f.Directory, f.Owner, f.SHA256)
	restoreScript := f.Directory + ".restore.sh"
	if err = l.pushFridaScript(ctx, restoreScript, script); err != nil {
		return fmt.Errorf("写入 Frida 恢复脚本失败")
	}
	out, err = l.privilegedScript(ctx, restoreScript)
	if err != nil || !strings.Contains(strings.ReplaceAll(string(out), "BAIZ2_", "BAIZ_"), "BAIZ_FRIDA_RESTORED") {
		return fmt.Errorf("Frida 进程或目录归属无法确认，保留恢复日志")
	}
	return nil
}

func FridaArchitecture(abi string) (string, error) {
	switch strings.TrimSpace(abi) {
	case "arm64-v8a":
		return "arm64", nil
	case "armeabi-v7a", "armeabi":
		return "arm", nil
	case "x86_64":
		return "x86_64", nil
	case "x86":
		return "x86", nil
	}
	return "", fmt.Errorf("不支持此设备架构的 Frida 自动准备")
}
