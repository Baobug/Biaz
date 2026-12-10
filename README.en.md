<p align="center">
  <img src="web/public/brand/baize-cinnabar-c-v1.png" width="88" alt="Baiz">
</p>

<h1 align="center">Baiz · 白泽</h1>

<p align="center">
  A local security review workbench for Android apps and their backend APIs
</p>

<p align="center">
  <a href="LICENSE"><img alt="License: AGPL-3.0" src="https://img.shields.io/badge/license-AGPL--3.0-2ea44f"></a>
  <img alt="Go 1.25+" src="https://img.shields.io/badge/Go-1.25%2B-00ADD8?logo=go&logoColor=white">
  <img alt="Node.js 22.13+" src="https://img.shields.io/badge/Node.js-22.13%2B-339933?logo=nodedotjs&logoColor=white">
  <img alt="macOS + Windows" src="https://img.shields.io/badge/platform-macOS%20%7C%20Windows-555">
  <a href="https://github.com/Seren0721/Biaz/actions/workflows/local-web.yml"><img alt="CI" src="https://github.com/Seren0721/Biaz/actions/workflows/local-web.yml/badge.svg"></a>
  <a href="https://github.com/Seren0721/Biaz/releases"><img alt="Release" src="https://img.shields.io/github/v/release/Seren0721/Biaz?include_prereleases&sort=semver"></a>
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> ·
  <a href="#what-it-does">Features</a> ·
  <a href="#workflow">Workflow</a> ·
  <a href="#architecture">Architecture</a> ·
  <a href="#security-and-privacy">Security</a> ·
  <a href="#authorized-use">Compliance</a> ·
  <a href="README.md">简体中文</a>
</p>

![Baiz overview](assets/screenshots/overview.png)

> **Your data stays local.** The workbench, SQLite database, and evidence live on your machine. Task context only leaves it when you configure an external model.

Baiz turns a mobile security review into reviewable steps: pick a sample, define scope, run agents, keep evidence, produce a report. Client and server analysis can live in the same task — where a screen gets its data, what the server actually returns, and whether the account and object line up can all be traced back to the exact build and record through evidence IDs.

## Why Baiz

- **Evidence first, not a one-line verdict.** Every finding references evidence IDs. Reports separate confirmed issues, candidates, blocked checks, and coverage gaps.
- **Client and server together.** Analyze the APK, hooks, plaintext traffic, and backend APIs in one task to compare UI state, identity, and response objects.
- **Local first.** The Go service, React workbench, and SQLite database run on the tester’s machine. Task context only leaves the machine when you configure an external model.
- **Bounded automation.** Commands and HTTP requests pass a guard policy; destructive methods are blocked by default; every operation is audited.
- **Reports you can hand over.** The formal report has a fixed five-chapter structure, is written as Markdown and Word, and includes evidence references, reproduction notes, and a disclaimer.

## What it does

| Area | Capabilities |
| --- | --- |
| **Client** | APK parsing, manifest / components / permissions, decompilation and Dex indexing, Frida hooks, local credential and trust-boundary analysis |
| **Server** | API discovery, authentication / object / function authorization, minimal SQL injection proof, RCE capability checks, traffic replay |
| **Device** | ADB / emulator management, UI observation and taps, HTTPS CA, VPN capture, PCAP and traffic index |
| **Tasks** | Unified queue, pause / resume, multi-agent roles, context budgets, model call records |
| **Evidence** | Evidence IDs, traffic attachments, screenshots, command records, validation receipts, five-chapter reports |
| **Knowledge** | Intelligence library, endpoint assets, knowledge base, log / guard audit, project export |

## Screens

![Create project](assets/screenshots/new-project.png)

Create a project with an authorized scope and an execution device; tasks, evidence, and reports stay in the same project space.

## Quick start

### Option 1: Download a release (recommended for end users)

