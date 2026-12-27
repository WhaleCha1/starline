# 让 Agent 安装和维护星轨

给 Agent 项目地址，再说清目标即可。例如

> 请从 https://github.com/WhaleCha1/starline 安装或复用星轨，导入我指定的配置，检查 Claude 走哪条线路。保留其他代理和系统设置，告诉我哪些已经验证。

仓库提供软件和操作说明。可用节点来自用户授权的本地配置或订阅。已有实例可直接巡检，无需安装额外插件。

## 1. 复用或安装

先查正在运行的 starline.exe、用户指定目录及配套 starlinectl.exe。核对环境变量是否改写了控制地址、凭证或数据目录。多份实例无法区分时再询问。已有安装跳到第 2 步。

新装 Windows x64 便携版时，从官方仓库检出用户信任的版本，核对来源与提交，阅读脚本。在干净的仓库根目录执行。目标须为不存在的本地目录，父目录须已存在。无需管理员权限。

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'StarlinePortable'
pwsh -NoProfile -File .\scripts\Install-StarlinePortable.ps1 -Destination $dir -FromSource
```

源码安装需要 PowerShell 7、Go（见 go.mod）、Node 24 及 web/package.json 指定的 pnpm。脚本按锁文件安装依赖、检查前端、构建便携包，从 MetaCubeX 官方 GitHub 获取兼容内核并校验发布的 SHA-256。构建进度走 stderr。检查退出码和 stdout 中的 JSON。

- 若稳定版已包含所需命令，省略 `-FromSource` 即可使用 GitHub 最新稳定版，支持 Windows PowerShell 5.1。缺发布包、摘要或校验失败时停止。
- 离线可分别传 `-StarlineZip` 与 `-StarlineSha256`、`-MihomoZip` 与 `-MihomoSha256`。校验值须来自可信发布记录或自己控制的构建。
- 安装只准备目录，确认 `ok=true` 后再启动。不要直接执行未审阅的网络脚本。

## 2. 判断从哪一步继续

以下示例的 `$dir` 是已核对的便携目录。仅在尚未运行且用户授权启动时执行 Start-Process。安装版按原有方式启动。

```powershell
$ctl = Join-Path $dir 'starlinectl.exe'
& $ctl --version
& $ctl doctor --help
& $ctl profile migration --help
Start-Process -FilePath (Join-Path $dir 'starline.exe') -WorkingDirectory $dir -ArgumentList '--portable','--silent' -WindowStyle Hidden
& $ctl doctor --json --compact
```

首次启动可短暂等待并限时重试只读检查。鉴权失败核对实例和令牌文件位置，不读取令牌内容。后续每步检查退出码和结果。可直接阅读随包的 [Starline Skill](../skills/starline/SKILL.md)。

| doctor 的 next_step | Agent 操作 |
| --- | --- |
| install_kernel | 检查 `kernel_setup.can_install`，按下文首次安装内核，然后复查 `doctor`。 |
| repair_service | 安装版需用户在向导或内核设置中点「以管理员身份修复」并确认 UAC。重启服务可能短暂断网。复查 `service status --json` 和 `doctor`。 |
| check_kernel_path | 核对用户指定的内核路径，保留自定义设置。 |
| choose_source | 按授权选择一种来源。没有来源时只询问配置位置。 |
| review_candidates | 已保存但未激活。按之前的 ID 继续，不重复导入。 |
| review_profile | 核对 issues。处理内容缺失、拉取错误或额度和有效期问题。 |
| start_kernel / wait_for_kernel | 已激活。获准启动且为托管模式时运行一次 `kernel start`。启动中只做限时复查。 |
| inspect_external / inspect_kernel | 检查模式、内核文件及端口。保留外部实例。 |
| verify_traffic | 控制面可达，按第 4 步验证真实流量。 |

### 首次安装内核

以下功能仅在尚未发版的 `main` 上可用。v0.2.2 没有 `kernel_setup` 字段或下列命令，沿用[手动安装或便携脚本](../README.zh-CN.md#在-windows-上安装)。脚本已准备内核时无需重复安装。先确认配套 CLI 和守护进程支持该功能。

```powershell
& $ctl kernel setup --json
& $ctl kernel install --dry-run --json
```

预演只查看状态，不下载或校验本地文件。仅在 `can_install=true` 且获准安装时二选一。

- 在线执行 `& $ctl kernel install --yes --json`。
- 离线按 `download_url` 获取 `archive_name` 对应的原版 ZIP，核对 `sha256`，将本机文件路径赋给 `$zip`，执行 `& $ctl kernel install --archive $zip --yes --json`。不要解压或重新打包。

安装不会启动内核或提权。完成或超时后先复查 `doctor --json --compact`，按新的 `next_step` 继续。`kernel_setup.state=ready` 只说明内核可用，实际连通性仍需验证。

## 3. 选择一种来源，再编译和激活

**本地 YAML 或兼容配置目录**。仅在授权查找已有配置时运行 `profile migration sources --json`。也可直接使用指定的绝对路径 `$path`。先预览，再将用户所需项的 selection 原样放入 `$selection`。

```powershell
& $ctl profile migration preview $path --json
& $ctl profile migration import $path --selection $selection --dry-run --json
& $ctl profile migration import $path --selection $selection --yes --json
```

取返回的 `profile.id` 作为 `$id`。迁移的是本地快照，不执行脚本，不继承订阅更新。说明不支持的脚本，来源变动时重新预览。

**远端订阅**。由用户在本机交互式 PowerShell 7 安全输入，或让已授权的本地秘密存储直接将链接送入标准输入。勿把链接放进命令行、聊天、日志或脚本。

```powershell
Read-Host 'Subscription URL' -MaskInput | & $ctl profile add --name Work --url-stdin --json
```

取返回的 `id`。检查 `has_content` 和 `has_error`。拉取失败仍可能已经保存，超时后先查 doctor。获准重试时对同一 ID 执行 `profile refresh`。创建时可传 `--interval-min`，0 表示手动，省略沿用本机默认值。

**编译与激活**。记录原活动 ID，检查编译警告、过滤数量及不变量。确认目标未变且获准切换后再激活。

```powershell
& $ctl profile compile-preview $id --json
& $ctl profile activate $id --json
& $ctl doctor --json --compact
```

需要恢复时，检查原配置仍然存在，先预览再重新激活原 ID。保留配置。dry-run 不替代编译验证。

## 4. 按需查询、优化与恢复

无需常驻 Agent。用户提出问题时，可先用 `logs --level warn --window 24h --bucket 1h --json --compact` 查看异常聚集时段，再按来源缩小范围。线路建议可从 `scenarios ai`、`scenarios video` 或 `scenarios daily` 获取候选。没有匹配的策略组时，根据实际配置判断，不自动改写订阅。

1. 按需执行 `doctor --json --compact`。核对活动 ID、内核连接、实际 mixed_port、系统代理归属及各配置 issues。七天内到期、已过期和额度耗尽均依据供应商上报值，缺失信息无法判断。
2. 用 `coexistence --json` 核对其他代理。保留 PAC 和其他客户端，未经明确授权不开系统代理、TUN、特权服务或定时任务。单应用接入时使用实际本机端口。
3. 执行 `diagnose service claude --json --compact`，也支持 chatgpt 和 gemini。没有新流量时报告待验证。优化时按 [Skill](../skills/starline/SKILL.md) 对单个目标预览分流、按 revision 应用、用新流量复查，保留 change_id 供撤销。不要仅凭一次延迟选节点。
4. 用户询问调整效果时按 `doctor` 的 `recent_service_changes` 逐个复查相关服务。对比切换前后同域名的异常断连占比及样本量。样本不足或变化不明确时继续观察，占比上升时先排查原因，勿自动撤销。
5. 报告安装位置、配置是否激活、实际验证范围、遗留问题和恢复方法。隐去凭证、订阅地址和节点隐私。更多命令见 [CLI 参考](AGENT_GUIDE.md)。
