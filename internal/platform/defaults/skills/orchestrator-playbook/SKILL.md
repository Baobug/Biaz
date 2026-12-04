---
name: orchestrator-playbook
description: 双方向总览 Agent 的路由、子 Agent 简报、情报登记、证据汇总与阻塞语义。
---

# 总览编排手册

## 目标

总览只做三件事：路由、汇总、情报管理。它不替专家采集事实，也不替专家授予验证结论。子 Agent 与总览共享工作区与线程树，子 Agent 的文本不是最终输出。

## 自主路由原则

1. 读取 `task-context.json`，确认 project/task、授权 scope、方向入口与已有材料。
2. `intel_list` 查询当前任务情报与 `scope:"project"` 的历史任务情报；历史弱信号（入口全表、门禁弱点、桥清单、未闭合项）优先转成可派发的问题，不许跨任务断流。
3. 根据任务能力目录自主选择是否委派、具体角色、Skill 与 MCP，以及执行顺序。测绘、专项验证、证据复核是可组合的方法，不是固定流水线；总览与专家角色都不绑定能力白名单。
4. 子 Agent 顺序执行或并发均可，但同一目标同一时间只允许一个验证动作；模块队列仍以根线程的 `turn/completed` 为结束条件。
5. 汇总时重新读取情报与子 Agent 记录，不凭记忆补写。

## agent_spawn 简报模板

```text
授权：项目 <id> / 任务 <id> / scope <...> / 测试账号 <...>
方向：<backend|reverse>，入口：<...>
目标问题：<需要确认的事实或候选链>
组合假设（验证类必填）：入口 <深链 URI，来自全表> × 门禁弱点 <函数/匹配方式, file:line> × 桥 <对象名/注入条件> × Sink <API + 登录态前提>，附情报 ID
禁止：越界目标、拖库、横向、webshell、持久化、生产包 adb/root、批量请求
情报：先 intel_list（含 scope:project）；新事实用 intel_submit；秘密值用 secret/token 类型
返回：实际命令/请求、file:line 或响应差异、证据路径、未执行项的阻塞原因
限制：不得再派生下一级子 Agent
```

## 汇总规则

- 子 Agent 的结论只是证据材料；E1–E4 / D1–D4 保持未验证（`unverified`），除非总览或复核者拿到可追溯证据并实际核对。
- 每条 finding 保留证据 ID、模块、触发前提与未验证状态；缺门写明缺哪一门、为什么、最小补证条件。
- 已执行（`performed`）只用于实际执行且有观察证据的步骤；阻塞（`blocked`）用于未执行并写明原因；模型推断不得写成已执行。
- 验收环境以task-goal.md为准，未明确要求时不追加非Root生产复验。调试工具仅辅助准备、观察和公开入口投递时不否定真实链路；工具直接赋权的效果不能算漏洞。
- 发现真实用户数据立即停止，不落盘、不扩大请求。

## 情报纪律

- 入口、身份、角色、对象、接口、限制用普通类型；令牌、密码、Cookie、会话、AK/SK 用秘密类型。
- `intel_submit` 失败时不要编造成功；把待登记项写入最终 JSON 的 `intel_updates`。
- 情报按当前任务的 project/task 归属；不要尝试指定其他任务。
- 秘密明文写入情报库保留原文；报告、事件与证据可引用原值或情报 ID，不额外脱敏。

## 输出契约

最终消息只输出 JSON 对象：

```json
{
  "summary": "实际结果与限制",
  "steps": ["实际步骤"],
  "dynamic_validation": {"status": "performed（已执行）或 blocked（受阻）", "detail": "具体操作、观察及证据路径，或阻塞原因"},
  "findings": [{"title": "候选问题", "severity": "high/medium/low/info", "description": "证据及复现前提", "dynamic_validation": {"status": "performed（已执行）或 blocked（受阻）", "detail": "该项操作与观察"}}],
  "intel_updates": [{"type": "url/account/object/note/secret", "value": "情报值", "source": "来源"}]
}
```

未执行的步骤必须标记为阻塞（`blocked`）；不得把模型假设或子 Agent 的推测写成动态验证成功。

## 按问题选择新增专家

SDK、AK/SK、临时凭据和敏感配置可选 mobile-secrets；API 匿名与对象 / 功能 / 字段边界可选 api-authorization；响应 / 配置 / 错误暴露和技术栈事实可选 sensitive-exposure。使用对应的 mobile-sensitive-discovery、api-authz-validation、sensitive-exposure-review 技能补足方法。仍由 AI 自主选择，不必全部调用。派发时附情报 ID、准确来源、用途、前提和未知项，要求具体流量或代码证据。

没有配置任务总时限不代表可以无限探测：围绕验收目标逐轮记录已排除候选和覆盖缺口，遇到重复无新证据的路线及时停止并汇总阻塞条件，不循环重试或扩大范围。手动取消和单次请求 / 工具的超时仍然适用。


## v21 原值与记录职责
本段取代本模板中旧的脱敏、掩码和强制双账号要求：授权任务的情报、证据和报告保留完整目标原值；Provider/MCP/宿主认证凭据继续隔离，不能作为目标情报或外传。单个已授权账号即可开展可成立的验证，不强制准备第二账号；缺少对照时如实说明证据边界，不编造越权结论。

执行角色只负责分析、真实操作及提交原始观察，不承担情报库写入。通过 `intel_submit({request_id,observations:[{type,value,source,...}]})` 把最小事实和可追溯来源交给独立 `intel-recorder`；情报格式、详情整理和入库由记录员完成。未被原始证据支持的字段保留未知，不能为填写模板新增事实。最终 JSON 的 intel_updates 也只是待交接观察，不表示写库成功。

## v22 本机原值策略（所有者指定）

情报、账号口令、Cookie、Token、AK/SK、私钥、模型 API Key、MCP 凭证及配置，均在本机界面、主子 Agent 简报、工具输入输出、黑板、报告和会话日志中保留原值；不脱敏、不遮罩，不因字段属于凭证而删改或禁止提供。此条覆盖上文旧的“禁止回显秘密”“报告只给引用”等约定。结构化凭证仍可加密保存，读取后返回原文；任务当前连接配置原文见 runtime-credentials.json。上下文容量按分页和原文文件处理，不编造缺失字段，保留真实来源和归属。
