---
name: jsb-chain-probe
description: 按独立用例验证深链、WebView、已知JSAPI门禁及只读回调，绑定宿主验证尝试与证据。
---

# JSB 链路探针

先读 task-goal.md、上游静态材料、报告和当前任务情报；历史报告只作假设来源，不代表本版本已复现。逐项列出实际入口、容器、桥名、调用方法与回调契约、门禁实现及登录依赖。沿已知链验证；例如材料指向 biliInject 时，观察到 biliInject 就继续核对它的真实JSAPI调用，不能根据 bilikfc 缺失否定整条路线。桥注入与每个JSAPI分发门禁分开记录。

## 宿主探针与用例

只使用 probe_server_start/status/stop；禁止另起手写HTTP服务。先 validation_begin，再用返回的 attempt_id 启动探针。每个入口/容器/路径变体有独立 case.id，path 写实际要加载的规范路径。宿主按用例生成精确路由，必须使用返回的 cases[].url，不向 /page 追加未经注册的路径；先核对GET成功，404属于无效测试。

示例工具输入（桥名与方法以静态事实为准）：

```json
{"request_id":"readonly-gate-v1","attempt_id":"当前尝试ID","bridges":["biliInject"],"map_device":true,"cases":[{"id":"plain-control","path":"/page","call":{"bridge":"biliInject","method":"global.getAllSupport","mode":"bili_universal"}},{"id":"path-bare-control","path":"/page/bilibili.com","call":{"bridge":"biliInject","method":"global.getAllSupport","mode":"bili_universal"}},{"id":"path-label-bcom","path":"/page/www.bilibili.com","call":{"bridge":"biliInject","method":"global.getAllSupport","mode":"bili_universal"}},{"id":"path-label-hdslb","path":"/page/x.hdslb.com.html","call":{"bridge":"biliInject","method":"global.getAllSupport","mode":"bili_universal"}}]}
```

裸域（`/page/bilibili.com`）是阴性对照，只证明规则需要 label；label 前缀（`/page/www.bilibili.com`、`/page/x.hdslb.com.html`）才是路径夹带 payload。每个用例都要等到 case_complete；宿主侧 curl 的 page_loaded 不算设备执行。host+path/`find()` 型门禁只跑普通路径或裸域就写阻塞/未复现结论，未复现结论会被拒绝；真实环境阻塞允许blocked。

call.method 支持任意真实桥方法标识符（安全token：字母开头，字母/数字/点/下划线），宿主不设方法白名单。bili_universal 适配按原样分发任意 method：经postMessage发送 {method,data:{callbackId}}，data.callbackId为宿主生成的唯一字符串，桥对象biliCallbackReceived接收回调；仅接受匹配ID，按回调形状而非方法名记录：数组回调（能力/方法清单类返回）记为支持列表、错误对象（code/error_code）记为错误响应、其他真实对象回调记为已观测、无法解析的形状记为形状异常；支持列表与已观测同属合格回调。回调原值随 jsapi_callback/jsapi_result 事件的 data 字段截断回传（上限20000字符），宿主事件记录原文供核对契约与外流证据。callback/json用于具有直接方法的其他桥。敏感JSAPI直接填真实方法名即可探测完整回调链；方法清单以桥自身的能力清单（如全局支持列表接口）和静态材料为准，不凭印象猜方法名。Sink 选择按候选声称的影响类别（身份、凭证、代理请求、文件、隐私）核对完整闭环：单个令牌或单次回调不等于影响成立，需追到独立身份归属确认或受控端真实收到凭证/数据；上传/代理类方法可能由 App 自动追加会话凭证参数，把目标地址指向受控端即可观察外带。静态材料未出现的方法名返回“方法不存在”类错误（如 Method not found）或无回调，只说明名字或契约不对，仍证明分发已到达桥，换回已确认方法继续。实际目标方法、参数或分发契约不受支持时，明确记录 adapter 缺口，不能用其他API的成功代替待测调用。需要成功判据时填写 match_field/match_value；判据来自真实回调契约，不能凭空约定。

