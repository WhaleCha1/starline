Starline 便携版使用说明（Portable Edition）
============================================

1. 目录内容
-----------
- starline.exe         主程序（GUI 托盘 + 本地控制面守护进程）
- starlinectl.exe      独立命令行客户端（Console 子系统，支持 --json）
- skills\starline\SKILL.md  与本版 CLI 配套的 Agent 操作指南，按需接入
- web\dist\            前端静态资源
- core\                外部 mihomo 内核放置目录（详见 core\README-core.txt）
- portable.flag        便携模式标记文件（存在时数据写入当前目录 .\data\ 与 .\logs\）
- LICENSE              Starline 主仓许可证（MIT License）
- THIRD_PARTY_NOTICES.txt  第三方组件与外部 mihomo 内核许可声明

注意：便携版不包含也不安装 starline-svc.exe Windows 特权服务，
因此不会弹出 UAC 提权提示，也不写入 %LOCALAPPDATA%\starline\。

2. 能力与模式边界
-----------------
- 便携版默认以非提权「系统代理 / 纯代理模式」运行（HTTP/SOCKS 混合端口）。
- 如需开启 TUN 增强模式，请使用安装版。便携版不连接增强服务。
- 若需连接已运行的外部 Mihomo 控制器，可通过环境变量或命令行参数指定
  --mihomo-url / --proxy-url / STARLINE_MIHOMO_SECRET。

3. 外部 mihomo 内核与开源许可边界
---------------------------------
- Starline 主仓采用 MIT License。
- 运行时调用的 mihomo 内核遵循 GPL-3.0 协议，作为独立外部子进程运行。
- 本项目不静态链接、不内嵌 mihomo Go 源码。首次启动可在向导下载并校验官方
  ZIP，或按向导显示的版本和 SHA256 选择离线原包。内核写入 .\data\core\。
- 也可运行 .\starlinectl.exe kernel setup --json 检查状态，确认后运行
  .\starlinectl.exe kernel install --yes。安装不会自动接管系统代理。
- 如已有自行核验的 mihomo.exe，仍可放在 .\core\ 目录。

4. 校验完整性与 SmartScreen 提示
--------------------------------
当前版本尚未配备 EV/OV Authenticode 代码签名证书，Windows SmartScreen
可能在首次启动时提示「Windows 已保护你的电脑」。运行前请先校验发布包旁
SHA256SUMS.txt 中的哈希值：

  PowerShell:
    Get-FileHash .\starline.exe -Algorithm SHA256
    Get-FileHash .\starlinectl.exe -Algorithm SHA256

确认哈希一致后，可点击「更多信息」→「仍要运行」。

5. 启动与卸载（删除）
---------------------
- 启动：双击 starline.exe（系统托盘将出现 Starline 图标）。
- 退出：右键托盘图标退出，或执行退出命令，确保系统代理已自动还原。
- 删除：完全退出程序并确认系统代理已关闭后，直接删除整个便携版文件夹即可。
  若需备份配置与订阅，请保留 .\data\ 目录。
