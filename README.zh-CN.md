<p align="center"><img src="assets/starline-icon-512.png" width="72" alt="" /></p>

<h1 align="center">星轨 · Starline</h1>

<p align="center"><strong>基于 Mihomo（Clash Meta）的 Windows 代理客户端，支持应用分流、TUN 和 AI Agent 命令行操作。</strong></p>

<p align="center">
  <a href="https://github.com/WhaleCha1/starline/releases/latest"><strong>下载 Windows x64 版</strong></a> ·
  <a href="README.md">English</a> ·
  <a href="docs/AGENT_SETUP.md">让 Agent 安装</a> ·
  <a href="docs/AGENT_GUIDE.md">CLI 手册</a>
</p>

想让 Claude 走新加坡、Codex 走东京，GitHub 继续自动选线？星轨可以为每个服务、网站或应用指定策略组，保存前预览规则，保存后查看新连接实际走了哪条线路。你可以在桌面操作，也可以让 Agent 通过 `starlinectl` 完成。

![星轨 Windows 客户端的定向分流页面，分别为 Claude、ChatGPT、codex.exe 和 github.com 指定策略组](docs/images/routing-zh.png)

*图中使用演示数据。Claude 的两个域名都已命中，ChatGPT 暂时只观测到其中一个域名。*

## 在 Windows 上安装

