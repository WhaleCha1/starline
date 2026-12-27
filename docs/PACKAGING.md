# Starline 打包、安装与签名发布指南

本文档说明 Starline Windows 桌面版本（当前基线 `0.2.2`，与 [`internal/config/config.go`](../internal/config/config.go) `const Version` 一致）的交付产物、NSIS 安装与干净卸载、便携版使用、Windows 资源文件复现、SmartScreen 未签名阶段提示、Ed25519 自签更新清单发布流程、`mihomo` GPL-3.0 合规边界，以及当前原生桌面宿主分层。

## 1. 交付产物矩阵

| 产物 | 子系统 / 形态 | 包含 `starline-svc.exe` | 数据目录 | 适用场景 |
| --- | --- | --- | --- | --- |
| `starline.exe` | Windows GUI（`-H windowsgui`） | — | `%LOCALAPPDATA%\starline\`（便携模式为 `.\data\`） | 日常托盘 + 本地控制面守护进程 |
| `starlinectl.exe` | Console 子系统 | — | 纯 HTTP 客户端，不直开 DB | 终端、脚本与 Agent `--json` 自动化（可靠 stdout/stderr/退出码） |
| `starline-svc.exe` | Windows Service | — | `%ProgramData%\starline\run\` | 仅 TUN 增强模式与受控内核升级提权 |
| `starline-v<ver>-windows-amd64-setup.exe` | NSIS 安装包 | 是 | `%LOCALAPPDATA%\starline\` | 完整桌面安装，注册 `StarlineService` 支持免 UAC 开关 TUN |
| `starline-v<ver>-windows-amd64-portable.zip` | 便携压缩包（含 `portable.flag`） | 否 | `.\data\` 与 `.\logs\` | 免安装、零 UAC 纯代理模式 |
| `THIRD_PARTY_NOTICES.txt` | 第三方许可声明 | — | — | 随 `build-release.ps1` 生成，说明 MIT 主仓与 GPL-3.0 外部内核/Geo 数据边界 |
| `SHA256SUMS.txt` | 校验清单 | — | — | 标准 `sha256sum -c` / `Get-FileHash` 完整性校验 |
| `manifest.json`（可选） | Ed25519 自签更新清单 | — | — | 配合 `internal/updater` 执行验签内核升级 |

> **关键设计**：`starlinectl.exe` 保持 Console 子系统，`starline.exe` 使用 `-H windowsgui` 消除启动黑框；两者分离保证管道重定向与 `--json` 输出永不丢失。

### 首次获取 Mihomo（`main` 尚未发版）

v0.2.2 仍按 [README](../README.zh-CN.md#在-windows-上安装) 手动放置内核或使用便携脚本。`main` 的默认包仍不捆绑内核。Windows x64 用户可在向导、内核设置或通过 [CLI](AGENT_SETUP.md#首次安装内核) 在线安装，也可提交同一份原版 ZIP。两条路径都校验压缩包和可执行文件的大小与 SHA-256，写入数据目录下的 `core\mihomo.exe`，不会覆盖已有内核。更新固定版本时同步核对 [coreinstall](../internal/coreinstall/install.go) 中的版本、文件名、大小和摘要。已有内核升级仍走第 6 节的签名清单。

若 `doctor` 提示 `repair_service`，由用户单独选择「以管理员身份修复」并批准 UAC，服务重启可能短暂中断连接。修复后用 `starlinectl service status --json` 和 `starlinectl doctor --json` 复查。便携版无需修复服务。

## 2. NSIS 安装与干净卸载

脚本位于 [`packaging/nsis/starline.nsi`](../packaging/nsis/starline.nsi)。

### 安装内容与行为
- 如通过独立管理员账户提权，可用 `/USER_SID=S-1-...` 指定获准连接命名管道的交互用户。安装器先校验显式传入的 SID，参数无效时以退出码 87 中止。未指定时使用提权账户，之后可在「设置 → 特权服务与 TUN」修复。
- 覆盖安装前先通过 `BestEffortRecoverSysProxy`（`starlinectl.exe sysproxy recover`）尝试还原残留系统代理，再终止运行中的 `starline.exe`。此时旧服务仍在运行。
- 安装 `starline.exe`、`starlinectl.exe`、`starline-svc.exe`、`LICENSE`、`THIRD_PARTY_NOTICES.txt`、`web\dist\` 及 `core\` 占位说明（`core\README-core.txt`）至 `$PROGRAMFILES64\Starline`。
- `starline-svc.exe install --reinstall` 保存原服务配置和运行状态，暂存并校验新文件，再停止和替换旧服务。新服务绑定命名管道后才报告 `Running`。安装命令等待最多 15 秒确认启动，再清理备份。
- 启动失败时，安装命令尝试恢复原文件、服务配置和运行状态。如果无法确认新服务已停止，或文件未能完整恢复，命令会报告错误并保留剩余备份。此时请检查安装日志和服务状态，避免直接覆盖备份。
- 创建开始菜单快捷方式（`Starline` / `卸载 Starline`），可选桌面快捷方式与默认不勾选的「开机自动启动」（勾选时写入 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run\Starline` = `"$INSTDIR\starline.exe" --silent`，登录后静默驻留托盘）。
- 写入标准 64 位 `Add/Remove Programs` 注册表项（`HKLM\Software\Microsoft\Windows\CurrentVersion\Uninstall\Starline`）。

