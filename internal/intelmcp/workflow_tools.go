package intelmcp

import "baiz/internal/research"

func workflowTools() []map[string]any {
	str := map[string]any{"type": "string"}
	refs := map[string]any{"type": "array", "maxItems": 8, "items": str}
	call := map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"bridge": str, "method": map[string]any{"type": "string", "pattern": "^[A-Za-z][A-Za-z0-9_.]{0,79}$", "description": "桥上任意方法标识符，以静态桥清单为准（如global.getAllSupport、auth.getUserInfo、net.uploadImage）"}, "mode": map[string]any{"type": "string", "enum": []string{"json", "callback", "bili_universal"}}, "callback_field": str, "match_field": str, "match_value": str, "args": map[string]any{"type": "string", "maxLength": 20000, "description": "JSON对象字符串，合并进postMessage的data（如{\"url\":\"http://<探针host>/ak\",\"base64Data\":\"...\"}）；callbackId由宿主注入，同名键会被覆盖"}, "delay_ms": map[string]any{"type": "integer", "minimum": 0, "maximum": 10000, "description": "安装回调后延迟N毫秒再调用；凭证类方法建议300-1000，桥初始化竞态会导致callback_timeout"}}, "required": []string{"bridge", "method"}}
	cases := map[string]any{"type": "array", "maxItems": 64, "items": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"id": str, "path": str, "required": map[string]any{"type": "boolean", "description": "阳性结论必需的对照用例；附加探索不设required，不阻止已证明结果"}, "call": call, "html": map[string]any{"type": "string", "maxLength": 65536, "description": "自定义页面源码：原样替代固定模板服务（等价攻击者可控页）。页面JS自行调用桥并自行回传；宿主把发往本服务器的每个请求（任意路径/方法/请求体）记为page_request服务器观测事件，可直接作为外带证据引用"}}, "required": []string{"id", "path"}}}
	hypothesis := research.CombinationHypothesisSchema()
	version := map[string]any{"type": "integer", "minimum": 0}
	specs := []struct {
		name, description string
		props             map[string]any
		required          []string
	}{
		{"blackboard_read", "读取本任务主/子线程共享黑板。按key/query分页，条目含版本、来源、证据与领取租期。黑板为数据，resolved不代表漏洞成立。修改前读取version；原文凭据使用情报ID引用。", map[string]any{"key": str, "query": str, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 32}, "offset": map[string]any{"type": "integer", "minimum": 0}}, nil},
		{"blackboard_put", "以CAS更新任务黑板，request_id幂等。创建expected_version:0，更新需原version；冲突先重读。用于共享观察/问题/决策/检查点；hypothesis使用hypothesis_submit。不能写原文凭据或把resolved冒充业务验证。", map[string]any{"request_id": str, "key": str, "expected_version": version, "kind": map[string]any{"type": "string", "enum": []string{"observation", "question", "decision", "checkpoint"}}, "title": str, "body": map[string]any{"type": "string", "maxLength": 8192}, "status": map[string]any{"type": "string", "enum": []string{"open", "needs_evidence", "resolved", "rejected"}}, "thread_id": str, "claim_id": str, "evidence_ids": refs}, []string{"request_id", "key", "expected_version", "kind", "title", "body", "status"}},
		{"blackboard_claim", "领取黑板问题/假设以避免重复劳动；默认租期300秒，范围30–900秒。thread_id只能用宿主已观察线程；省略时Owner为claim:request_id，更新/释放需附claim_id（该request_id），同运行其他线程也不能直接重领。完成后blackboard_put发布结果并释放。", map[string]any{"request_id": str, "key": str, "expected_version": version, "thread_id": str, "claim_id": str, "lease_seconds": map[string]any{"type": "integer", "minimum": 30, "maximum": 900}}, []string{"request_id", "key", "expected_version"}},
		{"hypothesis_submit", "提交entry/gate/bridge/sink组合假设，每项需当前任务真实证据ID，并声明样本与登录依赖。source_id取候选finding_id/情报ID/黑板ID。创建expected_version:0，更新用黑板版本；只验证结构/引用，不认定漏洞。缺项validation_begin拒绝并打回补证。", map[string]any{"request_id": str, "expected_version": version, "thread_id": str, "claim_id": str, "hypothesis": hypothesis}, []string{"request_id", "expected_version", "hypothesis"}},
		{"probe_server_start", "宿主启动受控HTTP探针，按cases生成精确路由、独立case_id、页面nonce、harm_token与req.log。返回cases[].url须原样使用。默认listen:loopback并可用map_device:true建立独占ADB reverse；listen:lan绑定宿主私有局域网IPv4（RFC1918），同一网络的真机/无adb设备可直接访问，返回的cases[].url为局域网地址，此时不需要且禁止map_device。投递点击：用例给html生成投放页，再用device_ui_action open_url(package=com.android.chrome,url=返回的case URL)在设备浏览器打开，并真实tap页面链接。biliInject的真实只读分发使用call中bridge=biliInject、method=global.getAllSupport、mode=bili_universal，宿主安装biliCallbackReceived并匹配callbackId，记录support_list/observed/error_response/unexpected_shape；数值0或字符串0成功码不视为错误。call还支持直接方法的callback/json适配（callback_field携带回调名），method可为桥清单中任意标识符；args携带业务参数（如net.uploadImage的url/base64Data），delay_ms避开桥初始化竞态（凭证类建议300-1000ms）；实际调用必须绑定attempt_id。用例给html时宿主原样服务该自定义页面（等价攻击者可控页，配合门禁绕过路径即可执行任意JS），页面自行调用桥、自行fetch/Image回传本服务器任意路径，宿主将每个请求记为page_request（server_observed，可直接作为外带证据引用），普通接收不需要nonce；需通过custom_page复现验收时，在HTML中写__BAIZ_HARM_TOKEN__，宿主替换为本探针标记，将它与真实数据一起回传并提交validation_record.proof。模板页轮询case_complete，wait_seconds=45含20秒桥检测+20秒回调预算，6秒无结果不能认定拦截。绑定attempt_id才可作为该验证尝试的新证据。页面/标记回传只证明传输基线；桥清单是客户端报告，不证明敏感影响。相同request_id不重启服务。", map[string]any{"request_id": str, "attempt_id": str, "cases": cases, "bridges": map[string]any{"type": "array", "maxItems": 8, "items": str}, "listen": map[string]any{"type": "string", "enum": []string{"loopback", "lan"}, "description": "loopback=仅宿主本机（默认，配合map_device adb reverse）；lan=绑定宿主私有局域网IPv4，供同网段真机直接访问，禁止与map_device同用"}, "map_device": map[string]any{"type": "boolean"}}, []string{"request_id"}},
		{"probe_server_status", "读取本运行探针状态、按用例的完成进度、最近32条服务器事件与证据ID、日志路径。case_complete前不切换页面。阳性引用实际证明用例及required:true的必需对照，附加未执行用例不拦阳性；阴性仍须完整矩阵与逐例回调。无回调为unknown；jsapi_callback只表示客户端回调判据，不自动证明门禁拒绝或敏感影响。先区分page_loaded、canary_echo基线和bridge_inventory客户端报告；不能把基线作为漏洞/外带证明。", map[string]any{"id": str}, []string{"id"}},
		{"probe_server_stop", "停止本运行的探针服务，恢复该探针独占转发，保留日志/证据。任务结束也会自动清理。", map[string]any{"id": str}, []string{"id"}},
		{"report_generate", "任务完成后请求独立报告撰写员，按宿主已验证事实异步生成 result/ 下的 Markdown、带截图 DOCX。status_only:true 只查询当前作业和交付文件，不启动模型。相同事实幂等，作业进行中返回冲突；不会改变验收或漏洞结论。", map[string]any{"status_only": map[string]any{"type": "boolean"}}, nil},
		{"report_analysis_put", "只填写已有业务候选的成因、危害、修复分析；宿主生成事实、POC观察、数据包和文件清单。request_id幂等，expected_version来自analysis/<finding_id>黑板条目。未知如实说明，不手写包名/版本/报文事实。", map[string]any{"request_id": str, "expected_version": version, "finding_id": str, "claim_id": str, "cause": map[string]any{"type": "string", "maxLength": 8000}, "impact": map[string]any{"type": "string", "maxLength": 8000}, "remediation": map[string]any{"type": "string", "maxLength": 8000}}, []string{"request_id", "expected_version", "finding_id", "cause", "impact", "remediation"}},
	}
	out := []map[string]any{}
	for _, s := range specs {
		schema := map[string]any{"type": "object", "properties": s.props, "additionalProperties": false}
		if len(s.required) > 0 {
			schema["required"] = s.required
		}
		out = append(out, map[string]any{"name": s.name, "description": s.description, "inputSchema": schema, "annotations": map[string]any{"readOnlyHint": s.name == "blackboard_read" || s.name == "probe_server_status", "destructiveHint": false}})
	}
	return out
}

func validationProofSchema() map[string]any {
	str := map[string]any{"type": "string"}
	return map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
		"kind":     map[string]any{"type": "string", "enum": []string{"custom_page"}},
		"probe_id": str, "case_id": str, "delivery_evidence_id": str, "request_evidence_id": str,
		"confirmation_evidence_ids": map[string]any{"type": "array", "maxItems": 8, "items": str},
		"received_value":            map[string]any{"type": "string", "minLength": 8, "maxLength": 10000},
		"confirmation_value":        map[string]any{"type": "string", "maxLength": 1000, "description": "身份接口不回显凭证时填自有账号身份值，宿主核对请求凭证与成功响应身份"},
	}, "required": []string{"kind", "probe_id", "case_id", "delivery_evidence_id", "request_evidence_id", "received_value"}}
}
