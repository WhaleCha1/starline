# Starline AI-Native 命令行与自动排障指南（AGENT_GUIDE.md）

本文档为 AI Coding Agent 与自动化脚本提供基于源码实地核查的 **`starline.exe`**（`cmd/starline/cli*.go`）与 **`starlinectl.exe`**（`cmd/starlinectl/*.go`）确定性 JSON CLI 参考、退出码契约（`internal/apiclient/exit.go`）、只读排障协议与可直接复用的 Agent Skill 模板。

> **为什么推荐优先使用 `starlinectl.exe`？**  
> GUI 程序 `starline.exe` 在 Windows 管道重定向时可能丢失控制台句柄。控制台程序 `starlinectl.exe` 通过 HTTP 操作守护进程，不抢占单实例锁，也不直接打开 SQLite。自动化脚本可读取 JSON 输出和退出码。

---

首次安装、导入、激活和巡检请从 [Agent 接入指南](AGENT_SETUP.md) 开始。

## 1. 鉴权、全局参数与安全边界

### 找到配套 CLI

优先使用正在运行的 Starline 所在目录中的 `starlinectl.exe`。安装版默认位于 `%ProgramFiles%\Starline`。便携版应使用与 `portable.flag` 同目录的 CLI，它会按可执行文件的位置查找数据。可用 `Get-Command starlinectl.exe -All` 查看 PATH 中的副本。存在多个版本时，使用已核对的完整路径，先跑 `--version`、`assignment --help` 和 `status --json`，确认支持目标操作并连到预期实例。下文的相对路径假定在该目录运行。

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
| `--compact` | `false` | — | 仅 `starlinectl`：配合 `--json` 输出单行紧凑 JSON |
| `--window` | `24h` | — | 观测时间窗口（如 `1h`, `6h`, `24h`, `7d`） |
| `--dry-run` | `false` | — | 不提交变更。`assignment` 与 `website` 会请求编译预览，其他命令可能只回显参数 |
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
| `8` | `ExitBusy` | 资源忙、并发冲突或限流（HTTP `409` / `412` / `429`） | 稍后重试或重新拉取 ETag / 检查并发任务 |

使用 `--json` 时，失败响应统一输出到 stderr/对应输出流：`{"ok": false, "exit_code": <code>, "error": "<msg>"}`。

---

## 2. `starlinectl` 子命令全量参考（核查自 `cmd/starlinectl/`）

> 控制面包括订阅源与覆写、策略组与测速、规则、连接与断连记录。规则优先级从高到低依次为全局置顶、单订阅置顶、网站与服务的精确域名、应用进程名、托管模板或底稿规则。自定义 YAML 的前置规则可能优先命中，应以编译预览和新连接核验为准。

### 2.1 只读观测与诊断

| 命令 | 局部标志 | 说明 |
| --- | --- | --- |
| `health` | — | 查询守护进程健康探活（`GET /api/health`） |
| `status` | — | 聚合健康态、内核状态、系统代理、运行模式与观测窗口关键指标（子接口失败会写入 JSON `errors`） |
| `coexistence` | — | 检测宿主机其他代理内核、系统代理（含 PAC）与 Wintun 共存状态（`GET /api/coexistence/status`） |
| `route <domain[:port]>` | `--port`, `--network` (`tcp`) | 基于 live `/rules` 执行确定性路由模拟（不发起 DNS） |
| `routing` | `--group`, `--conn`, `--date` (`YYYY-MM-DD`) | 查看实时路由聚合详情（`rationale`、`isolation_status`、当前策略组） |
| `drops` | `--host`, `--chain`, `--cliff-only`, `--limit` (`50`) | 查询历史断开会话与异常中断（含 `close_reason`、`idle_before_close_ms`） |
| `timeline` | `--host`, `--limit` (`50`) | 查询关联时间轴（断连、重试、策略组切换） |
| `active` | `--group`, `--host` | 查看当前活跃连接（`--group` 为忽略大小写子串匹配；时长、空闲时间、上下行字节、链路） |
| `logs` | `--source`, `--level` (`debug\|info\|warn\|error`), `-q/--query`, `--conn`, `--group`, `--tail` (`100`), `--before-id`, `-f/--follow` | 查询（支持 `--before-id` 游标翻页，不可与 `-f` 同用）或通过 SSE 实时尾随脱敏日志 |
| `events` | `--types`, `--since-id`, `--limit` (`0`=持续) | 实时订阅控制面领域事件流（`GET /api/events` SSE；`--types` 使用蛇形名如 `routing_mode,kernel_state`，另有 `sysproxy_state,service_state,profile_changed,config_reloaded,proxy_switched,recovery,probe_finished,health,snapshot`） |

