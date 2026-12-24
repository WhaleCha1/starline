# Starline 架构蓝图

本文档沉淀 Starline 从「Mihomo 外部控制器观测工作台」演进为「独立、稳健、Agent 一等公民的开源桌面代理客户端」的核心架构决策与安全边界。

## 1. 总体定位与技术栈

- **定位**：日常开箱稳用、排障一眼查清、Agent 一等公民。
- **核心技术栈**：Go 1.25（`CGO_ENABLED=0`）+ 纯 Go SQLite（`modernc.org/sqlite`，WAL 模式）+ React 19 / Vite / TypeScript / Tailwind CSS（`pnpm`）+ 外部 `mihomo` 独立子进程。
- **开源许可边界**：主仓采用 MIT License；不静态链接、不内嵌 `mihomo` Go 源码，严守 GPL-3.0 独立进程边界。

## 2. 目标进程与特权分离拓扑（P2-B 终态）

```mermaid
flowchart LR
    UI["starline.exe (Wails v2 + Daemon + Tray)"] -->|"HTTP/Named Pipe (Bearer/Session)"| CORE["User-space Compiler & Store"]
    CLI["starlinectl.exe (Console, --json)"] -->|"Named Pipe / Loopback Bearer"| CORE
    CORE -->|"CurrentUser DPAPI BLOB"| DB["SQLite (user_version)"]
    CORE -->|"Compiled YAML Bytes (No Paths)"| SVC["starline-svc.exe (Windows Service)"]
    SVC -->|"Sanitize + Validate + Atomic Reload"| MIHOMO["mihomo.exe (Isolated Child, GPL-3.0)"]
    UI -.->|"Pure Proxy Mode (KILL_ON_JOB_CLOSE)"| MIHOMO
```

