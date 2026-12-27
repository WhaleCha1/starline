# Starline 架构蓝图

本文档记录 Starline 当前已落地的进程拓扑、安全边界、配置事务管线、实时事件流与桌面壳架构（核对基线：`26b4ad3`）。

## 1. 总体定位与技术栈

- **定位**：日常开箱稳用、排障一眼查清、Agent 一等公民。
- **核心技术栈**：Go 1.25（`CGO_ENABLED=0`）+ 纯 Go SQLite（`modernc.org/sqlite`，WAL 模式，`PRAGMA user_version = 6`）+ 纯 Go Win32 原生宿主与按需 WebView2（`internal/winapp`，已拆分 `amd64`/`arm64` `putBounds` ABI）+ React 19 / Vite / TypeScript / Tailwind CSS / `@tanstack/react-virtual`（`pnpm`）+ 外部 `mihomo` 独立子进程。
- **开源许可边界**：主仓采用 MIT License；不静态链接、不内嵌 `mihomo` Go 源码，严守 GPL-3.0 独立进程边界。

## 2. 进程拓扑与特权分离

```mermaid
flowchart LR
    UI["starline.exe (Win32 + WebView2 + Daemon + Tray)"] -->|"Loopback HTTP (Cookie + CSRF) / SSE"| CORE["RuntimeCoordinator & apply.Coordinator"]
    CLI["starlinectl.exe (Console, --json)"] -->|"Loopback HTTP (Bearer)"| CORE
    CORE -->|"events.Bus (Ring 256)"| SSE["GET /api/events (SSE)"]
    CORE -->|"CurrentUser DPAPI BLOB"| DB["SQLite (user_version = 6)"]
    CORE -->|"Compiled YAML Bytes (No Paths)"| SVC["starline-svc.exe (Windows Service)"]
    SVC -->|"CREATE_SUSPENDED + Job Object"| MIHOMO["mihomo.exe (Isolated Child, GPL-3.0)"]
    UI -.->|"Pure Proxy Mode (KILL_ON_JOB_CLOSE)"| MIHOMO
```

- **`starline.exe`**（GUI 子系统，`-H windowsgui`）：
  - **纯 Go Win32 宿主 + 按需 WebView2**（`internal/winapp`）：基于 `github.com/wailsapp/go-webview2` 的精简 COM vtbl 绑定直接管理无边框原生窗口与托盘（**未引入** Wails v2 应用框架）；`webview_com_bounds_{amd64,arm64}.go` 适配 Windows x64 与 ARM64（AAPCS64）`RECT` 传参约定。
  - 隐藏到托盘时销毁 WebView2 COM 对象（`suspendWebView`）并收缩工作集内存；重新打开时按需重建。
  - **崩溃自愈与多 DPI**：监听 `ProcessFailed` 事件（`webview_policy.go`），在 60 秒窗口内最多自动重建 3 次，退避基准 2s；在初始化与 `WM_DPICHANGED` 时同步 `PutRasterizationScale`，并在 `WM_DISPLAYCHANGE` / 显示时重约束窗口位置。
  - **窗口状态持久化与托盘韧性**：退出/移动时原子写入 `window-state.json`（`internal/winapp/window_state.go`），恢复时以主显示器工作区偏移与目标显示器 DPI 调用 `clampWindowRect`。若开机自启时 `Shell_NotifyIconW(NIM_ADD)` 暂败，保留隐藏消息窗口并带退避重试以保护 `WM_ENDSESSION`/`WM_POWERBROADCAST`。若宿主机缺少 WebView2 Runtime，自动回退至浏览器应用窗口。
