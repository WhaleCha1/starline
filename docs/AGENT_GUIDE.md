# Starline AI-Native 命令行与自动排障指南（AGENT_GUIDE.md）

本文档为 AI Coding Agent 与自动化脚本提供基于源码实地核查的 **`starline.exe`**（`cmd/starline/cli*.go`）与 **`starlinectl.exe`**（`cmd/starlinectl/*.go`）确定性 JSON CLI 参考、退出码契约（`internal/apiclient/exit.go`）、只读排障协议与可直接复用的 Agent Skill 模板。

> **为什么推荐优先使用 `starlinectl.exe`？**  
> `starline.exe` 使用 `-H windowsgui` 子系统以消除启动黑框，在 Windows 管道重定向时可能丢失控制台句柄；`starlinectl.exe` 为独立 **Console 子系统**二进制，纯 HTTP 通信、不抢占单实例锁、不直开 SQLite，保证 `--json` stdout、stderr 与退出码 `0–8` 100% 可靠。

---

## 1. 鉴权、全局参数与安全边界

### 鉴权解析优先级
1. 环境变量 `STARLINE_AUTH_TOKEN`（最高优先级，直接覆盖令牌文件）。
2. 全局标志 `--token-file` 或环境变量 `STARLINE_TOKEN_FILE`。
3. 默认路径：`%LOCALAPPDATA%\starline\run\control.token`（便携模式位于可执行文件旁 `.\data\run\control.token`）。

CLI 自动附加 `Authorization: Bearer <token>` 请求头；切勿在日志、聊天或诊断结果中打印令牌内容。

### 全局持久化标志（两者一致）

| 标志 | 默认值 | 环境变量 | 说明 |
| --- | --- | --- | --- |
| `--addr` | `http://127.0.0.1:9099` | `STARLINE_ADDR` | Starline 守护进程回环 HTTP 地址 |
| `--token-file` | `""`（自动回退默认路径） | `STARLINE_TOKEN_FILE` | 守护进程令牌文件路径 |
| `--json` | `false` | — | 输出结构化 JSON |
| `--window` | `24h` | — | 观测时间窗口（如 `1h`, `6h`, `24h`, `7d`） |
| `--dry-run` | `false` | — | 仅预览操作影响，不修改任何状态 |
| `--yes` | `false` | — | 确认高风险/破坏性变更操作 |
| `--timeout` | `15s`（`starline`）/ `30s`（`starlinectl`） | — | 单次 HTTP 请求超时 |

### 稳定退出码契约（`internal/apiclient/exit.go`）

| 退出码 | 常量 | 含义 | Agent 建议处理 |
| --- | --- | --- | --- |
| `0` | `ExitOK` | 成功 | 解析 stdout JSON 继续流程 |
| `1` | `ExitRuntimeErr` | 运行时错误 | 记录 stderr 错误并上报 |
| `2` | `ExitBadArgs` | 参数错误 | 检查子命令与标志拼写后修正 |
| `3` | `ExitUnreachable` | 守护进程或上游不可达 | 提示用户确认 `starline.exe` 已运行或端口正确 |
| `4` | `ExitConfirmRefused` | 确认被拒（缺少 `--yes` 或安全门拦截） | 向用户确认影响范围后决定是否加 `--yes` |
| `5` | `ExitValidationFail` | 配置校验失败 | 检查 syntax/invariants 结果并定位配置问题 |
| `6` | `ExitTimeout` | 请求超时 | 增大 `--timeout` 或检查上游响应 |
| `7` | `ExitAuthFail` | 鉴权失败（HTTP `401` / `403`） | 核对 `--token-file` 或 `STARLINE_AUTH_TOKEN` |
| `8` | `ExitBusy` | 资源忙或冲突（HTTP `409` / `423`） | 稍后重试或检查是否已有并发任务 |

使用 `--json` 时，失败响应统一输出到 stderr/对应输出流：`{"ok": false, "exit_code": <code>, "error": "<msg>"}`。

---

## 2. `starlinectl` 子命令全量参考（核查自 `cmd/starlinectl/`）