**按需查看使用情况**　先运行 `starlinectl diagnose network --window 24h --json --compact`。网络报告包含当前接管状态和活跃链路的策略组、出口与共享出口数量。共享按出口标签判断，不能推断公网 IP 或拥塞。只看历史可用 `diagnose anomalies`。两者均按来源和错误类别汇总警告与错误，只有连接 ID 能唯一匹配时才附上进程名。检查 `logs_truncated`、`log_earliest`、`log_dropped_count` 和 `patterns_truncated`，同类日志条数不等于故障次数。

用 `starlinectl usage --by app --window 24h --json --compact` 按应用统计，也可选 `service`、`group`。跨配置统计窗口内结束的连接，整条连接的流量归入结束时间，不含仍在使用的连接。看 `earliest` 确认第一条样本。默认显示前 20 项，`--limit` 接受 1 到 100，`truncated` 仅表示省略了部分分组，合计覆盖全部分组。服务优先匹配目录中的精确域名，`ai_client` 仅表示识别到客户端，不能归为某个服务请求。分享报告前隐藏应用和策略组名称。

流量统计单列内核明确标记的内部传输。历史记录缺少标记时原样保留。比较 `status` 中两次同一计数周期的 `overview.kernel_up_bytes`、`kernel_down_bytes` 差值时，核对 `kernel_epoch_observed_at` 和采样时间，避免直接与今日累计值相减。仅命中短时断开窗口的连接标为 `suspected_timeout`，空闲回收标为 `idle_recycle`。匹配到同一主机附近的客户端错误时才计入 `anomaly_drop`。相关性不足以证明线路故障，缺少客户端错误来源也可能低估异常。

**按需聚合日志**　用 `starlinectl logs --level warn --window 24h --bucket 1h --json --compact` 查看每小时的警告与错误。窗口支持 1h、6h、24h、7d，粒度支持 5m、1h、1d。支持来源、级别、关键词、连接和策略组筛选，不能与分页、条数或跟随模式混用。

只返回非空 UTC 时段的来源、级别与计数。普通日志来自最近 2,000 条缓存。指定 warn 或 error 时还会补入早于缓存的本机持久化警告和错误，最多保留七天、五万条。`retained_count` 为补入条数，`earliest` 是可见历史起点，`truncated` 表示无法确认覆盖整个窗口，`dropped_count` 是本次运行中队列等累计丢弃数。不要把缺失记录当作没有问题。需要近期详情时，去掉 --bucket，用 --tail 限量查询。

**按用途选线路**　`starlinectl scenarios [ai|video|daily] --json --compact` 只列出匹配的可见策略组，复用现有快照。优先识别星轨托管分组，也识别用途明确的订阅组名。日常自动只包含未固定的通用自动测速或故障转移组。`scenario_ready` 只表示快照中的链路能解析到存活的代理出口。AI 关注出口一致性，视频关注地区和实际播放，日常使用优先减少手工切换。查询不会触发测速或切换。

**按服务检查线路**　运行 `starlinectl diagnose service claude --json --compact`，也可选 `chatgpt` 或 `gemini`。该命令只读，不主动连接服务。已分流的服务沿用保存时确认的域名。运行中的连接按域名和链路聚合，`chain` 从外层策略组排到出口，可能包含改规则前建立的连接。仅 `status=verified` 表示全部目标域名都有新连接验证，不能据此断言服务可用或线路稳定。

