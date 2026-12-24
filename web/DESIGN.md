# Starline Web 设计系统基线（DESIGN.md）

克制的天文星图 / 星轨遥测美学（Orbital Telemetry）独立 VPN 桌面工作台。主锚定 **`Linear / Raycast` 精密键盘工作台**（深靛/冷白阶梯、`1px` 细线、`tabular-nums`、`<=180ms`、`Ctrl+K`），借用 Atlassian 语义表面分层与 Windows **Fluent 2** 字体生态（`Segoe UI Variable Text` + `Cascadia Mono`）。

**明确禁止混搭**：
- 不混用 Material Design 3 的大面积 `rounded-full` 吨位胶囊 / FAB（全圆角仅保留给状态圆点与 Switch 滑轨；主控件 `6–8px`、面板 `10–12px`）。
- 不混用 Ant Design 高密度全框表单 / 表格 chrome，不引入营销型渐变 Hero。

## 1. 单一值源与门禁（Single Source of Truth）

- **唯一允许写裸色值的文件**：[`src/styles/tokens.css`](src/styles/tokens.css)（Primitive → Semantic → Component 三层变量）。
- **Tailwind v4 语义映射**：[`src/index.css`](src/index.css)（`@theme inline`）。
- **自动门禁**（`pnpm run lint:tokens`）：
  - 严禁在 `tokens.css` 之外出现 `#hex`、`rgb()`、`rgba()`、`hsl()`、`oklch()`、`color-mix()`。
  - 严禁任意字号类（如 `text-[11px]`），统一使用 `text-micro` / `text-xs` / `text-sm` / `text-base` / `text-title` / `text-heading` / `text-kpi`。
  - 严禁同一元素混用 `flex` 与 `line-clamp-*`，或 `line-clamp-*` 与 `cjk-truncate`。
  - `[data-theme="dark"]` 与 `[data-theme="light"]` 所有语义 token key 1:1 对称。

## 2. 色彩阶梯、对比度与星轨角色

| 语义层 | 暗色（深邃夜空靛黑） | 亮色（晨光纸感微冷白） | 用途 |
| --- | --- | --- | --- |
| `--surface-sidebar` | `#0a0d14` | `#e9eef5` | 最深侧栏导航轨道 |
| `--surface-sunken` | `#0e121c` | `#e5ebf3` | 凹陷槽、内嵌列表井、分段轨道 |
| `--surface-canvas` | `#121724` | `#f1f5fa` | 主工作画布 |
| `--surface-raised` | `#171d2c` | `#f9fbfe` | 卡片、横幅、面板 |
| `--surface-overlay` | `#1d2538` | `#ffffff` | 弹窗、抽屉、下拉菜单、命令面板 |
| `--surface-selected` | `#1f3357` | `#e1ecff` | 当前选中行 / 导航高亮 |
| `--accent-primary` | `#9ec5ff`（星光冷银蓝） | `#1d4ed8`（高对比钴蓝） | 主操作、焦点环、星轨高亮 |
| `--status-info-fg` | `#7dd3fc`（天青蓝） | `#0369a1`（深天蓝） | 信息状态（与主强调色明确区隔） |

**WCAG 2.2 AA 对比度底线**：
- 暗色 `--text-faint`（`#90a4c2`）在 `--surface-selected`（`#1f3357`）上为 `4.96:1`（`>= 4.8:1`），且 `primary > secondary > tertiary > faint` 单调递减。
- 亮色 `--status-warn-fg`（`#9a3e06`）在 `--surface-sunken`（`#e5ebf3`）上为 `5.71:1`（`>= 4.5:1`）。
- 实心主 CTA（`--accent-primary` / `--text-on-accent`）：暗色 `10.58:1`、亮色 `6.70:1`。
- 最小交互热区：`>= 24×24px`（Switch、HelpTip、`…` 展开按钮均保证完整可点击热区）。

**排版、圆角与动效**：
- **字阶**：`text-micro` (`11px`，仅限 `<kbd>` / 徽章)、`text-xs` (`12px`，常规按钮与元数据)、`text-sm` (`13px`)、`text-base` (`14px`)、`text-title` (`15px`)、`text-heading` (`18px`)、`text-kpi` (`24px`, `tabular-nums`)。
- **CJK 原则**：`.cjk-label` 不加正字距（`letter-spacing: 0`），靠字重（500/600）与色阶建立层级；阅读说明段落限宽 `max-w-[68ch]`（`--measure-read`），不挤压表单容器。
- **圆角**：控件 `6–8px`（`rounded-sm` / `rounded-md`），面板/卡片 `12px`（`rounded-lg` / `rounded-xl`），全圆角仅限状态点与 Switch 滑轨。
- **动效**：瞬时 `80ms` / 快速 `140ms` / 常规 `180ms`，尊重 `prefers-reduced-motion: reduce`。

**装饰克制原则**：
- 品牌标志 `StarlineMark`：一颗主星 + 一条不断裂的优雅星轨弧线。
- 仅在 `首页` 英雄状态卡背景角落使用极淡 SVG 星轨弧线与微光信标点缀（`pointer-events-none`）。

## 3. `Operate / Read / Decide` 表面分层

| 表面类型 | 典型界面 | 视觉与交互策略 |
| --- | --- | --- |
| `Operate` | 顶栏、线路切换、实时连接、日志、规则筛选 | 紧凑行高（`h-8` / `30–36px`）、去 card-in-card（内嵌井用无边框 `bg-sunken`）、`tabular-nums` 右对齐、单焦点环、Zero-CLS 加载 |
| `Read` | 设置说明、使用指南、诊断详情 | 单列排布、说明 `<p>` 限宽 `max-w-[68ch]`、宽松行高与清楚的标题色阶，不套双侧栏 |
| `Decide` | 首页状态 Hero、开箱向导、端口冲突/TUN 确认 | 每屏唯一实心主 CTA（`Button variant="solid"`）、明确后果提示与关闭/放弃拦截 |

