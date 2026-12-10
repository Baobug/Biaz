# 安全政策 / Security Policy

## 报告安全问题 / Reporting a vulnerability

Baiz 本身是安全工具，但项目自身也可能存在漏洞。**请不要在公开 Issue 中披露未修复的安全问题。**

请优先使用 GitHub 的私密报告通道：

1. 打开仓库的 **Security** 页面；
2. 选择 **Advisories → Report a vulnerability**；
3. 填写影响版本或 commit、复现步骤、影响范围，以及可选的 PoC。

我们会在合理时间内确认收到，并在修复后与你协调披露时间。请给修复和回归测试留出时间，不要在修复发布前公开细节。

Please use **Security → Advisories → Report a vulnerability** on GitHub. Do not open a public issue for an unfixed vulnerability. Include the affected version or commit, reproduction steps, impact, and an optional proof of concept.

## 范围 / Scope

- Baiz 宿主、Web 工作台、Agent 运行时、设备助手和流量代理；
- 本地服务边界、凭证存储、审计与护栏绕过；
- 会导致未授权网络请求、任意文件读写、命令执行或敏感信息泄露的问题。

以下内容不在范围内：

- 针对第三方目标、真实用户数据或未授权系统的测试请求；
- 依赖项上游的已知问题（请直接报告给上游）；
- 需要本机已被完全控制才能利用的问题；
- 社会工程、钓鱼或物理访问。

## 安全使用 / Safe use

- Baiz 只应监听 loopback 地址，不要暴露到公网。
- 不要提交 `work/`、`secret.key`、真实报文或客户数据。
- 使用外部模型前，确认任务上下文可以发送到该服务地址。
- 测试前取得明确授权，并遵守当地法律和漏洞披露规定。

## 可选的 Android 助手重签名

发布包和常规源码启动使用内置 APK。只有重新构建设备助手才需要 APK 签名口令。首次构建时，脚本通过终端隐藏输入读取你选择的口令，并在 `work/android-capture-build/capture-signing.p12` 生成签名库；后续构建继续使用同一签名库和口令。无人值守构建可从 CI 的秘密变量注入 `BAIZ_ANDROID_SIGNING_PASSWORD`。请将签名库备份在受控位置，将口令保存在密码管理器中。

如果已有使用旧默认口令的签名库，可以保留签名身份并更换口令。先备份签名库，运行以下命令记录 `SHA256` 证书指纹，交互式修改口令后，再使用新口令核对指纹。输入原口令或新口令时请使用提示框，避免将其写入 shell 历史。轮换完成后也请保护旧备份，其中仍包含原私钥。

```sh
keytool -list -v -storetype PKCS12 -alias capture -keystore work/android-capture-build/capture-signing.p12
keytool -storepasswd -storetype PKCS12 -keystore work/android-capture-build/capture-signing.p12
keytool -list -v -storetype PKCS12 -alias capture -keystore work/android-capture-build/capture-signing.p12
```

## 支持版本 / Supported versions

安全修复会进入最新发布版本和 `main` 分支。历史版本不单独维护。
