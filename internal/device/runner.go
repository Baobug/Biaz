package device

import (
	"baiz/internal/host"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// boundedOutput drains all command output while retaining only a bounded diagnostic tail.
type boundedOutput struct {
	mu    sync.Mutex
	b     []byte
	limit int
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	length := len(p)
	if length >= b.limit {
		b.b = append(b.b[:0], p[length-b.limit:]...)
	} else {
		if len(b.b)+length > b.limit {
			b.b = append(b.b[:0], b.b[len(b.b)+length-b.limit:]...)
		}
		b.b = append(b.b, p...)
	}
	return length, nil
}
func (b *boundedOutput) Bytes() []byte { b.mu.Lock(); defer b.mu.Unlock(); return bytes.Clone(b.b) }

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, binary string, args ...string) ([]byte, error) {
	return (ExecRunner{}).RunOutput(ctx, binary, 128<<10, args...)
}

// RunOutput is used for the bounded screenshot envelope streamed over ADB.
func (ExecRunner) RunOutput(ctx context.Context, binary string, limit int, args ...string) ([]byte, error) {
	output := &boundedOutput{limit: limit}
	diagnostics := &boundedOutput{limit: 128 << 10}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdout = output
	// ADB can print daemon diagnostics while returning a structured response.
	// Mixing the streams can corrupt a UI screenshot envelope or package list.
	cmd.Stderr = diagnostics
	cmd.WaitDelay = time.Second
	err := host.RunServiceClient(cmd)
	if err != nil {
		if tail := diagnostics.Bytes(); len(tail) > 0 {
			output.Write([]byte("\n"))
			output.Write(tail)
		}
	}
	return output.Bytes(), err
}

type detachedProcess struct{ done chan error }

func (p *detachedProcess) Done() <-chan error { return p.done }

type ExecLauncher struct{}

func (ExecLauncher) Start(binary string, args ...string) (Process, error) {
	output := &boundedOutput{limit: 16 << 10}
	cmd := exec.Command(binary, args...)
	cmd.Stdout = output
	cmd.Stderr = output
	host.Detach(cmd)
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &detachedProcess{done: make(chan error, 1)}
	go func() {
		err := cmd.Wait()
		if err != nil {
			err = fmt.Errorf("模拟器进程退出: %w；%s", err, diagnostic(output.Bytes()))
		}
		p.done <- err
		close(p.done)
	}()
	return p, nil
}
func resolveTool(tool, configured string) (string, error) {
	if configured != "" {
		if binary, err := exec.LookPath(configured); err == nil {
			return binary, nil
		}
		_, err := exec.LookPath(configured)
		return "", fmt.Errorf("配置的 %s 程序不可执行: %w", tool, err)
	}
	if binary, err := exec.LookPath(tool); err == nil {
		return binary, nil
	}
	home, _ := os.UserHomeDir()
	sdkRoots := append(host.AndroidSDKRoots(), filepath.Join(home, "Library", "Android", "sdk"), filepath.Join(home, "Android", "Sdk"))
	component := "platform-tools"
	if tool == "emulator" {
		component = "emulator"
	}
	for _, root := range sdkRoots {
		if root == "" {
			continue
		}
		if path := host.FindExecutable(filepath.Join(root, component), tool); path != "" {
			return path, nil
		}
	}
	variable := "BAIZ_ADB_BIN"
	if tool == "emulator" {
		variable = "BAIZ_EMULATOR_BIN"
	}
	return "", fmt.Errorf("未找到 %s；请安装 Android SDK 并配置 %s 或 ANDROID_HOME", tool, variable)
}
func diagnostic(output []byte) string {
	value := strings.Join(strings.Fields(string(output)), " ")
	if len(value) > 900 {
		value = value[:900] + "…"
	}
	return value
}
