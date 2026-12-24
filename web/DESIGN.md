# starline Web 设计系统基线（DESIGN.md）

安静、克制、高密度的网络观测工作台。视觉结构依靠表面明度层级与 4px 间距节奏建立，而非堆叠边框或刺眼高饱和色块。所有页面共享同一套布局轨道与 `src/components/ui/` 原语，暗色与亮色双主题 1:1 token 对齐。

## 1. 单一值源（Single Source of Truth）

- **唯一允许写裸色值的文件**：[`src/styles/tokens.css`](src/styles/tokens.css)（含 Primitive → Semantic → Component 三层变量）。
- **Tailwind v4 语义映射**：[`src/index.css`](src/index.css)（`@theme inline`）。
- **禁止项**（由 `pnpm run lint:tokens` 自动门禁校验）：
  - 严禁在 `tokens.css` 之外出现 `#hex`、`rgb()`、`rgba()`、`hsl()`、`oklch()`、`color-mix()`。
  - 严禁任意字号类（如 `text-[11px]`），统一使用语义字号类。
  - 严禁同一元素同时使用 `flex` / `inline-flex` 与 `line-clamp-*`，或同时使用 `line-clamp-*` 与 `cjk-truncate`。
  - 暗色（`[data-theme="dark"]`）与亮色（`[data-theme="light"]`）的所有语义 token key 必须 1:1 对称。

## 2. 布局语法与水平轨道

- **统一水平轨道 `PageShell`**：`max-w-[var(--layout-content-max)]`（`1480px`）+ `mx-auto w-full min-w-0` + 默认 `px-3 sm:px-5`。
  - `Topbar`、`main` 内容区、`footer` 必须共用同一 `PageShell` 轨道，确保左右边缘逐像素对齐。
  - **滚动条对齐提示**：若 `Topbar` 位于 `main` 滚动容器外部，垂直滚动条出现会导致 `main` 可用宽度收缩约 8px。建议将 sticky `Topbar` 置于滚动容器内，或与 `main` 对齐 `scrollbar-gutter: stable`。
- **4px 间距节奏**：组件内部 `gap-1.5` / `gap-2` / `gap-3`（6–12px），同级模块与卡片网格 `gap-4`（16px），跨语义区块 `space-y-4` 或 `PageSection`。
- **最大 1 层嵌套边框原则**：
  - 卡片使用 `Panel`（1 层 `border-line`）。
  - `Panel` 内部通过表面色差（`bg-sunken`）、留白与单边分隔线（`border-t` / `border-b` / `divide-y`）组织子项，禁止 card-in-card 双重描边。
  - 复合输入控件只保留 1 个外边框和 1 个 `:focus-visible` 焦点环。

## 3. 容器与等高网格规则

- **`Panel` / `PanelHeader`**（[`src/components/ui/Panel.tsx`](src/components/ui/Panel.tsx)）：
  - 默认 `h-full flex flex-col min-w-0 rounded-xl border`，确保并排放置时底边对齐。
  - `padding` 三档：`none`（表格/自定义内边距）、`sm`（`p-3 sm:p-4`，紧凑诊断卡片）、`md`（`p-4 sm:p-5`，默认主卡片）。
  - `surface` 三档：`raised`（默认 `bg-raised border-line shadow-card`）、`sunken`（次级凹陷区）、`overlay`（浮层）。
  - `PanelHeader` 统一提供 `icon`、`title`、`subtitle`、`meta`、`actions` 插槽，配合 `bordered` / `padded` 适配 `padding="none"` 的表格面板。
- **等高 Bento 与对齐**：
  - 使用 `BentoGrid`（`grid items-stretch gap-4 min-w-0`），内置 `columns="1|2|3|4|hero-split"`（`hero-split` 为 `lg:grid-cols-[minmax(0,1.45fr)_minmax(0,1fr)]`）。
  - 右侧 2×2 快捷入口使用 `grid h-full grid-cols-2 grid-rows-2 gap-4` 包裹 `ShortcutCard`，使左右两列底边严格齐平。
  - 多行列表（如策略组速览）优先使用显式 CSS Grid 列轨道（或 CSS `subgrid`）对齐状态点、名称、类型 `Badge`、延迟与操作箭头，而非靠 `justify-between` 随意分散。
  - 宽度敏感的局部卡片使用 `@container` 响应自身容器宽度，而非仅依赖全局视口断点。

