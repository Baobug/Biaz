---
name: android-reverse
description: Android APK 静态逆向与入口测绘：Manifest、深链、WebView、组件、文件、认证、外设、JNI 与 Sink 清单。
---

# Android 逆向与入口测绘

## 前提

- 只分析任务上下文中的样本，路径以 `task-context.json` 与工作区实际文件为准。示例命令中的 `$SAMPLE` 指当前 APK。
- `JAVA_HOME` 已由运行时注入并优先于宿主 PATH；若 jadx/apktool 报 Java 错误，先记录 `java -version` 与实际 `JAVA_HOME`，不要自行猜测路径。
- 使用宿主 `decompile_start` / `reverse_tool_start`：默认先生成轻量类→DEX索引，围绕具体调用链用 `classes` 一批最多32个类。确需全量才传 `mode:"full"`；不要自行从 Shell 启动 JADX/apktool JVM。结果保存在任务工作目录，复用返回路径，用 `rg` 定向检索。
- 包名、版本与 SHA256 读取 `sample-facts.json`，下载流量和文件名不能充当样本版本。

## 解包

```sh
mkdir -p out
apktool d -f -o out/apktool "$SAMPLE"
# 通过 decompile_start({sample_id}) 建类索引，再用 classes:[...] 批量定向反编译；out/jadx 替换为返回目录。
aapt dump badging "$SAMPLE" > out/badging.txt
aapt dump xmltree "$SAMPLE" AndroidManifest.xml > out/manifest-tree.txt
unzip -l "$SAMPLE" > out/zip-list.txt
```

Split APK / XAPK 按 base + split 合并视角分析，不要只分析一个 split。

## 入口测绘

### Manifest 与深链

- `exported` 的 Activity / Service / Receiver / Provider 及其权限；targetSdk < 31 时带 intent-filter 的组件默认导出。
- `intent-filter`：action、category、scheme、host、pathPrefix、mimeType；`BROWSABLE`、`autoVerify`、assetlinks。
- 深链消费点：`getIntent().getData()`、`getQueryParameter`、`Uri.parse`、`Intent.parseUri`。
- FileProvider：authorities、`grantUriPermissions`、路径配置；ContentProvider 的 `openFile` 与返回值信任。
- `usesCleartextTraffic`、network security config、备份与 debuggable 标志、自定义权限 protectionLevel。

```sh
grep -RIn --include='*.xml' 'exported="true"\|intent-filter\|BROWSABLE\|autoVerify\|scheme=\|android:host\|pathPrefix\|FileProvider\|grantUriPermissions\|networkSecurityConfig' out/apktool
grep -RIn 'getIntent()\|getData()\|getQueryParameter\|Uri.parse\|Intent.parseUri\|getParcelableExtra("intent")' out/jadx/sources | head -100
```

### WebView 与 JSBridge

- `setJavaScriptEnabled`、`addJavascriptInterface`、`setAllowFileAccess`、`setAllowUniversalAccessFromFileURLs`。
- `shouldOverrideUrlLoading`、`shouldInterceptRequest`、`loadUrl`、`loadDataWithBaseURL`、`evaluateJavascript`。
- 桥方法白名单、origin 校验（还是信任自报 `pageUrl`）、iframe 继承、跨导航生命周期、敏感方法级鉴权。
- CSP、缓存目录、离线包/H5 资源加载路径。

深链 + 容器 + 桥是最高产组合，必须做链路串联（入口 → 路由 → `loadUrl` 外部可控性 → 调用门禁 → 凭证/敏感 JSAPI），并区分两个独立的门：

- **注入门**：`addJavascriptInterface` 的注入时机与域条件；
- **调用门**：每次 JSAPI 调用前的校验函数（常见命名 `*ControllerManager`、`enablePageJsBridge`、`isBridgeEnabled`）。二者相互独立——注入门有域校验不代表调用门安全；很多调用门校验的是"当前页面 URL"，存在以下高发缺陷模式：
  - host 与 path 拼接成单字符串后 `Pattern.find()`/`matches()` 无锚点子串匹配（路径可控即可嵌入合法域子串绕过）；
  - 服务端下发白名单正则未加 `^` 锚点；
  - `contains`/`startsWith`/`endsWith` 误用、URL 编码或 userinfo（`https://evil@trusted/`）混淆、重定向后不复查；
  - **解析器差异**：白名单解析器与实际加载器不同（如白名单 `URI.create()` 遇 `{}`/`|` 抛异常且 catch 放行，WebView 照常加载）；
  - **非 http(s) 全放行分支**：门禁对 `data:`/自定义 scheme 直接放行；
  - **动态挂桥条件竞争**：生命周期回调里按 URL 动态挂/摘桥——攻击页借白名单域跳转挂桥后 iframe 条件竞争保住桥对象；
  - **鉴权输入源可伪造**：校验 URL 取自桥协议自报参数（pageUrl/caller）而非 `webView.getUrl()`，谎报白名单域即放行（对照实验定罪：如实上报预期拒绝、伪造上报预期放行）。

