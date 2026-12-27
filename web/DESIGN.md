# Starline Web 设计系统基线（DESIGN.md — 1.0）

克制的天文星图 / 星轨遥测美学（Orbital Telemetry）独立 VPN 桌面工作台。主锚定 **`Linear / Raycast` 精密键盘工作台**（深烟曜石/冷白阶梯、`1px` 细线、`tabular-nums`、`<=180ms`、`Ctrl+K`），借用 Atlassian 语义表面分层与 Windows **Fluent 2** 字体生态（`Segoe UI Variable Text` + `Cascadia Mono`），并在 **1.0** 中升级为克制优雅的**三层光学玻璃材质体系**、**3 套主题预设 + 4 套 AA 安全强调色**、**安全沙箱自定义外观**与**强类型中英双语 i18n**。

**明确禁止混搭**：
- 不混用 Material Design 3 的大面积 `rounded-full` 吨位胶囊 / FAB（全圆角仅保留给状态圆点、强调色预览点与 Switch 滑轨；主控件 `6–8px`、面板 `10–12px`）。
- 不混用 Ant Design 高密度全框表单 / 表格 chrome，不引入营销型渐变 Hero。
- 严禁在大滚动虚拟列表 / 数据表格上堆叠 `backdrop-filter`，避免掉帧与文字发糊。

---

## 1. 单一值源与门禁（Single Source of Truth）

- **唯一允许写裸色值的文件**：[`src/styles/tokens.css`](src/styles/tokens.css)（Primitive → Semantic → Component 三层变量）。
- **Tailwind v4 语义映射与玻璃材质工具类**：[`src/index.css`](src/index.css)（`@theme inline`、`@layer base` 与克制材质工具类）。
- **自动门禁**（`pnpm run lint:tokens`，已集成 `web/scripts/check-contrast.mjs`）：
  - 严禁在 `tokens.css` 之外出现 `#hex`、`rgb()`、`rgba()`、`hsl()`、`oklch()`、`color-mix()`。
  - 严禁任意字号类（如 `text-[11px]`），统一使用 `text-micro` / `text-xs` / `text-sm` / `text-base` / `text-title` / `text-heading` / `text-kpi`。
  - 严禁同一元素混用 `flex` 与 `line-clamp-*`（含 `cn()` / 三元表达式），或 `line-clamp-*` 与 `cjk-truncate`。
  - `[data-theme="dark"]` 与 `[data-theme="light"]` 所有语义 token key **1:1 对称**（含 `--glass-*`、`--prism-*`、`--ambient-*`、`--cta-*`）。
  - 自动执行 `check-contrast.mjs` 验证全部 24 组 `theme × preset × accent` 组合（共 3,258 项检查，含 `#000`/`#fff` 自定义壁纸遮罩与 `--border-control`）。

---

## 2. 1.0 三层光学玻璃材质体系（Three-Layer Optical Glass）

通过 `[data-surface="glass" | "solid"]` 控制，默认开启克制光学玻璃材质；所有 `.starline-glass-*`、`.starline-specular-edge`、`.starline-cta-crystal` 与 `.starline-modal-backdrop` 均定义于 `@layer components` 中（确保 Tailwind `@layer utilities` 正常覆盖）。当用户切换为「经典实色」或系统启用 `@media (prefers-reduced-transparency: reduce)` 时，通过与 `html[data-has-custom-bg="1"]` 等价的选择器优先级自动归零所有环境光、壁纸、光束与遮罩模糊（含 `.starline-modal-backdrop` 与 `.starline-glass-nav-active`）。所有 `backdrop-filter` 严格限制在 **`blur <= 16px`**，且仅作用于 chrome、Hero 焦点卡与浮层，禁止全屏 `filter: blur(...)` 与实色数据卡的 `::after` 眩光线。

