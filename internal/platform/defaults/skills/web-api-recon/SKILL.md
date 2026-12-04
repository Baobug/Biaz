---
name: web-api-recon
description: 从 APK/JS/配置反推服务端资产、身份与对象模型，覆盖 BOLA/JWT/OAuth、输入面、基础设施与最小验证。
---

# Web / API 资产测绘

目标是先画出 **身份 → 接口 → 对象 → 数据** 的地图，而不是先找漏洞。

## 来源

1. APK 静态资源：`strings`、`assets/`、`res/raw/`、`META-INF/`、Manifest、native 字符串。
2. JS bundle：`fetch(`、`axios`、`XMLHttpRequest`、`baseURL`、`/api/`、sourceMappingURL。
3. 配置与常量：BuildConfig、环境枚举、网关/签名参数、公钥与证书。
4. 任务中已有的采集文件（`captures/`）与已知情报。

```sh
grep -RInE 'https?://[^"<> ]+' out/jadx/sources out/apktool/assets out/apktool/res 2>/dev/null | head -200
grep -RInE '"(/api/|/v[0-9]+/|/graphql|/admin|/internal|/debug|/actuator|/swagger)[^"]*"' out/jadx/sources | head -200
grep -RInE 'baseURL|apiHost|BASE_URL|sign\(|encrypt\(|X-Sign|Authorization|access[_-]?key|secret' out/jadx/sources | head -200
```

## 资产地图

- 域名、子域、IP、端口、CDN/网关、环境标识（dev/staging/prod）。
- 全部端点、API 版本、GraphQL schema/内省入口、WebSocket 端点。
- 认证流程、token 类型、刷新与过期逻辑、设备指纹/签名参数。
- 硬编码密钥、云存储地址、推送密钥、第三方回调地址。
- 隐藏/调试/管理路径（Actuator、Swagger、Kibana、Jenkins、健康检查、指标）。
- 错误信息、Feature Flag、APK/JS 中泄漏的服务端配置。
- 每个资产标注来源与置信度（已观察/推断/文档）。

## 端点卡片

- 方法、路径、Host、协议；
- 参数位置与类型（query/body/header/path/cookie）、是否必填、示例值（授权目标原文）；
- 认证方式（session cookie、Bearer、签名、设备指纹）；
- 角色要求（匿名/普通/管理员/未知）；
- 对象 ID 形态与归属字段；
- 来源与置信度。

## 身份与授权

身份类型：普通用户、管理员、设备、服务间调用。凭证类型：Session、JWT、API Key、OAuth token。

### BOLA / IDOR

平行端点、对象 ID、批量接口、导出/预览/下载、GraphQL node ID、WebSocket 消息中的对象引用、嵌套对象/子资源/历史版本。用两个自有测试账号做请求/响应差分，只读单条记录。

### JWT

算法混淆（alg none / RS256→HS256）、弱密钥、`kid` 注入、`jku`/`x5u`、不校验签名、过度信任 claim、过期与刷新逻辑。伪造测试只用自建密钥和自有账号，不攻击第三方 IdP。

### 管理 / 内部接口

Actuator、Swagger、Kibana、Jenkins、调试端点、健康检查、指标、默认口令、内网可访问但未授权。只做只读探测，发现即登记。

### OAuth

`redirect_uri` 是否精确匹配、PKCE 是否强制 S256、`state`/`nonce`、code 重用、client secret 泄漏、自定义 scheme 回调劫持。第三方 IdP 需单独授权。

### 越权层级

功能级（能调管理接口）、对象级（能读他人对象）、字段级（返回多余敏感字段）。

建立矩阵：

| 身份 | 接口 | 对象 | 数据 | 已观察/推断 | 越权候选 |
| --- | --- | --- | --- | --- | --- |

## 输入解析面

| 类别 | 测试点 | 最小证明 | 交接 |
| --- | --- | --- | --- |
| SQL / NoSQL | 查询、排序、过滤、批量接口 | 布尔/时间差分，最小数据 | `sqli-validation` |
| 命令 / 模板注入 | 系统命令拼接、SSTI | 无害命令输出、模板求值 | `server-rce-validation` |
| SSRF | URL 参数、图片抓取、Webhook、导入 | 自有回调唯一 ID | `server-rce-validation` |
| 上传 / 路径穿越 | 文件名、Content-Type、解压 | 写入标记文件、路径可控 | `server-rce-validation` |
| 反序列化 | Java/PHP/Python 序列化入口 | 无副作用探测或最小 gadget | `server-rce-validation` |
| XXE | XML 解析入口 | 外部实体回调 | `server-rce-validation` |
| GraphQL | 内省、批量、嵌套滥用 | schema 暴露、单条数据 | 本技能 + 复核 |
| 业务逻辑 | 改价、改状态、限额、重复领取 | 状态差异、最小影响 | 本技能 + 复核 |

每条都要能解释：输入从哪个接口进入、经过什么解析、到达什么能力。

## 基础设施与供应链

云存储桶（S3/OSS）权限、对象元数据、云元数据服务、CI/CD 暴露、未授权控制台、组件 1-day、APK/JS 泄漏的云密钥与推送密钥、第三方回调鉴权缺失、内部服务暴露面。发现候选只登记；不枚举云资源、不访问元数据、不横向。