- **`starlinectl.exe`**（Console 子系统）：纯 HTTP 客户端，保证管道重定向下 stdout `--json` / `--compact`、stderr 错误与退出码（`0–8`）完全可靠。
- **`starline-svc.exe`**（Windows Service，仅安装版含）：仅在 TUN 与受控内核升级时提权，UI 永不以管理员身份常驻。
  - 采用 **「用户态内存编译 + Named Pipe 推送 YAML 字节流」** 与 **IPC 协议握手**（`internal/svcproto/protocol.go` `ProtocolVersion = 1`、`Capabilities`、`ServiceVersion`）：服务绝不碰 SQLite / `CurrentUser` DPAPI，也不按用户态路径读取文件（消除 TOCTOU 与 symlink 提权面）。
  - 服务通过 `internal/yamlguard` + `svcproto.SanitizeYAMLWithSecret` 剥离 `script:` / `geox-url` / `external-controller-*` / `external-ui*` / `secret`，钳制 `allow-lan: false` 与回环 `bind-address`，校验 TLS 证书/路径与 provider 路径/URL，生成随机临时 `secret` 与回环端口，在 `%ProgramData%\starline\run\` 独占 ACL 目录经本地 `mihomo -t` 复检后原子重载。
  - **原子 `CREATE_SUSPENDED` Job Object 绑定**（`cmd/starline-svc/service_windows.go`）：`startSuspendedKernelProcess` 以 `CREATE_NO_WINDOW | CREATE_SUSPENDED` 创建 `mihomo.exe`，在恢复主线程前将进程句柄绑定至 `svcJobObject`（`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`），防止子进程在服务异常退出时逃逸。
  - **Session 0 轮转日志**：服务日志写入 `%ProgramData%\starline\logs\starline-svc.log`（`lumberjack.Logger`，单文件上限 5 MB、保留 2 份备份、不压缩）；`logs` 目录执行 `ensureExclusiveDir` 与祖先/叶节点重解析点校验，异常回退 `io.Discard`。
  - Named Pipe 在特权服务模式下使用受保护 SDDL DACL（`SYSTEM`/`BA` 全权 + 调用用户 `0x0012019b`，不含 `FILE_CREATE_PIPE_INSTANCE`）+ `FILE_FLAG_FIRST_PIPE_INSTANCE` + `PIPE_REJECT_REMOTE_CLIENTS` + 客户端映像路径校验；无代码签名阶段诚实标明边界。
  - 重装时先将新二进制暂存并校验于 `.new`，若停止旧服务超时则中止而不破坏现有服务；原子替换期间保留 `*.old` 回滚。
  - **内核升级能力门控**：服务未配置官方 Ed25519 公钥与清单 URL 时保持 `Upgrader: nil`，从 `Capabilities` 中移除 `upgrade_kernel`，经 `ServiceMihomoAdapter.SupportsUpgradeKernel()` 与 `GET /api/service/status` 返回 `can_upgrade_kernel: false`。

## 3. 统一控制面、事件总线与事务管线

### 3.1 `RuntimeCoordinator`（`cmd/starline/runtime.go`）
收敛运行时状态与回调，作为控制面单一事实源：
- 持有 `boundClient`、`routingMode`（`rule` / `global` / `direct`）、`serviceAvailable`（通过回调透传给 `api.Server` 消除双份状态）、`windowVisible`、`rc.ctx` 守护进程生命周期上下文及 `LogStream` 生命周期。
- 提供 `SyncKernelClient` 统一切换 `ConnTracker`、`ProxyPoller`、`cfgcheck.Checker` 与日志流（**始终绑定守护进程 `rc.ctx`** 而非请求 `r.Context()`，防止 HTTP 响应结束后中断日志流），并接收 `ServiceMihomoAdapter.OnClientChange` 以在服务侧轮换端口/密钥时即时重绑。
- 提供防抖 `Recover` 管线（`TryLock` 单飞 + 最小间隔 `defaultRecoverMinInterval = 2s`）与 `ValidateAndApplyActiveWithCommit`（供 `profile.Scheduler` 在 reload 成功后以独立提交回调落库，失败自动回滚）。
- 优雅退出时先关闭 `events.Bus` 与 `logMgr.CloseSubscribers()` 再调用 `httpSrv.Shutdown()`，消除活跃 SSE 连接导致的退出阻塞。

### 3.2 `events.Bus` 与 `GET /api/events`（SSE）
- **`internal/events/bus.go`**：线程安全、有界内存事件总线（重放环形缓冲 `DefaultRingCapacity = 256`，单订阅者通道缓冲 `DefaultSubscriberBufSize = 64`），非阻塞扇出并统计 `TotalDropped()`。
- 领域事件类型：`snapshot`、`kernel_state`、`routing_mode`、`sysproxy_state`、`service_state`、`profile_changed`、`config_reloaded`、`proxy_switched`、`recovery`、`probe_finished`、`health`。
- **`internal/api/events_sse.go`**：
  - 严格先 `Subscribe` 再捕获 `snapID`：若 `since_id` / `Last-Event-ID` 越界则先发 `event: dropped`（`stale_cursor` / `replay_gap`，均附 `last_id`），并在 `snapshot` 帧**之前**重放 `<= snapID` 的历史事件，随后发送 `snapshot` 并仅消费 `> snapID` 的实时事件，保证严格单调顺序。
  - 每 15s 发送 `: keepalive`（单次写超时 5s）；慢客户端溢出同样在实时与 keepalive 路径发送 `event: dropped`。`/api/logs/stream` 对齐相同的 `stale_cursor`/`replay_gap`/`last_id` 与 keepalive 溢出语义，且 `GET /api/logs` 支持 `?before_id=` 游标分页。

### 3.3 `apply.Coordinator`（`internal/apply/pipeline.go`）
- 以单一全局互斥锁串行化 GUI、CLI、调度器与自动化入口的全部配置变更（含 `pushActiveConfigToKernel`、订阅刷新、覆写保存、全局规则与快捷规则）。
- 手动和定时刷新在锁外下载订阅，取得应用锁后重读订阅地址、User-Agent 和激活状态。来源发生变化时丢弃旧响应，包括 304 和错误结果。活动订阅的编译、加载和数据库提交共用这把锁。
- `ApplyYAMLLocked` 执行标准事务：`WriteTempYAML`（`0o600` + `fsync` 临时文件）→ `Kernel.ReloadConfig` → `Commit`（失败时使用 `context.WithoutCancel` 5s 超时执行 `Rollback` 并显式上报 `rollback_error`）→ `OnApplied` → 发布 `config_reloaded` 事件。
- 覆写接口 `GET/PUT /api/profiles/{id}/overrides` 提供弱 `ETag` / `If-Match` 乐观并发控制（冲突返回 `412 etag_mismatch`），`POST /api/profiles/{id}/compile-preview` 执行纯内存脱敏编译预览（前 200 条脱敏规则 + 不变量摘要）；控制面另提供 `POST /api/providers/rules/{name}/refresh`、`POST /api/cache/flush` 及 `GET /api/proxies?compact=1&group=<name>`。

### 3.4 模块化内核管理（`internal/kernel/`）与 SQLite Schema v6
- **`managed.go` / `managed_config.go` / `managed_ports.go`**：`watchLoop` 与 `opMu` 串行化且可由 `Stop(ctx)` 抢占终止；`Rollback()` 受 `ErrKernelStarting` 保护并用实时 `(ctrlPort, mixedPort, secret)` 重打补丁；双栈（`127.0.0.1` + `[::1]`）探测；`SwitchableManager` 透传 `SetPortPolicy`/`PortPolicy` 与 `SupportsUpgradeKernel()` / `ServiceVersion()` / `ProtocolVersion()`。
- **`internal/store/store.go`（`CurrentSchemaVersion = 6`）**：`migrateV4` 新增 `proxy_health` 覆盖索引 `idx_proxy_health_node_ts_id_delay`、`idx_proxy_health_ts_delay_node` 及 `idx_system_logs_source_level_id`，移除冗余 `idx_conn_sessions_close_ts`、`idx_proxy_health_ts`；分析型多语句查询包在只读 WAL 快照事务内；`CleanupRetention()` 定期清理 `proxy_switches`；`conn_tracker`/`proxy_poller` 使用 `clientEpoch` + `pollMu` 防脏写。

## 4. 前端实时同步、设置与虚拟滚动

- **`EventStream` / `LogStream` 客户端**（`web/src/api/client.ts`）连接 `GET /api/events` 与 `/api/logs/stream`。收到 `stale_cursor` 时重置 `lastId`，日志页同步清空旧记录和暂停队列，从新进程回填日志。遇 `401`/`403`/`404`/`501` 时探测状态并停止无限重连。共享的 `fetchWithCsrf()` 合并并发 `403` 令牌刷新并统一解析 `error_summary`/`reload_error`/`code`。
- **`useTieredPolling` 降级轮询**（`web/src/hooks/useTieredPolling.ts`）：三层轮询（`fast: 3s`、`medium: 8s`、`slow: 25s`），具备单层 in-flight 守卫、代际计数、隐藏页中止在途请求与首帧 `snapshot` 防双请求去重。
- **Settings 5 标签页 & 虚拟化数据表**：设置页提供可键盘导航、URL hash 同步的 5 个 WAI-ARIA 标签页（`appearance`、`kernel-ports`、`service-tun`、`detection`、`assets`）。`DataTable` 在超过 40 行时启用 `@tanstack/react-virtual` 行虚拟化与 `measureElement` 动态测量；`LogStream` 与 `RulesLiveTab` 同样使用虚拟滚动。

## 5. 安全边界与配置编译管线

1. **Fail-Closed 鉴权与 CSP**：控制面仅监听回环地址（含 `[::1]`）；`starline_sid` Cookie 与派生的 `X-Starline-CSRF` 分离，统一返回 `nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer` 与 `script-src 'self'` CSP（启动脚本外置为 `/theme-boot.js`）。
2. **数据目录与迁移**：默认 `%LOCALAPPDATA%\starline\`（支持 `portable.flag` / `STARLINE_PORTABLE=1` / `--portable`）；SQLite 使用 `PRAGMA user_version`（`v6`）迁移并拒绝高版本降级打开；单实例互斥锁按用户隔离且不包含端口。v5 新增 `website_rules`，以配置 ID 和精确域名为主键，独立保存策略组及最近一次可撤销变更。v6 新增 `route_assignments`，按配置 ID、目标类型和目标名称保存服务或进程分流。服务固定使用预览确认过的精确域名列表，撤销时同时恢复原有策略组及域名。删除配置时级联清除关联规则。
3. **SSRF 与 YAML 炸弹防护（`internal/netguard`、`internal/yamlguard`）**：仅允许 `http`/`https`，阻断 `https→http` 重定向降级，拦截私网/RFC 6890/IPv4-in-IPv6 前缀（保留 `198.18.0.0/15` 供 `fake-ip` 使用），拨号期固定 IP；共享 `internal/yamlguard` 为所有 YAML 入口提供深度/节点/别名/循环炸弹防护。
4. **通用脱敏与零盲扫**：`internal/redact` 统一清洗 URL userinfo、Basic/Bearer 令牌、连字符敏感键与代理 URI 查询参数，并限制动态黑名单正则上限；默认启动绝不盲扫宿主机 `*clash*` 目录。
5. **声明式配置编译管线**：
   ```text
   基础配置 (Base, 经 yamlguard 校验)
     → 通用预设包 (balanced / long_conn)
     → 规则模板 (preserve / starline_standard, CDN 镜像 cdn.jsdelivr.net / raw.githubusercontent.com)
     → 类型化覆写 (Typed Patch / yaml.v3 Merge，倍率/地区/协议勾选合成过滤)
     → DNS / TUN 安全兜底
     → 不变量检查 (cfgcheck.EvaluateInvariants)
     → 内核语法预检 (mihomo -t)
     → apply.Coordinator 原子切换与 last_good.yaml 自动回滚
   ```
   订阅源与敏感内容经 `CurrentUser` DPAPI 加密存 SQLite `BLOB`；导入旧配置检测到 `.js` / `Script` 覆写时拦截告警并保留只读备份，绝不执行。

## 6. 明确的非目标（Non-Goals）

1. **绝不引入 `goja` / JS 覆写脚本引擎**（破坏静态安全校验与排错可预测性）。
2. **绝不做多内核客户端**（聚焦 `mihomo`）。
3. **绝不静态链接或内嵌 `mihomo` Go 源码**（严守 GPL-3.0 隔离边界）。
4. **绝不复刻 Zashboard 全量面板**（仅保留可选高级入口）。
5. **保持薄宿主原则**：不引入重型 Wails v2 应用框架，核心业务逻辑与 `cmd/starlinectl` / `cmd/starline-svc` 严格解耦。