> **四对象模型**：控制面围绕 4 个正交对象组织——**`profiles`**（订阅源与覆写）、**`proxies`**（策略组选择、测速与容灾）、**`rules`**（三层规则栈：`global_rules` 全局置顶 → `profile_prepend_rules` 单订阅置顶 → `rule_template` 托管模块/底稿规则）、**`connections`**（活跃连接、异常断连与时间轴）。

### 2.1 只读观测与诊断

| 命令 | 局部标志 | 说明 |
| --- | --- | --- |
| `health` | — | 查询守护进程健康探活（`GET /api/health`） |
| `status` | — | 聚合健康态、内核状态、系统代理、运行模式与观测窗口关键指标 |
| `route <domain[:port]>` | `--port`, `--network` (`tcp`) | 基于 live `/rules` 执行确定性路由模拟（不发起 DNS） |
| `routing` | `--group`, `--conn`, `--date` (`YYYY-MM-DD`) | 查看实时路由聚合详情（`rationale`、`isolation_status`、当前策略组） |
| `drops` | `--host`, `--chain`, `--cliff-only`, `--limit` (`50`) | 查询历史断开会话与异常中断（含 `close_reason`、`idle_before_close_ms`） |
| `timeline` | `--host`, `--limit` (`50`) | 查询关联时间轴（断连、重试、策略组切换） |
| `active` | `--group`, `--host` | 查看当前活跃连接（时长、空闲时间、上下行字节、链路） |
| `logs` | `--source`, `--level` (`debug\|info\|warn\|error`), `-q/--query`, `--conn`, `--group`, `--tail` (`100`), `-f/--follow` | 查询或通过 SSE 实时尾随脱敏结构化日志 |

### 2.2 流量控制与保活探针

| 命令 | 局部标志 | 确认门 | 说明 |
| --- | --- | --- | --- |
| `switch <group> <target>` | `--close-conns` | `Fallback`/`URLTest` 或 `--close-conns` 需 `--yes` | 切换策略组成员 |
| `unpin <group>` | — | 支持 `--dry-run` | 解除策略组 `fixed` 锁定，恢复自动故障转移 |
| `delay <group\|node>` | `--preset` (`gstatic_204\|cloudflare_204`), `--timeout-ms` (`5000`), `--group`, `--node` | 支持 `--dry-run` | 白名单延迟测速 |
| `kill [<conn_id>]` | `--scope` (`host\|group\|process\|all`), `--value` | `--scope` 批量关闭需 `--yes` | 关闭单条连接或按 scope 批量关闭 |
| `probe` | `--wait` (`75`, 范围 `10..240`), `--host` (`www.gstatic.com`) | 支持 `--dry-run` | 触发静默 HTTPS Keep-Alive 保活探针（异步启动返回 ID） |
| `mode <rule\|global\|direct>` | — | 支持 `--dry-run` | 切换运行模式 |

> 注意：`starlinectl probe` **不含** `--follow` 标志；若需同步等待探针结束，请使用 `starline.exe probe --follow` 或轮询 `GET /api/probes`。

### 2.3 订阅、覆写与内核生命周期