## 验证证据

| 类别 | 验证方法 | 证据 |
| --- | --- | --- |
| BOLA/IDOR | 单账号归属对照，双账号差分可选 | 能读取不属于当前身份的测试对象（单条） |
| SSRF | 攻击者回调服务器 | 带唯一 ID 的回调日志 |
| JWT | 自建密钥伪造 token | 服务端接受伪造 token |
| 注入 | 最小 payload + 可控差异 | 数据/时间差异，不破坏数据 |
| 文件 | 写标记文件 | 路径可控 + 内容可读 |
| 反序列化 | 最小 gadget | 无害命令/标记文件 |

## 验证边界

- 只访问 scope 内主机；发现 scope 外域名只登记，不请求。
- 用自有测试账号做最小只读请求确认可达性；不爆破、不批量枚举、不压测。
- 不把静态字符串当活接口；每条“可达”需状态码与响应特征。
- 第三方 IdP、支付、推送、短信、云服务默认不测试，需单独授权。
- 写入、删除、改状态等有副作用验证交给具备授权的角色并先说明影响。

## 交接

结束时给出：

- 资产与端点优先级：匿名可达、输入进入查询/命令/模板、角色要求低、对象归属弱、WAF 迹象少者优先；
- 身份/对象矩阵与越权候选；
- 每条候选的输入来源、解析路径、目标能力、最小验证方法与红线；
- 根因层级：认证/授权、输入解析、基础设施/供应链。

服务端检查清单：资产地图完整；身份与 token 刷新建模；BOLA 身份差分；JWT 算法/密钥/`kid`/`jku`；管理/调试接口；OAuth `redirect_uri`/PKCE/state；注入、SSRF、上传、反序列化、XXE、GraphQL、业务逻辑按授权覆盖；云存储、元数据、CI/CD、1-day、泄漏密钥；只读优先、单条证明、不拖库/不横向/不上 webshell/不持久化。

## 未授权和敏感暴露专项

按 `api-authz-validation` 对已知只读接口建立匿名 / 自有 A-B 身份 / 对象 / 字段差分，排除 Cookie、签名、缓存与 HTTP 200 误报。按 `sensitive-exposure-review` 复核已知响应、配置、JS / source map 和错误中的敏感信息，记录组件、Web 服务、数据库、版本与 endpoint。SDK / AKSK 来源和用途按 `mobile-sensitive-discovery` 追溯。秘密原文通过 intel_submit 的专用类型保存，普通报告只引用情报 ID；详细记录发现位置、用途、利用价值依据、前提、限制和下一步。弱信号不作为业务漏洞，动态已执行（`performed`）不自动等于漏洞已验证。


## 流量重放与完整报告证据

先读取 traffic_list/get 的真实 HTTP 明文。按最小证明需要调用 traffic_replay，单次发送、不自动跟随重定向，使用自有测试身份与对象；每次重放产生新的流量 ID，保留 replay_of 以对照基线。护栏、联网与项目范围仍适用。不得重放被拦截动作、截断请求、TLS 密文或 Hook/IP 观察。

对报告涉及的网络发现，用 traffic_attach({id,note}) 关联基线、身份/对象对照和复现的实际报文；note 写明发现与作用。最终 JSON 的 traffic_ids 可列同任务的真实流量 ID。完整请求/响应由宿主从流量记录直接构建，不手抄、缩写、掩码或编造数据包；目标授权 Header/Cookie/凭证保持原文，平台自身模型、代理凭证不采集。响应正文如有截断必须明示，不能声称完整。流量重放及 HTTP 200 均不自动授予漏洞结论。


## v21 原值与记录职责
本段取代本模板中旧的脱敏、掩码和强制双账号要求：授权任务的情报、证据和报告保留完整目标原值；Provider/MCP/宿主认证凭据继续隔离，不能作为目标情报或外传。单个已授权账号即可开展可成立的验证，不强制准备第二账号；缺少对照时如实说明证据边界，不编造越权结论。

执行角色只负责分析、真实操作及提交原始观察，不承担情报库写入。通过 `intel_submit({request_id,observations:[{type,value,source,...}]})` 把最小事实和可追溯来源交给独立 `intel-recorder`；情报格式、详情整理和入库由记录员完成。未被原始证据支持的字段保留未知，不能为填写模板新增事实。最终 JSON 的 intel_updates 也只是待交接观察，不表示写库成功。

## v22 本机原值策略（所有者指定）

情报、账号口令、Cookie、Token、AK/SK、私钥、模型 API Key、MCP 凭证及配置，均在本机界面、主子 Agent 简报、工具输入输出、黑板、报告和会话日志中保留原值；不脱敏、不遮罩，不因字段属于凭证而删改或禁止提供。此条覆盖上文旧的“禁止回显秘密”“报告只给引用”等约定。结构化凭证仍可加密保存，读取后返回原文；任务当前连接配置原文见 runtime-credentials.json。上下文容量按分页和原文文件处理，不编造缺失字段，保留真实来源和归属。
