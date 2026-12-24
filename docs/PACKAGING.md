# Starline 打包、安装与签名发布指南

本文档说明 Starline Windows 桌面版本的交付产物、NSIS 安装与干净卸载、便携版使用、SmartScreen 未签名阶段提示、Ed25519 自签更新清单发布流程、`mihomo` GPL-3.0 合规边界，以及未来 Wails v2 原生壳的无痛替换路径。

## 1. 交付产物矩阵

| 产物 | 子系统 / 形态 | 包含 `starline-svc.exe` | 数据目录 | 适用场景 |
| --- | --- | --- | --- | --- |
| `starline.exe` | Windows GUI（`-H windowsgui`） | — | `%LOCALAPPDATA%\starline\`（便携模式为 `.\data\`） | 日常托盘 + 本地控制面守护进程 |
| `starlinectl.exe` | Console 子系统 | — | 纯 HTTP 客户端，不直开 DB | 终端、脚本与 Agent `--json` 自动化（可靠 stdout/stderr/退出码） |
| `starline-svc.exe` | Windows Service | — | `%ProgramData%\starline\run\` | 仅 TUN 增强模式与受控内核升级提权 |
| `starline-v<ver>-windows-amd64-setup.exe` | NSIS 安装包 | 是 | `%LOCALAPPDATA%\starline\` | 完整桌面安装，注册 `StarlineService` 支持免 UAC 开关 TUN |
| `starline-v<ver>-windows-amd64-portable.zip` | 便携压缩包（含 `portable.flag`） | 否 | `.\data\` 与 `.\logs\` | 免安装、零 UAC 纯代理模式 |
| `SHA256SUMS.txt` | 校验清单 | — | — | 标准 `sha256sum -c` / `Get-FileHash` 完整性校验 |
| `manifest.json`（可选） | Ed25519 自签更新清单 | — | — | 配合 `internal/updater` 执行验签内核升级 |

> **关键设计**：`starlinectl.exe` 保持 Console 子系统，`starline.exe` 使用 `-H windowsgui` 消除启动黑框；两者分离保证管道重定向与 `--json` 输出永不丢失。

## 2. NSIS 安装与干净卸载

脚本位于 [`packaging/nsis/starline.nsi`](../packaging/nsis/starline.nsi)。

### 安装内容与行为
- 安装 `starline.exe`、`starlinectl.exe`、`starline-svc.exe`、`LICENSE`、`web\dist\` 及 `core\` 占位说明（`core\README-core.txt`）至 `$PROGRAMFILES64\Starline`。
- 调用 `starline-svc.exe install` 注册 `StarlineService` 并尝试启动。
- 创建开始菜单快捷方式（`Starline` / `卸载 Starline`），可选桌面快捷方式与默认不勾选的「开机自动启动」。
- 写入标准 64 位 `Add/Remove Programs` 注册表项（`HKLM\Software\Microsoft\Windows\CurrentVersion\Uninstall\Starline`）。

### 干净卸载顺序
1. 在结束守护进程前，先尝试调用 `starlinectl.exe sysproxy recover` 还原可能残留的系统代理设置。
2. 优雅结束 `starline.exe`（超时后强制终止）。
3. 停止并调用 `starline-svc.exe uninstall` 移除 `StarlineService`（失败时兜底 `sc.exe delete StarlineService`）。
4. 移除桌面/开始菜单快捷方式、可选自启项与安装目录（仅移除已知安装文件，避免误删用户自行放入 `core\` 的文件）。
5. 清除 `Add/Remove Programs` 注册表项。
6. 弹窗询问是否删除 `%LOCALAPPDATA%\starline`，**默认选择「否」（保留用户配置与日志）**；静默卸载（`/S`）一律保留用户数据。

## 3. 便携版使用与清理

便携版说明见 [`packaging/portable/README-portable.txt`](../packaging/portable/README-portable.txt)。

- 包内自带 `portable.flag`，启动时自动将 `data/`、`run/`、`logs/` 与 SQLite 数据库隔离在可执行文件同级目录，不写入 `%LOCALAPPDATA%\starline\`。
- **不包含 `starline-svc.exe`**，以非提权纯代理 / WinINET 系统代理模式运行，零 UAC 弹窗。
- 退出并确认系统代理已还原后，直接删除整个文件夹即可完成清理。

## 4. 本地构建发布包

脚本位于 [`scripts/build-release.ps1`](../scripts/build-release.ps1)：

```powershell
# 无 makensis 环境或快速本地出包（产 3 二进制 + 便携 zip + SHA256SUMS.txt）
pwsh -NoProfile -File .\scripts\build-release.ps1 -SkipNSIS