| 材质层 | 工具类 | 视觉规格 | 适用范围 |
| --- | --- | --- | --- |
| **Layer 1 · Ambient Mesh**（环境微光底场） | `.starline-ambient-mesh` | 柔和冷星光径向衰减（无全屏 `filter: blur(...)`；`graphite` 预设归零为 `transparent`），支持可选 `--starline-custom-bg` 本地背景图并自动叠加暗/亮可读性遮罩 | 应用主画布背景 |
| **Layer 2 · Glass Overlays**（光学玻璃浮层，`blur <= 16px`） | `.starline-glass-sidebar`<br>`.starline-glass-topbar`<br>`.starline-glass-panel`<br>`.starline-glass-overlay`<br>`.starline-modal-backdrop`<br>`.starline-toast` | • 内置渐变背景下，侧栏、顶栏与首页状态卡直接叠加半透明底色。自定义壁纸下，三者按下列半径模糊。浮层和 Toast 在玻璃模式下保留背景模糊。<br>• Sidebar / Topbar / Toast：`blur(14px) saturate(var(--glass-saturate))`<br>• Hero Panel：`blur(16px) saturate(var(--glass-saturate))` + `--surface-glass` + 顶部 `1px` 光学高光（`.starline-glass-panel::after` / `.starline-glint-strong`）<br>• Overlay：`blur(16px) saturate(var(--glass-saturate))` + `--surface-glass-overlay` + 顶部内高光（`inset 0 1px 0 var(--glass-rim-top)`）<br>• Modal Backdrop：统一模态/抽屉遮罩，在实色/降低透明度模式下清除 `backdrop-filter` | 侧栏、顶栏、首页 Hero 焦点卡、开箱向导、弹窗、抽屉、`Select` 下拉、`CommandPalette`、Toast |
| **Layer 3 · Solid Virtual Data**（实色虚拟数据层） | `.starline-specular-edge`<br>`.starline-glass-card`<br>`.kpi-slab` | 保持实色 `--surface-raised` 确保 **60fps** 流畅滚动与锐利可读性；**不施加** `backdrop-filter` 与 `::after` 眩光线 | 常规 `Panel`、`KpiSlab`、`LogStream`、`RulesPage`、`DataTable`、代理列表 |

配套语义玻璃与分层 Token（暗/亮成对定义于 `tokens.css`）：`--surface-glass`、`--surface-glass-strong`、`--surface-glass-topbar`、`--surface-glass-sidebar`、`--surface-glass-overlay`、`--glass-rim-top`、`--glass-rim-border`、`--border-control`（暗 `rgba(255, 255, 255, 0.35)` / 亮 `rgba(15, 23, 42, 0.48)`，保障控件边框对比度）、`--prism-beam-*`、`--ambient-glow-1`、`--ambient-glow-2` 与 `--p-z-tooltip: 65`（位于抽屉/弹窗 `60` 之上、Toast `70` 之下，供 Tooltip 与 `Select` Portal 复用）。

无障碍与系统偏好护栏：
- `@media (prefers-reduced-transparency: reduce)`：与 `[data-theme][data-preset]` / `html[data-has-custom-bg="1"]` 匹配优先级覆盖所有玻璃、壁纸与光束变量，并禁用 `backdrop-filter` 与光束层。
- `@media (prefers-reduced-motion: reduce)`：压缩动画/过渡至 `0.01ms` 并强制 `scroll-behavior: auto`。
- `@media (forced-colors: active)`：为 `.starline-glass-panel`、`.starline-glass-card`、`.starline-glass-overlay`、`.kpi-cell`、`.seg-thumb`、`[role="switch"]` 恢复 `1px solid ButtonBorder` / `CanvasText` 清晰轮廓。

---

## 3. 色彩阶梯、主题预设与 AA 安全强调色

### 基础暗/亮海拔阶梯