域管控模型先分类：**黑名单/灰名单**（配置查不到 → 放行，未配置 host 免检）还是**默认拒绝白名单**（查不到 → 拒绝）。JSAPI 按能力分级清点：凭证类（getCookie/readCookies、带登录态代理请求如 `needBduss`/`requestWithSign`、KV 登录态读取、token 签发）、文件类（下载/写盘）、UI 接管类（隐藏地址栏/假对话框）、路由类；重点看**读写不对称**（读无前缀/域限制 > 写有限制）。回调多为异步（exec 同步返回常为空），PoC 页预置回调壳 + 轮询。Cookie 类结论核对进程模型：多进程 WebView（`dataDirectorySuffix`）Cookie 按进程隔离，登录态 Cookie 常由容器打开特定域页面时注入——需同进程预热；区分"接口可达"与"凭据可达"（未登录设备接口照发但无凭据注入）。`setAllowFileAccessFromFileURLs(true)` 时 file:// 页面可 XHR 拖私有目录，http(s) 页面只能走桥——origin 决定能力上限。

检索词（不要只搜 `addJavascriptInterface`，会漏掉全部调用门与自研桥）：

```sh
rg -n 'JsbController|JsBridgeDispatcher|enablePageJsBridge|JsInject|Inject.*[Bb]ridge|postMessage|@JavascriptInterface|addJavascriptInterface' out/jadx/sources
rg -n 'matcher\([^)]*\+[^)]*\)\.find\(\)|\.matcher\(.*\+.*\)' out/jadx/sources
rg -n 'getHost\(\)|getPath\(\)' out/jadx/sources | rg -i 'whitelist|allow|check|verify|controller|pattern|matcher'
rg -n 'URI\.create|Uri\.parse|startsWith|endsWith|\.contains\(' out/jadx/sources | rg -i 'whitelist|allow|check|verify|trusted|host'
```

门禁放行/拒绝的结论用最小动态探针确认：受控页路径预置白名单子串 + 唯一标记回调，观察凭证类 JSAPI 是否放行。

### 组件、文件与身份回调

- PendingIntent（`FLAG_IMMUTABLE`、空 Intent、可变 extras）、Intent 转发、`startActivity`/`startService`/`sendBroadcast`。
- FileProvider 路径穿越、`displayName` 穿越写、DirtyStream 类 Provider 写入、下载落盘与解压。
- OAuth 自定义 scheme 回调、Custom Tabs、PKCE、`redirect_uri`、token 存储与刷新。
- 剪贴板、Intent extras、ContentProvider 返回值是否被默认可信。

### 消息与外设

- 推送 Service、短信 Receiver 的 data/URL 是否直接进入路由、WebView 或 JSBridge。
- BLE GATT、NFC NDEF、Wi-Fi/mDNS/SSDP/UPnP 数据是否进入命令、配置、URL 解析或自动连接。

### 动态加载与命令汇点

```sh
grep -RIn 'DexClassLoader\|PathClassLoader\|InMemoryDexClassLoader\|System.load\|System.loadLibrary' out/jadx/sources | head -100
grep -RIn 'Runtime.getRuntime\|ProcessBuilder\|\.exec(\|/system/bin/sh' out/jadx/sources | head -100
```

同步排查 JNI / native `system` / `popen` 和合规包装类。区分“整条命令可控”与“注入固定命令”。Android 10+ 可写目录 exec 受限，so/类加载成功不等于执行可控逻辑。

## 输出格式

入口清单：

| 入口 | 类型 | 位置 file:line | 触发方式 | 可达性 | 数据信任级 | 潜在 Sink | 下一步 |
| --- | --- | --- | --- | --- | --- | --- | --- |

另附：

- Sink 全量表（读凭据、认证代理、文件读写、动态加载、命令执行、相机/麦克风/截屏）——按 Sink 反向穷举：逐类 grep 全量调用者并逐个读上下文给参数来源分类，静态覆盖不了的调用者登记 Lead（零遗漏）；Sink 覆盖率不足时在报告声明缺口，不得把"没搜到"写成"不存在"；
- 写原语全量表（下载、解压、Provider、FileProvider、缓存目录）；
- 组件导出与权限矩阵；
- 候选链（入口 → 边界 → Sink），每条标注已观察事实、假设、断点与升格条件；
- 阻塞项（加固、混淆、缺失 split、native 未展开等）；
- SDK / 组件与版本表、敏感线索情报 ID（来源、用途、完整性、前提、绑定、验证状态）；秘密原文通过 intel_submit 专用类型保存，普通输出不复制。

