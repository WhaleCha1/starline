<p align="center">
  <img src="assets/starline-icon-512.png" width="88" alt="Starline" />
</p>

<h1 align="center">Starline</h1>

<p align="center">
  <strong>独立、光学玻璃质感、对 AI 友好的 Windows Mihomo/Clash 桌面客户端与长连接观测工作台</strong>
</p>

<p align="center">
  <a href="README.md">English</a> | 简体中文
</p>

<p align="center">
  <img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-blue.svg" />
  <img alt="Go 1.25+" src="https://img.shields.io/badge/Go-1.25%2B-00ADD8.svg" />
  <img alt="React 19" src="https://img.shields.io/badge/React-19-61DAFB.svg" />
  <img alt="Platform: Windows" src="https://img.shields.io/badge/platform-Windows-0078D6.svg" />
</p>

---

Starline 面向依赖稳定长连接的开发者与高频 AI 用户——AI Coding Agent、流式对话、SSH/WebSocket 会话与 Colab 笔记本。它将独立托管的 `mihomo` 内核、深度断连观测分析、三层光学玻璃界面与确定性 JSON CLI 融为一体，让日常代理开箱稳用、异常断连一眼查清、AI 排障直接接管。

## 让 Agent 帮你安装和维护

把仓库地址发给 Agent，再告诉它配置来源和目标。例如「按[接入指南](docs/AGENT_SETUP.md)安装或复用星轨，导入我指定的配置，检查 Claude 走哪条线路，保留系统代理设置。」

Agent 可直接阅读[随包 Skill](skills/starline/SKILL.md)，使用 `starlinectl doctor --json --compact` 判断初始化进度和维护事项。订阅链接可在本机输入，无需发到聊天里。

## 核心特性

- **长连接断连观测与静默悬崖检测**：每秒采集活跃连接（热环缓冲 + 分钟级历史桶落盘），精准区分异常中断与正常空闲回收（`59s / 89s / 119s / 179s` 悬崖窗口），关联重试与策略组切换事件，并支持经本地代理发起静默 HTTPS Keep-Alive 保活探针（`probe`）。
- **独立托管 Mihomo 内核 + 一键 UAC 特权服务与 TUN + 智能端口避让共存**：以隔离外部子进程（`KILL_ON_JOB_CLOSE`）托管 `mihomo.exe`，支持自动体检、原子重载与 `last_good.yaml` 自动回滚。安装版内置可选特权服务（`starline-svc.exe`），一键 UAC 安装后即可免提权静默开关 TUN；结合 WinINET 崩溃残留恢复与 `mixed-port` 冲突自动避让，可与宿主机其他代理客户端和平共存。
- **光学玻璃质感与中英双语 i18n**：构建「环境微光层 / 光学玻璃浮层 / 实色虚拟数据层」三层材质体系，内置 3 套主题预设（`obsidian` 星轨曜石 / `arctic` 冰川浅透 / `graphite` 极简石墨）、4 套 AA 对比度强调色（`starlight` / `teal` / `violet` / `amber`）、深色/浅色/跟随系统主题、安全沙箱化的自定义 CSS 与本地素材库，以及编译期零漏翻键的中英双语（`zh-CN` / `en-US`）i18n。
- **日常高频工作流打磨**：连接页一键添加快捷分流规则（直连 `DIRECT` / 走代理 / 屏蔽 `REJECT`，写入声明式 `prepend_rules` 并热重载），节点收藏置顶并在首页快切与线路页优先排序，订阅流量配额与到期时间解析，配置迁移预览与脚本提示，以及零 JS 声明式覆写（`balanced` / `long_conn` 预设）。
- **AI-Native 确定性运维**：提供独立 Console 子系统命令行工具 `starlinectl.exe`，支持结构化 `--json` 输出、稳定退出码（`0–8`）、`--dry-run` / `--yes` 安全确认门、零副作用路由模拟与白名单脱敏诊断包（`.zip`），附带可直接复用的 Agent Skill 模板，详见 [docs/AGENT_GUIDE.md](docs/AGENT_GUIDE.md)。

## 架构与 GPL-3.0 外部内核边界