| 语义层 | 暗色（烟熏曜石碳灰） | 亮色（冷雾磨砂纸白） | 用途 |
| --- | --- | --- | --- |
| `--surface-sidebar` | `#0a0b0d` | `#e9eef5` | 最深侧栏导航轨道 |
| `--surface-sunken` | `#0c0e11` | `#e4ebf4` | 凹陷槽、内嵌列表井、分段轨道 |
| `--surface-canvas` | `#0e1013` | `#f0f4f9` | 主工作画布 |
| `--surface-raised` | `#16181d` | `#fbfdff` | 卡片、横幅、面板 |
| `--surface-overlay` | `#1d2026` | `#ffffff` | 弹窗、抽屉、下拉菜单、命令面板 |
| `--surface-selected` | `#202835` | `#dcebff` | 当前选中行 / 导航高亮 |
| `--status-ok-fg` | `#6ee7b7`（薄荷绿） | `#065f46`（深祖母绿） | 在线 / 健康状态（亮色全背景 >= `5.94:1`） |
| `--status-info-fg` | `#7dd3fc`（天青蓝） | `#0369a1`（深天蓝） | 信息状态（与主强调色明确区隔） |

### 3 套主题预设（`[data-preset]`）

| 预设键值 | 名称 | 调性 |
| --- | --- | --- |
| `obsidian`（默认） | 星轨曜石 Obsidian | 无彩度烟熏曜石（`#0a0b0d` / `#0e1013` / `#16181d`），Hero 平衡透明（暗 `0.70`、chrome `0.78–0.88`）+ 克制斜向棱镜光束（`--prism-beam-core: 0.16`） |
| `arctic` | 冰川浅透 Arctic | 通透冷青冰川雾感，更高饱和度与冷青微光玻璃表现 |
| `graphite` | 极简石墨 Graphite | 纯净中性石墨灰阶：所有 `--prism-beam-*` / `--ambient-glow-*` / `--glass-ribbon-*` 归零为 `transparent`，高不透明度实感表面（暗 `0.90–0.94` / 亮 `0.92–0.96`），中性外框对齐 `obsidian` |

### 4 套 AA 安全强调色（`[data-accent]`）

| 强调色键值 | 名称 | 说明 |
| --- | --- | --- |
| `starlight`（默认） | 星光蓝 | 暗色冷银蓝（`#9ec5ff`）/ 亮色高对比钴蓝（`#1d4ed8`），亮色 CTA 渐变 `#2563eb` → `#1d4ed8` → `#1e40af` |
| `teal` | 冰川青 | 清晰青蓝，亮色主强调色 `--p-teal-700`（`#115e59`，hover `--p-teal-800` `#134e4a`），亮色 CTA 渐变 `#0f766e` → `#115e59` |
| `violet` | 星云紫 | 克制柔紫，亮色 CTA 渐变 `#6d28d9` → `#5b21b6` |
| `amber` | 暖琥珀 | 温暖高对比琥珀色，亮色 CTA 渐变 `#b45309` → `#9a3e06` → `#7c3105` |

所有 24 组 `theme × preset × accent` 组合均通过 `web/scripts/check-contrast.mjs`（3,258 项检查，含 `#000`/`#fff` 自定义壁纸遮罩）验证 **WCAG 2.2 AA（>= 4.5:1）**：
- 暗色与亮色 `--text-faint` 经微调后在全部 24 组表面、棱镜高光区与自定义壁纸遮罩上均 >= `4.5:1`，且 `primary > secondary > tertiary > faint` 单调递减。
- 亮色 `--status-ok-fg`（`#065f46`）在所有背景上最低为 `5.94:1`；`--status-warn-fg`（`#9a3e06`）在 `obsidian` `--surface-sunken`（`#e4ebf4`）上为 `5.70:1`。
- 亮色 4 套 `--cta-surface` 渐变**每一个色标**对 `#ffffff` 均 >= `4.5:1`（`starlight` `5.17:1` / `teal` `5.47:1` / `violet` `7.10:1` / `amber` `5.02:1`）。
- 实心主 CTA 基准色（`--accent-primary` / `--text-on-accent`）：暗色 `10.76:1`、亮色 `6.70:1`。
- 主题模式支持 `dark` / `light` / `system`（监听 `prefers-color-scheme`）。
- 最小交互热区：`>= 24×24px`（`Switch` 原语内置 `after:-inset-y-1.5` / `after:-inset-y-1` 透明热区扩展）。