`history` 固定统计本机近 24 小时各配置的已结束连接，`null` 表示查询不可用。异常断连与空闲回收分开统计。根据 `next_step` 检查内核、重新访问目标、核对规则或查看断连分析。未经授权不要改规则或断开现有连接。对外分享前隐藏策略组和出口名称。

**复查策略组切换**　`doctor` 的 `recent_service_changes` 列出当前配置近七天内可复查的服务 ID。空数组表示没有，null 表示读取失败。对相关服务运行 `diagnose service <id>`，查看可选的 `comparison`。仅比较最后一次更换策略组前后共有的域名。首次设置、撤销、缺少共同域名或查询不可用时无对比结果。

从切换时刻起向前、向后各取等长时段，最长各 24 小时。仅纳入时段内建立并结束、精确域名规则和外层策略组均吻合的代理连接。异常断连占比的分母为这些连接总数，空闲回收不计入异常。每个域名任一侧少于 20 条为 `insufficient`。两侧 95% Wilson 区间重叠时显示 `unclear`，分离时显示 `lower` 或 `higher`。这是展示筛选条件。连接可能成批发生，历史还可能包含其他配置下的同名策略组，不能据此断言因果或自动切换线路。

### 2.2 流量控制与保活探针

| 命令 | 局部标志 | 确认门 | 说明 |
| --- | --- | --- | --- |
| `switch <group> <target>` | `--close-conns` | `Fallback`/`URLTest` 或 `--close-conns` 需 `--yes`（查询策略组失败时 fail-closed） | 切换策略组成员 |
| `unpin <group>` | — | 支持 `--dry-run` | 解除策略组 `fixed` 锁定，恢复自动故障转移 |
| `delay <group\|node>` | `--preset` (`gstatic_204\|cloudflare_204`), `--timeout-ms` (`5000`), `--group`, `--node` | 支持 `--dry-run` | 白名单延迟测速 |
| `kill [<conn_id>]` | `--scope` (`host\|group\|process\|all`), `--value` | `--scope` 批量关闭需 `--yes`（`group` 为区分大小写精确跳点匹配） | 关闭单条连接或按 scope 批量关闭 |
| `probe` | `--wait` (`75`, 范围 `10..240`), `--host` (`www.gstatic.com`), `--follow` | 支持 `--dry-run` | 触发静默 HTTPS Keep-Alive 保活探针（`--follow` 阻塞等待结果） |
| `mode <rule\|global\|direct>` | — | 支持 `--dry-run` | 切换运行模式 |
| `cache flush [dns\|fakeip\|all]` | — | 支持 `--dry-run` | 刷新内核 DNS 或 FakeIP 缓存（默认 `all`） |

### 2.3 订阅、覆写与内核生命周期

