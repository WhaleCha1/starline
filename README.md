# Starline — 稳定可控的 Mihomo 长连接观测与独立代理工作台

**Starline** 是一个以 **Go 1.25（纯 Go / `CGO_ENABLED=0` + `modernc.org/sqlite`）+ React 19 + 外部 `mihomo` 独立子进程** 构建的开源长连接观测、诊断与控制工作台。

- **当下（P2-0）**：零配置接入宿主机已运行的 Mihomo External Controller（默认 `http://127.0.0.1:9097`），提供默认关闭鉴权绕过的安全控制面、结构化日志、长连接悬崖断连分析、确定性规则模拟与 Agent-First CLI。
- **演进方向**：逐步演进为不依赖第三方 GUI 的独立桌面代理客户端（P2-A 托管内核与多订阅管线 → P2-B Wails v2 原生壳、特权分离服务与 TUN 自愈 → P3 代码签名与流式推送）。详见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)。

> **外部内核许可边界**：Starline 主仓采用 **MIT License**。运行时调用的 `mihomo` 为 **GPL-3.0** 独立外部进程，本项目不静态链接、不内嵌 `mihomo` Go 源码，仅通过本地进程边界与受控 HTTP/配置接口协同工作。

## 核心特性

- **安全控制面（Fail-Closed）**：
  - 仅允许绑定本地回环地址（`127.0.0.1` / `localhost` / `::1`）。
  - 所有受保护 `/api/*` 接口（含 `GET` 与变更接口）强制要求有效 **Bearer Token**（CLI/Agent）或服务端下发的 **`HttpOnly; SameSite=Strict` 会话 Cookie**（变更操作同时校验 `X-Starline-CSRF`，不再豁免空 `Origin`）。
  - 守护进程启动时使用 `crypto/rand` 生成 32 字节随机令牌（失败即退出，绝不退化为时间戳），以受限权限写入运行目录令牌文件（`control.token`），退出时自动清理。
  - 默认关闭 `localhost:5173` 开发 CORS，仅在显式传递 `--allow-dev-cors` 或 `STARLINE_DEV_CORS=1` 时启用。
  - 统一脱敏管线覆盖 URL userinfo、Basic Auth、通用订阅路径/查询参数、Bearer 令牌、节点密码、UUID 及自定义中转关键词，不在日志、响应或诊断包中回显明文凭据。
- **去端口化单实例与规范数据目录**：
  - 默认将数据与运行态令牌存放在系统用户目录（Windows：`%LOCALAPPDATA%\starline\`；其他平台：`os.UserConfigDir()/starline/`），不再写入可执行文件同级目录。
  - 若可执行文件旁存在 `portable.flag`、设置 `STARLINE_PORTABLE=1` 或传入 `--portable`，可切换至便携模式。
  - SQLite 迁移统一基于 `PRAGMA user_version`，升级旧库前自动生成 `.pre-v<old>.bak` 快照，拒绝高版本库降级打开。
  - 启动单实例互斥锁按用户隔离且不包含端口号，防止双开不同端口冲突。
- **观测、诊断与控制**：
  - `1s` 轮询 `/connections`（热环缓冲 + 分钟级 `activity_buckets` 冷落盘），定期快照 `/proxies` 健康度与切换记录，滚动脱敏 JSONL 日志（支持 SSE 实时尾随）。
  - 零副作用域名路由模拟（严格按 live `/rules` 顺序评估，无法离线求值时诚实降级为 `ambiguous`）。
  - 通用配置不变量体检（DNS 防环路、冷启动 `lazy: false`、坏节点排除过滤及可选隔离策略）。
- **零配置开箱即用**：
  - 无 Profile 文件即可运行，不再在启动时静默盲扫宿主机 `*clash*` 目录；控制器密钥仅从 `STARLINE_MIHOMO_SECRET`、`--secret`、`--clash-config` 或显式 `starline.profile.yaml` 读取。
  - 可复制 [starline.profile.example.yaml](starline.profile.example.yaml) 为 `starline.profile.yaml`（已加入 `.gitignore`）按需配置非敏感偏好。

## 编译与测试

要求：Go 1.25+、Node.js 22+、`pnpm`。

```powershell
# 后端（仓库根目录）
$env:CGO_ENABLED="0"
go test -count=1 ./...
go build -o starline.exe ./cmd/starline

