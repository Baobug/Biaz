package platform

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"baiz/internal/device"
)

// reportProfile is the source of the first chapter: what was tested, on which
// device and account, and which tools the host actually observed in use.
type reportProfile struct {
	Module      string            `json:"module"`
	Scope       []string          `json:"scope,omitempty"`
	Account     string            `json:"account"`
	StartedAt   string            `json:"started_at,omitempty"`
	EndedAt     string            `json:"ended_at,omitempty"`
	Environment reportEnvironment `json:"environment"`
}

type reportEnvironment struct {
	Tools     []string `json:"tools,omitempty"`
	Commands  int      `json:"commands,omitempty"`
	Frida     string   `json:"frida,omitempty"`
	Traffic   bool     `json:"traffic_capture,omitempty"`
	Packets   int64    `json:"captured_packets,omitempty"`
	HTTPS     string   `json:"https_decryption,omitempty"`
	UIActions int      `json:"ui_actions,omitempty"`
	Roles     []string `json:"roles,omitempty"`
	Skills    []string `json:"skills,omitempty"`
}

// reportRejected is a path the host tried and could not reproduce. It is
// listed so readers do not mistake silence for an untested surface.
type reportRejected struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Detail      string   `json:"detail,omitempty"`
	EvidenceIDs []string `json:"evidence_ids,omitempty"`
}

var reportGoalSection = regexp.MustCompile(`【([^【】\n]{1,40})】`)

func reportScope(goal string) []string {
	var scope []string
	for _, m := range reportGoalSection.FindAllStringSubmatch(goal, -1) {
		if title := strings.TrimSpace(m[1]); strings.Contains(title, "目标") && !slices.Contains(scope, title) {
			scope = append(scope, title)
		}
	}
	return scope
}

func reportLoginStatus(status string) string {
	switch status {
	case "not_requested":
		return "未申请"
	case "preparing":
		return "准备中"
	case "awaiting_login":
		return "等待用户登录"
	case "confirming":
		return "确认中"
	case "interrupted":
		return "已中断"
	case "cancelled":
		return "已取消"
	case "failed":
		return "失败"
	}
	return status
}

func reportAccount(login *TaskLoginPreparation) string {
	if login == nil {
		return "未登记测试账号"
	}
	switch login.Mode {
	case "skip":
		return "未使用测试账号（创建任务时选择跳过登录准备）"
	case "install":
		switch login.Status {
		case "ready":
			text := "用户确认已登录的自有测试账号（是否可用以只读验证为准）"
			if n := len(login.CredentialIDs); n > 0 {
				text += fmt.Sprintf("；已保存 %d 条会话凭证观察", n)
			}
			return text
		case "":
			return "登录准备未登记"
		default:
			return "登录准备未完成（" + reportLoginStatus(login.Status) + "）"
		}
	}
	return "未登记测试账号"
}

var reportCommandSplit = regexp.MustCompile(`\|\||&&|;|\||\n`)

// Only tools whose name is unambiguous are listed; a shell pipeline, Python
// or Node invocation says nothing about which test tool was used.
var reportToolLabels = map[string]string{
	"adb": "ADB", "adb.exe": "ADB",
	"frida": "Frida", "frida-ps": "Frida", "frida-ls-devices": "Frida", "frida-trace": "Frida",
	"frida-discover": "Frida", "frida-server": "Frida",
	"jadx": "JADX", "jadx-gui": "JADX", "apktool": "apktool", "objection": "Objection",
	"mitmdump": "mitmproxy", "mitmproxy": "mitmproxy", "mitmweb": "mitmproxy", "drozer": "Drozer",
}