准备一份兼容 Mihomo 的 YAML 配置或订阅链接。星轨不提供代理节点，正式安装包和便携包均需另配 [Mihomo 内核](https://github.com/MetaCubeX/mihomo/releases/latest)。

| [最新版本下载](https://github.com/WhaleCha1/starline/releases/latest) | 适用场景 | 数据目录 |
| --- | --- | --- |
| 安装版 `*-setup.exe` | 系统代理或 TUN 模式。安装 Windows 辅助服务时需要管理员授权。 | `%LOCALAPPDATA%\starline` |
| 便携版 `*-portable.zip` | 只用系统代理，无需安装服务或管理员授权，不支持 TUN。 | 程序旁的 `.\data` |

1. 下载相应版本和 `SHA256SUMS.txt`。将命令中的文件名换成实际下载的文件名，用 `Get-FileHash -LiteralPath .\文件名 -Algorithm SHA256` 核对校验值。安装包尚未签名，Windows 可能提示未知发布者。
2. **v0.2.2** 安装或解压星轨。下载 Windows x64 版 Mihomo ZIP，核对上游校验值，解压后将可执行文件放到 `starline.exe` 同级目录下的 `core\mihomo.exe`。如果先安装了服务、后补内核，请重新运行安装包，让服务获取内核后再开启 TUN。
3. 打开星轨，导入配置，选好策略组后开启系统代理。如果应用不遵循系统代理，可在安装版的「设置 → 服务与 TUN」启用 TUN。请先退出其他正在接管网络的 TUN 客户端。

**`main` 源码构建（尚未发版）** 第 2 步可在配置向导或内核设置中点「下载并安装」。离线时，按「离线包与校验值」列出的信息获取原版 ZIP，再点「选择离线包」。也可用 `starlinectl kernel setup --json` 查看指定版本和 SHA-256。如提示「以管理员身份修复」，需单独确认 UAC，服务重启可能短暂中断连接。详见 [CLI 接入指南](docs/AGENT_SETUP.md)。

想一次装好便携版和内核？先查看[便携版安装脚本](scripts/Install-StarlinePortable.ps1)，再从仓库根目录运行以下命令。脚本会下载并校验两份发布包，目标目录须尚不存在。

```powershell
.\scripts\Install-StarlinePortable.ps1 -Destination "$env:LOCALAPPDATA\StarlinePortable"
```

## 如何让不同 AI 服务、网站和应用走不同线路？

进入「规则 → 定向分流」，选择目标和当前配置中的策略组。预览并应用后，重新发起请求，趁连接活跃时点击「刷新验证」。

| 分流对象 | 示例 | 匹配范围 |
| --- | --- | --- |
| AI 服务 | ChatGPT、Claude、Gemini | 预览中列出的网页和 API 精确域名，登录和 CDN 请求可能走其他线路。 |
| 网站 | `github.com` | 只匹配这个域名。若要覆盖 `api.github.com`，需要单独添加。 |
| Windows 应用 | `codex.exe` | 匹配所有同名进程。在定向分流规则中，服务和网站的精确域名优先。 |

「新连接已命中」说明请求走了指定线路。服务是否接受请求、响应是否流畅，还要看实际使用情况。

## 让 Agent 帮你排查网络

把下面这段话发给能在 Windows 上执行本地命令的 Agent。

> 请打开 https://github.com/WhaleCha1/starline 并阅读 docs/AGENT_SETUP.md。优先复用我已安装的星轨，检查 Claude 实际走哪条线路，汇总最近 24 小时的连接问题。保留现有分流、系统代理和 TUN 设置。如果还没完成初始化，告诉我缺什么。

首次使用时，Agent 也可以按[随包 Skill](skills/starline/SKILL.md)安装、导入、启用配置并验证连接。订阅链接可以在本机通过标准输入传入，避免写进聊天记录或命令历史。

### 在 PowerShell 中查看流量和断连

保持星轨运行，在 `starlinectl.exe` 所在目录执行以下只读命令。

```powershell
.\starlinectl.exe doctor --json --compact
.\starlinectl.exe diagnose service claude --json --compact
.\starlinectl.exe usage --by app --window 24h --json --compact
.\starlinectl.exe diagnose network --window 24h --json --compact
.\starlinectl.exe diagnose anomalies --window 1h --json --compact
```

- **哪些应用最耗流量？** 还可以把 `--by app` 换成 `--by service` 或 `--by group`。报告跨配置统计窗口内结束的连接，整条连接的流量归入结束时间。识别到 Codex 进程只能确认客户端，命中服务目录里的精确域名才能归到对应服务。
- **长连接真的断了吗？** 只命中时间窗口时，星轨会标记为疑似超时。若同一主机在相近时间还有客户端报错，才计入异常中断。排查时还要看样本起点和日志覆盖范围，详见[诊断手册](docs/AGENT_GUIDE.md)。

## 迁移后，订阅还会自动更新吗？

在「订阅 → 添加配置 → 迁移配置」中选取来源，先预览再导入。星轨会跳过脚本。

- **Clash Verge 或 Clash Verge Rev 目录**。来源索引能明确识别订阅时，可保留链接和更新周期。若星轨中已有唯一一份内容完全相同的快照，可点「关联已有配置」，保留分流和覆写，不立即切换或重载。
- **单独的 YAML 文件**。只保存本地快照。文件中的节点提供者链接仅用于更新对应的节点集合。
- **星轨便携版**。先退出便携版，再用同一 Windows 账户选择便携版目录。每次复制一份配置，保留订阅、更新周期、覆写和专属分流。全局规则和系统设置保持独立。

手动更新的订阅保持手动，未指定周期时采用星轨默认值。未启用的订阅也会按计划更新缓存。下载失败时保留上次可用的内容，内容不变时跳过重载。

## 开发与隐私

<details>
<summary>从源码构建与打包</summary>

使用 Go 1.25+（`CGO_ENABLED=0`，使用纯 Go `modernc.org/sqlite`）、Node.js 24、`pnpm`，如需生成安装包则另装 NSIS（`makensis`）。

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

# 3. 编译三个可执行文件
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
pwsh -NoProfile -File .\scripts\build-release.ps1 -OutDir dist/release -RequireNSIS
```

</details>

<details>
<summary>组件与进程边界</summary>

```mermaid
flowchart LR
    UI["starline.exe (GUI + 守护进程 + 托盘)"] -->|"回环 HTTP (Cookie + CSRF)"| CORE["用户态编译与存储"]
    CLI["starlinectl.exe (Console, --json)"] -->|"回环 HTTP (Bearer)"| CORE
    CORE -->|"CurrentUser DPAPI BLOB"| DB["SQLite (user_version)"]
    CORE -->|"编译后 YAML 字节流"| SVC["starline-svc.exe (可选特权服务)"]
    SVC -->|"SDDL 命名管道 + 清洗 + mihomo -t"| MIHOMO["mihomo.exe (外部进程, GPL-3.0)"]
    UI -.->|"纯代理模式 (KILL_ON_JOB_CLOSE)"| MIHOMO
```

</details>

<details>
<summary>外部端点和默认设置</summary>

星轨在本机保存连接历史。启用订阅更新后，星轨会按计划访问你的订阅地址。以下功能还可能访问第三方服务。

- **Mihomo 首次安装（尚未发版）** 仅在选择在线安装时从 MetaCubeX 的 GitHub 发布页下载指定版本 ZIP。
- **Geo 数据库与托管规则集**：按需从 MetaCubeX [`meta-rules-dat`](https://github.com/MetaCubeX/meta-rules-dat) 下载（Geo 数据库镜像：GitHub Releases、`testingcf.jsdelivr.net`、`cdn.jsdelivr.net`；托管 `.mrs` 规则集镜像：`cdn.jsdelivr.net`、`raw.githubusercontent.com`；`@latest`/`@release`/`@meta` 资源未固定静态 SHA-256）。`GeoLite2-ASN.mmdb` 受 MaxMind GeoLite2 EULA 约束。
- **连通性探测**：快捷与延迟测速严格限定白名单（`delay`：`www.gstatic.com`、`cp.cloudflare.com`；`quick`：另含 `github.com/robots.txt`）。静默 HTTPS Keep-Alive 保活探针（`POST /api/probe/idle` / `probe`）接受任意合法公网 DNS 主机名（拒绝 IP 字面量、`localhost`、`.localhost`、`.local`、`.internal`、`.home.arpa`），且不跟随 HTTP 重定向。
- **默认 DNS 回退**：当配置/TUN 请求未指定 DNS 时，编译模板默认回退至公共 DNS（`223.5.5.5`、`119.29.29.29`，及 DoH `https://223.5.5.5/dns-query`、`https://1.12.12.12/dns-query`）。
- **外部 Web 控制台**：可选外链默认指向社区托管的 Zashboard（`https://board.zash.run.place/`），可通过 `starline.profile.yaml` 的 `ui.zashboard_url` 覆写（仅支持覆写，留空仍回退至默认值）。

</details>

## 文档导航

| 文档 | 说明 |
| --- | --- |
| [README.md](README.md) | English homepage |
| [docs/AGENT_GUIDE.md](docs/AGENT_GUIDE.md) | `starline` 与 `starlinectl` 完整命令参考、退出码契约、AI 自动排障工作流与 Agent Skill 模板 |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | 架构蓝图、特权分离拓扑、SSRF 防护与声明式配置编译管线 |
| [docs/PACKAGING.md](docs/PACKAGING.md) | Windows 安装/卸载、便携版、SmartScreen 提示与 Ed25519 更新清单签名 |
| [web/DESIGN.md](web/DESIGN.md) | 界面设计、主题、自定义 CSS 与图标 |
| [SECURITY.md](SECURITY.md) | 控制面鉴权、DPAPI 加密、SSRF 阻断、Named Pipe SDDL、CSS/SVG 沙箱与漏洞报告 |
| [CONTRIBUTING.md](CONTRIBUTING.md) | 本地开发、校验门禁、隐私与密钥红线及贡献规范 |

## 许可证

[MIT License](LICENSE)。`mihomo` 作为独立进程运行，遵循 GPL-3.0 协议（<https://github.com/MetaCubeX/mihomo>）。
