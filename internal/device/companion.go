package device

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

const CompanionPackage = "com.baiz.capture"

var apkDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (l *Lab) CompanionPath(ctx context.Context) (string, error) {
	out, err := l.Command(ctx, "shell", "pm", "path", CompanionPackage)
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if err != nil || len(lines) != 1 || !strings.HasPrefix(lines[0], "package:") {
		return "", fmt.Errorf("设备助手尚未安装")
	}
	path := strings.TrimPrefix(lines[0], "package:")
	if !apkDevicePath.MatchString(path) || strings.Contains(path, "..") {
		return "", fmt.Errorf("设备助手安装路径无效")
	}
	return path, nil
}

// EnsureCompanion compares the installed bytes before upgrading. It never
// uninstalls an app or erases its data to resolve a signing mismatch.
func (l *Lab) EnsureCompanion(ctx context.Context, path, digest string) error {
	if !apkDigest.MatchString(digest) {
		return fmt.Errorf("设备助手摘要无效")
	}
	matches := func() bool {
		remote, err := l.CompanionPath(ctx)
		if err != nil {
			return false
		}
		out, err := l.Command(ctx, "shell", "sha256sum", remote)
		fields := strings.Fields(string(out))
		return err == nil && len(fields) > 0 && fields[0] == digest
	}
	if matches() {
		return nil
	}
	out, err := l.Command(ctx, "install", "-r", path)
	if err != nil || !strings.Contains(string(out), "Success") {
		if strings.Contains(string(out), "UPDATE_INCOMPATIBLE") {
			return fmt.Errorf("设备已有不同签名的 Baiz 助手，已保留原程序与数据；请使用相同签名的统一助手或专用测试设备")
		}
		return fmt.Errorf("安装统一设备助手失败：%s", diagnostic(out))
	}
	if !matches() {
		return fmt.Errorf("设备助手安装后摘要不一致，未标记就绪")
	}
	return nil
}