| 命令 | 局部标志 | 确认门 | 说明 |
| --- | --- | --- | --- |
| `profile list` | — | 只读 | 列出全部订阅（脱敏，无明文 URL/token/YAML） |
| `profile get <id>` | — | 只读 | 查看单个订阅脱敏详情 |
| `doctor` | — | 只读 | 初始化进度、配置问题、内核连接、系统代理归属及 `next_step`。未发版的 `main` 另含 `kernel_setup` |
| `profile migration sources / preview <path> / import <path>` | 导入时传 `--selection`，可选 `--subscription`、`--link-profile <id>`、`--activate` | 实际导入需 `--yes` | 仅使用授权的本地路径。便携版先退出，同一 Windows 账户下指定含 `portable.flag` 的目录。`portable: true` 自动保留订阅、覆写和专属分流。其他来源默认复制本地快照 |
| `profile add` | `--name`, `--kind` (`remote\|local`), `--url-stdin` 或 `--url`, `--file`, `--user-agent`, `--interval-min`, `--fetch` (`true`) | 支持 `--dry-run` | 新增远端或本地订阅（省略 `--interval-min` 时继承自动更新默认间隔；显式 `0` 为仅手动） |
| `profile activate <id>` | — | 支持 `--dry-run` | 编译、预检并原子激活订阅 |
| `profile refresh <id>` | — | 支持 `--dry-run` | 刷新远端订阅（编译/重载失败返回非零退出码） |
| `profile delete <id>` | — | **需 `--yes`** | 删除指定订阅 |
| `profile import-clash <path>` | `--name`, `--activate` | 支持 `--dry-run` | 旧版快照导入，跳过并告警 `.js` 脚本。需要保留订阅时用 `profile migration` |
| `profile compile-preview <id>` | `--preset` (`balanced\|long_conn`), `--patch` (JSON), `--custom-yaml` (文件路径) | 只读 | 纯内存编译预览（不落盘、不重载、返回脱敏规则与不变量摘要） |
| `override get <profile_id>` | — | 只读 | 读取订阅声明式覆写配置（含 `etag`） |
| `override set <profile_id>` | `--preset` (`balanced\|long_conn`), `--patch` (JSON), `--custom-yaml` (文件路径), `--if-match` (ETag), `--apply` (`true`) | 支持 `--dry-run` | 更新覆写配置（支持 `If-Match` 乐观并发；`412` 映射退出码 `8`） |
| `assignment list` | — | 只读 | 当前配置、策略组、服务目录、可见进程、已保存的分流规则及新连接验证状态 |
| `assignment preview <kind> <target>` | `--group` | 只读 | 预览服务、网站或应用的实际匹配范围，返回警告和版本 |
| `assignment apply <kind> <target>` | `--group`, `--revision` | 需匹配预览版本 | `--dry-run` 只编译预览 |
| `assignment undo <kind> <target>` | `--change-id`, `--revision` | 默认只预览 | 按撤销预览的版本恢复最近变更前的范围和策略组 |
| `assignment remove <kind> <target>` | `--revision` | 默认只预览 | 按移除预览的版本删除分流及其撤销信息 |
| `website list` | — | 只读 | 当前配置、可用策略组、网站规则、最近变更标识与新连接验证状态 |
| `website preview <host>` | `--group` | 只读 | 编译预览，返回作用范围、目标组、警告和 `revision` |
| `website apply <host>` | `--group`, `--revision` | 提交需匹配预览版本 | `--dry-run` 仅请求编译预览 |
| `website undo <host>` | `--change-id`, `--revision` | 默认只预览 | 提供撤销预览的版本后恢复上一次绑定，首次创建时则移除 |
| `website remove <host>` | `--revision` | 默认只预览 | 提供移除预览的版本后删除该网站规则及其撤销信息 |
| `rules stack` | — | 只读 | 查看三层规则栈状态、Profile 形态、全局规则与托管模块（`GET /api/rules/stack`） |
| `rules global list` | — | 只读 | 列出全局置顶规则（1-based 序号与 `global_rules`） |
| `rules global add <domain>` | `--action` (`DIRECT\|REJECT\|<group>`, 必填), `--match` (`domain_suffix\|domain`, 默认 `domain_suffix`), `--scope` (`global\|profile`, 默认 `global`) | 支持 `--dry-run` | 添加单条置顶快捷规则（`POST /api/profiles/active/quick-rule`） |
| `rules global set` | `--rules` (可重复，保留逗号), `--rule` (`--rules` 别名), `--file` (换行规则文件，忽略空行与 `#`), `--no-apply` | 支持 `--dry-run`；**删减/清空已有规则需 `--yes`** | 全量替换全局置顶规则（`PUT /api/rules/global`） |
| `rules global remove <index-or-exact-rule>` | `--no-apply` | 支持 `--dry-run` | 按 1-based 序号或精确文本（忽略大小写）移除一条全局规则 |
| `rules global repair` | `--target-group` | 支持 `--dry-run` | 修复指向当前订阅不存在策略组的悬空全局规则（`POST /api/rules/global/repair`） |
| `rules template` | `--mode` (`preserve\|starline_standard`, 必填), `--profile`, `--mirror` (`jsdelivr\|github`), `--ai`, `--dev`, `--streaming`, `--im`, `--ads`, `--china-direct`, `--no-apply` | 支持 `--dry-run` | 切换规则模板模式及托管模块开关（仅发送显式传入的标志，保留未指定开关原值） |
| `kernel status` | — | 只读 | 查看托管内核状态、模式、版本、`mixed_port` 与重启次数 |
| `kernel setup`（未发版） | — | 只读 | 检查 `state`、`can_install`、指定的官方 ZIP 和 SHA-256 |
| `kernel install`（未发版） | `--archive <path>` | 执行需 `--yes` | 默认从 GitHub 首次安装。离线传指定的原版 ZIP。`--dry-run` 只检查状态，不读取文件 |
| `kernel start\|stop\|restart\|reload` | — | 支持 `--dry-run` | 控制托管 Mihomo 内核生命周期 |
| `kernel switch-port` | `--port` (`1..65535`) | **需 `--yes`** | 显式切换 `mixed-port` |
| `kernel upgrade <version>` | — | **需 `--yes`** | 经 Ed25519 自签清单升级托管内核（仅接受安全 semver；未配置签名源时 `can_upgrade_kernel: false`） |
| `sysproxy status` | — | 只读 | 查看系统代理状态与崩溃残留 `dirty` 标记 |
| `sysproxy enable` | `--bypass`, `--server` | 支持 `--dry-run` | 开启系统代理 |
| `sysproxy disable\|recover` | — | 支持 `--dry-run` | 关闭系统代理或恢复崩溃残留 |
| `rollback` | — | 支持 `--dry-run` | 恢复 `last_good.yaml` 并重载内核。持久化的覆写和定向分流仍会在重编译时生效 |
| `export-diag` | `-o/--output` | 覆盖已有文件需 `--yes` | 导出白名单脱敏诊断包（`.zip`） |
| `assets status\|sync` | — | `sync` 支持 `--dry-run` | 查看或同步 Geo 规则资产 |