- **`starline.exe`**（GUI 子系统）：桌面壳、控制面守护进程与系统托盘（独立 `LockOSThread` 隐藏顶层 `HWND`，响应 `WM_POWERBROADCAST` / `WM_ENDSESSION`）。
- **`starlinectl.exe`**（Console 子系统）：保证管道重定向下 stdout JSON、stderr 错误与退出码（`0–8`）完全可靠。
- **`starline-svc.exe`**（Windows Service，仅安装版含）：仅在 TUN 与受控内核升级时提权，UI 永不以管理员身份常驻。
  - 采用 **「用户态内存编译 + Named Pipe 推送 YAML 字节流」**：服务绝不碰 SQLite / `CurrentUser` DPAPI，也不按用户态路径读取文件（消除 TOCTOU 与 symlink 提权面）。
  - 服务强制剥离 `script:` / `external-controller` / `external-ui` 等危险字段，校验 `rule-providers` / `proxy-providers` 禁止 `..` 路径穿越，生成随机临时 `secret` 与回环端口，在 `%ProgramData%\starline\run\` 独占 ACL 目录经本地 `mihomo -t` 复检后原子重载。
  - Named Pipe 使用 SDDL DACL（仅 `SYSTEM` / Administrators / 安装用户 SID）+ `FILE_FLAG_FIRST_PIPE_INSTANCE` + 客户端映像路径校验；无代码签名阶段诚实标明边界，待 Authenticode / SignPath 签名后升级为签名强校验。
  - 内核升级由服务内置固定源升级器执行（UI 仅传版本号），基于项目自签 `manifest.json`（含锁定版本与官方包 SHA256）校验后原子替换并保留 `*.bak` 回滚。

## 3. 安全边界（P2-0 已落地地基）

1. **Fail-Closed 鉴权**：
   - 控制面仅允许回环监听地址。
   - 全部受保护 `/api/*` 请求（含 `GET`、`GET /api/session` 与变更方法）必须携带合法 `Authorization: Bearer <token>` 或服务端托管 `index.html` 时下发的 `HttpOnly; SameSite=Strict` 会话 Cookie（变更方法须同时匹配 `X-Starline-CSRF`，彻底移除 `Origin == ""` 豁免）。
   - 随机令牌与 Trace ID 强制使用 `crypto/rand`，失败即 fail-closed 退出，绝不退化到时间戳。
   - `control.token` 写入受限 ACL/权限的 `run/` 目录，退出时自动清理；日志绝不输出令牌值。
   - 开发期 CORS 默认关闭，仅在 `--allow-dev-cors` 时允许 `localhost:5173` / `127.0.0.1:5173`。
2. **数据目录与迁移**：
   - 数据与运行态文件默认位于 `%LOCALAPPDATA%\starline\`（非 Windows 为 `os.UserConfigDir()/starline/`），支持 `portable.flag` / `STARLINE_PORTABLE=1` / `--portable` 便携模式。
   - SQLite 统一使用 `PRAGMA user_version` 管理迁移，升级旧库前自动生成 `.pre-v<old>.bak` 快照，拒绝高版本库降级打开。
   - 单实例互斥锁按用户隔离且**不包含端口**，防止多端口双开。
3. **SSRF 防护（`internal/netguard`）**：
   - 仅允许 `http` / `https`，逐跳校验重定向（最多 5 跳）。
   - 拦截 loopback、RFC1918 私网、link-local、CGNAT、ULA、multicast、unspecified 地址，并在拨号时二次校验解析结果以防 DNS rebinding。
4. **通用脱敏与零盲扫**：
   - `internal/redact` 移除任何个人化正则，覆盖 URL userinfo、Basic Auth、通用订阅路径与查询参数、Bearer 令牌、敏感 header/cookie 及自定义中转关键词。
   - 默认启动不再盲扫宿主机 `*clash*` 配置目录；仅读取显式参数、环境变量或 Profile 指定的密钥来源。

## 4. 配置与订阅编译管线（P2-A）

```text
基础配置 (Base)
  → 通用预设包 (Preset Pack: balanced / long_conn)
  → 类型化覆写 (Typed Patch / yaml.v3 Merge，倍率/地区/协议勾选合成过滤)
  → DNS / TUN 安全兜底
  → 不变量检查 (cfgcheck.EvaluateInvariants)
  → 内核语法预检 (mihomo -t)
  → 原子切换与 last_good.yaml 自动回滚
```

- 订阅源与敏感字段采用 `CurrentUser` DPAPI 加密存 SQLite `BLOB`。
- 导入旧配置若检测到 `.js` / `Script` 覆写，**拦截告警并留只读备份，绝不执行或静默丢弃**。

## 5. 分阶段路线图

| 阶段 | 目标与关键交付 | 验收门禁（Go/No-Go） |
| --- | --- | --- |
| **P2-0** | 安全地基与开源工程化：Fail-Closed 鉴权、去盲扫、数据目录与 `PRAGMA user_version` 迁移、去端口单实例锁、`netguard`、通用脱敏、CI（`-race` / Windows `CGO_ENABLED=0` / `pnpm check` / `gitleaks`） | `gitleaks` 0 命中；无凭证请求全部 401/403；双开不同端口被互斥锁拦截；无外部客户端依赖单测全绿 |
| **P2-A** | 独立可用 MVP：`ManagedMihomoAdapter`（子进程 + `KILL_ON_JOB_CLOSE` + 退避熔断 + 动态控制口/随机 secret）、多订阅引擎与原子回滚、WinINET 三层防断网、`mixed-port` 确认式切换、5 顶级页极简 UI（首页/线路/订阅/诊断/设置） | 退出第三方客户端独立跑通导入→体检→系统代理→崩溃/kill 自愈零死代理；坏 YAML 5s 内自动回滚 |
| **P2-B** | 正式桌面客户端：Wails v2 桌面壳、`starline-svc.exe` 与 Named Pipe 特权分离、TUN 与网络切换自愈、自签清单内核双轨升级、NSIS 安装包 + 便携 zip | 非管理员账户无 UAC 静默开关 TUN；越权/穿越/symlink 安全测试全拦截；卸载干净还原网络 |
| **P3** | 生态与深水区：代码签名强化调用方校验、基于 `starlinectl --json` 的薄 stdio MCP Server、实时流式推送替代全量轮询、配置快照对比 | P2-A/P2-B 稳定运行 ≥1 个版本周期后按真实需求立项 |

## 6. 明确的非目标（Non-Goals）

1. **绝不引入 `goja` / JS 覆写脚本引擎**（破坏静态安全校验与排错可预测性）。
2. **绝不做多内核客户端**（聚焦 `mihomo`）。
3. **绝不静态链接或内嵌 `mihomo` Go 源码**（严守 GPL-3.0 隔离边界）。
4. **绝不复刻 Zashboard 全量面板**（仅保留可选高级入口）。
5. **MVP 阶段不做**在线规则集市场、多皮肤/自定义仪表盘、PAC 模式与重型独立 schema MCP Server。