### 干净卸载顺序
1. 在结束守护进程前，先执行 `BestEffortRecoverSysProxy` 尝试调用 `starlinectl.exe sysproxy recover` 还原可能残留的系统代理设置。
2. 优雅结束 `starline.exe`（超时后强制终止）。
3. 停止 `StarlineService` 并通过 `WaitForServiceStopped` 等待进入 `STOPPED` 后，再调用 `starline-svc.exe uninstall` 移除服务（失败时兜底 `sc.exe delete StarlineService`）。
4. 移除桌面/开始菜单快捷方式、可选自启项与安装目录（包含 `LICENSE` 与 `THIRD_PARTY_NOTICES.txt`，仅移除已知安装文件，避免误删用户自行放入 `core\` 的文件）。
5. 清除 `Add/Remove Programs` 注册表项。
6. 弹窗询问是否删除 `%LOCALAPPDATA%\starline`，**默认选择「否」（保留用户配置与日志）**；静默卸载（`/S`）一律保留用户数据。

## 3. 便携版使用与清理

便携版说明见 [`packaging/portable/README-portable.txt`](../packaging/portable/README-portable.txt)。

- 包内自带 `portable.flag`，启动时自动将 `data/`、`run/`、`logs/` 与 SQLite 数据库隔离在可执行文件同级目录，不写入 `%LOCALAPPDATA%\starline\`。
- **不包含 `starline-svc.exe`**，以非提权纯代理 / WinINET 系统代理模式运行，零 UAC 弹窗。
- 随包包含 `LICENSE` 与 `THIRD_PARTY_NOTICES.txt`。退出并确认系统代理已还原后，直接删除整个文件夹即可完成清理。

## 4. 本地构建发布包

脚本位于 [`scripts/build-release.ps1`](../scripts/build-release.ps1)：

```powershell
# 无 makensis 环境或快速本地出包（产 3 二进制 + 便携 zip + THIRD_PARTY_NOTICES.txt + SHA256SUMS.txt）
pwsh -NoProfile -File .\scripts\build-release.ps1 -SkipNSIS

# 若前端 web/dist 已构建，可跳过前端步骤
pwsh -NoProfile -File .\scripts\build-release.ps1 -SkipWebBuild -SkipNSIS

