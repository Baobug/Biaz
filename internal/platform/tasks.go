package platform

import (
	"baiz/internal/guard"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"baiz/internal/localtime"
)

func sortEvents(events []Event) {
	sort.SliceStable(events, func(i, j int) bool { return chronologicalLess(events[j].CreatedAt, events[i].CreatedAt) })
}
func event(t *Task, kind, message string) {
	t.Events = append(t.Events, Event{ID: id("event"), TaskID: t.ID, Kind: kind, Message: message, CreatedAt: now()})
	t.UpdatedAt = now()
}
func node(taskID, suffix, title, kind string, deps ...string) Node {
	if deps == nil {
		deps = []string{}
	}
	return Node{ID: taskID + "_" + suffix, Title: title, Kind: kind, Status: "pending", DependsOn: deps, Summary: "", EvidenceIDs: []string{}}
}
func executionPrefix(t Task, module string) string {
	if (t.Module == "both" || module == "validation") && module != "" {
		return t.ID + "_" + module
	}
	return t.ID
}
func moduleName(module string) string {
	if module == "validation" {
		return "动态验证"
	}
	if module == "backend" {
		return "服务端"
	}
	if module == "reverse" {
		return "客户端"
	}
	return "服务端与客户端"
}
func moduleEntry(t Task, module string) string {
	if module == "reverse" && t.Unpack != nil && t.Unpack.Status == "completed" && t.Unpack.ArtifactSampleID != "" {
		return "sample:" + t.Unpack.ArtifactSampleID
	}
	if t.Module == "both" && module == "reverse" && t.ClientEntry != "" {
		return t.ClientEntry
	}
	return t.Entry
}

