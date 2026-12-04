---
name: app-feature-recon
description: 以"功能点→接口"为目标的全景侦察：静态清单与运行时捕获两层并进，无凭据用 stub 撑开登录后壳层只录出站流量，逐点覆盖点击；结果落到 endpoint_record 与 feature_record，覆盖差值由宿主 endpoint_list 真值判定。
---

# App 功能点全景侦察

目标是把 **App 功能点 → 触发的 Web 服务接口** 画成全景清单，而不是先找漏洞。与既有技能分工：web-api-recon 做静态反推资产，app-gui-exploration 做业务流程留证，server-feature-test 做七类检查矩阵；本技能负责"一个功能点对应哪些接口"的侦察面。先读任务目标、handoff/context.json 与 endpoint_list(scope=task) 现状，已有清单只补差值，不重复登记。

## 两层模型

**静态层（只收集，不测试）**

1. `reverse_tool_start`（manifest/dex_index）与 `decompile_start`（轻量类→DEX 索引）起步，命中关键词的类再 `classes` 定向反编译（≤32 个/批）。
2. 在产物中收割：URL/路径常量、Retrofit/OkHttp 注解与接口定义、请求组装点（拦截器、签名器、序列化器）、gRPC/GraphQL/WebSocket 定义、本地路由表。重点 grep：

```sh
grep -RInE '@(GET|POST|PUT|DELETE|PATCH|Multipart|FormUrlEncoded)|Retrofit\.Builder|baseUrl|OkHttpClient' out/decompile/sources | head -200
grep -RInE '"(/api/|/v[0-9]/|/gateway|/graphql|/ws/)[^"]*"' out/decompile/sources | head -200
grep -RInE 'addInterceptor|sign\(|token|deviceId|X-[A-Za-z-]+' out/decompile/sources | head -100
```

3. 每个候选记：方法、路径、host、参数位置与类型、认证附着点（header/签名/设备指纹）、来源类:行号与置信度（已观察/推断）。**只收集，不发起请求。**
4. 收割到的接口用 `endpoint_record`（source=decompile，evidence_ids 引用静态证据）登记；与功能点对应的先建 feature 骨架。

**运行时层（真实出站流量）**

1. `device_status` 确认采集 ready，`device_hook_start` 挂被动 URLConnection/OkHttp 观察，`device_app_start` 启动 App。HTTPS 解密状态以 `device_https_verify`/实际流量为准。
2. 每个功能点对应一组出站请求：`traffic_list` 过滤该操作时间窗，`traffic_get` 读方法+body+响应。多样本 diff：同一接口在不同输入/空态/分页下的请求差异定出**必填 vs 可选**参数，不靠猜。
3. 发现静态清单没有的接口同样登记（source=gui）；静态有、运行时没触发的标注"未触发"，不删除。

## 无凭据撑壳（受限）

登录态缺失不放弃壳层观察：可用 Frida **stub** 登录/权限/菜单/配置类 bootstrap 接口，返回"结构正确、业务码成功、数据可空"的响应，让登录后壳层渲染并触发更多出站请求。

硬边界：

- **只录出站**。stub 的目标是扩大观察面，不是绕过认证；mock 数据为空属预期，不是缺陷结论。
- 不得把 stub 后的界面状态当真实登录态；不得声称持有账号身份；stub 覆盖只限 bootstrap/菜单/配置类接口，不碰业务提交类接口。
- stub 期间产生的任何异常不得记为漏洞；发现的可疑接口走 `intel_submit`（weak_signal）留给验证阶段。
- 平台已具备登录准备（login_preparation）时优先真实登录态，stub 只是无凭据场景的兜底。

## 覆盖点击模式

以 UI 触发点为枚举单位：`device_ui_observe` 列出当前界面可操作控件，逐个 Tab、卡片、弹窗、菜单、表格操作用 `device_ui_action` 触发（唯一 request_id，最新 snapshot_id/node_id），每个触发点在流量里应有对应出站请求；对不上的记"界面触发无流量"（本地功能或未命中）并留证据。列表类页面翻页/筛选/空态各触发一次，参数矩阵更完整。

## 纪律表（硬规则）

| 规则 | 说明 |
| --- | --- |
| 同一命令失败 ≥2 次必须换策略 | 换入口（反编译类名、UI 路径、深链 android_deeplinks），不重复蛮试 |
| 未完成参数矩阵不得声称掌握全部参数 | 每个接口标"已观察 N 种输入/响应"；单一样本只写单样本结论 |
| 侦察阶段禁止注入、爆破、破坏性操作 | 只观察真实业务流量；任何探测性 payload 留给验证阶段按闸门执行 |
| 同一接口只登记一次 | endpoint_record 幂等去重（host+method+path）；重复登记会被合并，不必手工清理 |
| 侦察完成 = 已观察/未触达差值有去向；检查覆盖单独核对 | 静态清单 ∪ 动态捕获中：已触发并捕获 → 完整；未触发 → 标注原因；无法到达 → blocked 写明阻塞点 |

## 收尾与接线

1. 每个功能点用 `feature_record` 登记（name/action/identity/endpoint/object），`endpoint_ids` 锚定其触发的端点；做了七类检查的按 server-feature-test 语义带 checks。
2. `endpoint_list({scope:"task",limit:500,offset:0})` 是本任务覆盖统计，按 next_offset 分页直到 null；project 为历史参考，不能继承为已测。summary.untested 是断点。侦察触发和七类检查分开：收到流量只登记资产，不代表 tested。声明端点全量检查覆盖时 goal_review coverage 条目填 coverage_target=endpoints，宿主核对任务专属的接口证据；阻塞/排除如实说明，不冒充 tested，不在清单之外宣布检查完整。
3. 有价值但本轮不展开的线索（硬编码密钥、可疑调试接口、非常用协议）用 `intel_submit` 登记 weak_signal，不丢弃。

## App 组合素材归档（v27）

按当前样本版本收集并通过 intel_submit 交给情报记录员，不只登记漏洞或凭证：
- 权限：uses-permission、自定义权限、protectionLevel、组件要求的权限；声明与设备实际 granted/denied 分开记录。
- 黑白名单与过滤：规则原文、配置来源及实际校验位置、检查对象、正则引擎/flags、matches/find 或精确/前后缀匹配、解码与规范化顺序、黑白名单先后、异常与缺配置默认行为。
- JSAPI：桥对象、注册条件、方法及参数/回调签名、分发与调用位置、注入门与调用门、账号/来源/权限门禁、真实输入输出及 Sink。深链、导出组件、网络、存储与加解密能力也分项留存。
- 使用 details.app_surface 保存结构化素材，原始代码和正则逐字保存在 value/details.evidence/filter.pattern，不改写、不脱敏。state 区分 declared/observed/inferred/unknown；静态登记不声称已动态授权/可利用。
- 每条记录绑定 package/version 与发现位置；关联使用 related_intel_ids、endpoint_ids、evidence_ids。组合研究使用现有 research facts/conversion、精确绑定和 unknown 前提，不能将“入口存在 + 桥注册”直接写成链成立。
- 执行角色只提交原始观察；不要求它们填满所有字段。缺项由记录员按已有来源整理，不能编造。已有素材先 intel_list(query,scope=task/project,offset) 检索，其他任务前提不自动继承。
