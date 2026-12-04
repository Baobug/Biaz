package platform

import (
	"baiz/internal/localtime"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

type FeatureCheck struct {
	Category    string   `json:"category"`
	Status      string   `json:"status"`
	Detail      string   `json:"detail"`
	EvidenceIDs []string `json:"evidence_ids"`
}
type FeatureCoverage struct {
	Module    string         `json:"module,omitempty"`
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Action    string         `json:"action"`
	Identity  string         `json:"identity"`
	Endpoint  string         `json:"endpoint"`
	Object    string         `json:"object"`
	Checks    []FeatureCheck `json:"checks"`
	UpdatedAt string         `json:"updated_at"`
	RunID     string         `json:"run_id"`
}
type ValidationAttempt struct {
	Proof       *ValidationProof `json:"proof,omitempty"`
	ID          string           `json:"id"`
	FindingID   string           `json:"finding_id"`
	RunID       string           `json:"run_id"`
	Status      string           `json:"status"`
	Detail      string           `json:"detail"`
	EvidenceIDs []string         `json:"evidence_ids"`
	StartedAt   string           `json:"started_at"`
	CompletedAt string           `json:"completed_at"`
}
type CommandObservation struct {
	ItemID    string `json:"item_id,omitempty"`
	ThreadID  string `json:"thread_id,omitempty"`
	CWD       string `json:"cwd,omitempty"`
	ID        string `json:"id"`
	RunID     string `json:"run_id"`
	Command   string `json:"command"`
	Output    string `json:"output"`
	ExitCode  *int   `json:"exit_code"`
	CreatedAt string `json:"created_at"`
}

func (rt *RuntimeIntegration) registerWorkRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/internal/work/skill_load", rt.handleSkillLoad)
	for _, name := range []string{"device_status", "device_app_start", "device_hook_start", "validation_setup", "validation_status", "validation_begin", "validation_record", "feature_record", "work_evidence", "device_proxy_mode", "device_https_verify"} {
		mux.HandleFunc("POST /api/internal/work/"+name, rt.handleWork)
	}
}
func (rt *RuntimeIntegration) handleWork(w http.ResponseWriter, r *http.Request) {
	session := rt.requestIntelSession(w, r)
	if session == nil {
		return
	}
	op := strings.TrimPrefix(r.URL.Path, "/api/internal/work/")
	var body struct {
		FindingID   string           `json:"finding_id"`
		AttemptID   string           `json:"attempt_id"`
		Status      string           `json:"status"`
		Detail      string           `json:"detail"`
		EvidenceIDs []string         `json:"evidence_ids"`
		Mode        string           `json:"mode"`
		Feature     *FeatureCoverage `json:"feature"`
		EndpointIDs []string         `json:"endpoint_ids"`
		Proof       *ValidationProof `json:"proof,omitempty"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	session.mu.Lock()
	d := session.device
	session.mu.Unlock()
	if slices.Contains([]string{"device_status", "validation_setup", "device_app_start", "device_hook_start", "device_proxy_mode", "device_https_verify"}, op) {
		if d == nil {
			respond(w, 200, map[string]any{"status": "blocked", "error": "本运行未启用选定 App 的设备采集；检查设备服务、样本与任务方向"}, nil)
			return
		}
		var e error
		if op == "device_proxy_mode" {
			if d.status().Status != "ready" {
				respond(w, 409, nil, bad("设备转发尚未准备"))
				return
			}
			if body.Mode != "mitm" && body.Mode != "opaque" {
				respond(w, 400, nil, bad("mode 必须是 opaque 或 mitm"))
				return
			}
			if d.t.HTTPSMode == "auto" && body.Mode == "opaque" {
				respond(w, 409, nil, bad("当前任务要求 HTTPS 解密，不能静默退回密文，请记录证书或应用适配阻塞"))
				return
			}
			d.relay.MITM.Store(body.Mode == "mitm")
			respond(w, 200, map[string]any{"mode": body.Mode, "ca_pem": d.relay.CA(), "note": "mitm 仅用于已信任该 CA 的测试 App；不修改系统信任、不绕过证书固定；不支持时恢复 opaque 并记录覆盖缺口"}, nil)
			return
		}
		if op == "device_https_verify" {
			if d.t.HTTPSMode != "auto" {
				respond(w, 409, nil, bad("当前任务未启用自动 HTTPS 准备"))
				return
			}
			d.verifyHTTPS()
			respond(w, 200, d.status(), nil)
			return
		}
		if op == "device_app_start" {
			e = d.appStart()
		}
		if op == "device_status" && d.status().Debugger == "ready" {
			d.debugMu.Lock()
			if err := d.checkDebugger(r.Context()); err != nil {
				d.debuggerBlocked(err)
			}
			d.debugMu.Unlock()
		}
		if op == "device_hook_start" {
			if e = d.waitPrepared(r.Context()); e == nil {
				e = d.prepareDebugger()
			}
			if e == nil {
				e = d.hook()
			}
		}
		respond(w, 200, d.status(), e)
		return
	}
	var out any
	var gateError error
	e := rt.store.transaction(func(tx *sql.Tx) error {
		t, e := get[Task](tx, "task", session.taskID)
		if e != nil {
			return e
		}
		q, e := get[QueueEntry](tx, moduleQueueKind, session.queueID)
		if e != nil {
			return e
		}
		if q.Status != "running" || t.ProjectID != session.projectID {
			return &Error{409, "运行已结束"}
		}
		switch op {
		case "work_evidence":
			rows, e := tx.Query("SELECT metadata FROM traffic WHERE task_id=? AND run_id=? ORDER BY started_at DESC LIMIT 50", t.ID, session.runID)
			if e != nil {
				return e
			}
			flows := []TrafficEntry{}
			for rows.Next() {
				var raw []byte
				if e = rows.Scan(&raw); e != nil {
					rows.Close()
					return e
				}
				var v TrafficEntry
				if e = json.Unmarshal(raw, &v); e != nil {
					rows.Close()
					return e
				}
				flows = append(flows, v)
			}
			e = rows.Err()
			rows.Close()
			if e != nil {
				return e
			}
			commands := []CommandObservation{}
			for _, c := range t.Commands {
				if c.RunID == session.runID {
					commands = append(commands, c)
				}
			}
			if len(commands) > 50 {
				commands = commands[len(commands)-50:]
			}
			uiRows, e := uiEvidenceRows(tx, t.ID, session.runID)
			if e != nil {
				return e
			}
			out = map[string]any{"flows": flows, "commands": commands, "ui": uiRows}
			return nil
		case "validation_status":
			pending := validationPendingWork(t)
			out = map[string]any{"validation": t.Validation, "attempts": t.ValidationAttempts, "features": t.Features, "goal_review": t.GoalReview, "goal_hash": taskGoalHash(t), "pending_count": len(pending), "pending_work": pending, "required_next": "pending_work含待处理（pending）/进行中（running）/待补证（needs_evidence）；全部处理或明确阻塞后提交完整goal_review，不以旧候选数量收尾"}
			return nil
		case "feature_record":
			if q.Module != "backend" && q.Module != "reverse" && q.Module != validationModule {
				return bad("功能覆盖仅在主模块或验证补证阶段登记")
			}
			f := body.Feature
			if f == nil || strings.TrimSpace(f.Name) == "" || len(f.Name) > 200 || len(f.Action) > 1000 || len(f.Identity) > 500 || len(f.Endpoint) > 2000 || len(f.Object) > 500 || len(f.Checks) > 12 {
				return bad("功能点结构或长度无效")
			}
			featureModule := q.Module
			if q.Module == validationModule {
				featureModule = f.Module
				if featureModule == "" && t.Module != "both" {
					featureModule = t.Module
				}
				if !slices.Contains(selectedModules(t), featureModule) {
					return bad("验证补证须声明任务所选feature.module方向")
				}
			}
			if f.Endpoint != "" && !targetInScope(f.Endpoint, mustProjectScope(tx, t.ProjectID)) {
				return bad("功能点接口超出范围")
			}
			seen := map[string]bool{}
			for _, check := range f.Checks {
				if seen[check.Category] || !slices.Contains([]string{"authentication", "session", "authorization", "injection", "sensitive_data", "file_handling", "business_logic"}, check.Category) || !slices.Contains([]string{"not_tested", "tested", "blocked", "not_applicable"}, check.Status) || len(check.Detail) > 4000 || len(check.EvidenceIDs) > 20 {
					return bad("检查分类、状态或证据数量无效")
				}
				seen[check.Category] = true
				if check.Status != "not_tested" && strings.TrimSpace(check.Detail) == "" {
					return bad("检查结果需说明实际观察、不适用或阻塞原因")
				}
				if check.Status == "tested" {
					if len(check.EvidenceIDs) == 0 {
						return bad("tested 必须引用实际观察证据")
					}
					if e = checkWorkRefs(tx, t, session.runID, "", check.EvidenceIDs, true); e != nil {
						return e
					}
					if featureModule == "backend" {
						found, e := hasPlaintextWorkRef(tx, t.ID, session.runID, check.EvidenceIDs)
						if e != nil {
							return e
						}
						if !found {
							return bad("服务端 tested 必须引用本运行实际 HTTP 明文请求/响应，命令或密文不能替代")
						}
					}
				}
			}
			if f.Checks == nil {
				f.Checks = []FeatureCheck{}
			}
			for i := range f.Checks {
				if f.Checks[i].EvidenceIDs == nil {
					f.Checks[i].EvidenceIDs = []string{}
				}
			}
			f.RunID = session.runID
			f.Module = featureModule
			f.UpdatedAt = now()
			if f.ID == "" {
				if len(t.Features) >= 256 {
					return bad("功能点超过256项")
				}
				f.ID = id("feature")
				t.Features = append(t.Features, *f)
			} else {
				found := false
				for i, v := range t.Features {
					if v.ID == f.ID {
						if v.Module != "" && v.Module != featureModule {
							return bad("不能覆盖另一方向的功能记录")
						}
						t.Features[i] = *f
						found = true
						break
					}
				}
				if !found {
					return errNotFound
				}
			}
			if len(body.EndpointIDs) > 0 {
				if len(body.EndpointIDs) > 50 {
					return bad("endpoint_ids 过多")
				}
				for _, endpointID := range body.EndpointIDs {
					if _, e = recordEndpointFeatureTx(tx, t, session.runID, *f, endpointID); e != nil {
						return e
					}
				}
			}
			out = f
		case "validation_begin", "validation_record":
			if q.Module != validationModule || t.Validation == nil {
				return bad("仅动态验证阶段可登记复现")
			}
			if len(body.Detail) > 8000 || len(body.EvidenceIDs) > 20 {
				return bad("验证结果过长")
			}
			index := -1
			for i, c := range t.Validation.Candidates {
				if c.FindingID == body.FindingID {
					index = i
					break
				}
			}
			if index < 0 {
				return errNotFound
			}
			c := &t.Validation.Candidates[index]
			if op == "validation_begin" {
				if validationTerminal(c.Status) {
					return &Error{409, "候选已完成，不重复执行；需由goal_review指定retry_candidate_ids安排补测"}
				}
				if mobileValidation(t) {
					c.Hypothesis = hypothesisForCandidateTx(tx, t, *c)
					if missing := hypothesisMissing(c.Hypothesis); len(missing) > 0 {
						if e = reworkHypothesisTx(tx, &t, c, session.runID); e != nil {
							return e
						}
						gateError = &Error{409, c.Detail + "；已打回共享黑板 rework/" + c.FindingID}
						out = map[string]any{"status": "needs_evidence", "missing": missing}
						return save(tx, "task", t.ID, t)
					}
					if e = validateHypothesisTx(tx, t, c.Hypothesis); e != nil {
						return e
					}
					gate := evaluateLoginGate(t)
					if gate.State == "waiting_user" {
						if _, e = applyLoginGateTx(tx, &t, &q); e != nil {
							return e
						}
						gateError = &Error{409, gate.Reason}
						return nil
					}
					if gate.State == "waived" && *c.Hypothesis.RequiresLogin {
						return &Error{409, "候选依赖登录态，不能用无登录结果代替"}
					}
				}
				if c.Status == "running" {
					if a := findAttempt(&t, c.AttemptID); a != nil && a.RunID == session.runID {
						out = a
						return nil
					}
				}
				for _, v := range t.Validation.Candidates {
					if v.Status == "running" && v.FindingID != c.FindingID {
						return &Error{409, "先完成当前候选"}
					}
					if !validationTerminal(v.Status) && v.Priority > c.Priority {
						return &Error{409, "请先处理更高优先级候选"}
					}
				}
				a := ValidationAttempt{ID: id("attempt"), FindingID: c.FindingID, RunID: session.runID, Status: "running", StartedAt: now(), EvidenceIDs: []string{}}
				if len(t.ValidationAttempts) >= 1024 {
					return bad("验证尝试超过1024次")
				}
				t.ValidationAttempts = append(t.ValidationAttempts, a)
				c.Status = "running"
				c.AttemptID = a.ID
				c.UpdatedAt = now()
				out = a
			} else {
				// A partial receipt may be supplemented within the same live run;
				// it must continue to describe exactly the original observation.
				resumePartial := c.Status == "unverified" && c.AttemptID == body.AttemptID && body.Status == "reproduced"
				if c.Status != "running" && !resumePartial || c.AttemptID != body.AttemptID {
					return &Error{409, "请先开始当前候选尝试"}
				}
				a := findAttempt(&t, c.AttemptID)
				if a == nil || a.RunID != session.runID {
					return bad("不能引用历史运行的尝试")
				}
				if resumePartial {
					if a.Status != "unverified" || !sameCustomPageReceipt(a.Proof, body.Proof) {
						return bad("补充核对必须沿用原尝试的投递、接收及原值")
					}
					for _, ref := range a.EvidenceIDs {
						if !slices.Contains(body.EvidenceIDs, ref) {
							body.EvidenceIDs = append(body.EvidenceIDs, ref)
						}
					}
					if len(body.EvidenceIDs) > 20 {
						return bad("验证结果证据超过20条")
					}
				}
				if !validationTerminal(body.Status) || strings.TrimSpace(body.Detail) == "" {
					return bad("需提交逐项结论与原因")
				}
				if body.Proof != nil {
					if body.Status != "reproduced" && body.Status != "unverified" {
						return bad("custom_page仅用于reproduced或unverified；阴性结论仍须真实对照")
					}
					// These references are already explicit in the submitted proof.
					// Complete the list, then validate all references against host
					// records below; this never invents or chooses an observation.
					proofRefs := append([]string{body.Proof.DeliveryEvidenceID, body.Proof.RequestEvidenceID}, body.Proof.ConfirmationEvidenceIDs...)
					for _, ref := range proofRefs {
						if ref != "" && !slices.Contains(body.EvidenceIDs, ref) {
							body.EvidenceIDs = append(body.EvidenceIDs, ref)
						}
					}
					if len(body.EvidenceIDs) > 20 {
						return bad("补齐proof引用后证据超过20条")
					}
					if e = rt.store.checkCustomPageProof(tx, t, *a, body.EvidenceIDs, body.Proof, body.Status == "unverified"); e != nil {
						return e
					}
					if e = checkAttemptProbeRefs(tx, t, *a, body.EvidenceIDs, body.Status, true); e != nil {
						return e
					}
				} else if e = checkAttemptProbeRefs(tx, t, *a, body.EvidenceIDs, body.Status); e != nil {
					return e
				}
				if e = checkGateVariantMatrix(tx, t, *c, *a, body.Status); e != nil {
					return e
				}
				if body.Status == "reproduced" || body.Status == "not_reproduced" || body.Proof != nil {
					if len(body.EvidenceIDs) == 0 {
						return bad("复现结论必须引用实际流量或命令观察")
					}
					if e = checkWorkRefs(tx, t, session.runID, a.StartedAt, body.EvidenceIDs, true); e != nil {
						return e
					}
				}
				if body.Proof != nil {
					probe, e := get[ProbeRecord](tx, "probe_server", body.Proof.ProbeID)
					if e != nil {
						return e
					}
					page, e := get[ProbeEvent](tx, "probe_event", body.Proof.PageEvidenceID)
					if e != nil {
						return e
					}
					receipt, e := json.Marshal(map[string]any{"attempt_id": a.ID, "proof": body.Proof, "probe": probe, "page_loaded": page})
					if e != nil {
						return e
					}
					receiptID := validationProofEvidenceID(a.ID)
					if resumePartial {
						receiptID = id("evidence")
					}
					t.Evidence = append(t.Evidence, Evidence{ID: receiptID, Module: validationModule, Kind: "validation_proof", Title: "宿主自定义页面验证收据", Content: string(receipt), CreatedAt: now()})
					if resumePartial {
						body.EvidenceIDs = append(body.EvidenceIDs, receiptID)
					}
					if !slices.Contains(body.EvidenceIDs, page.ID) {
						body.EvidenceIDs = append(body.EvidenceIDs, page.ID)
					}
					if len(body.EvidenceIDs) > 20 {
						return bad("验证结果含宿主收据后超过20条，请减少引用")
					}
				}
				a.Proof = body.Proof
				a.Status = body.Status
				a.Detail = body.Detail
				a.EvidenceIDs = body.EvidenceIDs
				if a.EvidenceIDs == nil {
					a.EvidenceIDs = []string{}
				}
				a.CompletedAt = now()
				c.Status = a.Status
				c.Detail = a.Detail
				c.EvidenceIDs = a.EvidenceIDs
				c.UpdatedAt = now()
				evidenceID := id("evidence")
				t.Evidence = append(t.Evidence, Evidence{ID: evidenceID, Module: validationModule, Title: "动态验证 · " + c.Title, Kind: "validation_attempt", Content: fmt.Sprintf("%s\n%s\n引用：%s", a.Status, a.Detail, strings.Join(a.EvidenceIDs, ", ")), CreatedAt: now()})
				for i := range t.Findings {
					if t.Findings[i].ID == c.FindingID {
						// A later incomplete or negative attempt is a separate
						// observation, not permission to erase a prior confirmation.
						if t.Findings[i].Verdict == "verified_dynamic" && t.Findings[i].DynamicValidation != nil && t.Findings[i].DynamicValidation.Status == "verified" {
							continue
						}
						status := "unverified"
						if a.Status == "blocked" {
							status = "blocked"
						}
						if a.Status == "reproduced" {
							status = "performed"
						}
						if a.Status == "not_reproduced" {
							status = "not_reproduced"
						}
						t.Findings[i].DynamicValidation = &DynamicValidation{Status: status, Detail: a.Detail, EvidenceIDs: []string{evidenceID}}
						t.Findings[i].EvidenceIDs = append(t.Findings[i].EvidenceIDs, evidenceID)
					}
				}
				event(&t, "validation", c.Title+"："+a.Status)
				out = a
			}
		default:
			return bad("未知任务工具")
		}
		return save(tx, "task", t.ID, t)
	})
	if e == nil && gateError != nil {
		e = gateError
	}
	respond(w, 200, out, e)
}

func hasPlaintextWorkRef(tx *sql.Tx, taskID, runID string, refs []string) (bool, error) {
	for _, ref := range refs {
		var raw []byte
		var state string
		e := tx.QueryRow("SELECT metadata,state FROM traffic WHERE id=? AND task_id=? AND run_id=?", ref, taskID, runID).Scan(&raw, &state)
		if e == sql.ErrNoRows {
			continue
		}
		if e != nil {
			return false, e
		}
		var flow TrafficEntry
		if e = json.Unmarshal(raw, &flow); e != nil {
			return false, e
		}
		flow.State = state
		kind := flow.PayloadKind
		if kind == "" {
			kind = legacyPayloadKind(flow)
		}
		if state == "completed" && kind == "http_plaintext" {
			return true, nil
		}
	}
	return false, nil
}
func findAttempt(t *Task, id string) *ValidationAttempt {
	for i := range t.ValidationAttempts {
		if t.ValidationAttempts[i].ID == id {
			return &t.ValidationAttempts[i]
		}
	}
	return nil
}
func mustProjectScope(tx *sql.Tx, pid string) []string {
	p, e := get[Project](tx, "project", pid)
	if e != nil {
		return []string{"invalid-scope"}
	}
	return p.Scope
}
func checkWorkRefs(tx *sql.Tx, t Task, runID, after string, refs []string, strict bool) error {
	for _, ref := range refs {
		ok := false
		for _, cmd := range t.Commands {
			if cmd.ID == ref && cmd.RunID == runID && executionTimeAtOrAfter(cmd.CreatedAt, after) && cmd.ExitCode != nil {
				ok = true
			}
		}
		if !ok {
			var raw []byte
			e := tx.QueryRow("SELECT metadata FROM traffic WHERE id=? AND task_id=? AND run_id=?", ref, t.ID, runID).Scan(&raw)
			if e == nil {
				var flow TrafficEntry
				if json.Unmarshal(raw, &flow) == nil && !localtime.After(after, flow.StartedAt) {
					kind := flow.PayloadKind
					if kind == "" {
						kind = legacyPayloadKind(flow)
					}
					ok = flow.State == "completed" && kind == "http_plaintext"
					if !strict {
						ok = flow.State != "running" && flow.State != "blocked" && flow.State != "failed"
					}
				}
			} else if e != sql.ErrNoRows {
				return e
			}
		}
		if !ok {
			var observed int
			err := tx.QueryRow(`SELECT count(*) FROM records WHERE id=? AND kind IN ('device_ui_action','device_ui_snapshot') AND json_extract(body,'$.task_id')=? AND json_extract(body,'$.run_id')=? AND json_extract(body,'$.created_at')>=? AND (json_extract(body,'$.status')='observed' OR (json_extract(body,'$.status')='completed' AND length(json_extract(body,'$.after_snapshot_id'))>0))`, ref, t.ID, runID, after).Scan(&observed)
			if err != nil {
				return err
			}
			ok = observed > 0
		}
		if !ok {
			action, err := get[uiAction](tx, "device_ui_action", ref)
			if err != nil && err != errNotFound {
				return err
			}
			if err == nil && action.TaskID == t.ID && action.ProjectID == t.ProjectID && action.RunID == runID && action.Action == "open_url" && action.Status == "completed" && executionTimeAtOrAfter(action.CreatedAt, after) {
				ok, err = goalDeliveryObservedTx(tx, t, action)
				if err != nil {
					return err
				}
			}
		}
		if !ok {
			event, err := get[ProbeEvent](tx, "probe_event", ref)
			if err != nil && err != errNotFound {
				return err
			}
			if err == nil && event.TaskID == t.ID && event.RunID == runID && executionTimeAtOrAfter(event.CreatedAt, after) && event.AttemptID != "" {
				attempt := findAttempt(&t, event.AttemptID)
				ok = attempt != nil && attempt.RunID == runID && attempt.StartedAt == after
			}
		}
		if !ok {
			return bad("证据引用不存在、未完成、时间不匹配或不属于当前运行：" + ref)
		}
	}
	return nil
}
func serverFeaturePolicy() string {
	return `
## 上线前业务功能审查
服务端模块开始先 device_status；采集准备期间可做静态分析，按需使用 device_app_start 与 device_hook_start。网络测试需先 traffic_list 的 plaintext 视图，再 traffic_get 读取实际请求与响应；HTTPS 需 CA 受信任且真实报文可解密。失败使用 issues/diagnostics 排查并标记 blocked，不以 TLS 密文或 Hook 观察替代 HTTP 测试。
从 App 菜单与操作入口、APK 网络调用和实际流量构建“业务功能 → 身份/角色 → 请求接口 → 业务对象”矩阵。用 feature_record 持久化功能点，authentication/session/authorization/injection/sensitive_data/file_handling/business_logic 七类逐项标记 not_tested/tested/blocked/not_applicable。tested 只是实际执行，不等于测试通过或安全；服务端 tested 必须至少引用本运行实际 HTTP 明文流量 ID，命令观察可作补充；detail 写明请求差异、观察与限制。未知身份、版本、对象归属不得当作已知。
认证覆盖匿名与有效身份；会话覆盖过期、退出与令牌边界；授权使用自有的不同角色/租户/对象做差分；注入只做有依据的最小只读证明；敏感信息区分公开配置和真正秘密；文件只用自有测试文件；业务逻辑涉及订单、付款、删除等状态变更时先标 blocked，说明所需沙箱和账号条件。不可为追求覆盖触发真实业务变更。接口存在或 HTTP 200 不代表漏洞，也不代表安全。
所有功能与接口均在当前项目授权范围内。第三方组件、版本、接口与弱信号通过 intel_submit 保存详细来源及作用。候选 findings 保持待复核，由自动追加的动态验证阶段按优先级逐项复现。最终 summary 必须说明实际覆盖、未覆盖和阻塞；不得只报告 SQL/RCE 而遗漏认证与业务功能。
项目维护端点资产目录：真实流量由宿主自动登记；反编译、界面观察或人工分析发现的接口必须用 endpoint_record 登记，feature_record 用 endpoint_ids 锚定。endpoint_list(scope=task) 返回本任务的覆盖统计，按 next_offset 分页直到 null；project 为历史参考。tested 须逐端点匹配本任务、本运行、相同主机/方法/路径的明文请求证据，不继承其他任务结果。声明端点全量检查覆盖时 goal_review 的 coverage 条目加 coverage_target=endpoints；尚有未测接口不得声称检查完整，阻塞/排除说明真实限制，不能伪装成 tested。
`
}

func taskCoverageReport(t Task) string {
	if t.Validation == nil && len(t.Features) == 0 && t.DeviceCapture == nil {
		return ""
	}
	text := "\n## 业务功能与采集覆盖\n\n已执行表示有观察证据，不等于安全或漏洞成立。\n"
	if d := t.DeviceCapture; d != nil {
		text += fmt.Sprintf("\n设备采集：%s；被动 Hook：%s；环境恢复：%s；设备计数：%d；丢弃：%d。%s\n", d.Status, d.Hook, d.Cleanup, d.Packets, d.Dropped, d.Error)
		if d.UI != "" {
			text += fmt.Sprintf("\n本阶段图形界面：%s；真实观察 %d 次，动作尝试 %d 次，已确认并取得新界面 %d 次。%s\n", d.UI, d.UIObservations, d.UIActions, d.UICompleted, d.UIError)
		}
	}
	if len(t.Features) == 0 && t.Module != "reverse" {
		text += "\n未登记业务功能覆盖，不能据此声明已完成上线审查。\n"
	}
	for _, f := range t.Features {
		text += fmt.Sprintf("\n### %s\n\n入口：%s；身份：%s；对象：%s；接口：%s。\n", f.Name, f.Action, f.Identity, f.Object, f.Endpoint)
		for _, c := range f.Checks {
			text += fmt.Sprintf("\n- %s：%s。%s 引用：%s\n", c.Category, c.Status, c.Detail, strings.Join(c.EvidenceIDs, ", "))
		}
	}
	if v := t.Validation; v != nil {
		text += "\n## 自动动态验证\n\n" + v.Status + "：" + v.Summary + "\n"
		for _, c := range v.Candidates {
			kind := "业务候选"
			if c.SourceKind == "intelligence" {
				kind = "研究线索，非业务漏洞结论"
			}
			text += fmt.Sprintf("\n- %s（%s；%s）：%s。%s 引用：%s\n", c.Title, c.Severity, kind, c.Status, c.Detail, strings.Join(c.EvidenceIDs, ", "))
		}
	}
	return text
}
