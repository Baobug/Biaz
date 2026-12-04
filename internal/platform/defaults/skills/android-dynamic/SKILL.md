---
name: android-dynamic
description: Android 动态验证的任务环境验收、工具作用边界、只读采集与触发记录。
---

# Android 动态验证边界

真实 GUI 探索可按需加载 app-gui-exploration；定位具体失败环节可加载 runtime-investigation。先查 task_context_read 找回原派发问题与已有证据，复用宿主设备状态，不重复准备。完整交付用 security-report-writing，把报告路径登记到 report_files，正文不反复回灌主/子线程。

## 验收环境由当前任务目标决定

默认在任务授权的设备、模拟器或测试机上验收。设备有Root、连接ADB或使用Frida被动观察，不等于利用链依赖调试权限。Root/ADB/Frida可用于准备环境、观察、正常交互及启动公开入口；必须证明可控输入经过App自身路径产生真实影响，禁止把直接读取私有文件、注入执行、强制放行或伪造返回等工具赋予的效果算作漏洞。

只有用户在task-goal.md明确要求生产包、非Root真机、关闭USB调试或纯链接/消息触发时，才将这些条件纳入验收。未明确要求的生产可迁移性单列为未验证，不否定已满足当前目标的链路，也不追加无调试设备。明确要求但当前无法执行时，保留已复现结果与证据，goal_review写阻塞（blocked）并记录解除条件；不要反复提交继续（continue）。已有任务目标需用户显式调整，不能由Agent自行放宽。

三个不等号：能读到 ≠ 能外带；一键触发 ≠ 零点击；App UID RCE ≠ 系统/root RCE。

## 允许与不计入

允许用于生产验收：生产包、真实账号、普通浏览器、IM、邮件、二维码、可写 NFC 标签、ESP32/nRF52、恶意热点、同网恶意页面、自建回调服务器、屏幕录制、攻击端日志、标记文件。

按任务目标记录真实触发条件；仅当当前目标限定点链接/收消息时，才排除其他投递方式。调试工具直接赋予的效果不计入漏洞影响。`am start`、`dumpsys`、`pm get-app-links` 只用于实验室确认路由。

依赖规则：区分工具辅助投递/观察与工具直接赋权。需要额外攻击权限的链明确记录该前提，不得冒充无前提一键链；不因测试设备已Root而自动降级。

## 只读采集

```sh
adb devices -l
adb shell getprop ro.build.version.release
adb shell getprop ro.build.version.sdk
adb shell pm list packages | grep -i <keyword>
adb shell dumpsys package <pkg> | grep -E 'versionName|versionCode|debuggable|dataDir'
adb shell pidof <pkg>
adb logcat -d --pid=$(adb shell pidof <pkg>) -t 300
adb shell run-as <pkg> ls  # 仅 debug 包，且仅实验室
adb exec-out screencap -p > out/screen.png
```

- 采集前记录设备序列号、系统版本、包名、版本、安装来源。
- 日志与截图保留原文落盘，报告引用真实文件。
- 不修改系统设置、不卸载业务应用、不清数据，除非任务明确且可回滚。

## 触发与记录

每次动态验证记录：

- 触发方式与 L 级（链接、消息、推送、扫码、同网、adb/root 等）；
- 完整命令或链接；
- 时间戳、目标包与版本；
- 预期观察与实际观察（日志、回调、文件、界面）；
- harm token（唯一标记、`id` 输出、回调请求）；
- 成功 / 失败 / 阻塞及原因。

触发矩阵状态：✅ 实测（目标验收环境完整复现）；⚠️ 假设（代码/环境支持但未完整复现）；❌ 排除（原因 + `file:line` + 必要时升格条件）。只把 ✅ 写成成果。

失败同样有价值：记录挡在哪一道校验（权限、签名、SELinux、Android 版本限制、CSP、桥未注入）。

## 判据落点

- 深链投递与页面加载：受控服务器 req.log（含唯一标记），UI dump 仅确认 Activity 层。
- JSB 桥与门禁：页面 JS 枚举 `window` 键 + `getAllSupport` 全表 + 目标 API 回调，全部回传攻击者侧；需要门禁真值时用 Frida hook 门禁函数 dump 实际正则与返回值。
- 凭证/数据窃取：以攻击者服务器收到受害者凭据回传为终态判据；登录态下自己取到的 token 是基线不是窃取证据。
- 对照成对出现：未绕过基线（预期拒绝，0 回调）与绕过变体（预期放行，全表回调）同轮完成。

探针模板、变体矩阵与 hook 脚本按 `jsb-chain-probe` 剧本生成。凭证类候选验证前先核登录态；未登录记为阻塞（工具入参 `blocked`，缺登录态），不用未登录设备跑完后写成"无法复现"。

## 常见陷阱

- Android 10+ 禁止从可写目录执行 native 代码；so“落地成功”不等于可加载执行。
- `DexClassLoader` 加载成功不等于执行了可控代码。
- WebView 缓存投毒要同时满足写入、路径映射、消费点、内容类型与 origin。
- 生产包可能启用加固、签名校验、完整性校验；实验室改包结果不可直接外推。
- 不要用截图、弹窗、崩溃日志单独充当 RCE 证据。
- 只证明文件可写或组件可启动，不等于到达有价值的 Sink。

## 禁止

- 不安装来源不明的 APK，不执行未知 native 代码。
- 不读取真实用户私有数据；遇到立即停止并记录。
- 不进行持久化、提权或横向操作。


## v21 原值与记录职责
本段取代本模板中旧的脱敏、掩码和强制双账号要求：授权任务的情报、证据和报告保留完整目标原值；Provider/MCP/宿主认证凭据继续隔离，不能作为目标情报或外传。单个已授权账号即可开展可成立的验证，不强制准备第二账号；缺少对照时如实说明证据边界，不编造越权结论。

执行角色只负责分析、真实操作及提交原始观察，不承担情报库写入。通过 `intel_submit({request_id,observations:[{type,value,source,...}]})` 把最小事实和可追溯来源交给独立 `intel-recorder`；情报格式、详情整理和入库由记录员完成。未被原始证据支持的字段保留未知，不能为填写模板新增事实。最终 JSON 的 intel_updates 也只是待交接观察，不表示写库成功。

## v22 本机原值策略（所有者指定）

情报、账号口令、Cookie、Token、AK/SK、私钥、模型 API Key、MCP 凭证及配置，均在本机界面、主子 Agent 简报、工具输入输出、黑板、报告和会话日志中保留原值；不脱敏、不遮罩，不因字段属于凭证而删改或禁止提供。此条覆盖上文旧的“禁止回显秘密”“报告只给引用”等约定。结构化凭证仍可加密保存，读取后返回原文；任务当前连接配置原文见 runtime-credentials.json。上下文容量按分页和原文文件处理，不编造缺失字段，保留真实来源和归属。