```mermaid
flowchart LR
    UI["starline.exe (GUI + 守护进程 + 托盘)"] -->|"回环 HTTP (Cookie + CSRF)"| CORE["用户态编译与存储"]
    CLI["starlinectl.exe (Console, --json)"] -->|"回环 HTTP (Bearer)"| CORE
    CORE -->|"CurrentUser DPAPI BLOB"| DB["SQLite (user_version)"]
    CORE -->|"编译后 YAML 字节流"| SVC["starline-svc.exe (可选特权服务)"]
    SVC -->|"SDDL 命名管道 + 清洗 + mihomo -t"| MIHOMO["mihomo.exe (外部进程, GPL-3.0)"]
    UI -.->|"纯代理模式 (KILL_ON_JOB_CLOSE)"| MIHOMO
```

> **开源许可边界**：Starline 源码以 **[MIT License](LICENSE)** 发布；运行时调用的 `mihomo` 内核遵循 **GPL-3.0**，严格作为**独立外部子进程**运行。本项目不 `import`、不内嵌、不静态链接任何 `mihomo` Go 源码；默认发布包**不内置** `mihomo.exe`（请从官方渠道核对 SHA256 后放入 `core\mihomo.exe`）。

## 快速上手

### 方式一：安装包（推荐，支持免 UAC 开关 TUN）

1. 从 Releases 下载 `starline-v<version>-windows-amd64-setup.exe` 与 `SHA256SUMS.txt`。
2. 校验完整性：`Get-FileHash .\starline-v<version>-windows-amd64-setup.exe -Algorithm SHA256`。
3. 完成安装后，将官方 `mihomo.exe` 放入安装目录的 `core\mihomo.exe`（或在「设置 → 内核与端口」中指定）。
4. 启动 **Starline**，粘贴订阅链接或导入兼容 Mihomo 的 YAML 文件，按需开启系统代理或安装特权服务启用 TUN 模式。

**迁移配置** 位于初始向导和「订阅 → 添加配置」。先完全退出星轨便携版，再用同一 Windows 账户打开安装版。选择检测到的便携版，或填写含 `portable.flag` 的根目录。每次复制一份配置，保留订阅和更新间隔、覆写、网站及服务和应用分流。全局规则和系统设置保持独立。多份配置可分别导入。

选择检测到的 Clash Verge 或 Clash Verge Rev 目录时，如果索引能明确识别远程订阅，默认保留链接和更新频率。取消勾选可只导入本地快照。若星轨已有唯一一份内容完全相同的快照，可原地关联，保留覆写和分流，不立即重载。单独导入 YAML 文件只保存快照。迁移会跳过脚本。

迁移后先用本地缓存。原先手动更新的订阅保持手动，未指定频率的使用星轨默认值。未启用的订阅也会按计划更新缓存，只有当前配置内容发生变化时才重载。下载失败时保留上次可用的配置。

**规则 → 定向分流** 支持 ChatGPT、Claude、Gemini、单个网站和 Windows 应用。先查看精确域名或进程名，再选择当前配置中的策略组并预览。服务只覆盖列出的入口，已有设置不会随目录更新自动扩展。应用按同名进程匹配，精确域名优先。重新发起请求后点击「刷新验证」，可查看仍活跃的新连接是否命中。Agent 可通过 [assignment 命令](docs/AGENT_GUIDE.md) 完成同一流程。

### 方式二：便携版（免安装、零 UAC）

便携版支持系统代理，即使电脑已安装增强服务也不会连接它。需要 TUN 请选安装版。两个版本默认使用独立的数据目录，切换流量前请先导入配置并核对自定义规则。

1. 解压 `starline-v<version>-windows-amd64-portable.zip`（自带 `portable.flag`，不含 `starline-svc.exe`）。
2. 所有配置、SQLite 历史数据与日志均隔离在 `.\data\` 与 `.\logs\` 中，不污染系统目录（若不通过 `portable.flag` 而是显式传 `--portable` 启动，需同时传 `--log-dir` 才会落盘 JSONL 日志）。
3. 放入 `core\mihomo.exe` 后直接运行 `starline.exe`。

### 命令行速览（`starlinectl.exe`）

```powershell
# 查看守护进程、内核与系统代理状态（JSON）
.\starlinectl.exe status --json

# 只读检查 Claude 的实际线路和过去 24 小时跨配置的断连统计
.\starlinectl.exe diagnose service claude --json --compact

# 定位最近 24 小时的异常悬崖断连
.\starlinectl.exe drops --cliff-only --window 24h --json

# 对目标域名执行零副作用实时规则模拟
.\starlinectl.exe route api.example.com:443 --json

