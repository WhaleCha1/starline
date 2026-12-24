# Starline Web 设计系统基线（DESIGN.md）

克制的天文星图 / 星轨遥测美学（Orbital Telemetry）独立 VPN 工作台。拒绝廉价霓虹与满屏粒子，依靠深邃夜空靛黑分层画布（暗色）/ 晨光纸感微冷白分层（亮色）、极细 `1px` 星轨边框、`tabular-nums` 等宽遥测数字与柔和星光蓝信标建立清晰的视觉层级。

## 1. 单一值源（Single Source of Truth）

- **唯一允许写裸色值的文件**：[`src/styles/tokens.css`](src/styles/tokens.css)（Primitive → Semantic → Component 三层变量）。
- **Tailwind v4 语义映射**：[`src/index.css`](src/index.css)（`@theme inline`）。
- **自动门禁**（`pnpm run lint:tokens`）：
  - 严禁在 `tokens.css` 之外出现 `#hex`、`rgb()`、`rgba()`、`hsl()`、`oklch()`、`color-mix()`。
  - 严禁任意字号类（如 `text-[11px]`），统一使用 `text-micro` / `text-xs` / `text-sm` / `text-base` / `text-title` / `text-kpi`。
  - 严禁同一元素混用 `flex` 与 `line-clamp-*`，或 `line-clamp-*` 与 `cjk-truncate`。
  - `[data-theme="dark"]` 与 `[data-theme="light"]` 所有语义 token key 1:1 对称。

## 2. 色彩与星轨视觉角色

| 语义层 | 暗色（深邃夜空靛黑） | 亮色（晨光纸感微冷白） | 用途 |
| --- | --- | --- | --- |
| `--surface-sidebar` | `#0b0e16` | `#eef2f7` | 最深侧栏导航轨道 |
| `--surface-sunken` | `#0e121c` | `#e8edf5` | 凹陷槽、代码区、分段轨道 |
| `--surface-canvas` | `#121724` | `#f4f7fb` | 主工作画布 |
| `--surface-raised` | `#171d2c` | `#ffffff` | 卡片、横幅、面板 |
| `--surface-overlay` | `#1d2538` | `#ffffff` | 弹窗、抽屉、命令面板 |
| `--accent-primary` | `#9ec5ff`（星光冷银蓝） | `#1d4ed8`（高对比钴蓝） | 主操作、焦点环、星轨高亮 |
| `--accent-orbit-line` | 极淡星光弧线 | 极淡钴蓝弧线 | 仅用于首页英雄卡与品牌标志装饰 |

**装饰克制原则**：
- 品牌标志 `StarlineMark`：一颗主星 + 一条不断裂的优雅星轨弧线。
- 仅在 `首页` 英雄状态卡背景角落使用极淡 SVG 星轨弧线与 CSS 驱动的微光信标点缀（`pointer-events-none`），不影响任何文字可读性与对比度。

## 3. 5 页独立 VPN 信息架构（P2-A）

侧栏仅保留顶级 5 页：
1. **首页 (`/`)**：Hero 状态卡（在线 / 未启动 / 端口冲突 / 需恢复）+ 常用线路快切 + 今日稳定性摘要 + 快捷入口（P2-A 隐藏首页 TUN 开关）。
2. **线路 (`/proxies`)**：策略组与节点切换、批量测速。
3. **订阅 (`/profiles`)**：多源 Profile 卡片（`remote` / `local` / `clash_import`、配额进度条、到期时间、JS 拦截警告）、显式「从 Clash Verge 导入」对话框（无后台盲扫）、覆写配置抽屉（预设 `balanced | long_conn`、过滤芯片、Typed Patch、原始 YAML 默认折叠）。
4. **诊断 (`/diagnostics`)**：顶部紧凑 Tab 收纳 4 个排障视图：`断连诊断` / `实时连接` / `规则与模拟` / `日志`。原 `/connections`、`/rules`、`/logs` 保留重定向；`/routing` 保留深链访问。
5. **设置 (`/settings`)**：内核状态/启停/重启/端口切换/Geo 资产同步、配置回滚、导出脱敏诊断包、异常中断阈值覆写、主题与密度、使用指南与高级外链（`Zashboard` 移入此处及 `Ctrl+K`）。

**顶栏常驻日常控件**：系统代理总开关（联动 `/api/sysproxy`）+ 模式切换（规则 / 全局 / 直连）+ 命令面板（`Ctrl+K`）。

## 4. 故障信任感与人话文案

- 异常退出残留系统代理：顶部横幅提示并提供「一键恢复网络」。
- `mixed-port` 占用：明确说明冲突端口，仅在用户弹窗确认后切换端口并同步系统代理。
- 导入含 JS 脚本：非阻断警告列出已拦截脚本名，不静默丢弃。
- 配置校验失败回滚：明确提示已回滚至最近可用版本，技术细节折叠在「详情」。
