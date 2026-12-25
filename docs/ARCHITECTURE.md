# Starline 架构蓝图

本文档记录 Starline 当前已落地的进程拓扑、安全边界、配置事务管线、实时事件流与桌面壳架构（核对基线：`b3a543e`）。

## 1. 总体定位与技术栈

- **定位**：日常开箱稳用、排障一眼查清、Agent 一等公民。
- **核心技术栈**：Go 1.25（`CGO_ENABLED=0`）+ 纯 Go SQLite（`modernc.org/sqlite`，WAL 模式）+ 纯 Go Win32 原生宿主与按需 WebView2（`internal/winapp`）+ React 19 / Vite / TypeScript / Tailwind CSS / `@tanstack/react-virtual`（`pnpm`）+ 外部 `mihomo` 独立子进程。
- **开源许可边界**：主仓采用 MIT License；不静态链接、不内嵌 `mihomo` Go 源码，严守 GPL-3.0 独立进程边界。

## 2. 进程拓扑与特权分离

```mermaid
flowchart LR
    UI["starline.exe (Win32 + WebView2 + Daemon + Tray)"] -->|"Loopback HTTP (Cookie + CSRF) / SSE"| CORE["RuntimeCoordinator & apply.Coordinator"]
    CLI["starlinectl.exe (Console, --json)"] -->|"Loopback HTTP (Bearer)"| CORE
    CORE -->|"events.Bus (Ring 256)"| SSE["GET /api/events (SSE)"]
    CORE -->|"CurrentUser DPAPI BLOB"| DB["SQLite (PRAGMA user_version)"]
    CORE -->|"Compiled YAML Bytes (No Paths)"| SVC["starline-svc.exe (Windows Service)"]
    SVC -->|"CREATE_SUSPENDED + Job Object"| MIHOMO["mihomo.exe (Isolated Child, GPL-3.0)"]
    UI -.->|"Pure Proxy Mode (KILL_ON_JOB_CLOSE)"| MIHOMO
```

- **`starline.exe`**（GUI 子系统，`-H windowsgui`）：
  - **纯 Go Win32 宿主 + 按需 WebView2**（`internal/winapp`）：基于 `github.com/wailsapp/go-webview2` 的精简 COM vtbl 绑定直接管理无边框原生窗口与托盘（**未引入** Wails v2 应用框架）。
  - 隐藏到托盘时销毁 WebView2 COM 对象（`suspendWebView`）并收缩工作集内存；重新打开时按需重建。
  - **崩溃自愈**：监听 `ProcessFailed` 事件（`webview_policy.go`），在 60 秒窗口内最多自动重建 3 次，退避基准 2s；超限后等待用户手动重开。
  - **窗口状态持久化**：退出/移动时原子写入 `window-state.json`（`internal/winapp/window_state.go`），恢复时通过 `clampWindowRect` 约束在多显示器工作区内。
  - **可见性回调**：通过 `winapp.SetWindowVisibilityHandler` 将原生窗口可见状态同步至 `RuntimeCoordinator.SetWindowVisible`。若宿主机缺少 WebView2 Runtime，自动回退至 `OpenBrowserAppWindow`。