# 前端（web/ 目录）
cd web
pnpm install --frozen-lockfile
pnpm run check
```

Linux / macOS 可使用 `go test -race -count=1 ./...` 运行竞态检测。

## 启动守护进程

```powershell
# 默认启动（含 Windows 系统托盘）
.\starline.exe

# 无托盘后台 / 自动化模式
.\starline.exe serve --no-tray

# 显式指定控制器地址、令牌文件与便携模式
.\starline.exe serve --no-tray --mihomo-url http://127.0.0.1:9097 --proxy-url http://127.0.0.1:7897 --token-file .\run\control.token

# 前端开发联调（显式开启 localhost:5173 CORS）
.\starline.exe serve --no-tray --allow-dev-cors
```

常用参数：`--listen`、`--mihomo-url`、`--proxy-url`、`--profile`、`--db`、`--log-dir`、`--log-level`、`--token-file`、`--portable`、`--allow-dev-cors`、`--web-dist`、`--no-tray`、`--open`。环境变量前缀为 `STARLINE_*`（控制器密钥：`STARLINE_MIHOMO_SECRET`；CLI 令牌：`STARLINE_AUTH_TOKEN` 或 `STARLINE_TOKEN_FILE`）。

## Agent-First CLI

除 `serve` 外，所有子命令均为纯 HTTP 薄客户端（不抢占单例锁、不直开 SQLite），自动从 `STARLINE_AUTH_TOKEN` 或 `--token-file`（默认 `%LOCALAPPDATA%\starline\run\control.token`）读取令牌并附加 `Authorization: Bearer <token>`。

全局参数：`--addr`、`--token-file`、`--json`、`--window`、`--dry-run`、`--yes`、`--timeout`。

退出码：

| 退出码 | 含义 |
| --- | --- |
| `0` | 成功 |
| `1` | 运行时错误 |
| `2` | 参数错误 |
| `3` | 守护进程或上游不可达 |
| `4` | 确认被拒（缺少 `--yes` 或安全保护拦截） |
| `5` | 配置校验失败 |
| `6` | 请求超时 |
| `7` | 鉴权失败（HTTP `401` / `403`） |
| `8` | 资源忙或冲突（HTTP `409` / `423`） |

```powershell
# 观测与诊断
.\starline.exe status --json
.\starline.exe route api.example.com:443 --json
.\starline.exe routing --group Proxy --json
.\starline.exe drops --cliff-only --window 24h
.\starline.exe timeline --limit 50
.\starline.exe active --group Proxy
.\starline.exe logs --level warn --tail 100
.\starline.exe logs -f --source mihomo

# 控制与保活探测
.\starline.exe switch Proxy "Node-A" --yes --close-conns
.\starline.exe unpin Auto-Failover
.\starline.exe delay Proxy --preset gstatic_204
.\starline.exe kill --scope host --value example.com --dry-run
.\starline.exe kill --scope all --yes
.\starline.exe probe --wait 75 --host www.gstatic.com --follow

# 配置校验与模式切换
.\starline.exe validate --json
.\starline.exe config check --json
.\starline.exe config mode rule
.\starline.exe config publish --dry-run
.\starline.exe config publish --yes --skip-fetch
```

## 安全边界与开源声明

- 严禁向仓库提交订阅 URL、token、密码、UUID、私钥、运行日志或数据库文件（CI 已集成 `gitleaks` 扫描）。
- 本项目默认不包含任何个人节点名、机场域名、私有路径或私有脚本。
- 详见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) 了解特权分离、配置管线与 SSRF 防护设计。

## License

Starline 源码以 [MIT License](LICENSE) 发布。外部 `mihomo` 内核遵循其自身的 GPL-3.0 协议，作为独立子进程运行。