// Samples are global resources; each task explicitly freezes the references it
// uses. Backend APK inputs are additional to the HTTP entry, not client entries.
func taskSampleIDs(t Task) []string {
	ids := []string{}
	for _, ref := range []string{t.Entry, t.ClientEntry, "sample:" + t.SampleID} {
		if id, ok := strings.CutPrefix(ref, "sample:"); ok && id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// analysisSampleIDs extends the frozen inputs with the unpacked APK. The
// artifact is analysis-only: dynamic install and device traffic must keep using
// the original sample via taskSampleIDs.
func analysisSampleIDs(t Task) []string {
	ids := taskSampleIDs(t)
	if t.Unpack != nil && t.Unpack.ArtifactSampleID != "" && !slices.Contains(ids, t.Unpack.ArtifactSampleID) {
		ids = append(ids, t.Unpack.ArtifactSampleID)
	}
	return ids
}
func requireTaskSamplesTx(tx *sql.Tx, t Task) error {
	for _, id := range taskSampleIDs(t) {
		if _, err := get[Sample](tx, "sample", id); err != nil {
			if err == errNotFound {
				return bad("任务关联的样本已不存在，请重新选择样本创建任务")
			}
			return err
		}
	}
	return nil
}
func moduleNodes(t Task, module string) []Node {
	prefix := executionPrefix(t, module)
	discoverTitle := "测绘 App 资产、身份、接口与对象"
	analyzeTitle := "构建认证授权、输入解析与基础设施假设"
	dynamicTitle := "多角色对象权限动态验证（模拟）"
	if module == "reverse" {
		discoverTitle = "测绘客户端入口、凭证与本地信任边界"
		analyzeTitle = "分析凭证流、私有数据与 App UID 执行候选"
		dynamicTitle = "客户端运行时动态复核（模拟）"
	}
	nodes := []Node{node(prefix, "discover", discoverTitle, "discovery"), node(prefix, "analyze", analyzeTitle, "analysis", prefix+"_discover"), node(prefix, "dynamic", dynamicTitle, "dynamic", prefix+"_analyze")}
	for i := range nodes {
		nodes[i].Module = module
	}
	return nodes
}
func newTask(projectID, name, module, entry, goal, taskID string) Task {
	t := Task{ID: taskID, ProjectID: projectID, Name: name, Module: module, Entry: entry, Goal: goal, Status: "draft", Mode: "simulation", GraphVersion: 1, Nodes: []Node{}, Events: []Event{}, Evidence: []Evidence{}, Findings: []Finding{}, Messages: []Message{}, CreatedAt: now(), UpdatedAt: now()}
	policy := auditPolicy()
	t.Methodology = &policy
	deps := []string{}
	if module == "both" {
		backend := moduleNodes(t, "backend")
		reverse := moduleNodes(t, "reverse")
		// Interleave independent module stages; each module retains its own evidence dependencies.
		for i := 0; i < len(backend); i++ {
			t.Nodes = append(t.Nodes, backend[i], reverse[i])
		}
		deps = append(deps, backend[2].ID, reverse[2].ID)
	} else {
		nodes := moduleNodes(t, module)
		t.Nodes = append(t.Nodes, nodes...)
		deps = append(deps, nodes[2].ID)
	}
	t.Nodes = append(t.Nodes, node(t.ID, "report", "核对证据、覆盖限制并生成报告", "report", deps...))
	event(&t, "planner", "模拟 Planner 已根据起点与终点创建任务图 v1；尚未调用模型或真实测试工具。")
	return t
}

type TaskOptions struct {
	LoginMode      string
	HTTPSMode      string
	AutoValidation bool
	DeviceSerial   string
	ClientEntry    string
	SampleID       string
	SerialQueue    bool
	Mode           string
	Runtime        ExecutionSelection
}

func (s *Store) CreateTask(projectID, name, module, entry, goal string) (Task, error) {
	return s.CreateTaskWithOptions(projectID, name, module, entry, goal, TaskOptions{})
}
func (s *Store) CreateTaskWithOptions(projectID, name, module, entry, goal string, options TaskOptions) (Task, error) {
	var out Task
	name = strings.TrimSpace(name)
	entry = strings.TrimSpace(entry)
	goal = strings.TrimSpace(goal)
	options.ClientEntry = strings.TrimSpace(options.ClientEntry)
	options.SampleID = strings.TrimSpace(options.SampleID)
	if name == "" || len(name) > 200 || goal == "" || len(goal) > 8000 || len(entry) > 4000 || len(options.ClientEntry) > 4000 || len(options.SampleID) > 128 {
		return out, bad("任务名称、入口和终点必填，内容不能超过长度限制")
	}
	if module != "backend" && module != "reverse" && module != "both" {
		return out, bad("module 仅支持 backend、reverse 或 both")
	}
	if module != "both" && options.ClientEntry != "" {
		return out, bad("client_entry 仅适用于服务端与客户端组合任务")
	}
	e := s.transaction(func(tx *sql.Tx) error {
		p, _, e := contextInTx(tx, projectID, "", true)
		if e != nil {
			return e
		}
		validateEntry := func(value string, allowSample bool) error {
			if strings.HasPrefix(value, "sample:") {
				if !allowSample {
					return bad("服务端入口必须为授权 HTTP(S) URL，样本仅支持客户端分析")
				}
				if _, e := get[Sample](tx, "sample", strings.TrimPrefix(value, "sample:")); e != nil {
					if e == errNotFound {
						return bad("样本不存在")
					}
					return e
				}
				return nil
			}
			if !targetInScope(value, p.Scope) {
				return bad("入口不匹配项目授权范围，控制面已拒绝越界目标")
			}
			return nil
		}
		discovery := entry == "" && module == "backend" && options.Mode == "native"
		if discovery {
			if options.SampleID == "" {
				return bad("未知服务端入口时，请先选择 Android APK 样本")
			}
			if !options.Runtime.Network {
				return bad("接口采集需要启用设备网络")
			}
		} else if e = validateEntry(entry, module == "reverse"); e != nil {
			return e
		}
		if module == "both" && options.ClientEntry != "" {
			if e = validateEntry(options.ClientEntry, true); e != nil {
				return e
			}
		}
		if options.SampleID != "" {
			sample, err := get[Sample](tx, "sample", options.SampleID)
			if e = err; e != nil {
				if e == errNotFound {
					return bad("测试样本不存在，请先在样本库上传或采集")
				}
				return e
			}
			if discovery && (sample.Platform != "android" || !strings.HasSuffix(strings.ToLower(sample.Name), ".apk")) {
				return bad("接口采集需要 Android APK 样本")
			}
		}
		out = newTask(projectID, name, module, entry, goal, id("task"))
		out.ClientEntry = options.ClientEntry
		out.SampleID = options.SampleID
		out.SerialQueue = false
		if options.Mode != "" && options.Mode != "simulation" && options.Mode != "native" {
			return bad("执行模式无效")
		}
		if options.Mode == "native" {
			if options.LoginMode != "" && options.LoginMode != "skip" && options.LoginMode != "install" {
				return bad("login_mode 必须为 skip 或 install")
			}
			mode := options.LoginMode
			if mode == "" {
				mode = "unspecified"
			}
			out.Login = &TaskLoginPreparation{Mode: mode, Status: "not_requested", SessionState: "not_provided", CredentialIDs: []string{}}
			serial := strings.TrimSpace(options.DeviceSerial)
			if serial == "" {
				serial = p.DeviceSerial
			}
			if e = requireDeviceTx(tx, serial); e != nil {
				return e
			}
			out.DeviceSerial = serial
			if options.Runtime.ClientAgentID != "" && module != "both" {
				return bad("client_agent_id 仅适用于服务端与客户端组合任务")
			}
			serverSelection := options.Runtime
			serverSelection.ClientAgentID = ""
			if discovery {
				out.Discovery = &APIDiscovery{Status: discoveryIdle, Candidates: []APICandidate{}}
				out.Runtime = &RuntimeBundle{Selection: serverSelection}
				if serverSelection.ProviderID != "" {
					p, err := get[RuntimeItem](tx, "runtime_providers", "runtime_providers:"+serverSelection.ProviderID)
					if err != nil || !p.Enabled || !p.CredentialConfigured {
						return bad("请选择可用的 Provider，或关闭 AI 归类")
					}
					p.CredentialRef = ""
					out.Runtime.Provider = p
				}
				out.Login = nil
			} else {
				out.Runtime, e = runtimeSnapshotForDirection(tx, serverSelection, module)
			}
			if e != nil {
				return e
			}
			if module == "both" {
				clientSelection := options.Runtime
				clientSelection.AgentID = options.Runtime.ClientAgentID
				clientSelection.ClientAgentID = ""
				clientBundle, err := runtimeSnapshotForDirection(tx, clientSelection, "reverse")
				e = err
				if e != nil {
					return e
				}
				if clientBundle.Selection.AgentID != out.Runtime.Selection.AgentID {
					out.ClientRuntime = clientBundle
				} else {
					for _, warning := range clientBundle.Warnings {
						if !slices.Contains(out.Runtime.Warnings, warning) {
							out.Runtime.Warnings = append(out.Runtime.Warnings, warning)
						}
					}
				}
			}
			if options.HTTPSMode != "" && options.HTTPSMode != "auto" && options.HTTPSMode != "opaque" {
				return bad("https_mode 必须是 auto 或 opaque")
			}
			out.HTTPSMode = options.HTTPSMode
			if out.HTTPSMode == "" && options.AutoValidation {
				out.HTTPSMode = "auto"
			}
			out.Mode = "native"
			out.Methodology.ClientAcceptance = taskClientAcceptance
			if discovery {
				out.HTTPSMode = "opaque"
				out.DeviceTraffic = true
			} else if options.AutoValidation {
				if e = initializeValidationTask(tx, &out, options.Runtime); e != nil {
					return e
				}
				out.DeviceTraffic = len(taskSampleIDs(out)) > 0
			}
			out.Events = []Event{}
			for i := range out.Nodes {
				out.Nodes[i].Title = strings.ReplaceAll(out.Nodes[i].Title, "（模拟）", "")
			}
			if discovery {
				event(&out, "discovery", "服务端入口未知；启动后仅观察选定 App 的流量，不启动主动测试。")
			} else {
				event(&out, "planner", "已创建 BaizAgent 任务；启动后由模型在模块目标内自主规划，动态验证须如实记录限制。")
			}
			for _, warning := range out.Runtime.Warnings {
				event(&out, "warning", warning)
			}
			if out.ClientRuntime != nil {
				for _, warning := range out.ClientRuntime.Warnings {
					event(&out, "warning", "客户端方向："+warning)
				}
			}
		}
		policy := guard.DefaultPolicy(out.ID, "system_default")
		out.GuardPolicy = &policy
		if e = ensureTaskGuardPolicyTx(tx, &out); e != nil {
			return e
		}
		if e = s.bindTaskDirectoryTx(tx, &out); e != nil {
			return e
		}
		return save(tx, "task", out.ID, out)
	})
	return out, e
}
func (s *Store) Action(taskID, action string) (Task, error) {
	t, err := s.moduleAction(taskID, action)
	if err == nil && t.RetestOf != nil {
		err = s.syncRetestTaskState(t)
	}
	return t, err
}

// SetTaskGuard changes only a draft's task-wide guard choice. Once enqueued,
// all modules and retries use the same frozen choice.
func (s *Store) SetTaskGuard(taskID string, enabled bool) (Task, error) {
	var out Task
	err := s.transaction(func(tx *sql.Tx) error {
		var err error
		out, err = get[Task](tx, "task", taskID)
		if err != nil {
			return err
		}
		if _, _, err = contextInTx(tx, out.ProjectID, out.ID, true); err != nil {
			return err
		}
		if out.Mode != "native" || out.Runtime == nil {
			return bad("仅 BaizAgent 任务支持护栏设置")
		}
		if out.Status != "draft" {
			return &Error{409, "护栏设置仅允许在任务首次入队前修改"}
		}
		for _, bundle := range []*RuntimeBundle{out.Runtime, out.ClientRuntime, out.ValidationRuntime} {
			if bundle != nil {
				bundle.Selection.GuardEnabled = &enabled
			}
		}
		label := "已关闭"
		if enabled {
			label = "已开启"
		}
		event(&out, "runtime_config", "任务护栏"+label+"；首次入队后沿用此设置。")
		return save(tx, "task", out.ID, out)
	})
	return out, err
}
func markNextRunning(t *Task) {
	completed := map[string]bool{}
	for _, n := range t.Nodes {
		if n.Status == "completed" {
			completed[n.ID] = true
		}
	}
	for i := range t.Nodes {
		n := &t.Nodes[i]
		if t.executionModule != "" && (n.Kind == "report" || nodeModule(*t, *n) != t.executionModule) {
			continue
		}
		if n.Status == "completed" {
			continue
		}
		ready := true
		for _, dep := range n.DependsOn {
			if !completed[dep] {
				ready = false
			}
		}
		if ready {
			n.Status = "running"
			return
		}
	}
}
func chronologicalLess(a, b string) bool {
	first, e1 := time.Parse(time.RFC3339Nano, a)
	second, e2 := time.Parse(time.RFC3339Nano, b)
	if e1 == nil && e2 == nil {
		return first.Before(second)
	}
	return a < b
}
func queueLess(a, b Task) bool {
	if a.QueueOrder != b.QueueOrder {
		return a.QueueOrder < b.QueueOrder
	}
	if a.QueuedAt != b.QueuedAt && a.QueuedAt != "" && b.QueuedAt != "" {
		return chronologicalLess(a.QueuedAt, b.QueuedAt)
	}
	if a.CreatedAt != b.CreatedAt {
		return chronologicalLess(a.CreatedAt, b.CreatedAt)
	}
	return a.ID < b.ID
}
func queuedIndices(tasks []Task) []int {
	indices := []int{}
	for i := range tasks {
		if tasks[i].Status == "queued" {
			indices = append(indices, i)
		}
	}
	sort.SliceStable(indices, func(i, j int) bool { return queueLess(tasks[indices[i]], tasks[indices[j]]) })
	return indices
}
func setQueuePositions(tasks []Task) {
	for i := range tasks {
		tasks[i].QueuePosition = 0
	}
	for position, index := range queuedIndices(tasks) {
		tasks[index].QueuePosition = position + 1
	}
}
func taskWithQueuePosition(tx *sql.Tx, taskID string) (Task, error) {
	task, e := get[Task](tx, "task", taskID)
	if e != nil {
		return Task{}, e
	}
	if e = loadDispatchRound(tx, &task); e != nil {
		return Task{}, e
	}
	normalizeDiscovery(&task)
	tasks := []Task{task}
	if e = setModuleQueueTaskPositions(tx, tasks); e != nil {
		return Task{}, e
	}
	return tasks[0], nil
}

// The first queued serial task is a barrier: only the normal prefix ahead of it may start.
func (s *Store) dispatchQueue(tx *sql.Tx) error { return s.dispatchModuleQueue(tx) }
func (s *Store) recoverTasks() error {
	if err := s.recoverModuleQueue(); err != nil {
		return err
	}
	return s.transaction(func(tx *sql.Tx) error {
		rows, err := list[GuardReview](tx, "guard_review")
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Status == "running" {
				row.Status = "interrupted"
				row.Error = "服务重启，审计结果未确认"
				row.UpdatedAt = now()
				if err := save(tx, "guard_review", row.ID, row); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
func (s *Store) Advance() error { return s.advanceModuleQueue() }
func (s *Store) advanceTask(tx *sql.Tx, t *Task) error {
	markNextRunning(t)
	index := -1
	for i, n := range t.Nodes {
		if n.Status == "running" && (t.executionModule == "" || nodeModule(*t, n) == t.executionModule) {
			index = i
			break
		}
	}
	if index < 0 {
		setTaskStatus(t, "failed")
		event(t, "error", "任务图无法继续：存在未满足依赖，保留已生成证据。 ")
		return nil
	}
	n := t.Nodes[index]
	module := n.Module
	if module == "" && n.Kind != "report" {
		module = t.Module
	}
	prefix := executionPrefix(*t, module)
	e := Evidence{ID: prefix + "_evidence_" + n.Kind, Module: module, Kind: "simulation", CreatedAt: now()}
	switch n.Kind {
	case "discovery":
		e.Title = "模拟入口观察记录"
		e.Content = "来源：内置合成场景；未读取真实应用、固件、设备或服务器。入口仅用于授权匹配与任务路由演示。"
		if module == "backend" {
			e.Content += "\n合成观察：订单接口同时存在测试角色 A 与 B，可创建对象权限差异假设。"
		} else {
			e.Content += "\n合成观察：客户端包含运行时资源加载入口，需要补充资源来源与完整性校验分支。"
		}
		branchTitle := "补充角色与对象访问矩阵"
		summary := "发现新的角色/对象关联证据，插入权限矩阵分支，再进入候选分析。"
		if module == "reverse" {
			branchTitle = "追踪运行资源与内嵌固件线索"
			summary = "发现运行时加载线索，插入资源/固件来源追踪分支，再进行数据流分析。"
		}
		branch := node(prefix, "branch", branchTitle, "correlation", n.ID)
		branch.Module = module
		branch.Summary = "证据驱动的模拟重规划节点"
		nodes := make([]Node, 0, len(t.Nodes)+1)
		nodes = append(nodes, t.Nodes[:index+1]...)
		nodes = append(nodes, branch)
		nodes = append(nodes, t.Nodes[index+1:]...)
		t.Nodes = nodes
		for i := range t.Nodes {
			if t.Nodes[i].Kind == "analysis" && (t.Module != "both" || t.Nodes[i].Module == module) {
				t.Nodes[i].DependsOn = []string{branch.ID}
			}
		}
		t.GraphVersion++
		event(t, "replan", fmt.Sprintf("任务图更新至 v%d：%s（依据 %s）", t.GraphVersion, summary, e.ID))
		intelValue := moduleEntry(*t, module)
		intelType := "url"
		scopeStatus := "in_scope"
		if strings.HasPrefix(intelValue, "sample:") {
			intelType = "sample"
			scopeStatus = "unassessed"
		}
		item := Intelligence{ID: prefix + "_intel_entry", ProjectID: t.ProjectID, TaskID: t.ID, Type: intelType, Value: intelValue, Source: "模拟观察 / " + e.ID, ScopeStatus: scopeStatus, CreatedAt: now()}
		if err := s.putIntel(tx, item, intelValue); err != nil {
			return err
		}
		secret := Intelligence{ID: prefix + "_intel_token", ProjectID: t.ProjectID, TaskID: t.ID, Type: "token", Masked: false, Value: "simulated-not-a-real-token-" + prefix, Source: "内置合成令牌，仅用于原值展示演示 / " + e.ID, ScopeStatus: "unassessed", CreatedAt: now()}
		if err := s.putIntel(tx, secret, "simulated-not-a-real-token-"+prefix); err != nil {
			return err
		}
		n.Summary = "已登记入口与合成令牌引用，并根据新观察调整路径。"
	case "correlation":
		e.Title = "模拟关联证据与验证前提"
		if module == "backend" {
			e.Content = "合成角色：A/B；合成对象：order-demo-001。验证前提：使用预置测试对象，不读取生产用户数据。仅在本地内置模拟状态中比较结果。"
		} else {
			e.Content = "合成资源：runtime/demo-firmware.bin；来源：合成测试夹具。未从应用或设备提取真实固件。下一节点检查资源信任边界。"
		}
		n.Summary = "补充了后续分析需要的角色/对象或资源关联信息。"
	case "analysis":
		e.Title = "模拟静态分析与候选依据"
		e.Content = "此证据来自内置合成场景，无真实代码审计结论。候选仍需动态复核，模拟分析不会证明目标存在漏洞。"
		n.Summary = "生成待验证假设，交由动态节点记录验证条件与差异。"
	case "dynamic":
		e.Title = "模拟动态验证记录"
		title := "合成订单对象权限缺失"
		description := "合成角色 B 访问角色 A 的测试订单，内置模拟返回允许；已保存角色、对象与基线/测试差异。"
		e.Content = "执行方式：内置合成状态机（simulation），未向外部目标发送请求。\n基线：测试角色 A → order-demo-001 → 合成状态 allowed。\n测试：测试角色 B → order-demo-001 → 合成状态 allowed。\n差异：角色发生变化，合成模型未拒绝。\n环境：Baiz 内置演示场景，无真实网络、账号或设备。"
		if module == "reverse" {
			title = "合成运行资源完整性校验缺失"
			description = "合成客户端加载未签名测试资源；内置模拟状态仍为加载成功，关联静态分析与运行时观察。"
			e.Content = "执行方式：内置合成状态机（simulation），未操作真实设备。\n合成环境：Android demo / App demo-v1 / 虚拟资源 runtime/demo-firmware.bin。\n触发：替换合成资源完整性标记，再调用内置状态转移。\n基线：signed=true → 合成状态 loaded。\n测试：signed=false → 合成状态 loaded。\n证据：仅合成夹具，无截图、真实日志或实际固件。"
		}
		t.Findings = append(t.Findings, Finding{ID: prefix + "_finding", Module: module, Title: title, Severity: "medium", Verdict: "verified_simulation", Description: description + " 仅模拟验证通过，不代表真实目标存在漏洞。", EvidenceIDs: []string{prefix + "_evidence_analysis", e.ID}})
		decorateFinding(&t.Findings[len(t.Findings)-1])
		n.Summary = "模拟验证通过；真实环境与真实工具尚未接入，结论仅适用于合成场景。"
	case "report":
		required := map[string]bool{"backend": false, "reverse": false}
		if t.Module != "both" {
			required = map[string]bool{t.Module: false}
		}
		for _, candidate := range t.Nodes {
			if candidate.Kind == "dynamic" && candidate.Status == "completed" {
				origin := candidate.Module
				if origin == "" {
					origin = t.Module
				}
				if _, ok := required[origin]; ok {
					required[origin] = true
				}
			}
		}
		for _, verified := range required {
			if !verified {
				n.Status = "blocked"
				n.Summary = "交付被阻塞：所选模块的动态验证尚未完成。"
				t.Nodes[index] = n
				setTaskStatus(t, "failed")
				event(t, "error", n.Summary)
				return nil
			}
		}
		e.Title = "交付验收与覆盖限制"
		e.Content = "已检查所选模块的动态节点与证据引用。当前执行均为模拟；真实代码、目标、模型、设备和请求验证未接入，覆盖不完整。"
		setTaskStatus(t, "completed")
		n.Summary = "报告已生成，保留所有模拟标识、证据与覆盖限制。"
	default:
		return fmt.Errorf("unsupported simulation node kind")
	}
	if t.Module == "both" && module != "" {
		e.Title = moduleName(module) + " · " + e.Title
	}
	n.Status = "completed"
	n.EvidenceIDs = append(n.EvidenceIDs, e.ID)
	// The replan may have changed the slice, so assign the updated node by ID.
	for i := range t.Nodes {
		if t.Nodes[i].ID == n.ID {
			t.Nodes[i] = n
			break
		}
	}
	t.Evidence = append(t.Evidence, e)
	if t.Status == "completed" {
		t.Report = makeReport(*t)
	}
	event(t, "node_completed", n.Title+"："+n.Summary)
	if t.Status == "running" {
		markNextRunning(t)
	} else {
		event(t, "completed", "模拟任务已完成，报告可以下载；真实目标未接受测试。")
	}
	return nil
}
func makeReport(t Task) string {
	module := "功能与后端测试"
	if t.Module == "reverse" {
		module = "客户端逆向分析"
	} else if t.Module == "both" {
		module = "服务端与客户端联合测试"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n> 模拟执行；不证明真实目标存在漏洞。\n\n- 模块：%s\n- 任务：%s\n- 授权入口：%s\n- 交付目标：%s\n- 执行模式：simulation（内置确定性模拟；未调用 AI 模型或真实测试工具）\n- 任务图版本：v%d\n\n## 发现与动态验证\n\n", t.Name, module, t.ID, t.Entry, t.Goal, t.GraphVersion)
	if t.Module == "both" {
		fmt.Fprintf(&b, "- 客户端入口：%s\n\n", moduleEntry(t, "reverse"))
	}
	for _, f := range t.Findings {
		origin := f.Module
		if origin == "" {
			origin = t.Module
		}
		fmt.Fprintf(&b, "### %s\n\n- 级别：%s\n- 判定：模拟验证通过（verified_simulation）\n- 说明：%s\n- 证据引用：%s\n\n", moduleName(origin)+" · "+f.Title, f.Severity, f.Description, strings.Join(f.EvidenceIDs, ", "))
	}
	b.WriteString("## 证据与追溯\n\n")
	for _, e := range t.Evidence {
		fmt.Fprintf(&b, "- %s · %s（%s）\n", e.ID, e.Title, localtime.Display(e.CreatedAt))
	}
	b.WriteString("\n## 覆盖限制与后续工作\n\n当前仅验证平台的规划、情报登记、证据、动态验证与报告链路。未进行真实 SQL 注入、越权、服务端探测、应用逆向、固件提取或设备操作。真实模型、隔离执行环境、测试账号与真机接入后需要重新验证。模拟验证通过不等于真实漏洞确认，也不等于目标安全。\n\n情报中的敏感值以引用和遮罩保存；此报告不包含秘密明文。\n")
	b.WriteString(methodologyReport(t))
	return b.String()
}
func (s *Store) RunScheduler(ctx context.Context, interval time.Duration, onError func(error)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if e := s.Advance(); e != nil && onError != nil {
				onError(e)
			}
		}
	}
}