func reportCommandTools(command string) []string {
	var found []string
	for _, segment := range reportCommandSplit.Split(command, -1) {
		for _, token := range strings.Fields(segment) {
			if strings.Contains(token, "=") {
				continue
			}
			name := strings.Trim(token, `"'`)
			if i := strings.LastIndexAny(name, `/\`); i >= 0 {
				name = name[i+1:]
			}
			if label, ok := reportToolLabels[name]; ok && !slices.Contains(found, label) {
				found = append(found, label)
			}
			break
		}
	}
	return found
}

func reportHTTPSLabel(decryption string) string {
	switch decryption {
	case "decrypted":
		return "已解密"
	case "partial":
		return "部分可解密"
	case "app_rejected":
		return "App 拒绝解密代理"
	case "blocked":
		return "解密被阻塞"
	case "awaiting_app":
		return "未观察到可解密流量"
	}
	return ""
}

func reportTaskProfile(t Task) reportProfile {
	profile := reportProfile{Module: moduleName(t.Module), Scope: reportScope(t.Goal), Account: reportAccount(t.Login), StartedAt: t.StartedAt, EndedAt: t.EndedAt}
	env := &profile.Environment
	env.Commands = len(t.Commands)
	tools := map[string]bool{}
	for _, c := range t.Commands {
		for _, label := range reportCommandTools(c.Command) {
			tools[label] = true
		}
	}
	for label := range tools {
		env.Tools = append(env.Tools, label)
	}
	sort.Strings(env.Tools)
	if c := t.DeviceCapture; c != nil {
		env.Traffic, env.Packets, env.UIActions = t.DeviceTraffic, c.Packets, c.UIActions
		if c.DebuggerClient != "" {
			env.Frida = strings.TrimSpace("Frida " + c.DebuggerVersion)
		}
		env.HTTPS = reportHTTPSLabel(c.HTTPS.Decryption)
	}
	roles, skills := map[string]bool{}, map[string]bool{}
	for _, use := range t.CapabilityUses {
		switch use.Kind {
		case "agent":
			// The report's own writer, the background recorder and whoever the
			// writer delegates to are delivery machinery, not part of the test.
			if use.Source == "report_writer" || use.Source == "intel_recorder" || use.Module == "report" {
				continue
			}
			if use.Name != "" && !roles[use.Name] {
				roles[use.Name] = true
				env.Roles = append(env.Roles, use.Name)
			}
		case "skill":
			if use.Name != "" && !skills[use.Name] {
				skills[use.Name] = true
				env.Skills = append(env.Skills, use.Name)
			}
		}
	}
	return profile
}

func reportRejectedPaths(t Task) []reportRejected {
	var out []reportRejected
	seen := map[string]bool{}
	add := func(id, title, detail string, refs []string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, reportRejected{ID: id, Title: title, Detail: strings.TrimSpace(detail), EvidenceIDs: refs})
	}
	if t.Validation != nil {
		for _, c := range t.Validation.Candidates {
			if c.Status == "not_reproduced" {
				add(c.FindingID, c.Title, c.Detail, c.EvidenceIDs)
			}
		}
	}
	if t.Mode != "simulation" {
		for _, f := range t.Findings {
			if f.Verdict != "not_reproduced" {
				continue
			}
			detail, refs := f.Description, slices.Clone(f.EvidenceIDs)
			if v := f.DynamicValidation; v != nil {
				if v.Detail != "" {
					detail = v.Detail
				}
				refs = append(refs, v.EvidenceIDs...)
			}
			add(f.ID, f.Title, detail, refs)
		}
	}
	return out
}

func reportStoredDevice(t Task) *device.Device {
	if t.DeviceCapture == nil {
		return nil
	}
	return t.DeviceCapture.Device
}

// lookupReportDevice reads the live inventory for a task that never stored a
// device snapshot. It only reads build properties and changes nothing.
func (rt *RuntimeIntegration) lookupReportDevice(ctx context.Context, serial string) *device.Device {
	if serial == "" || rt.devices == nil || rt.devices.manager == nil {
		return nil
	}
	bounded, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	inventory, err := rt.devices.manager.Inventory(bounded)
	if err != nil {
		return nil
	}
	for _, d := range inventory.Devices {
		if d.Serial != serial {
			continue
		}
		return &device.Device{Serial: d.Serial, Platform: d.Platform, State: d.State, Model: d.Model, DeviceName: d.DeviceName, AndroidVersion: d.AndroidVersion, SDKLevel: d.SDKLevel, ABI: d.ABI, Emulator: d.Emulator, RootStatus: d.RootStatus}
	}
	return nil
}

const (
	maxReportPendingObservations    = 6
	maxReportPendingObservationText = 3000
)

// pendingObservations exposes the raw host records behind a candidate's
// evidence references so the writer can describe them without re-testing.
func (rt *RuntimeIntegration) pendingObservations(t Task, refs []string) []reportObservation {
	seen := map[string]bool{}
	out := []reportObservation{}
	add := func(ref, kind, at, text string) {
		if ref == "" || seen[ref] || len(out) >= maxReportPendingObservations || strings.TrimSpace(text) == "" {
			return
		}
		seen[ref] = true
		out = append(out, reportObservation{ID: ref, Kind: kind, At: at, Text: truncateText(text, maxReportPendingObservationText)})
	}
	for _, ref := range refs {
		for _, e := range t.Evidence {
			if e.ID == ref {
				add(ref, e.Kind, e.CreatedAt, e.Content)
			}
		}
		for _, c := range t.Commands {
			if c.ID == ref || c.ItemID == ref {
				add(ref, "command", c.CreatedAt, c.Command+"\n"+c.Output)
			}
		}
		if d, e := rt.store.trafficDetail(t.ProjectID, t.ID, ref); e == nil && d.PayloadKind == "http_plaintext" && d.State == "completed" {
			add(ref, "http_plaintext", d.StartedAt, reportPacketPlain(reportPacket(d, true)+"\n"+reportPacket(d, false)))
		}
	}
	_ = rt.store.transaction(func(tx *sql.Tx) error {
		for _, ref := range refs {
			if e, eErr := get[ProbeEvent](tx, "probe_event", ref); eErr == nil && e.TaskID == t.ID && e.ProjectID == t.ProjectID {
				add(ref, e.Kind, e.CreatedAt, e.Data)
			}
		}
		return nil
	})
	return out
}