- **`starlinectl.exe`**（Console 子系统）：纯 HTTP 客户端，保证管道重定向下 stdout `--json`、stderr 错误与退出码（`0–8`）完全可靠。
- **`starline-svc.exe`**（Windows Service，仅安装版含）：仅在 TUN 与受控内核升级时提权，UI 永不以管理员身份常驻。
  - 采用 **「用户态内存编译 + Named Pipe 推送 YAML 字节流」**：服务绝不碰 SQLite / `CurrentUser` DPAPI，也不按用户态路径读取文件（消除 TOCTOU 与 symlink 提权面）。
  - 服务强制剥离 `script:` / `external-controller` / `external-ui` 等危险字段，校验 `rule-providers` / `proxy-providers` 禁止 `..` 路径穿越，生成随机临时 `secret` 与回环端口，在 `%ProgramData%\starline\run\` 独占 ACL 目录经本地 `mihomo -t` 复检后原子重载。
  - **原子 `CREATE_SUSPENDED` Job Object 绑定**（`cmd/starline-svc/service_windows.go`）：`startSuspendedKernelProcess` 以 `CREATE_NO_WINDOW | CREATE_SUSPENDED` 创建 `mihomo.exe`，在恢复主线程前将进程句柄绑定至 `svcJobObject`（`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`），防止子进程在服务异常退出时逃逸。
  - **Session 0 轮转日志**：服务日志写入 `%ProgramData%\starline\logs\starline-svc.log`（`lumberjack.Logger`，单文件上限 5 MB、保留 2 份备份、不压缩）；目录创建使用 `0o700` 并在 `MkdirAll` 前后执行 `isReparsePoint` 校验，服务模式下遇异常安全回退至 `io.Discard`。
  - Named Pipe 使用受保护 SDDL DACL（仅 `SYSTEM` / Administrators / 安装用户 SID）+ `FILE_FLAG_FIRST_PIPE_INSTANCE` + 客户端映像路径校验；无代码签名阶段诚实标明边界，待 Authenticode / SignPath 签名后升级为签名强校验。
  - 重装时先将新二进制暂存并校验于 `.new`，再停止/删除旧服务后原子替换（`stageServiceAssetsToPending`），避免失败破坏现有服务。
  - 内核升级由服务内置固定源升级器执行（UI 仅传版本号），基于项目自签 `manifest.json`（Ed25519 + 锁定版本与 SHA256）校验后原子替换并保留 `*.bak` 回滚。

## 3. 统一控制面、事件总线与事务管线

### 3.1 `RuntimeCoordinator`（`cmd/starline/runtime.go`）
收敛原本分散在多处的运行时状态与回调，作为控制面单一协调者：
- 持有 `boundClient`、`routingMode`（`rule` / `global` / `direct`）、`serviceAvailable`、`windowVisible` 及 `LogStream` 生命周期（支持动态 `SetLogStreamLevel`）。
- 提供 `SyncKernelClient` 统一切换 `ConnTracker`、`ProxyPoller`、`cfgcheck.Checker` 与日志流并触发即时轮询与托盘刷新。
- 提供防抖 `Recover` 管线（`TryLock` 单飞 + 最小间隔 `defaultRecoverMinInterval = 2s`）：状态检查 → 降级态受控拉起 → 客户端重绑 → 尽力刷新 DNS/FakeIP 缓存 → 即时采集 → 发布 `recovery` 事件。
- 提供 `Snapshot()` 非阻塞快照供 SSE 首帧水合，以及 `validateAndApplyActiveProfile` 在定时刷新落库前完成编译与原子预检。

### 3.2 `events.Bus` 与 `GET /api/events`（SSE）
- **`internal/events/bus.go`**：线程安全、有界内存事件总线（重放环形缓冲 `DefaultRingCapacity = 256`，单订阅者通道缓冲 `DefaultSubscriberBufSize = 64`），非阻塞扇出并统计 `TotalDropped()`。
- 领域事件类型：`snapshot`、`kernel_state`、`routing_mode`、`sysproxy_state`、`service_state`、`profile_changed`、`config_reloaded`、`proxy_switched`、`recovery`、`probe_finished`、`health`。
- **`internal/api/events_sse.go`**：
  - 严格先 `Subscribe` 再取 `Snapshot` 与 `ReplaySince`（避免并发窗口漏事件），按单调 ID 去重。
  - 支持 `?types=a,b` 过滤、`?since_id=N` 及 `Last-Event-ID` 断点续传；若发生环形缓冲覆盖（`replay_gap`）、重启后游标大于当前 `snapID`（`stale_cursor`）或慢客户端溢出（`overflow`），发送 `event: dropped` 告知前端刷新。
  - 每 15s 发送 `: keepalive`（单次写超时 5s）；事件总线未配置时返回 `503`。

### 3.3 `apply.Coordinator`（`internal/apply/pipeline.go`）
- 取代原有的 `Server.configMu`，以单一全局互斥锁串行化 GUI、CLI、调度器与自动化入口的全部配置变更。
- `ApplyYAMLLocked` 执行标准事务：`WriteTempYAML`（`0o600` + `fsync` 临时文件）→ `Kernel.ReloadConfig` → `Commit`（失败自动触发 `Rollback` 或回滚至 `last_good.yaml`）→ `OnApplied` → 发布 `config_reloaded` 事件。

### 3.4 模块化内核管理（`internal/kernel/`）
- **`managed.go`**：子进程托管生命周期、±20% 抖动退避重启、连续异常退出上限熔断（`DefaultMaxRestarts = 5`）及 `StateStarting` / `StateDegraded` 状态守卫。
- **`managed_config.go`**：`prepareActiveConfigYAML`（注入回环控制器、随机 `secret` 与 `mixed-port`）、`ensureProfileStoreSelected`（默认持久化策略选择），并在纯代理模式下强制钳制 `tun.enable: false`。
- **`managed_ports.go`**：双栈（`127.0.0.1` + `[::1]`）回环端口探测、`selectMixedPort`（`auto_fallback` 自动顺延 / `strict` 冲突报错）及 `allocateControllerPort`。
- **`job_windows.go`**：纯代理模式下的 Win32 Job Object（`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`）。

## 4. 前端实时同步与虚拟滚动

- **`EventStream` 客户端**（`web/src/api/client.ts`）：以 `withCredentials: true` 连接 `GET /api/events`，维护 `lastId` 支持 `since_id` 续传与重连退避；遇不支持或断流自动探测并降级。
- **`useTieredPolling` 降级轮询**（`web/src/hooks/useTieredPolling.ts`）：三层轮询（`fast: 3s`、`medium: 8s`、`slow: 25s`），具备单层 in-flight 守卫、代际计数与 `AbortController` 取消；收到领域事件时按 `EVENT_TIER_MAP` 防抖（`150ms`）刷新对应切片，页面不可见（`document.visibilityState === 'hidden'`）时暂停 SSE 与定时器并在切回前台时单飞追赶。
- **虚拟化数据表**：`DataTable`（`web/src/components/ui/DataTable.tsx`）基于 `@tanstack/react-virtual` 在超过 40 行时自动启用行虚拟化；`LogStream` 与 `RulesLiveTab` 同样使用虚拟滚动保持 60fps 响应。

## 5. 安全边界与配置编译管线

1. **Fail-Closed 鉴权**：控制面仅监听回环地址，全部受保护 `/api/*` 请求（含 `GET /api/events` 与变更方法）强制要求 `Authorization: Bearer <token>` 或服务端下发的 `HttpOnly; SameSite=Strict` 会话 Cookie（变更方法额外校验 `X-Starline-CSRF`，无空 `Origin` 豁免）。令牌与 Trace ID 强制使用 `crypto/rand`，`control.token` 存于受限 `run/` 目录并于退出清理。开发期 CORS 仅在 `--allow-dev-cors` 时开启。
2. **数据目录与迁移**：默认 `%LOCALAPPDATA%\starline\`（支持 `portable.flag` / `STARLINE_PORTABLE=1` / `--portable`）；SQLite 使用 `PRAGMA user_version` 迁移并拒绝高版本降级打开；单实例互斥锁按用户隔离且不包含端口。
3. **SSRF 防护（`internal/netguard`）**：仅允许 `http` / `https`，逐跳校验重定向（最多 5 跳），拦截 loopback/RFC1918/CGNAT/link-local/ULA 等私网并在拨号时二次校验防 DNS rebinding。
4. **通用脱敏与零盲扫**：`internal/redact` 统一清洗 URL userinfo、Basic/Bearer 令牌、订阅路径/查询参数与敏感 header；默认启动绝不盲扫宿主机 `*clash*` 目录。
5. **声明式配置编译管线**：
   ```text
   基础配置 (Base)
     → 通用预设包 (balanced / long_conn)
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