# 若前端 web/dist 已构建，可跳过前端步骤
pwsh -NoProfile -File .\scripts\build-release.ps1 -SkipWebBuild -SkipNSIS

# 安装 NSIS 后的完整出包（自动检测 makensis）
pwsh -NoProfile -File .\scripts\build-release.ps1 -Version 0.2.0 -OutDir dist/release
```

当 `makensis` 不在 `PATH` 或标准 Program Files 目录时，脚本会发出提示并优雅跳过安装包生成，不会中断二进制、便携 zip 与校验文件产出。

CI 发布工作流见 [`.github/workflows/release.yml`](../.github/workflows/release.yml)，推送 `v*` tag 自动构建 3 二进制、便携 zip、NSIS 安装包、`THIRD_PARTY_NOTICES.txt` 与可选 Ed25519 自签 `manifest.json`，校验 `SHA256SUMS.txt` 后发布 GitHub Release。

## 5. Windows SmartScreen 提示与代码签名路线

当前阶段尚未配备 EV/OV Authenticode 代码签名证书，首次运行 `starline.exe` 或安装器时，Windows SmartScreen 可能弹出「Windows 已保护你的电脑」。

- **用户验证指引**：运行前核对 `SHA256SUMS.txt`：
  ```powershell
  Get-FileHash .\starline-v0.2.0-windows-amd64-setup.exe -Algorithm SHA256
  Get-FileHash .\starline.exe -Algorithm SHA256
  ```
  确认一致后点击「更多信息」→「仍要运行」。
- **无签名阶段诚实边界**：`starline-svc` 命名管道校验调用方映像路径并结合 SDDL DACL 与 `FILE_FLAG_FIRST_PIPE_INSTANCE` 防抢占，但在未接入 Authenticode 签名之前不宣称具备操作系统级强签名证明。
- **后续演进**：接入 SignPath 或 OV/EV 代码签名证书后，可在 `release.yml` 签名步骤对 3 个 `.exe` 与 NSIS 安装包签名，并将 `starline-svc` 调用方校验升级为 Authenticode 强校验。

## 6. Ed25519 自签更新清单（`manifest.json`）

Starline 不假设上游 `mihomo` 自带 Ed25519 签名，而是通过项目自有 Ed25519 密钥签发 `manifest.json`，由 `internal/updater.VerifyManifest` 在客户端 / 服务侧严格验签，再校验下载文件大小、SHA256 与可选预检（失败自动回滚 `*.bak`）。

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

## 8. Wails v2 未来无痛替换路径

当前桌面壳采用「Go 守护进程 + `web/dist` 内嵌托管 + 系统浏览器/独立窗口 + `internal/winapp` 隐藏顶层 `HWND` 托盘」的轻量化方案。未来升级为 **Wails v2 原生 WebView2 窗口** 时，得益于严格分层，无需推倒重写核心逻辑：

1. **零改动复用层**：`internal/*`（编译管线、订阅引擎、DPAPI、SQLite 迁移、`netguard`、`redact`、`updater`、`svcproto`、`svcpipc`、`kernel`）、`cmd/starlinectl` 与 `cmd/starline-svc` 完全保持不变。
2. **薄壳替换点**：仅新增 `cmd/starline` 的 Wails v2 窗口宿主入口，将 `web/dist` 交由 `embed.FS` 提供给 WebView2（保留同源会话 Cookie / CSRF 或通过 Wails 绑定传递启动期 ephemeral token，延续 Fail-Closed 安全模型）。
3. **前端零/微改动**：React 19 界面继续通过现有 `web/src/api.ts` 通信，仅需可选封装窗口标题栏/最小化到托盘事件。
4. **打包管线延续**：`scripts/build-release.ps1`、`packaging/nsis/starline.nsi`、`packaging/portable/README-portable.txt` 与 `.github/workflows/release.yml` 仅需把 `starline.exe` 的构建命令切换为 `wails build`（或在 `CGO_ENABLED=0` 约束下沿用官方纯 Go WebView2loader 参数），并随安装说明补充 WebView2 Runtime 检查（Windows 10/11 默认已预装）。
