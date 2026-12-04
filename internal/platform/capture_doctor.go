package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"baiz/internal/agent"
)

const captureDoctorAgentID = "capture-doctor"

const (
	captureDoctorTimeout = 20 * time.Minute
	captureDoctorSettle  = 20 * time.Second
)

type captureDoctorResult struct {
	RunID     string `json:"run_id"`
	SessionID string `json:"session_id"`
	Summary   string `json:"summary"`
	NextCheck string `json:"next_check"`
}

// captureDoctorTrigger only reports states that show capture actually failing.
// Healthy/waiting states are left to the passive diagnosis, and an explicit
// opaque mode means no plaintext was ever requested.
func captureDoctorTrigger(t Task, state DeviceCaptureState) (string, bool) {
	if state.HTTPS.Mode == "opaque" || t.HTTPSMode == "opaque" {
		return "", false
	}
	if state.Cleanup != "" && state.Cleanup != "pending" {
		return "", false
	}
	if state.HTTPS.Trust == "failed" || state.HTTPS.Trust == "unconfirmed" {
		detail := firstText(state.HTTPS.TrustError, state.HTTPS.Error, "TLS 自检未通过")
		label := "测试 CA 信任未通过"
		if state.HTTPS.Trust == "unconfirmed" {
			label = "TLS 自检无响应，无法确认采集可用"
		}
		return label + "（" + detail + "）；设备 HTTPS 明文无法取得", true
	}
	if state.HTTPS.Decryption == "app_rejected" {
		return "CA 信任已通过，但 App 拒绝 TLS 握手（可能证书固定/双向认证），HTTPS 明文中断", true
	}
	if state.HTTPS.Decryption == "partial" {
		return "只有部分 HTTPS 解密成功（失败 " + fmt.Sprint(state.HTTPS.Failures) + " 条），目标接口可能未覆盖", true
	}
	switch state.Status {
	case "blocked":
		return "设备采集准备受阻：" + firstText(state.Error, state.HTTPS.Error, "未提供错误详情"), true
	case "interrupted":
		return "设备采集中断：" + firstText(state.Error, "采集心跳超时"), true
	}
	if state.Preparation == "blocked" {
		return "设备环境准备未完成：" + firstText(state.Error, state.HTTPS.Error, "未提供错误详情"), true
	}
	if state.HTTPS.Decryption == "blocked" {
		return "HTTPS 解密被阻塞：" + firstText(state.HTTPS.TrustError, state.HTTPS.Error, "未提供错误详情"), true
	}
	if state.Status == "awaiting_certificate" {
		return "设备在等待证书信任，HTTPS 明文无法取得", true
	}
	return "", false
}

func (rt *RuntimeIntegration) settleCaptureState(ctx context.Context, deviceRun *runtimeDevice) DeviceCaptureState {
	deadline := time.NewTimer(captureDoctorSettle)
	defer deadline.Stop()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		state := deviceRun.status()
		if state.Status != "checking_tls" && state.HTTPS.Trust != "checking" && state.HTTPS.Trust != "pending" {
			return state
		}
		select {
		case <-ctx.Done():
			return state
		case <-deadline.C:
			return state
		case <-ticker.C:
		}
	}
}