## 4. 5 页独立 VPN 信息架构（P2-B + 自动策略实态）

侧栏仅保留顶级 5 页（行高 `32px`，启用 `proMode` 后在可折叠「专业视图」分组解锁 `/routing`、`/rules`）：
1. **首页 (`/`)**：Hero 状态卡（在线 / 未启动 / 端口自动避让 `port_auto_shifted` / 需恢复）+ TUN 快捷开关（P2-B 已上线）+ 常用线路快切（跳 `/proxies?group=`）+ 3 格核心 KPI（系统代理归属顶栏，首页不重复）。
2. **线路 (`/proxies`)**：策略组与节点切换、批量测速；支持 URL `?group=` 自动定位展开。
3. **订阅 (`/profiles`)**：多源 Profile 卡片（`remote` / `local` / `clash_import`、配额与到期时间、跳过脚本警告）、显式「从 Clash Verge 导入」对话框、覆写配置抽屉（预设 `balanced | long_conn`、过滤芯片、Typed Patch、脏态关闭拦截）。
4. **诊断 (`/diagnostics`)**：顶部紧凑 Tab 收纳 `断连诊断` / `实时连接` / `规则与模拟` / `日志`。原 `/connections`、`/rules`、`/logs` 保留重定向。
5. **设置 (`/settings`)**：单列 + 顶部轻锚点导航，涵盖：内核与本地代理端口（支持端口切换/自动避让与可用备份回滚）、服务与 TUN（`/api/settings/automation` 与 `ServiceTunCard` 签名校验/回环豁免人话文案）、断连检测阈值、本地历史数据与 Geo 资产、主题（暗色 / 亮色 / 跟随系统）与密度、使用指南与高级外链（`Zashboard`）。

**顶栏常驻日常控件**：系统代理总开关（联动 `/api/sysproxy`，支持 `关 / 开 / 其他代理` 三态，收紧为 `rounded-md` 圆角矩形）+ 模式切换（规则 / 全局 / 直连）+ 命令面板（`Ctrl+K`，覆盖当前全部主导航与专业视图）。

## 5. 组件契约与保存模型

- **`Button`**：`variant="solid"` 严格限用于每屏唯一 `Decide` 主 CTA；`primary` 软蓝描边用于卡片内/次主操作；禁用态采用扁平中性灰底 + `text-faint` + `cursor-not-allowed`；`loading` 使用相对容器 + 原内容 `invisible` + 绝对居中 `Loader2`（0px 宽度抖动）。
- **`Select`**：统一基于 `@radix-ui/react-select`（内部处理空字符串 `""` 哨兵映射，Portal 层级 `z-toast` 确保不被 Dialog/Drawer 遮挡），全面替代原生 `<select>`。
- **`Toaster`**：全局启用 `closeButton`，持久错误（`duration: Infinity`）均附关闭与可重试 `action`。
- **保存模型**：明确区分**即时生效开关**（外观/系统代理/模式/TUN）与**需保存草稿表单**（`DetectionCard`、`OverridesDrawer` 均采用局部「`N 项未保存更改 · 保存 / 放弃`」条；`OverridesDrawer` 含关闭拦截防误丢）。全局不设混淆作用域的悬浮保存条。
- **单一 `Tooltip.Provider`**：仅在 `App.tsx` 根节点挂载一次，子组件不得重复嵌套。

## 6. 故障信任感与人话文案

- 异常退出残留系统代理：顶部横幅提示并提供「一键恢复网络」。
- `mixed-port` 占用：明确说明冲突端口，弹窗确认后切换端口或并行试用，并同步系统代理。
- 导入含自动化脚本：非阻断警告列出已跳过脚本名，不静默丢弃。
- 配置校验失败回滚：提示已回滚至可用备份，技术细节折叠在「详情」。
- 主界面避免暴露底层工程词：`PackageFamilyName` → 应用包名、`CheckNetIsolation` → 回环豁免、`Mixed 端口` → 本地代理端口、`ETag` → 自动检查更新、`SQLite` → 本地历史数据。

## 7. Adoption 状态表

| 模块 / 能力 | 状态 | 说明 |
| --- | --- | --- |
| 三层 Token + 暗/亮对称门禁 | 已采纳 | `tokens.css` + `lint:tokens` 强制执行 |
| AA 对比度修复 + `info` 与 `accent` 区隔 | Wave 1/3 落地 | 暗 `text-faint` / 亮 `warn` 达标，亮色 `raised`/`overlay` 拉开海拔 |
| `Select` 原语 + 清零原生 `<select>` | Wave 2 落地 | `components/ui/Select.tsx`（含空值哨兵与 `z-toast`） |
| `Button` `solid` / Zero-CLS `loading` / 扁平禁用 | Wave 1/3 落地 | `components/ui/Button.tsx` |
| 跟随系统主题 (`system`) | Wave 2 落地 | `lib/preferences.ts` 监听 `prefers-color-scheme` |
| 壳层去噪（Topbar 圆角收紧 / 侧栏 `h-8` / `CommandPalette` 单焦环） | Wave 1/3 落地 | `Topbar.tsx` / `Sidebar.tsx` / `CommandPalette.tsx` |
| 局部保存模型与防丢草稿拦截 | Wave 2 落地 | `DetectionCard` / `OverridesDrawer` |
| `Sidebar` 拖拽调宽 / `dropdown-menu` / `popover` | 明确延后 | `Ctrl+B` 已满足宽屏需求，暂不引入额外原语 |