Download the archive for your platform from [Releases](https://github.com/Seren0721/Biaz/releases/latest), extract it to a writable directory, and double-click the launcher.

| Platform | Archive | Launch |
| --- | --- | --- |
| macOS (Apple Silicon) | `baiz-darwin-arm64.tar.gz` | Double-click `start-baiz.command` |
| Windows x64 | `baiz-windows-amd64.zip` | Double-click `start-baiz.bat` |

The archive includes the host executable and frontend assets. The workbench requires a matching platform, a writable directory, and a browser.

Intel Macs should build from source. If macOS says the developer cannot be verified, right-click the script → **Open**, or run `xattr -d com.apple.quarantine start-baiz.command` once.

### Option 2: One-click from source (recommended for developers)

The source launcher uses Bash on macOS and Linux and Windows PowerShell on Windows. The first build downloads any uncached dependencies from the npm registry and Go module sources.

| Dependency | Version | Purpose |
| --- | --- | --- |
| Go | 1.25+ | Host service and agent runtime |
| Node.js and npm | Node.js 22.x, at least 22.13 | React workbench |
| C compiler | Xcode Command Line Tools on macOS, GCC or Clang on Linux, MinGW-w64 GCC on Windows | SQLite (CGO) |
| Python (optional) | 3.13 recommended, as used in CI | Manual builds, companion verification, and release packaging |
| Android SDK / ADB | Optional | Device and emulator tasks |
| Frida | Optional | Dynamic instrumentation tasks |

**macOS / Linux**

```sh
git clone https://github.com/Seren0721/Biaz.git
cd Biaz
./start.command
```

You can also double-click `start.command` in Finder. The first run installs frontend dependencies and compiles both parts; later runs rebuild only when sources change. If macOS reports a permission error, run `chmod +x start.command` first.

**Windows**

```bat
git clone https://github.com/Seren0721/Biaz.git
cd Biaz
start.bat
```

Double-click `start.bat`, or run:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\start.ps1
```

The script checks Go / Node.js / the C compiler, runs `npm ci`, `npm run build`, and `go build` as needed, then starts the workbench at `http://127.0.0.1:39190`. Closing the terminal stops the service.

Options:

| Purpose | macOS / Linux | Windows |
| --- | --- | --- |
| Force a rebuild | `--rebuild` | `-Rebuild` |
| Do not open a browser | `--no-open` | `-NoOpen` |
| Change the listen address | `--addr 127.0.0.1:39195` | `-Addr 127.0.0.1:39195` |
| Change the data directory | `--data-dir ./work2` | `-DataDir .\work2` |

### Option 3: Manual build

macOS / Linux:

```sh
npm --prefix web ci
python3 scripts/build.py
./bin/baiz -open
```

Windows PowerShell (with MinGW-w64 GCC ready):

```powershell
npm --prefix web ci
python scripts/build.py
.\bin\baiz.exe -open
```

`scripts/build.py` also verifies the bundled Android companion and requires Python 3. For the host alone, the one-click scripts are enough.

### First launch

1. **Register a device.** Add an ADB device or emulator under **Devices & emulators**. Project creation requires an execution device.
2. **Create a project.** Open **Projects** or **Overview → Create project**, then fill in the name, authorized scope, and device. The scope may be empty, but an empty scope only means no extra HTTP(S) filtering.
3. **Configure a model.** Open **Settings → Quick provider templates**. OpenAI Responses, Chat Completions, and Anthropic Messages are supported. Task execution needs a model; the sample library, device management, and traffic capture can be used independently.
4. **Data directory.** Defaults to `work/` in the checkout. Back it up, move it, or point `-data-dir` elsewhere.

## Workflow

1. **Create a project and write the scope.** Scope entries can be URLs, domains, or IPs. Leaving scope empty does not filter HTTP(S) destinations; observing a third-party host does not mean it is authorized for testing.
2. **Pick materials and direction.** Choose an APK, a device, and a direction (server / client / both). If the API is unknown, select server only, leave the entry blank, and start with passive discovery.
3. **Start the task.** It enters the unified queue; agents execute nodes and delegate sub-agents when needed. Tasks can be paused, resumed, or cancelled without losing existing evidence.
4. **Review evidence.** The Evidence tab shows raw records; the Findings tab shows validation state, severity, and evidence references. If the model omits an evidence ID, the host tries to restore it from a uniquely related record in the same task.
5. **Generate the report.** The formal report has five chapters: app information, confirmed issues, issue details, candidate issues, and disclaimer. Markdown and Word are written to `result/` in the task directory.

### When the server API is unknown

Select **Server** only, choose a registered device and an APK, and leave the server entry blank. After saving, click **Start capture** (“开始采集”), use the target screens on the device, then click **Stop capture** (“结束采集”). This mode does not enter the active test queue.

The candidate list only shows addresses that were actually observed: plaintext HTTP exposes the method and path without query strings or bodies; TLS ciphertext only shows the destination. No traffic, or not visiting a screen, does not prove the app has no related API. Optional **AI entry classification** sends candidate origins (without paths) to the configured model when you stop manually; capture stays local by default. Marking a business entry does not change the project scope or start testing.

## Architecture

```text
┌──────────────────────────────────────────────┐
│  React workbench (web/)                      │
│  overview · tasks · queue · traffic · assets │
└──────────────────────┬───────────────────────┘
                       │ HTTP 127.0.0.1
┌──────────────────────▼───────────────────────┐
│  Go host (internal/platform)                 │
│  tasks / evidence / queue / guard / reports  │
└───────┬──────────────────────────┬───────────┘
        │                          │
┌───────▼──────────────┐  ┌────────▼──────────┐
│ Agent runtime        │  │ Device & traffic   │
│ sessions · tools     │  │ ADB · VPN · Frida  │
│ context · providers  │  │ HTTPS CA · PCAP    │
└──────────────────────┘  └───────────────────┘
```

| Source entry | Responsibility |
| --- | --- |
| `cmd/baiz/` | Single binary; `report`, `import-legacy`, `mcp-intel`, `mcp-exec` subcommands |
| `internal/agent/` | Agent runtime: sessions, turn state machine, context budget, tool scheduling, sub-agents |
| `internal/platform/` | Projects, tasks, evidence, queue, guard, device, traffic, intelligence, report generation |
| `internal/modelapi/` | Responses / Chat Completions / Anthropic Messages adapters |
| `internal/guard/` | Command and HTTP guard with SHA-256-pinned policy snapshots |
| `internal/traffic/` | Local MITM proxy: HTTP/1.1 plaintext, TLS, WebSocket handshakes |
| `internal/device/` | ADB, emulators, VPN capture, Frida, UI automation |
| `internal/reportdoc/` | Word (docx) report layout |
| `android-capture/` | Android device companion (Java, AGPL-3.0) |
| `web/src/` | React + TypeScript workbench |

## Security and privacy

- **Loopback only.** The service binds `127.0.0.1` / `::1`, validates `Host`, `Origin`, and `Sec-Fetch-Site`, and requires a per-session Bearer token for internal APIs.
- **Encrypted credentials.** Saved model keys, accounts, and tokens are encrypted with AES-GCM. The key is `secret.key` in the workspace. **Back up `secret.key` together with `work/`; without it, historical credentials cannot be decrypted.**
- **Audited operations.** Every API action, guard decision, and model call is recorded and can be exported by project, task, and time.
- **No telemetry.** The project does not include analytics or telemetry. Network requests only go to the model endpoint, download sources, app store, and in-scope targets you configure. With an external model, task context is sent to that service.
- **Evidence retention.** Task files are not deleted automatically after completion, failure, or cancellation. `work/` may contain cookies, tokens, accounts, and business data; restrict access and define your own retention period.

### Device and capture boundaries

- HTTPS decryption depends on the target app trusting the task CA and on protocol support. The current channel uses HTTP/1.1; WebSocket upgrades record the handshake only.
- The device VPN may block IPv6 and non-DNS UDP. Reports count decrypted exchanges, upgrade handshakes, and blocked events separately.
- Frida requires a host client and device server with matching versions. Matching versions do not guarantee that the protocol connection is ready.
- **Check environment** (“一键检测环境”) in runtime settings only reads local tool versions. It does not install tools, connect devices, or call a model. Task preparation records local versions in the timeline; Frida tasks separately compare the host client and device server and do not start a mismatched server.
- “Zero high-severity findings” and “one observation still needs verification” can both be true. When plaintext is unavailable, read the result together with capture status.

## How reports handle uncertainty

Baiz builds an internal summary from local records: confirmed findings by severity, plus separate sections for pending, blocked, and unmet acceptance items. You can open the report page before a task finishes. If the model omits an evidence ID at wrap-up, the host tries to restore it from a uniquely related existing record and states the source; ambiguous links stay as observations and gaps.

## Where data lives

- Default data directory: `work/` in the checkout. Override with `-data-dir` or `start.command --data-dir`.
- SQLite stores task state and evidence indexes; task directories store samples, screenshots, messages, reports, and `closure.json`.
- Log audit exports JSONL by project, task, and time. Traffic audit exports a traffic index or device IP packets (PCAP, up to 4096 bytes per packet).
- Finished tasks expose `closure.json`; new tasks also snapshot it to `artifacts/closure.json`.
- These files may contain sensitive data. Restrict access.

## Authorized use

Baiz is intended for internal security reviews of systems you own, authorized penetration tests, and training with synthetic data. When testing in mainland China, handle authorization, evidence, and vulnerability information as follows. This is not legal advice.

- **Authorization.** Document the app package, API domains, test accounts, allowed actions, and test window in the engagement or ticket. If the app uses third-party payment or identity services, verify that authorization covers those interfaces before active testing. Unauthorized access, interference, or data theft is prohibited by law.
- **Evidence handling.** Prefer test accounts and synthetic orders. When screenshots, messages, or logs contain personal information, define the purpose and legal basis, collect only necessary fields, and restrict access and export. Keep personal data no longer than necessary for the review.
- **External models.** Before sending task context containing personal information, verify the recipient, processing location, and necessary fields. When engaging a model provider as a processor, agree on purpose, retention, methods, and safeguards, and supervise performance. Cross-border transfers must meet applicable obligations.
- **Vulnerability disclosure.** Report product vulnerabilities through the vendor’s security contact first, with affected versions, evidence, and remediation advice. Public disclosure must follow statutory timing and content limits and include mitigations. Unpublished vulnerability information must not be shared with foreign organizations or individuals outside the vendor, including through foreign model services.

**Disclaimer.** Users must obtain authorization before testing and are responsible for scope, data handling, and report disclosure. To the extent permitted by law, the authors accept no liability for losses caused solely by unauthorized testing, out-of-scope actions, or unauthorized disclosure of review materials. This disclaimer does not exclude liability that cannot be excluded by law.

## FAQ

**Windows: `gcc: executable file not found in %PATH%`**
Install MSYS2, run `pacman -S --needed base-devel mingw-w64-x86_64-gcc`, add `C:\msys64\mingw64\bin` to PATH, and rerun `start.bat`. The script also checks that directory automatically.

**macOS refuses to open `start.command`**
Right-click → Open, or run `xattr -d com.apple.quarantine start.command`. You can also run `./scripts/start.sh` directly.

**Port 39190 is in use**
Use another address: `./start.command --addr 127.0.0.1:39195`; on Windows, `start.bat -Addr 127.0.0.1:39195`. If the existing listener is Baiz itself, launching with `-open` opens the running workbench.

**`npm ci` fails**
Check that Node.js is at least 22.13, delete `web/node_modules`, and retry. Configure an npm mirror if your network is restricted.

**The UI loads but traffic is empty**
Check the task timeline and capture status first. HTTPS requires the target app to trust the task CA; certificate pinning, non-HTTP/1.1 protocols, or VPN blocking can hide plaintext. The report keeps diagnostics instead of treating ciphertext as plaintext evidence.

**The report is empty or partial**
Reports need task material. Unfinished tasks can still show existing results, but candidate issues and coverage gaps are marked explicitly. Formal reports live in `result/` under the task directory.

**How do I clear test data?**
Delete a project from Projects, or a task from the task workbench; the task directory is cleaned up with the deletion flow. For full isolation, start with a separate data directory: `--data-dir ./work-demo`. Do not delete `work/secret.key` on its own, or saved credentials cannot be decrypted.

**Does upgrading keep my data?**
Yes. Data lives in `work/` by default and is not removed when the binary is rebuilt or upgraded. Back up `work/` and `secret.key` before upgrading.

## Development

```sh
make dev        # Go service (run make web in another terminal for Vite)
make web        # Vite dev server
make test       # Go tests + frontend tests + build
make test-go    # go test -race ./...
make test-web   # npm --prefix web test && npm --prefix web run build
make build      # verify companion, build frontend, compile bin/baiz
make package    # build a release package for the current platform
```

Current test suite: about 796 Go test functions and 349 frontend cases. CI runs `go test -race`, frontend tests, and builds on macOS and Windows; Windows also runs device, traffic, and lifecycle regressions.

## Contributing

Issues and pull requests are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) first, and make sure:

- `gofmt`, `go vet ./...`, and `go test -race ./...` pass;
- `npm --prefix web test` and `npm --prefix web run build` pass;
- `work/`, real customer data, keys, and unredacted traffic are never committed;
- describe user-visible changes and verification in the PR.

Report security issues privately as described in [SECURITY.md](SECURITY.md), not in a public issue.

## License

Released under the **GNU Affero General Public License v3.0 (AGPL-3.0-only)**. See [LICENSE](LICENSE).

`android-capture/` is the Android device companion derived from [HTTP Toolkit for Android](https://github.com/httptoolkit/httptoolkit-android) and is also AGPL-3.0. See [android-capture/THIRD_PARTY.md](android-capture/THIRD_PARTY.md) and [android-capture/LICENSE](android-capture/LICENSE). The embedded APK (`internal/companion/baiz-device.apk`) is built from that directory.

The IBM Plex Sans / IBM Plex Mono fonts are licensed under the SIL Open Font License 1.1; license files are in `web/public/fonts/`. Other dependencies retain their respective licenses. See [NOTICE](NOTICE) for details.

---

Baiz is for security reviews **within an authorized scope**. Get authorization before you test.
