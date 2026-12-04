package platform

import (
	"baiz/internal/agent"
	"baiz/internal/modelapi"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestModelTimeoutAppearsInTaskTimeline(t *testing.T) {
	store := testStore(t)
	task := runtimeTask(t, store, testProject(t, store))
	rt := NewRuntimeIntegration(store)
	defer rt.Close()
	rt.toolchain = Toolchain{Tools: []ToolStatus{{ID: "adb", Name: "adb"}}}
	rt.run = func(context.Context, agent.Spec, agent.Callbacks) (string, error) {
		return "", &modelapi.APIError{Code: "request_timeout", Message: "模型请求超时"}
	}
	if _, err := store.Action(task.ID, "start"); err != nil {
		t.Fatal(err)
	}
	rt.tick(context.Background())
	waitRuntime(t, rt)
	after, err := store.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	var checked, explained bool
	for _, item := range after.Events {
		if item.Kind == "environment_check" && strings.Contains(item.Message, "adb：未找到") {
			checked = true
		}
		if item.Kind == "model_blocked" && strings.Contains(item.Message, "模型未在时限内响应") {
			explained = true
		}
	}
	if !checked || !explained || after.Status != "blocked" {
		t.Fatalf("status=%s checked=%v explained=%v events=%v", after.Status, checked, explained, after.Events)
	}
}

func TestStopReasonChinese(t *testing.T) {
	for _, row := range []struct {
		err  error
		want string
	}{{fmt.Errorf("save: %w", syscall.ENOSPC), "空间"}, {errors.New("database or disk is full"), "配额"}, {&modelapi.APIError{Code: "request_timeout"}, "模型未在时限内响应"}, {context.DeadlineExceeded, "未能确认"}, {context.Canceled, "取消"}} {
		if !strings.Contains(stopReason(row.err), row.want) {
			t.Fatal(row.err, stopReason(row.err))
		}
	}
}
func TestEnvironmentVersionProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	path := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n[ \"$1\" = version ] || exit 1\nprintf 'Android Debug Bridge version 1.0.41\\nVersion 35.0.2-123456\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	tc := Toolchain{Tools: []ToolStatus{{ID: "adb", Name: "adb", Available: true, Path: path}, {ID: "java", Name: "java"}, {ID: "unknown", Name: "unknown", Available: true}}}
	rows := checkVersions(context.Background(), tc)
	if rows[0].Result != "35.0.2-123456" || rows[1].Result != "未找到可用工具" || rows[2].Result != "已发现，未核验版本" {
		t.Fatal(rows)
	}
}
