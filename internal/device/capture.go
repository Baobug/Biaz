package device

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var packagePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)
var apkPathPattern = regexp.MustCompile(`^/data/app/[A-Za-z0-9_./=+~@-]+\.apk$`)

type CaptureFile struct {
	Name string
	Path string
	Kind string
}
type CaptureResult struct {
	Files    []CaptureFile
	Warnings []string
}

// Capture never starts/stops the target, changes root, or reads unrelated logs.
// It shares the same device lease used for Root/Unroot.
func (m *Manager) Capture(parent context.Context, serial, pkg, dest string, apks, logs bool) (CaptureResult, error) {
	result := CaptureResult{Files: []CaptureFile{}, Warnings: []string{}}
	if !serialPattern.MatchString(serial) || !packagePattern.MatchString(pkg) || len(pkg) > 200 {
		return result, failure(400, "设备序列号或 Android 包名无效")
	}
	ctx, cancel := m.operationContext(parent, 0)
	defer cancel()
	release, e := acquire(ctx, &m.deviceLocks, serial)
	if e != nil {
		return result, e
	}
	defer release()
	binary, e := m.resolve("adb")
	if e != nil {
		return result, e
	}
	raw, e := m.adb(ctx, binary, serial, "get-state")
	if e != nil || strings.TrimSpace(string(raw)) != "device" {
		return result, commandFailure("设备连接核验", raw, e)
	}
	raw, e = m.adb(ctx, binary, serial, "shell", "pm", "path", pkg)
	if e != nil {
		return result, commandFailure("读取安装包位置", raw, e)
	}
	paths := []string{}
	for _, line := range strings.Split(string(raw), "\n") {
		p := strings.TrimSpace(strings.TrimPrefix(line, "package:"))
		if p == "" {
			continue
		}
		if !apkPathPattern.MatchString(p) || path.Clean(p) != p {
			return result, failure(400, "包路径不符合已安装 APK 采集规则")
		}
		paths = append(paths, p)
	}
	if len(paths) == 0 {
		return result, failure(404, "未找到指定包；请先安装应用")
	}
	if e = os.MkdirAll(dest, 0700); e != nil {
		return result, e
	}
	write := func(name, kind string, data []byte) error {
		file := filepath.Join(dest, name)
		if e := os.WriteFile(file, data, 0600); e != nil {
			return e
		}
		result.Files = append(result.Files, CaptureFile{name, file, kind})
		return nil
	}
	raw, e = m.adb(ctx, binary, serial, "shell", "dumpsys", "package", pkg)
	if e != nil {
		result.Warnings = append(result.Warnings, "包信息读取失败")
	} else if e = write("package.txt", "metadata", raw); e != nil {
		return result, e
	}
	if logs {
		pidraw, e := m.adb(ctx, binary, serial, "shell", "pidof", pkg)
		pids := strings.Fields(string(pidraw))
		if e != nil || len(pids) == 0 {
			result.Warnings = append(result.Warnings, "目标进程未运行，未采集日志")
		} else {
			pid, e := strconv.Atoi(pids[0])
			if e != nil || pid <= 0 {
				return result, failure(400, "目标 PID 无效")
			}
			raw, e = m.adb(ctx, binary, serial, "logcat", "-d", "-t", "200", "--pid="+strconv.Itoa(pid))
			if e != nil {
				result.Warnings = append(result.Warnings, "目标进程日志采集失败")
			} else if e = write("process-logcat.txt", "logcat", raw); e != nil {
				return result, e
			}
		}
	}
	if apks {
		for i, p := range paths {
			raw, e = m.adb(ctx, binary, serial, "shell", "stat", "-c", "%s", p)
			size, se := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
			if e != nil || se != nil || size <= 0 {
				result.Warnings = append(result.Warnings, "APK 大小未知或文件为空，跳过 "+path.Base(p))
				continue
			}
			name := fmt.Sprintf("%02d-%s", i, path.Base(p))
			local := filepath.Join(dest, name)
			e = m.pullAPK(ctx, binary, serial, p, local)
			if e != nil {
				os.Remove(local)
				result.Warnings = append(result.Warnings, "APK 拉取失败："+path.Base(p)+"（"+e.Error()+"）")
				continue
			}
			info, e := os.Lstat(local)
			if e != nil || !info.Mode().IsRegular() || info.Size() != size {
				os.Remove(local)
				result.Warnings = append(result.Warnings, "APK 拉取后的大小或文件类型不一致")
				continue
			}
			if e = os.Chmod(local, 0600); e != nil {
				return result, e
			}
			result.Files = append(result.Files, CaptureFile{name, local, "apk"})
		}
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	return result, nil
}

// pullAPK permits arbitrarily long active transfers. Only a lack of progress,
// caller cancellation or host shutdown ends the transfer early.
func (m *Manager) pullAPK(ctx context.Context, binary, serial, remote, local string) error {
	transfer, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := make(chan struct{})
	finished := make(chan bool, 1)
	idle := m.options.CaptureIdleTimeout
	interval := min(5*time.Second, idle/4)
	if interval <= 0 {
		interval = time.Millisecond
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		lastProgress := time.Now()
		var size int64
		for {
			select {
			case <-stop:
				finished <- false
				return
			case <-transfer.Done():
				finished <- false
				return
			case <-ticker.C:
				if info, err := os.Stat(local); err == nil && info.Size() > size {
					size = info.Size()
					lastProgress = time.Now()
				}
				if time.Since(lastProgress) >= idle {
					finished <- true
					cancel()
					return
				}
			}
		}
	}()
	_, err := m.options.Runner.Run(transfer, binary, "-s", serial, "pull", remote, local)
	close(stop)
	if <-finished {
		return fmt.Errorf("传输长时间无进展，已停止并清理未完成文件")
	}
	if transfer.Err() != nil {
		return transfer.Err()
	}
	return err
}