# 安装 NSIS 后的完整出包（自动检测 makensis；加 -RequireNSIS 在缺失时直接失败）
pwsh -NoProfile -File .\scripts\build-release.ps1 -Version 0.2.2 -OutDir dist/release -RequireNSIS
```

- **版本锁步校验**：脚本强制校验 `-Version` 与 `internal/config/config.go` 中 `const Version` 一致，防止仅注入 `starline-svc.exe` `ServiceVersion` 导致版本漂移。
- **NSIS 检测**：未传 `-RequireNSIS` 且 `makensis` 缺失时，脚本会发出警告并跳过安装包生成；传入 `-RequireNSIS`（CI `release.yml` 已启用）则直接失败退出。
- **第三方声明与 GPL-3.0 校验**：脚本自动生成 `THIRD_PARTY_NOTICES.txt`（声明 Starline MIT 许可、外部 `mihomo` GPL-3.0 独立进程边界及可选 Geo 数据库/MaxMind GeoLite2 EULA 说明），将其纳入便携 zip、NSIS 安装包与 `SHA256SUMS.txt`。若显式传入 `-MihomoPath` 捆绑外部 `mihomo.exe`，脚本强制要求同时提供 `-MihomoLicensePath` 并将 GPL-3.0 许可与源码获取说明复制为 `core\LICENSE-mihomo-GPL-3.0.txt`。
- **ARM64 提示**：`windows/arm64` 可交叉编译（WebView2 `putBounds` 已拆分 `amd64`/`arm64` ABI），但当前仓库仅提交 `cmd/starline/resource_windows_amd64.syso`；当 `-GoArch arm64` 且缺失 `resource_windows_arm64.syso` 时脚本会发出警告（ARM64 产物将缺少内嵌图标、`PerMonitorV2` 清单与 `VERSIONINFO`）。

### GitHub Actions 打包与发布

- 涉及安装脚本、服务、IPC、版本资源或构建依赖的 PR 和 `main` 推送会触发 [Windows installer](../.github/workflows/installer.yml)。工作流在 GitHub 托管的 Windows 2025 上固定使用 Chocolatey 包 `nsis.install 3.13.0`，并核验编译器版本。日常开发无需安装 NSIS。
- 测试包可在 Actions → Release → Run workflow 手动构建。版本留空时读取仓库版本，显式输入必须与源码一致。下载 `starline-windows-amd64` 获取正式格式的构建产物。手动运行不会发布 GitHub Release。
- 推送 `v*` 标签才会触发自动发布。[Release](../.github/workflows/release.yml) 复用同一套打包和冒烟测试，额外运行 Go 检查。独立任务校验通过后可按配置签署 `manifest.json`，最终发布任务再次核验 `SHA256SUMS.txt`。只有发布任务具有写入权限。

工作流检查安装包版本、便携包内容和校验和。[冒烟测试](../scripts/test-installer.ps1) 在干净的托管虚拟机上静默安装 `0.0.0-ci`，验证错误 SID 被拒绝，再覆盖升级到目标版本。它检查服务重启、文件修复、注册表及静默卸载后的用户数据保留。基线包复用当前二进制，仅修改安装器版本信息，不能验证历史版本的数据迁移。基线包不会上传。通过检查的 `windows-installer-check` 产物保留 3 天。

### 复现 `cmd/starline/resource_windows_amd64.syso`

`starline.exe` 的图标、清单与版本资源已预编译提交为 `cmd/starline/resource_windows_amd64.syso`，常规 `go build` 无需额外工具链。当更新以下任一源文件时，请重新生成：

- [`packaging/windows/starline.rc`](../packaging/windows/starline.rc)
- [`packaging/windows/starline.manifest`](../packaging/windows/starline.manifest)
- [`assets/starline.ico`](../assets/starline.ico)

若修改了 [网页端标志](../web/public/starline.svg) 或托盘配色，先在 Python 3.10+ 虚拟环境中生成应用与托盘图标。常规打包直接使用仓库内的产物。NSIS 安装器和卸载器都读取 `assets/starline.ico`。

```powershell
python -m pip install Pillow==12.0.0 resvg-py==0.6.0
python .\scripts\build-icons.py --preview dist\icons.png
```

随后用 MinGW-w64 的 `windres`（或 LLVM 的 `llvm-windres`）更新可执行文件资源。

```powershell
# 在仓库根目录执行（需安装 windres / mingw-w64）
windres -i packaging/windows/starline.rc -O coff -o cmd/starline/resource_windows_amd64.syso
```

> 同步更新版本时，请确保 `internal/config/config.go`（`const Version`）、`cmd/starline-svc/handler.go`（默认 `ServiceVersion`）、`packaging/windows/starline.rc`、`packaging/windows/starline.manifest` 与 `packaging/nsis/starline.nsi` 默认值保持一致（当前均为 `0.2.2`）。

## 5. Windows SmartScreen 提示与代码签名路线

当前阶段尚未配备 EV/OV Authenticode 代码签名证书，首次运行 `starline.exe` 或安装器时，Windows SmartScreen 可能弹出「Windows 已保护你的电脑」。

- **用户验证指引**：运行前核对 `SHA256SUMS.txt`：
  ```powershell
  Get-FileHash .\starline-v0.2.2-windows-amd64-setup.exe -Algorithm SHA256
  Get-FileHash .\starline.exe -Algorithm SHA256
  ```
  确认一致后点击「更多信息」→「仍要运行」。
- **无签名阶段诚实边界**：`starline-svc` 命名管道校验调用方映像路径并结合受保护 SDDL DACL（SYSTEM 服务模式不含 `FILE_CREATE_PIPE_INSTANCE`）与 `FILE_FLAG_FIRST_PIPE_INSTANCE` 防抢占，但在未接入 Authenticode 签名之前不宣称具备操作系统级强签名证明。
- **后续演进**：接入 SignPath 或 OV/EV 代码签名证书后，可在 `release.yml` 签名步骤对 3 个 `.exe` 与 NSIS 安装包签名，并将 `starline-svc` 调用方校验升级为 Authenticode 强校验。

## 6. Ed25519 自签更新清单（`manifest.json`）

Starline 不假设上游 `mihomo` 自带 Ed25519 签名，而是通过项目自有 Ed25519 密钥签发 `manifest.json`，由 `internal/updater.VerifyManifest` 在客户端 / 服务侧严格验签（`-verify` 与在线校验均使用严格 JSON 解码，拒绝未知字段与尾随内容），再校验下载文件大小、SHA256、单调版本防降级与可选预检（失败自动回滚 `*.bak`）。

签名工具为 [`scripts/sign-manifest.go`](../scripts/sign-manifest.go)（含 `//go:build ignore`，不影响常规 `go test ./...` / `go build ./...`）：