**迁移其他应用的远程订阅**　指定包含配置索引的目录。先预览，再将所选条目的 `selection` 作为 `$selection`。仅当条目显示 `subscription: true` 且用户希望保留来源时才加 `--subscription`。`update_interval_min` 的单位是分钟，零表示仅手动刷新。配置内的节点提供者可以独立更新，不能据此推断整份配置有订阅来源。

```powershell
starlinectl profile migration preview "$directory" --json --compact
starlinectl profile migration import "$directory" --selection $selection --subscription --dry-run --json --compact
```

若预览已有 `existing_subscription_id` 或导入返回 `duplicate_subscription`，用 `profile list` 核对已有订阅，避免重复添加或误切换。若预览提供 `matching_profile_id` 且用户希望将这份本地快照关联到订阅，在第二条命令中加 `--link-profile $matching_profile_id`，保留 `--subscription`，不能同时传 `--activate`。关联会保留原配置 ID、覆写与分流，不立即刷新或重载。定时更新从关联时刻起计算。

确认后把 `--dry-run` 换成 `--yes`，保留其余参数。默认不切换生效配置。

### 2.4 特权服务与 TUN 增强模式

v0.2.2 不含上述首次安装命令。`main` 版 `doctor` 若返回 `next_step=repair_service`，请提示用户在向导或内核设置中点「以管理员身份修复」并确认 UAC。服务重启可能短暂中断连接。`kernel install` 不会提权或重启服务。详见[首次安装内核](AGENT_SETUP.md#首次安装内核)。

| 命令 | 局部标志 | 确认门 | 说明 |
| --- | --- | --- | --- |
| `service status` | — | 只读 | 查看 `starline-svc` 可用性、连接态、TUN 状态、版本/协议号与 `can_upgrade_kernel` |
| `network recover` | `--dry-run` | 执行需 `--yes` | 关闭星轨管理的 TUN，还原星轨接管的系统代理。可能改为直连。分别核对 `tun`、`system_proxy` 和 `ok`，启动设置不变 |
| `tun status` | — | 只读 | 查看当前 TUN 开关与服务可用性 |
| `tun enable\|disable` | — | **需 `--yes`** | 开关 TUN 增强模式 |

---

## 3. `starline.exe` 独有子命令差异（核查自 `cmd/starline/cli*.go`）

`starline.exe` 同样包含核心观测与控制命令（`status`, `route`, `routing`, `drops`, `timeline`, `active`, `logs`, `switch`, `unpin`, `delay`, `kill`, `probe`），差异如下：

- **`serve`（无参数默认执行；其全部标志也直接绑定在根命令 `starline.exe` 上，如 `starline.exe --no-tray`）**：启动守护进程与托盘/Web 工作台，支持 `--no-tray`、`--open`、`--silent`、`--allow-dev-cors`、`--portable`、`--profile`、`--listen`、`--mihomo-url`、`--proxy-url`、`--clash-config`、`--clash-dir`、`--repo-config`、`--mihomo-exe`、`--validate-script`、`--deploy-script`、`--secret`、`--db`、`--log-dir`、`--log-level`、`--agy-log-dir`、`--web-dist`、`--poll-interval`、`--proxy-interval`、`--agy-interval`、`--agy-files`、`--agy-backfill-kb`。
- **`validate [--live]`**：校验配置语法、脚本不变量与实时规则一致性；守护进程不可达时自动离线回退执行 `mihomo -t`（加 `--live` 禁用离线回退；未配置验证脚本时 `validator_status: "skipped"` 视为通过）。
- **`config check`**：调用守护进程执行配置语法与不变量检查。
- **`config mode <rule|global|direct>`**：切换运行模式（对应 `starlinectl mode`）。
- **`config publish [--skip-fetch]`**：受控发布远端订阅（强制校验通过 + 需 `--yes`；`--skip-fetch` 默认 `true`）。

---

## 4. 典型 AI 自动排障工作流（只读优先）

按以下 4 步收敛问题，前三步全程只读、零副作用：

```powershell
# 第 1 步：健康检查（确认守护进程、内核、共存态与系统代理状态）
.\starlinectl.exe health --json --compact
.\starlinectl.exe status --window 24h --json --compact
.\starlinectl.exe coexistence --json --compact

# 第 2 步：定位异常断连与关联事件（悬崖窗口 + 时间轴 + 日志）
.\starlinectl.exe drops --cliff-only --window 24h --limit 20 --json --compact
.\starlinectl.exe timeline --host api.example.com --limit 30 --json --compact
.\starlinectl.exe active --host api.example.com --json --compact
.\starlinectl.exe logs --level warn --tail 50 --json --compact

# 第 3 步：零副作用路由模拟、三层规则栈与策略组 rationale 检查
.\starlinectl.exe route api.example.com:443 --json --compact
.\starlinectl.exe rules stack --json --compact
.\starlinectl.exe routing --group Proxy --json --compact

# 第 4 步：生成脱敏诊断包供人工或离线深度分析
.\starlinectl.exe export-diag -o .\starline-diag.zip --json
```

如需进一步变更，先预览并核对授权范围。仅对表中要求确认的操作使用 `--yes`。

### 4.1 仅调整当前配置下的一个网站

命令行只接受 ASCII 域名，不接收完整网址、端口、路径、查询参数或凭据。避免将敏感网址写入命令历史。下列示例使用虚构域名和组名，执行时应从 `groups` 选择实际存在的策略组。

```powershell
.\starlinectl.exe website list --json
.\starlinectl.exe website preview api.example.com --group "Work" --json
```

核对配置、精确域名、原策略组、目标组及警告。用户授权后，使用本次预览返回的 `revision`。若退出码为 8，重新读取并检查变化，不要盲目重试。

```powershell
.\starlinectl.exe website apply api.example.com --group "Work" --revision $revision --json
.\starlinectl.exe website list --json
```

记录返回的 `change_id`。`reloaded` 只说明内核是否已重载。产生新流量后，再用 `website list` 复核。`pending` 表示证据不足，`mismatch` 表示观测到不一致，`verified` 表示观测到新连接命中目标规则和策略组。判断断连是否减少还需对比相近时间窗的样本。`active --host` 按子串筛选，核实时须检查完整主机名和连接开始时间。

撤销时用 `website undo api.example.com --change-id $changeId --json` 预览，确认这是要撤销的最近一次变更，再附加 `--revision $undoRevision` 执行。彻底删除规则使用 `website remove api.example.com --json`，核对后附加该次移除预览的 `--revision`。两者加 `--dry-run` 都只编译预览。

### 4.2 按 AI 服务、网站或应用分流

先运行 `assignment list --json`，确认当前配置、可选策略组和已有规则。输出可能含用户访问的网站和进程名，只向用户报告与任务有关的部分。按请求选定一种目标，下面三个预览示例互相独立。

```powershell
.\starlinectl.exe assignment list --json
.\starlinectl.exe assignment preview service claude --group "Work" --json
.\starlinectl.exe assignment preview website api.example.com --group "Work" --json
.\starlinectl.exe assignment preview process editor.exe --group "Work" --json
```

- `service` 使用 `services` 里的 ID，例如 `chatgpt`、`claude` 或 `gemini`。比较预览的 `previous_hosts` 和 `hosts`。保存后按确认过的精确域名列表分流，服务目录更新不会自动扩大已有范围。预设未必覆盖登录、API 或静态资源的每个端点。
- `website` 只接收单个 ASCII 域名。需要精细控制某个站点时使用它。第 4.1 节的 `website` 命令仍然可用。
- `process` 使用 Windows 可执行文件名，可参考 `processes` 或手动输入。所有同名进程都可能受影响，即使它们位于不同目录。不要擅自把完整路径截成文件名。若 `shared_process` 为真，先说明范围可能包含无关的浏览器标签或脚本。单站点需求优先选域名。缺少进程信息时不能确认命中，也不要自动开启 TUN 或更改进程探测设置。

同一个域名只能归属一条网站或服务规则。预览提示冲突时，先说明已有规则的影响，不要自动删除。确认范围、警告和授权后，以下命令使用首个服务预览对应的版本。每次操作的版本独立，不得在目标之间复用。

```powershell
.\starlinectl.exe assignment apply service claude --group "Work" --revision $revision --json
.\starlinectl.exe assignment list --json
```

记录 `change_id`。新流量出现后，对比已保存的 `hosts` 与 `matched_hosts`。`partial` 表示仅观察到部分域名命中，`pending` 表示证据不足，`mismatch` 表示观测到不一致，`verified` 表示已观察到目标规则和策略组命中。连接稳定性需要独立评估。

用 `assignment undo service claude --change-id $changeId --json` 预览恢复范围，或用 `assignment remove service claude --json` 预览移除。核对后，重复同一命令并附加该次预览返回的 `--revision` 才会提交。遇到版本冲突时，重新读取、预览并核对，不要自动重试。

### 4.3 编辑其他覆写

`override set --patch` 会**整体替换**已有 patch，且默认 `--apply=true`。只改预设时省略 `--patch`。需要修改 patch 时，先读 `override get`，保留无关字段，合并后用 `profile compile-preview` 编译候选内容。检查警告和不变量，再用原 `etag` 执行 `override set --if-match`。该版本只保护覆写本身，无法排除订阅或全局规则的变化。`override set --dry-run` 仅回显参数。

---

## 5. 可直接复用的 Agent Skill

仓库内唯一权威的 Agent Skill 定义位于 [`skills/starline/SKILL.md`](../skills/starline/SKILL.md)（可直接复制为 `.agents/skills/starline/SKILL.md`，避免多处副本漂移）。
