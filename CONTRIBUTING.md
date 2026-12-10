# 贡献指南 / Contributing

感谢你愿意改进 Baiz。提交 Issue 或 PR 前，请先确认改动符合项目的安全边界：Baiz 用于**授权范围内**的安全审查，不接收针对真实第三方目标的测试数据或攻击请求。

## 开发环境 / Development setup

- Go 1.25+
- Node.js 22.x（至少 22.13）和 npm
- CGO 所需的 C 编译器。macOS 用 Xcode Command Line Tools，Linux 用 GCC 或 Clang，Windows 用 MinGW-w64 GCC
- 手动构建、设备助手校验、冒烟测试和发布打包使用 Python 3（CI 使用 3.13）
- 可选：Android SDK / ADB、Frida（设备与动态分析相关改动）

```sh
git clone https://github.com/Seren0721/Biaz.git
cd Biaz
./start.command            # macOS / Linux
start.bat                  # Windows
```

或者手动构建：

```sh
npm --prefix web ci
python3 scripts/build.py
```

## 常用命令 / Commands

```sh
make dev        # Go 服务
make web        # Vite 开发服务器
make test-go    # go test -race ./...
make test-web   # npm --prefix web test && npm --prefix web run build
make test       # test-go + test-web + 集成冒烟
make build      # 校验设备助手、构建前端、编译 bin/baiz
make package    # 当前系统的发布包
```

## 提交前 / Before submitting

- `gofmt -w` 修改过的 Go 文件，`go vet ./...` 通过；
- `go test -race ./...` 通过（设备或平台相关改动请说明测试环境）；
- `npm --prefix web test` 和 `npm --prefix web run build` 通过；
- 在 PR 描述中说明用户可见的行为变化和验证方式；
- 不提交 `work/`、`secret.key`、真实客户数据、未脱敏报文或任何密钥。

## PR 约定 / Pull requests

- **保持聚焦。** 一个 PR 解决一个问题；大规模重构请先开 Issue 说明动机和边界。
- **带测试。** 修 bug 加回归用例；改行为补正向和反向用例。无法自动化的设备/真机验证，请在 PR 中写清设备、系统版本、操作步骤和结果。
- **界面改动附截图。** 说明改动前后的差异，以及窄屏/深色主题是否检查过。
- **不要降低安全边界。** 涉及命令执行、HTTP 请求、范围校验、凭证存储、审计的改动，需要说明为什么不会扩大攻击面。
- **提交信息清晰。** 推荐 `feat:`、`fix:`、`docs:`、`test:`、`chore:` 前缀，正文写“为什么”而不只是“做了什么”。

## 设备与真实环境测试 / Device testing

仓库的 CI 覆盖 macOS 和 Windows 的单元/集成测试，但无法覆盖所有真机、模拟器、厂商系统和证书固定场景。涉及以下改动时，请尽量提供实机证据：

- ADB / 模拟器生命周期；
- VPN 抓包、CA 安装与恢复；
- Frida 版本匹配与 Hook；
- 界面观察、点击和无障碍节点；
- 流量解密与 PCAP 导出。

测试产生的截图和日志请先脱敏，不要包含真实账号、Cookie、Token 或业务数据。

## 许可证 / License

提交即表示你同意以 **AGPL-3.0-only** 许可贡献代码，并确认你有权提交这些内容。详见 [LICENSE](LICENSE)。

By contributing, you agree that your contributions are licensed under AGPL-3.0-only and that you have the right to submit them.