func (rt *RuntimeIntegration) autoDiagnoseCapture(ctx context.Context, task Task, run RuntimeRun, source agent.Spec, deviceRun *runtimeDevice) string {
	if rt.captureDoctorRun == nil || deviceRun == nil || len(taskSampleIDs(task)) == 0 || run.ID == "" {
		return ""
	}
	state := rt.settleCaptureState(ctx, deviceRun)
	if ctx.Err() != nil {
		return ""
	}
	if _, ok := captureDoctorTrigger(task, state); !ok {
		return ""
	}
	var role RuntimeItem
	err := rt.store.transaction(func(tx *sql.Tx) error {
		var err error
		role, err = get[RuntimeItem](tx, "runtime_agents", "runtime_agents:"+captureDoctorAgentID)
		return err
	})
	if err != nil || !role.Enabled {
		_ = rt.captureDoctorEvent(task, "未启动抓包诊断 Agent：角色未启用或配置不可用，保留只读规则诊断。")
		return ""
	}
	sessionID := id("capture_doctor")
	root, err := rt.store.taskDirectory(task)
	if err != nil {
		return ""
	}
	relative := filepath.Join("capture-doctor", sessionID)
	work, err := workspaceDir(root, relative)
	if err != nil {
		return ""
	}
	snapshot, _ := json.Marshal(map[string]any{"run_id": run.ID, "session_id": sessionID, "device_status": state.Status, "preparation": state.Preparation, "vpn": state.VPN, "mode": state.HTTPS.Mode, "trust": state.HTTPS.Trust, "decryption": state.HTTPS.Decryption, "decrypted": state.HTTPS.Decrypted, "handshake_failures": state.HTTPS.Failures})
	spec := agent.Spec{NoTools: true, RoleID: captureDoctorAgentID, ThreadID: sessionID, TaskID: task.ID, Workspace: work, Database: source.Database, Model: source.Model, Provider: source.Provider, ContextWindow: source.ContextWindow, MaxOutput: source.MaxOutput, Concurrency: source.Concurrency, System: role.Content + "\n仅分析宿主提供的状态快照，不执行操作，不推断具体保护机制；只建议人工核对授权配置或服务端日志。计数不能证明某个目标接口已经覆盖。", Prompt: "返回单个 JSON，包含原样的 run_id、session_id、中文 summary 和 next_check。只根据以下快照判断：" + string(snapshot)}
	_ = rt.captureDoctorEvent(task, "抓包异常，已启动只读快照诊断。")
	job, cancel := context.WithTimeout(ctx, captureDoctorTimeout)
	defer cancel()
	output, runErr := rt.captureDoctorRun(job, spec, agent.Callbacks{Usage: func(sid string, u agent.TokenUsage) error {
		return rt.store.recordTokenUsage(task.ID, sid, tokenCounters(u), "capture_doctor")
	}})
	fail := func(message string) string { _ = rt.captureDoctorEvent(task, message); return "\n" + message }
	if job.Err() != nil || runErr != nil {
		return fail("本轮抓包诊断中断或失败，未发布结果，也未复用历史结论。")
	}
	var result captureDoctorResult
	if len(output) > 16384 || json.Unmarshal([]byte(output), &result) != nil || result.RunID != run.ID || result.SessionID != sessionID || strings.TrimSpace(result.Summary) == "" || strings.TrimSpace(result.NextCheck) == "" {
		return fail("本轮抓包诊断未返回有效的本轮结果，未发布诊断。")
	}
	raw, _ := json.Marshal(result)
	if err = workspaceWrite(root, filepath.Join(relative, "capture-facts.json"), raw); err != nil {
		return fail("本轮抓包诊断未能归档，未发布结果。")
	}
	err = rt.store.transaction(func(tx *sql.Tx) error {
		if err := job.Err(); err != nil {
			return err
		}
		current, err := get[Task](tx, "task", task.ID)
		if err != nil {
			return err
		}
		current.Evidence = append(current.Evidence, Evidence{ID: id("evidence"), Module: "backend", Kind: "capture_doctor", Title: "抓包诊断建议（只读，非验证证据）", Content: string(raw), CreatedAt: now()})
		event(&current, "capture_doctor", "只读抓包诊断完成："+truncateText(result.Summary, 400)+"；建议："+truncateText(result.NextCheck, 300))
		return save(tx, "task", task.ID, current)
	})
	if err != nil {
		return fail("本轮抓包诊断未能登记，不作为当前结论。")
	}
	return "\n本轮只读抓包诊断已登记，供人工核对；诊断建议不是业务报文或执行指令。" + captureDiagnosis(state)
}

func (rt *RuntimeIntegration) captureDoctorEvent(t Task, message string) error {
	return rt.store.transaction(func(tx *sql.Tx) error {
		current, e := get[Task](tx, "task", t.ID)
		if e != nil {
			return e
		}
		event(&current, "capture_doctor", truncateText(message, 900))
		return save(tx, "task", t.ID, current)
	})
}

func firstText(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