### 排版、圆角与动效
- **字阶**：`text-micro`（`11px`，**仅限** `<kbd>` / 紧凑英文徽章）、`text-xs`（`12px`，**Windows ClearType 下 CJK 标题/表头/副标题与辅助文字最低字号**）、`text-sm`（`13px`）、`text-base`（`14px`）、`text-title`（`15px`）、`text-heading`（`18px`）、`text-kpi`（`26px`, `--fs-kpi`, `tabular-nums`）。
- **CJK 原则**：`.cjk-label` 不加正字距（`letter-spacing: 0`）；CJK 表头/副标题（如 `DataTable`、`KpiSlab`、`Sidebar`、`SegmentedSwitch`、`PanelHeader`）与正文辅助信息严禁低于 `12px`（`text-xs`）；说明段落限宽 `max-w-[68ch]`（`--measure-read`）。
- **圆角**：控件 `6–8px`（`rounded-sm` / `rounded-md`），面板/卡片 `12px`（`rounded-lg` / `rounded-xl`）。
- **动效**：瞬时 `80ms` / 快速 `140ms` / 常规 `180ms`，尊重 `prefers-reduced-motion: reduce`（含 `scroll-behavior: auto`）。

---

## 4. 自定义 CSS 与本地素材安全护栏

设置页「外观与个性定制」内置可折叠高级样式与素材工作室，前后端协同实施严格沙箱：

- **自定义 CSS（`/api/theme/custom.css`）**：
  - 体积上限 **256 KiB**；写入/删除需鉴权 + CSRF。
  - 后端严格拦截远程 `@import`（`http://`/`https://`/`//`）、`javascript:`、`expression(`、`behavior:`、`-moz-binding`、`<script`。
  - 响应必带 `Cache-Control: no-store` 与 `X-Content-Type-Options: nosniff`。
  - 前端提供 Token 覆写示例模板、局部脏态保存/清空，保存后自动递增 `<link id="starline-custom-css">` query 版本号热更新。