| 命令 | 局部标志 | 确认门 | 说明 |
| --- | --- | --- | --- |
| `profile list` | — | 只读 | 列出全部订阅（脱敏，无明文 URL/token/YAML） |
| `profile get <id>` | — | 只读 | 查看单个订阅脱敏详情 |
| `profile add` | `--name`, `--kind` (`remote\|local`), `--url`, `--file`, `--user-agent`, `--interval-min`, `--fetch` (`true`) | 支持 `--dry-run` | 新增远端或本地订阅（绝不回显 URL） |
| `profile activate <id>` | — | 支持 `--dry-run` | 编译、预检并原子激活订阅 |
| `profile refresh <id>` | — | 支持 `--dry-run` | 刷新远端订阅 |
| `profile delete <id>` | — | **需 `--yes`** | 删除指定订阅 |
| `profile import-clash <path>` | `--name`, `--activate` | 支持 `--dry-run` | 从用户显式路径导入 Clash 配置（跳过并告警 `.js` 脚本，绝不后台盲扫） |
| `override get <profile_id>` | — | 只读 | 读取订阅声明式覆写配置 |
| `override set <profile_id>` | `--preset` (`balanced\|long_conn`), `--patch` (JSON), `--custom-yaml` (文件路径), `--apply` (`true`) | 支持 `--dry-run` | 更新覆写配置（可选立即重编译重载） |
| `rules stack` | — | 只读 | 查看三层规则栈状态、Profile 形态、全局规则与托管模块（`GET /api/rules/stack`） |
| `rules global list` | — | 只读 | 列出全局置顶规则（1-based 序号与 `global_rules`） |
| `rules global add <domain>` | `--action` (`DIRECT\|REJECT\|<group>`, 必填), `--match` (`domain_suffix\|domain`, 默认 `domain_suffix`), `--scope` (`global\|profile`, 默认 `global`) | 支持 `--dry-run` | 添加单条置顶快捷规则（`POST /api/profiles/active/quick-rule`） |
| `rules global set` | `--rules` (可重复，保留逗号), `--rule` (`--rules` 别名), `--file` (换行规则文件，忽略空行与 `#`), `--no-apply` | 支持 `--dry-run` | 全量替换全局置顶规则（`PUT /api/rules/global`） |
| `rules global remove <index-or-exact-rule>` | `--no-apply` | 支持 `--dry-run` | 按 1-based 序号或精确文本（忽略大小写）移除一条全局规则 |
| `rules template` | `--mode` (`preserve\|starline_standard`, 必填), `--profile`, `--mirror` (`jsdelivr\|github`), `--ai`, `--dev`, `--streaming`, `--im`, `--ads`, `--china-direct`, `--no-apply` | 支持 `--dry-run` | 切换规则模板模式及托管模块开关（仅发送显式传入的标志，保留未指定开关原值） |
| `kernel status` | — | 只读 | 查看托管内核状态、模式、版本、`mixed_port` 与重启次数 |
| `kernel start\|stop\|restart\|reload` | — | 支持 `--dry-run` | 控制托管 Mihomo 内核生命周期 |
| `kernel switch-port` | `--port` (`1..65535`) | **需 `--yes`** | 显式切换 `mixed-port` |
| `kernel upgrade <version>` | — | **需 `--yes`** | 经 Ed25519 自签清单升级托管内核（仅接受安全 semver） |
| `sysproxy status` | — | 只读 | 查看系统代理状态与崩溃残留 `dirty` 标记 |
| `sysproxy enable` | `--bypass`, `--server` | 支持 `--dry-run` | 开启系统代理 |
| `sysproxy disable\|recover` | — | 支持 `--dry-run` | 关闭系统代理或恢复崩溃残留 |
| `rollback` | — | 支持 `--dry-run` | 回滚至 `last_good.yaml` 并重载内核 |
| `export-diag` | `-o/--output` | 覆盖已有文件需 `--yes` | 导出白名单脱敏诊断包（`.zip`） |
| `assets status\|sync` | — | `sync` 支持 `--dry-run` | 查看或同步 Geo 规则资产 |

### 2.4 特权服务与 TUN 增强模式

| 命令 | 局部标志 | 确认门 | 说明 |
| --- | --- | --- | --- |
| `service status` | — | 只读 | 查看 `starline-svc` 可用性、连接态、TUN 状态与内核版本 |
| `tun status` | — | 只读 | 查看当前 TUN 开关与服务可用性 |
| `tun enable\|disable` | — | **需 `--yes`** | 开关 TUN 增强模式 |

---

## 3. `starline.exe` 独有子命令差异（核查自 `cmd/starline/cli*.go`）

`starline.exe` 同样包含核心观测与控制命令（`status`, `route`, `routing`, `drops`, `timeline`, `active`, `logs`, `switch`, `unpin`, `delay`, `kill`, `probe`），差异如下：