# 导出白名单脱敏诊断包（.zip）
.\starlinectl.exe export-diag -o .\diag.zip
```

## 从源码构建

**环境要求**：Go 1.25+（`CGO_ENABLED=0`，使用纯 Go `modernc.org/sqlite`）、Node.js 22+、`pnpm`，如需生成安装包则另装 NSIS（`makensis`）。

```powershell
# 1. 前端校验与构建（Token/对比度门禁 + 单元测试 + TypeScript + Vite）
cd web
pnpm install --frozen-lockfile
pnpm run check
cd ..

# 2. Go 静态检查与单元测试
$env:CGO_ENABLED = "0"
go vet ./...
go test -shuffle=on -count=1 ./...

# 3. 编译三个独立可执行文件
go build -ldflags "-s -w -H windowsgui" -o starline.exe ./cmd/starline
go build -ldflags "-s -w" -o starlinectl.exe ./cmd/starlinectl
go build -ldflags "-s -w" -o starline-svc.exe ./cmd/starline-svc
```

### 发布打包

```powershell
# 构建 3 个二进制 + 便携 zip + SHA256SUMS.txt（无 makensis 时自动跳过安装包）
pwsh -NoProfile -File .\scripts\build-release.ps1 -SkipNSIS

# 复用已构建的 web/dist
pwsh -NoProfile -File .\scripts\build-release.ps1 -SkipWebBuild -SkipNSIS

# 包含 NSIS 安装包的完整发布构建（CI 中加 -RequireNSIS 确保缺失 makensis 时失败）
pwsh -NoProfile -File .\scripts\build-release.ps1 -Version 0.2.2 -OutDir dist/release -RequireNSIS
```

## 默认外部端点与数据源

Starline 采用本地优先架构，**不包含任何遥测上报**。仅在用户主动启用相关功能时访问以下公共第三方地址：

- **Geo 数据库与托管规则集**：按需从 MetaCubeX [`meta-rules-dat`](https://github.com/MetaCubeX/meta-rules-dat) 下载（Geo 数据库镜像：GitHub Releases、`testingcf.jsdelivr.net`、`cdn.jsdelivr.net`；托管 `.mrs` 规则集镜像：`cdn.jsdelivr.net`、`raw.githubusercontent.com`；`@latest`/`@release`/`@meta` 资源未固定静态 SHA-256）。`GeoLite2-ASN.mmdb` 受 MaxMind GeoLite2 EULA 约束。
- **连通性探测**：快捷与延迟测速严格限定白名单（`delay`：`www.gstatic.com`、`cp.cloudflare.com`；`quick`：另含 `github.com/robots.txt`）。静默 HTTPS Keep-Alive 保活探针（`POST /api/probe/idle` / `probe`）接受任意合法公网 DNS 主机名（拒绝 IP 字面量、`localhost`、`.localhost`、`.local`、`.internal`、`.home.arpa`），且不跟随 HTTP 重定向。
- **默认 DNS 回退**：当配置/TUN 请求未指定 DNS 时，编译模板默认回退至公共 DNS（`223.5.5.5`、`119.29.29.29`，及 DoH `https://223.5.5.5/dns-query`、`https://1.12.12.12/dns-query`）。
- **外部 Web 控制台**：可选外链默认指向社区托管的 Zashboard（`https://board.zash.run.place/`），可通过 `starline.profile.yaml` 的 `ui.zashboard_url` 覆写（仅支持覆写，留空仍回退至默认值）。

## 文档导航

| 文档 | 说明 |
| --- | --- |
| [README.md](README.md) | English homepage |
| [docs/AGENT_GUIDE.md](docs/AGENT_GUIDE.md) | `starline` 与 `starlinectl` 完整命令参考、退出码契约、AI 自动排障工作流与 Agent Skill 模板 |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | 架构蓝图、特权分离拓扑、SSRF 防护与声明式配置编译管线 |
| [docs/PACKAGING.md](docs/PACKAGING.md) | Windows 安装/卸载、便携版、SmartScreen 提示与 Ed25519 更新清单签名 |
| [web/DESIGN.md](web/DESIGN.md) | 1.0 光学三层玻璃材质体系、主题预设与强调色、自定义 CSS 护栏、i18n 与全链路图标体系 |
| [SECURITY.md](SECURITY.md) | 控制面鉴权、DPAPI 加密、SSRF 阻断、Named Pipe SDDL、CSS/SVG 沙箱与漏洞报告 |
| [CONTRIBUTING.md](CONTRIBUTING.md) | 本地开发、校验门禁、隐私与密钥红线及贡献规范 |

## License

[MIT License](LICENSE)。外部 `mihomo` 内核遵循其自身的 GPL-3.0 协议（<https://github.com/MetaCubeX/mihomo>）。