- **本地素材库（`/api/theme/assets/*`）**：
  - 体积上限 **4 MiB**，仅放行白名单扩展名 `.png` / `.jpg` / `.jpeg` / `.webp` / `.svg`，并执行魔数嗅探与文件名清洗（`[a-zA-Z0-9._-]`，严防 `..` / `/` / `\` / 隐藏文件）。
  - `.svg` 严禁 `<script`、`onload`、`onerror`、`javascript:`，且响应强制携带 `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; sandbox` 与 `X-Content-Type-Options: nosniff`。
- **安全模式逃生口**：在 URL 附加 `?safe-theme=1` 可立即绕过自定义 CSS 与背景图并显示恢复提示条；卡片内同步提供一键「重置默认外观」。

---

## 5. 强类型中英双语 i18n 契约

- 零运行时第三方依赖，位于 `web/src/i18n/{zh-CN.ts,en-US.ts,index.ts}`。
- `zh-CN.ts` 定义扁平语义键字典（覆盖 `nav.*`、`topbar.*`、`common.*`、`home.*`、`proxies.*`、`profiles.*`、`diag.*`、`connections.*`、`rules.*`、`logs.*`、`settings.*`、`appearance.*`、`wizard.*`、`cmd.*`、`toast.*`）。
- `en-US.ts` 通过 `satisfies Record<TranslationKey, string>`（`TranslationKey = keyof typeof zhCN`）强制**编译期零漏翻键**。
- `I18nProvider` 挂载于 `App.tsx`，`useI18n()` 导出 `{ locale, setLocale, t }`（支持 `{param}` 占位插值），切换语言即时更新 `<html lang>` 并持久化至本地偏好。

---

## 6. 全链路品牌与图标体系

[starline.svg](public/starline.svg) 定义四角星、单条弧线和右上星点。浏览器和应用内直接使用该文件，Windows 图标沿用相同轮廓并增加深色圆角底板。

| 资产 / 组件 | 规格与生成方式 | 用途 |
| --- | --- | --- |
| `assets/starline-icon-512.png` | 512×512 透明底圆角图标 | README 与文档 |
| `assets/starline.ico` | 9 尺寸复合图标（`256/128/64/48/40/32/24/20/16` 像素） | Windows 可执行文件、任务栏、安装器与快捷方式 |
| `internal/winapp/assets/tray_{online,offline,warn}.png` | 32×32 HiDPI **三态**托盘图标（深曜石衬底适配深/浅任务栏：薄荷绿在线 / 冷静灰离线 / 琥珀金告警） | Windows 系统托盘状态指示 |
| `scripts/build-icons.py` | resvg 渲染 SVG，Pillow 缩放与封装 | 统一产出 512px PNG、多尺寸 `.ico` 与三态托盘 PNG |
| `web/src/components/ui/StarlineArtwork.tsx` | 纯 `currentColor` / CSS Token 矢量组件（零裸色） | `StarlineMark`（品牌标）、`HeroOrbitMotif`（首页背景星轨微光）、`EmptyStateGlyph`（`standby` / `profiles` / `proxies` / `calm` 44×44 空态玻璃徽章） |

---

## 7. `Operate / Read / Decide` 与 5 页信息架构

| 表面类型 | 典型界面 | 策略 |
| --- | --- | --- |
| `Operate` | 顶栏、线路切换、实时连接、日志、规则筛选 | 紧凑行高（`30–36px`）、实色高性能渲染、去 card-in-card、`tabular-nums`、单焦环、Zero-CLS 加载 |
| `Read` | 设置说明、使用指南、诊断详情 | 单列 `max-w-[68ch]` 阅读测度、清晰标题色阶 |
| `Decide` | 首页 Hero、开箱向导、端口冲突/TUN 确认 | 每屏唯一实心主 CTA（`Button variant="solid"`）、明确后果提示与防误丢拦截 |

顶级 5 页（`proMode` 解锁可折叠专业视图 `/routing`、`/rules`）：
1. **首页 (`/`)**：`.starline-glass-panel` Hero 状态卡（在线 / 未启动 / 端口自动避让 / 需恢复；避让态去重副标题）、TUN 快捷开关、常用线路快切（优先展示已测速与收藏置顶节点，隐藏默认 `Selector` 标签）与 3 格核心 KPI。
2. **线路 (`/proxies`)**：策略组与节点切换、单节点快捷测速、收藏星标置顶与「仅看收藏」筛选。
3. **订阅 (`/profiles`)**：多源 Profile（配额与到期解析、跳过脚本警告）、显式导入 Clash 对话框、覆写抽屉（`balanced | long_conn`、过滤芯片、Typed Patch 与 `prepend_rules` 置顶规则增删、脏态拦截）。
4. **诊断 (`/diagnostics`)**：收纳 `断连诊断`（零异常用 `EmptyStateGlyph variant="calm"`）/ `实时连接`（一键添加直连/走代理/屏蔽快捷规则）/ `规则与模拟` / `日志`（原 `/connections`、`/rules`、`/logs` 保留重定向）。
5. **设置 (`/settings`)**：5 个 WAI-ARIA 可访问标签页（`appearance` 外观、`kernel-ports` 内核与端口、`service-tun` 特权服务与 TUN、`detection` 检测阈值、`assets` 组件与数据），支持 URL `#hash` 同步与 `ArrowLeft`/`ArrowRight`/`Home`/`End` 键盘切换与焦点跟踪，涵盖语言、深浅色、材质、3 预设、4 强调色、自定义 CSS & 本地素材、自动化策略与高级外链。