- **`serve`（无参数默认执行）**：启动守护进程与托盘/Web 工作台，支持 `--no-tray`、`--open`、`--silent`、`--allow-dev-cors`、`--portable`、`--profile`、`--listen`、`--mihomo-url`、`--proxy-url`、`--clash-config`、`--clash-dir`、`--repo-config`、`--mihomo-exe`、`--validate-script`、`--deploy-script`、`--secret`、`--db`、`--log-dir`、`--log-level`、`--agy-log-dir`、`--web-dist`、`--poll-interval`、`--proxy-interval`、`--agy-interval`、`--agy-files`、`--agy-backfill-kb`。
- **`probe --follow`**：仅 `starline.exe probe` 支持 `--follow` 阻塞等待探针完成并返回结果。
- **`validate [--live]`**：校验配置语法、脚本不变量与实时规则一致性；守护进程不可达时自动离线回退执行 `mihomo -t`（加 `--live` 禁用离线回退）。
- **`config check`**：调用守护进程执行配置语法与不变量检查。
- **`config mode <rule|global|direct>`**：切换运行模式（对应 `starlinectl mode`）。
- **`config publish [--skip-fetch]`**：受控发布远端订阅（强制校验通过 + 需 `--yes`；`--skip-fetch` 默认 `true`）。

---

## 4. 典型 AI 自动排障工作流（只读优先）

按以下 4 步收敛问题，前三步全程只读、零副作用：

```powershell
# 第 1 步：健康检查（确认守护进程、内核与系统代理状态）
.\starlinectl.exe health --json
.\starlinectl.exe status --window 24h --json

# 第 2 步：定位异常断连与关联事件（悬崖窗口 + 时间轴 + 日志）
.\starlinectl.exe drops --cliff-only --window 24h --limit 20 --json
.\starlinectl.exe timeline --host api.example.com --limit 30 --json
.\starlinectl.exe active --host api.example.com --json
.\starlinectl.exe logs --level warn --tail 50 --json

# 第 3 步：零副作用路由模拟与策略组 rationale 检查
.\starlinectl.exe route api.example.com:443 --json
.\starlinectl.exe routing --group Proxy --json

# 第 4 步：生成脱敏诊断包供人工或离线深度分析
.\starlinectl.exe export-diag -o .\starline-diag.zip --json
```

如需进一步变更（如切换策略组或关闭异常连接）：先执行 `--dry-run` 展示影响范围，取得用户确认后再附加 `--yes` 执行。

---

## 5. 可直接复用的 Agent Skill 模板

将以下内容保存为 `.agents/skills/starline-diagnose/SKILL.md`（按需调整 `starlinectl.exe` 路径）：

```markdown
---
name: starline-diagnose
description: Use starlinectl.exe --json to perform read-only health checks, long-connection drop diagnosis, route simulation, and redacted diagnostic bundle export on Windows.
---

# Starline Read-Only Diagnosis Workflow

1. Prefer `starlinectl.exe` (console binary) with `--json`. Never print or read `control.token` contents.
2. Run read-only checks first:
   - `starlinectl.exe status --window 24h --json`
   - `starlinectl.exe drops --cliff-only --window 24h --limit 20 --json`
   - `starlinectl.exe route <target-domain>:443 --json`
   - `starlinectl.exe routing --group <group-name> --json`
   - `starlinectl.exe logs --level warn --tail 50 --json`
3. Handle exit codes deterministically:
   - `0`: success; summarize key metrics.
   - `3`: daemon unreachable; ask user to start Starline.
   - `4`: confirmation required; never pass `--yes` silently.
   - `5`: validation failure; report syntax/invariant errors.
   - `7`: auth failure; ask user to check `STARLINE_TOKEN_FILE` / `STARLINE_AUTH_TOKEN`.
4. Only when requested, run `starlinectl.exe export-diag -o <path>.zip --json` to produce a redacted bundle.
5. Before any mutating action (`switch`, `kill`, `tun`, `kernel switch-port`, `kernel upgrade`, `profile delete`), always run `--dry-run` first and obtain explicit user approval before using `--yes`.
```