## 4. `Button` 权重体系（[`src/components/ui/Button.tsx`](src/components/ui/Button.tsx)）

使用 `class-variance-authority`（`cva`）统一管理，默认 `type="button"`，统一 focus ring 与 disabled 态：

| `variant` | 视觉角色 | Token 组合 | 使用场景 |
| --- | --- | --- | --- |
| `primary` | 克制的 indigo 强调（**禁止**刺眼纯白实心块抢走状态横幅焦点） | `bg-accent-soft text-accent border-accent-border` | 页面主操作（如一键检测、应用切换） |
| `secondary` | 标准次级操作 | `bg-sunken text-text-2 border-line` | 工具按钮、复制命令、刷新 |
| `ghost` | 轻量化内联操作 | `bg-transparent text-text-2 border-transparent` | 表格行操作、工具栏图标按钮 |
| `danger` | 破坏性/高风险操作 | `bg-err-soft text-err border-err-border` | 断开连接、删除、回滚 |

尺寸档位：`xs`（`h-6 text-micro`）、`sm`（`h-8 text-xs`，默认）、`md`（`h-9 text-xs`）。

## 5. `Badge` 语义变体与 `StatusBanner`

- **`Badge`**（[`src/components/ui/Badge.tsx`](src/components/ui/Badge.tsx)）：支持 `tone: neutral | accent | ok | warn | err | drift | info`，`size: xs | sm`，可选 `dot`（色盲友好辅助点）与 `mono`（`tabular-nums` 等宽）。
- **`StatusBanner`**（[`src/components/ui/StatusBanner.tsx`](src/components/ui/StatusBanner.tsx)）：支持 `tone: ok | warn | err | offline | info`、`title`、`badge`、`summary`、`reasons`（可点击跳转到具体排障页的原因胶囊，替代模糊的“存在需关注项”）与 `actions`、`children`（内联检测结果条）。
- **`ShortcutCard`**（[`src/components/ui/BentoGrid.tsx`](src/components/ui/BentoGrid.tsx)）：去除冗余的“打开 →”文案，采用右上角悬停微动 `ArrowUpRight`、图标块、标题与 `line-clamp-2` 简述，可选 `badge`。

## 6. 字体比例与暗/亮主题规则

字号令牌定义于 `src/styles/tokens.css`，动态数字必须开启 `tabular-nums`，中英混排禁用 `uppercase` 与过度字距：

| Token Class | 字号 | 用途 |
| --- | --- | --- |
| `text-micro` | `11px` | `<kbd>`、微标签、`Badge xs`、紧凑时间/计数辅助 |
| `text-xs` | `12px` | 次级说明、表格正文、`Button sm/md` |
| `text-sm` | `13px` | 卡片标题（`PanelHeader`）、`ShortcutCard` 标题 |
| `text-base` | `14px` | 基准正文、主横幅标题（`StatusBanner`） |
| `text-title` | `15px` | 顶栏页面标题（`Topbar`） |
| `text-kpi` | `24px` | `KpiSlab` 主数值（`font-mono tabular-nums`） |

**双主题明度反转**：
- **暗色（默认）**：依靠明度阶梯区分层级（`sidebar` < `sunken` < `canvas` < `raised` < `overlay`），边框采用极细低不透明度 hairline。
- **亮色**：`raised` / `overlay` 亮于 `canvas`，`sidebar` 与 `sunken` 略微沉降，辅以极轻垂直阴影。

## 7. 工具函数约定（`src/lib/format.ts`）

- **`cn(...)`**：基于 `clsx` + `extendTailwindMerge`，已将 `text-micro` / `text-title` / `text-kpi` 注册为 `font-size` class group，避免覆盖 `text-*` 颜色类。
- **`formatBytes(bytes)`**：保持 `1024` 二进制换算基数，并在数值 `>= 1000`（或四舍五入达 `1000`）时提前进位（如 `1015 MB` 显示为 `0.99 GB`），避免四位数旧单位与新单位并列。

## 8. 采用状态

| 范围 | 状态 |
| --- | --- |
| `src/styles/tokens.css` & `src/index.css` | 已就绪（暗/亮 1:1 对称） |
| `src/components/ui/` 核心原语与 `Topbar` | 已就绪 |
| `src/App.tsx`、首页与核心业务页 | 迁移中（`@ds-home-core`） |
| 诊断与工具页（Connections/Diagnostics/Logs/Config/Settings/Guide） | 迁移中（`@ds-diag-util`） |