---

## 8. 组件契约与 Adoption 状态表

- **`Button`**：`variant="solid"` 仅限每屏唯一 `Decide` 主 CTA（`:not(:disabled)` 下应用水晶渐变）；扁平中性灰禁用态；Zero-CLS `loading`（原内容 `invisible` + 居中 `Loader2`）。
- **`Select`**：统一基于 `@radix-ui/react-select`（空值哨兵映射、`z-tooltip` Portal），零原生 `<select>`。
- **`Switch`**：统一基于 `@radix-ui/react-switch` 的精密拨动开关原语（全圆角仅用于滑轨与圆点；内置 `after:-inset-y-1.5` / `after:-inset-y-1` 确保 `>= 24px` 热区；未选中轨道使用 `--border-control`；`forced-colors: active` 下保留轮廓）。
- **`SettingRow`**：统一的设置项行原语，规范标题、说明（`>= 12px`）、控制区换行与分隔线密度。
- **`PanelHeader`**：`subtitle` 固定使用 `text-xs`（`12px`）以保障 Windows ClearType 下 CJK 锐度。
- **`Toaster`**：全局启用 `closeButton`，持久错误附关闭与重试 `action`。
- **保存模型**：即时生效开关（外观/语言/系统代理/模式/TUN）与局部脏态表单（`DetectionCard`、`OverridesDrawer`、自定义 CSS 编辑器）明确区分，无全局悬浮保存条。
- **单一 `Tooltip.Provider`**：仅挂载于 `App.tsx` 根节点。
- **导出收敛**：未引用的 `BentoGrid.tsx` 与 `ConfigDiffDrawer.tsx`（及死组件 `OnboardingCard.tsx`）已移除。

| 模块 / 能力 | 状态 | 说明 |
| --- | --- | --- |
| 三层 Token + 暗/亮 1:1 对称门禁 | 已采纳 | `tokens.css` + `lint:tokens`（含 `--glass-*`/`--prism-*`/`--ambient-*`/`--cta-*`） |
| 光学三层玻璃材质 + 降低透明度/高对比退化 | 1.0 落地 | `@layer components`、`blur <= 16px`、零全屏 blur、`.starline-modal-backdrop`、`prefers-reduced-transparency` / `forced-colors` 兜底 |
| 3 预设主题 + 4 AA 强调色 + 跟随系统 | 1.0 落地 | `check-contrast.mjs` 自动化校验 24 组 `theme × preset × accent`（3,258 项检查，含 `#000`/`#fff` 自定义壁纸遮罩） |
| `Switch` / `SettingRow` 原语 & `12px` CJK 底线 | 1.0 落地 | `Switch` `>= 24px` 热区 / `--border-control` / `PanelHeader` 等 CJK 标签 `text-xs` |
| 自定义 CSS & 本地素材沙箱 + `?safe-theme=1` | 1.0 落地 | 256 KiB CSS 拦截（含 `url()`/`image-set()`）/ 4 MiB 素材 / `encoding/xml` SVG 白名单 & CSP sandbox |
| 强类型中英双语 i18n | 1.0 落地 | `satisfies` 零漏翻键 + `<html lang>` 同步 |
| 全链路品牌与三态 HiDPI 托盘图标 | 1.0 落地 | `build-icons.py` + `.ico` + `StarlineArtwork.tsx` |
| 节点收藏置顶 & 一键快捷分流规则 | 1.0 落地 | `ProxiesPage` / `HomePage` / `ConnectionsPage` / `OverridesDrawer` |
| `Select` 原语 + 清零原生 `<select>` + 单焦环 | 已采纳 | `@radix-ui/react-select` + `z-tooltip: 65` + `@layer base` `:focus-visible` |
| `Sidebar` 拖拽调宽 / `popover` 原语 | 明确延后 | 保持轻量，暂不引入额外原语 |
