package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

type defaultsProgress struct {
	Phase        string              `json:"phase"`
	Message      string              `json:"message"`
	Completed    int                 `json:"completed"`
	Total        int                 `json:"total"`
	Key          string              `json:"key,omitempty"`
	Action       string              `json:"action,omitempty"`
	ToolID       string              `json:"tool_id,omitempty"`
	ToolState    string              `json:"tool_state,omitempty"`
	At           string              `json:"at"`
	Missing      []DefaultItemState  `json:"missing,omitempty"`
	MissingTools []ToolStatus        `json:"missing_tools"`
	Result       *DefaultsSyncResult `json:"result,omitempty"`
}

func (rt *RuntimeIntegration) streamDefaultsDetection(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	emit := func(event defaultsProgress) error {
		if err := r.Context().Err(); err != nil {
			return err
		}
		event.At = now()
		raw, err := json.Marshal(event)
		if err != nil {
			return err
		}
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err = fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
			return err
		}
		return controller.Flush()
	}
	fail := func(err error) { _ = emit(defaultsProgress{Phase: "failed", Message: err.Error()}) }
	if !rt.defaultsMu.TryLock() {
		fail(errors.New("已有检测安装任务正在执行，请等待完成后再试"))
		return
	}
	defer rt.defaultsMu.Unlock()
	if err := emit(defaultsProgress{Phase: "scanning", Message: "正在检测工具链：Java、JADX、ADB、Frida 及其他本机工具…"}); err != nil {
		return
	}
	tc := rt.refreshToolchain()
	if rt.hostTools {
		tc = rt.verifyExistingFrida(r.Context(), tc, func(stage string, _, _ int64) { _ = emit(defaultsProgress{Phase: "scanning", Message: stage}) })
	}
	before, err := RuntimeDefaultsStatus(rt.store, tc)
	if err != nil {
		fail(err)
		return
	}
	missing := []DefaultItemState{}
	tools := []ToolStatus{}
	names := map[string]string{}
	for _, item := range before.Items {
		names[item.Kind+"/"+item.ID] = item.Name
		if !item.Installed {
			missing = append(missing, item)
		}
	}
	for _, item := range tc.Tools {
		if !item.Available {
			tools = append(tools, item)
		}
	}
	// ADB and the emulator come from the Android SDK rather than the host
	// PATH, so they do not appear in the toolchain list. Surface the pending
	// emulator environment as one installable entry so the one-click flow can
	// provision it alongside the other host tools.
	if rt.hostTools && rt.emulatorEnvironmentPending() && !missingToolByID(tools, "emulator") {
		tools = append(tools, ToolStatus{ID: "emulator", Name: "Android Emulator"})
	}
	installable := []ToolStatus{}
	if rt.hostTools {
		for _, item := range tools {
			if installableHostTool(item.ID) {
				installable = append(installable, item)
			}
		}
	}
	total := len(before.Items) + len(installable)
	message := fmt.Sprintf("检测完成：缺少 %d 个内置项、%d 个宿主工具；接下来补齐内置项", len(missing), len(tools))
	if len(installable) > 0 {
		message += fmt.Sprintf("并自动安装 %d 个可自动配置的宿主工具", len(installable))
	}
	if err = emit(defaultsProgress{Phase: "checked", Message: message + "。", Total: total, Missing: missing, MissingTools: tools}); err != nil {
		return
	}
	completed := 0
	report, err := EnsureRuntimeDefaults(rt.store, tc, true, func(key, action string) error {
		completed++
		verb := "保留现有项"
		if action == "installing" {
			verb = "准备安装"
		}
		if action == "upgrading" {
			verb = "准备更新未修改模板"
		}
		return emit(defaultsProgress{Phase: "installing", Message: verb + "：" + names[key], Key: key, Action: action, Completed: completed, Total: total})
	})
	if err != nil {
		fail(err)
		return
	}
	remaining := tools
	summary := newHostToolSummary()
	installed := false
	if rt.hostTools && len(installable) > 0 {
		toolDone := 0
		summary = rt.installMissingHostTools(r.Context(), installable, tc, func(progress hostToolProgress) {
			if progress.State == "installed" || progress.State == "failed" || progress.State == "skipped" {
				toolDone++
			}
			_ = emit(defaultsProgress{Phase: "installing", Message: progress.Message, Key: "tool/" + progress.ToolID, ToolID: progress.ToolID, ToolState: progress.State, Completed: completed + toolDone, Total: total})
		})
		installed = true
		tc = rt.refreshToolchain()
		tc.Tools = append([]ToolStatus(nil), tc.Tools...)
		for i := range tc.Tools {
			if reason, failed := summary.Failed[tc.Tools[i].ID]; failed {
				tc.Tools[i].Diagnostic = truncateText(reason, 1800)
				if tc.Tools[i].ID == "frida" {
					tc.Tools[i].Available = false
				}
			}
		}
		rt.toolchainMu.Lock()
		rt.toolchain = tc
		rt.toolchainMu.Unlock()
		remaining = []ToolStatus{}
		for _, item := range tc.Tools {
			if !item.Available {
				remaining = append(remaining, item)
			}
		}
		if reason, failed := summary.Failed["emulator"]; failed {
			remaining = append(remaining, ToolStatus{ID: "emulator", Name: "Android Emulator", Diagnostic: truncateText(reason, 1800)})
		}
	}
	status, err := RuntimeDefaultsStatus(rt.store, tc)
	if err != nil {
		fail(err)
		return
	}
	message = fmt.Sprintf("已提交安装结果：补齐 %d 项，更新 %d 项；自定义和停用状态保留。", len(report.Seeded), len(report.Upgraded))
	if installed {
		message += fmt.Sprintf("宿主工具安装成功 %d 项，失败 %d 项，跳过 %d 项。", len(summary.Installed), len(summary.Failed), len(summary.Skipped))
	}
	if len(remaining) > 0 {
		message += fmt.Sprintf("仍有 %d 个宿主工具缺失，请按缺项列表处理。", len(remaining))
	}
	_ = emit(defaultsProgress{Phase: "complete", Message: message, Completed: total, Total: total, Missing: missing, MissingTools: remaining, Result: &DefaultsSyncResult{Report: report, Status: status}})
}