```powershell
# 1. 首次生成密钥对（私钥严禁提交仓库，存入离线安全位置或 CI Secrets）
go run ./scripts/sign-manifest.go -gen-key -key-out .\starline-ed25519.key -pubkey-out .\starline-ed25519.pub

# 2. 基于资产 JSON 生成自签 manifest.json（也可通过环境变量 STARLINE_SIGNING_KEY_BASE64 传私钥）
go run ./scripts/sign-manifest.go `
  -version 1.19.0 `
  -key-file .\starline-ed25519.key `
  -assets-json .\assets.json `
  -out .\dist\release\manifest.json

# 3. 离线复核签名
go run ./scripts/sign-manifest.go -verify -in .\dist\release\manifest.json -pubkey-file .\starline-ed25519.pub
```

`assets.json` 示例（如含 `local_path` 字段，工具将自动计算真实 SHA256 与字节数）：

```json
[
  {
    "os": "windows",
    "arch": "amd64",
    "file_name": "mihomo-windows-amd64.exe",
    "url": "https://example.invalid/releases/mihomo-windows-amd64.exe",
    "sha256": "0000000000000000000000000000000000000000000000000000000000000000",
    "size_bytes": 12345678
  }
]
```

## 7. `mihomo` GPL-3.0 独立进程合规边界