Source 清单按组件分类回查，勿漏：Activity `getIntent()`/`onNewIntent`；Service `onStartCommand`/`onBind` 及 AIDL `.Stub` 方法参数（跨进程输入，需查 `Binder.getCallingUid` 校验）；Receiver `onReceive.intent`（动态注册查 `RECEIVER_EXPORTED`）；Provider `query/insert/update/delete/openFile`；WebView 回调 `shouldOverrideUrlLoading`/`@JavascriptInterface` 参数/`onJsPrompt`；Notification PendingIntent、`JobService.onStartJob`、FCM `RemoteMessage.getData()`；Uri 取值 API（`getQueryParameter`/`getLastPathSegment` 等自带 URL 解码，单独标注隐藏转换）；本地剪贴板/外部存储/网络响应。

## 禁止

- 不修改或重新签名样本用于“验证”。
- 不把字符串命中当成漏洞；必须给出数据流或实际触发路径。
- 不执行样本中的未知 native 代码；不访问 scope 外主机。
- 当前平台 Android 优先；iOS 结果只做结构登记，不写成已验证结论。

## SDK 与敏感信息专项

对 SDK 初始化、资源 / native / JS 配置中的 AK/SK、临时凭据、token、私钥、连接串与敏感信息，按 `mobile-sensitive-discovery` 追溯来源与消费位置；正常公开标识与公钥单列。详细情报保留事实和 unknown，不因静态命中就产出业务漏洞。动态观察区分实验室条件与生产获取路径，并将最小验证问题交回主 Agent。

## 部分反编译产物复用

JADX 不要求达到 100% 才能继续。98% 等部分进度、个别方法报错或工具非零退出，只要已生成源码可读且覆盖当前分析点，就复用现有结果继续入口、SDK、凭证与调用链分析；不把进度未满单独判为任务失败。先核对关键类与方法是否存在；只有当前问题所需代码缺失时，按类定向补反编译，或回退 smali / DEX / 资源。记录最后进度、进程状态、可用目录、实际覆盖与缺口，不把部分产物写成全量完成，不把未找到当成不存在。不要为追求 100% 重启全量作业或让多个角色重复反编译；同一 APK 复用同一目录。若需停止卡住作业，只处理本任务记录的确切进程或工具会话，保留既有产物；不使用 killall。部分静态源码不能替代动态验证。

宿主工作流：先 blackboard_read 共享状态，领取问题后只补明确缺口；组合假设由 hypothesis_submit 交接 entry/gate/bridge/sink、证据ID、样本和 requires_login。缺项 validation_begin 会拒绝；登录缺失由宿主进入 WAITING_USER，不自行替用户确认。探针使用 probe_server_start/status，固定页面的基线回传不是漏洞影响。正式报告由宿主拼装，Agent仅填 finding.analysis 或 report_analysis_put 的 cause/impact/remediation；长叙述保留为原始分析材料。


## v21 原值与记录职责
本段取代本模板中旧的脱敏、掩码和强制双账号要求：授权任务的情报、证据和报告保留完整目标原值；Provider/MCP/宿主认证凭据继续隔离，不能作为目标情报或外传。单个已授权账号即可开展可成立的验证，不强制准备第二账号；缺少对照时如实说明证据边界，不编造越权结论。

执行角色只负责分析、真实操作及提交原始观察，不承担情报库写入。通过 `intel_submit({request_id,observations:[{type,value,source,...}]})` 把最小事实和可追溯来源交给独立 `intel-recorder`；情报格式、详情整理和入库由记录员完成。未被原始证据支持的字段保留未知，不能为填写模板新增事实。最终 JSON 的 intel_updates 也只是待交接观察，不表示写库成功。

## v22 本机原值策略（所有者指定）

情报、账号口令、Cookie、Token、AK/SK、私钥、模型 API Key、MCP 凭证及配置，均在本机界面、主子 Agent 简报、工具输入输出、黑板、报告和会话日志中保留原值；不脱敏、不遮罩，不因字段属于凭证而删改或禁止提供。此条覆盖上文旧的“禁止回显秘密”“报告只给引用”等约定。结构化凭证仍可加密保存，读取后返回原文；任务当前连接配置原文见 runtime-credentials.json。上下文容量按分页和原文文件处理，不编造缺失字段，保留真实来源和归属。