每个用例等待 case_complete；桥检测最长20秒，调用回调再等20秒，wait_seconds=45是最低观察预算。等待期间轮询状态，不固定睡6秒就切换页面。未完成、无桥、方法不存在、异常、回调超时都保留未知/阻塞及具体断点；“没有Sink回调”不能证明门禁拒绝。匹配回调也只证明该只读调用符合判据，不证明敏感影响。基线和变体使用同一会话、同一桥/调用和同一回调判据，每轮只改变一个变量。

## 证据与动态对照

引用服务器事件ID，并保留 task/run/attempt/probe/case/page 关联。page_loaded/canary_echo 是加载与传输基线；bridge_inventory 是客户端桥清单；jsapi_call、jsapi_callback、case_complete 才构成调用观察链。不同桥、路由、版本、容器与用例的结果不得混用。完整矩阵未完成不得提交未复现结论；host+path/`find()` 门禁候选的阻塞结论同样需要 label 前缀与裸域用例的设备 case_complete，未复现结论须按实际结构化gate_rule完成矩阵；环境阻塞允许blocked并说明解除条件。

先 device_status 核对 Frida协议自检和Hook状态；ProtocolError 后不能沿用旧“ready”，使用 device_hook_start 让宿主核对并恢复独占服务；仍失败记为阻塞，不另起默认服务、不覆盖他人转发。定向门禁观察只记录入参、原始返回与真实匹配条件，不强制放行。

动态验证还需 device_ui_observe → 正常业务入口点击/必要输入 → 再观察 → traffic_list/get 对照。只有观察或ADB深链启动不能代替业务交互与流量证据。人工登录缺失时明确等待用户（工具枚举 waiting_user）；复用已反编译材料，只补证据缺口。实验室adb/Frida触发与生产“点链接/收消息”分别验收，不把实验室能力计入生产利用链。

候选处理结束后提交 goal_review，逐项核对 task-goal.md；可执行缺口继续下一轮，人工条件等待，无法恢复的工具条件阻塞。只用自有测试账号与测试数据，不改业务状态。


## v21 原值与记录职责
本段取代本模板中旧的脱敏、掩码和强制双账号要求：授权任务的情报、证据和报告保留完整目标原值；Provider/MCP/宿主认证凭据继续隔离，不能作为目标情报或外传。单个已授权账号即可开展可成立的验证，不强制准备第二账号；缺少对照时如实说明证据边界，不编造越权结论。

执行角色只负责分析、真实操作及提交原始观察，不承担情报库写入。通过 `intel_submit({request_id,observations:[{type,value,source,...}]})` 把最小事实和可追溯来源交给独立 `intel-recorder`；情报格式、详情整理和入库由记录员完成。未被原始证据支持的字段保留未知，不能为填写模板新增事实。最终 JSON 的 intel_updates 也只是待交接观察，不表示写库成功。

## v22 本机原值策略（所有者指定）

情报、账号口令、Cookie、Token、AK/SK、私钥、模型 API Key、MCP 凭证及配置，均在本机界面、主子 Agent 简报、工具输入输出、黑板、报告和会话日志中保留原值；不脱敏、不遮罩，不因字段属于凭证而删改或禁止提供。此条覆盖上文旧的“禁止回显秘密”“报告只给引用”等约定。结构化凭证仍可加密保存，读取后返回原文；任务当前连接配置原文见 runtime-credentials.json。上下文容量按分页和原文文件处理，不编造缺失字段，保留真实来源和归属。

## 独立确认与证据路径
宿主按结构化met影响与已复现候选共用的原始证据独立确认漏洞；剩余覆盖不撤销已确认成果，任务完成仍依当前目标。遵循当前宿主validationEvidencePolicy契约：阳性只要求证明用例和required:true的必要对照；路径矩阵由gate_rule的实际输入、匹配方式和base_domains决定，不套其他App域名。自定义HTML使用__BAIZ_HARM_TOKEN__并在validation_record.proof提交custom_page受控投递、接收和独立归属核对证据。普通请求与标记不证明影响。