- **Starline 主仓许可**：[MIT License](../LICENSE)。
- **外部 `mihomo` 内核许可**：GNU General Public License v3.0（GPL-3.0），上游源码：<https://github.com/MetaCubeX/mihomo>。
- **严格隔离边界**：
  1. Starline **不** `import`、**不**内嵌、**不**静态链接任何 `mihomo` Go 源码。
  2. 仅通过操作系统进程边界（`os/exec` 启动独立 `mihomo.exe`）与本地回环 HTTP / YAML 配置文件交互。
  3. 默认构建脚本与安装包**不内置** `mihomo.exe` 二进制，仅放置 `core\README-core.txt` 与上游来源说明；如后续发布渠道随包附带独立 `mihomo.exe`，必须同时附带 GPL-3.0 许可证全文、精确版本与对应源码获取地址（详见 `THIRD_PARTY_NOTICES.txt`）。

## 8. 原生桌面宿主分层（`internal/winapp`）

**高 DPI 验收**　使用全新 WebView2 数据目录和默认页面缩放，等待欢迎弹窗出现。窗口边界使用物理像素，页面缩放交给 WebView2 自动跟随显示器。Windows 200% 缩放下，2560 × 1680 的客户区应报告 `devicePixelRatio = 2`、`innerWidth = 1280`、`innerHeight = 840`，580 CSS 像素的弹窗应占 1160 个物理像素。切换显示器或更改缩放后重新核对。仅检查页面能加载或窗口外框尺寸，无法发现页面被缩到 0.5 倍的问题。

当前 `starline.exe` 已内置纯 Go Win32 原生窗口宿主与按需 WebView2 容器（`internal/winapp`，基于 `github.com/wailsapp/go-webview2` 精简 COM vtbl 绑定，不依赖 Wails v2 应用框架）：

1. **核心与宿主解耦**：`internal/*`（编译管线、事件总线、事务管线、DPAPI、SQLite 迁移、`netguard`、`redact`、`updater`、`svcproto`、`svcpipc`、`kernel`）、`cmd/starlinectl` 与 `cmd/starline-svc` 均不依赖窗口宿主。
2. **按需创建与低内存常驻**：托盘隐藏时释放 WebView2 COM 实例并收缩工作集内存，重新唤醒时重建；具备 `ProcessFailed` 自动恢复（60s 内最多 3 次）与 `window-state.json` 多显示器位置恢复；缺少 WebView2 Runtime 时自动回退至 `OpenBrowserAppWindow`。
3. **单一前端与打包管线**：React 19 界面经 `embed.FS` 同源托管（保留 Cookie + CSRF 鉴权边界），`scripts/build-release.ps1`、`packaging/nsis/starline.nsi` 与 `.github/workflows/release.yml` 均以标准 `CGO_ENABLED=0 go build` 出包。

### 隔离验证首次安装

Windows x64 上可用本次构建的 CLI 和指定版本的官方 ZIP 运行下列测试。用两个文件的绝对路径替换示例。测试使用临时数据库、模拟系统代理和本地直连配置，端口 49632、49633 需空闲。

~~~powershell
$env:STARLINE_TEST_CLI = 'D:\test\starlinectl.exe'
$env:STARLINE_TEST_MIHOMO_ZIP = 'D:\test\mihomo.zip'
$env:STARLINE_TEST_RUN_INSTALLED_CORE = '1'
go test -count=1 -run '^TestAgentSetupCLI$' ./internal/api
~~~

在独立的 PowerShell 会话中运行，保持 STARLINE_TEST_MIHOMO 未设置。省略 STARLINE_TEST_RUN_INSTALLED_CORE 可仅验证真实解包并用模拟内核完成后续步骤。真实服务安装、UAC、系统代理与 TUN 仍需在干净的 Windows 环境中验收。
