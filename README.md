<p align="center"><img src="assets/starline-icon-512.png" width="72" alt="" /></p>

<h1 align="center">Starline · 星轨</h1>

<p align="center"><strong>A Windows proxy client for Mihomo (Clash Meta) with per-app routing, TUN and a CLI for AI agents.</strong></p>

<p align="center">
  <a href="https://github.com/WhaleCha1/starline/releases/latest"><strong>Download for Windows x64</strong></a> ·
  <a href="README.zh-CN.md">简体中文</a> ·
  <a href="docs/AGENT_SETUP.md">Agent setup</a> ·
  <a href="docs/AGENT_GUIDE.md">CLI reference</a>
</p>

Route Claude through Singapore, send Codex through Tokyo and let GitHub use your automatic group. Starline lets you preview each rule, then check which route a new connection actually used. You can do this in the desktop app or from a terminal with `starlinectl`.

![Starline targeted routing on Windows with Claude, ChatGPT, codex.exe and github.com assigned to different proxy groups](docs/images/routing-en.png)

*Example profile with simulated traffic. Both Claude hosts matched. Only one of the two ChatGPT hosts has been observed so far.*

## Install on Windows

Bring a Mihomo-compatible YAML file or a subscription URL. Starline provides the client. You supply the proxy servers and the external [Mihomo core](https://github.com/MetaCubeX/mihomo/releases/latest).

| [Release download](https://github.com/WhaleCha1/starline/releases/latest) | Choose it for | Data directory |
| --- | --- | --- |
| `*-setup.exe` | System proxy or TUN mode. Installs a Windows helper service with administrator approval. | `%LOCALAPPDATA%\starline` |
| `*-portable.zip` | System proxy without a service or admin prompt. No TUN. | `.\data` next to the app |

1. Download the package and `SHA256SUMS.txt`. In PowerShell, replace `your-download.exe` in `Get-FileHash -LiteralPath .\your-download.exe -Algorithm SHA256` with your actual filename and compare the result with the matching entry. Windows may flag the unsigned installer.
2. **v0.2.2** — Install or extract Starline. Verify the Windows x64 Mihomo ZIP against its upstream checksum, extract the executable and place it at `core\mihomo.exe` beside `starline.exe`. If you added the core after installing the helper service, rerun the installer to stage the core for TUN.
3. Open Starline and import your profile. Choose a proxy group and enable the system proxy. For apps that ignore the system proxy, use the installed edition and enable TUN under **Settings → Service & TUN**. Exit any conflicting TUN client first.

**Unreleased builds from `main`** — For step 2, open the setup wizard or kernel settings. Choose **Download and install** or **Choose ZIP** for the exact original archive listed under **Offline package and checksum**. Run `starlinectl kernel setup --json` to see the same pinned version and SHA-256. If prompted, **Repair as administrator** requires separate UAC approval and may briefly interrupt connections. [CLI setup guide](docs/AGENT_SETUP.md)

Prefer a scripted portable setup? The [portable installer script](scripts/Install-StarlinePortable.ps1) downloads and verifies both packages in a new directory. Review the script before running it from the repository root.

```powershell
.\scripts\Install-StarlinePortable.ps1 -Destination "$env:LOCALAPPDATA\StarlinePortable"
```

## Route an AI service, website or app

In **Rules → Targeted routing**, choose a target and a group from the active profile. Preview the change, apply it, then make a fresh request and refresh the status while the connection is active.

| Target | Example | Scope |
| --- | --- | --- |
| AI service | ChatGPT, Claude or Gemini | The exact web and API hosts listed in the preview. Sign-in and CDN domains may use other routes. |
| Website | `github.com` | One exact host. Add `api.github.com` separately if needed. |
| Windows app | `codex.exe` | All processes with that executable name. Exact website and service rules take priority within these assignments. |

A match shows which route a connection used. It cannot establish whether the service accepted the request or how fast it was.

## Diagnose connections with an AI agent

Copy this prompt into an agent that can run local commands on Windows.

> Open https://github.com/WhaleCha1/starline and read docs/AGENT_SETUP.md. Reuse my Starline installation if available. Check which route Claude used and summarize connection problems over the last 24 hours. Keep my routes, system proxy and TUN settings unchanged. If setup is missing, tell me what you need.

For initial setup, the [bundled Skill](skills/starline/SKILL.md) covers installation, profile import, activation and verification. Enter subscription URLs locally via stdin. Keep them out of chat and shell history.

### Check traffic and disconnects from PowerShell

Run these read-only examples in the folder containing `starlinectl.exe` while Starline is running.

```powershell
.\starlinectl.exe doctor --json --compact
.\starlinectl.exe diagnose service claude --json --compact
.\starlinectl.exe usage --by app --window 24h --json --compact
.\starlinectl.exe diagnose network --window 24h --json --compact
.\starlinectl.exe diagnose anomalies --window 1h --json --compact
```

- **Which apps used the most data?** Change `--by app` to `--by service` or `--by group` for another view. Usage counts lifetime bytes of sessions that closed in the window, across profiles. An AI client name identifies an app. Only an exact host match identifies a catalog service.
- **Did a long connection drop?** A timing match alone is a suspected timeout. Starline counts an abnormal close when it also finds a nearby client error for the same host. Check the available history and log coverage before drawing conclusions. See the [diagnosis guide](docs/AGENT_GUIDE.md) for limits and examples.

## Will my subscription keep updating after import?

Choose **Profiles → Add profile → Migrate profiles**. Starline previews the source before importing it and skips scripts.

- **Clash Verge or Clash Verge Rev folder** — Keep the subscription link when the source index identifies it. Your update schedule carries over. A unique, byte-identical Starline snapshot can be linked in place without switching or reloading.
- **Standalone YAML** — Saves a local snapshot. A provider URL inside the file only updates that provider.
- **Starline Portable** — Exit Portable first. Under the same Windows account, choose its folder to copy a profile, its schedule, overrides and custom routes. Global rules and system settings stay separate.

Manual subscriptions stay manual. Missing intervals use Starline’s default. Scheduled refreshes also update inactive caches. Failed downloads preserve the last usable copy. Unchanged content skips the reload.

## Development and privacy

<details>
<summary>Build from source and package for Windows</summary>

Use Go 1.25+ (`CGO_ENABLED=0`, pure Go SQLite via `modernc.org/sqlite`), Node.js 24, `pnpm`, and optionally NSIS (`makensis`) for installer builds.

```powershell
# 1. Verify and build frontend (token/contrast gates + unit tests + TypeScript + Vite)
cd web
pnpm install --frozen-lockfile
pnpm run check
cd ..

# 2. Run Go vet & tests
$env:CGO_ENABLED = "0"
go vet ./...
go test -shuffle=on -count=1 ./...

# 3. Build the three binaries
go build -ldflags "-s -w -H windowsgui" -o starline.exe ./cmd/starline
go build -ldflags "-s -w" -o starlinectl.exe ./cmd/starlinectl
go build -ldflags "-s -w" -o starline-svc.exe ./cmd/starline-svc
```

### Release Packaging

```powershell
# Build 3 binaries + portable zip + SHA256SUMS.txt (auto-skips NSIS if makensis is absent)
pwsh -NoProfile -File .\scripts\build-release.ps1 -SkipNSIS

# Reuse already-built web/dist
pwsh -NoProfile -File .\scripts\build-release.ps1 -SkipWebBuild -SkipNSIS

# Full release build including NSIS installer (add -RequireNSIS in CI to fail if makensis is absent)
pwsh -NoProfile -File .\scripts\build-release.ps1 -OutDir dist/release -RequireNSIS
```

</details>

<details>
<summary>Components and process boundaries</summary>

```mermaid
flowchart LR
    UI["starline.exe (GUI + Daemon + Tray)"] -->|"Loopback HTTP (Cookie + CSRF)"| CORE["User-space Compiler & Store"]
    CLI["starlinectl.exe (Console, --json)"] -->|"Loopback HTTP (Bearer)"| CORE
    CORE -->|"CurrentUser DPAPI BLOB"| DB["SQLite (user_version)"]
    CORE -->|"Compiled YAML Bytes"| SVC["starline-svc.exe (Optional Service)"]
    SVC -->|"SDDL Pipe + Sanitize + mihomo -t"| MIHOMO["mihomo.exe (External, GPL-3.0)"]
    UI -.->|"Pure Proxy Mode (KILL_ON_JOB_CLOSE)"| MIHOMO
```

</details>

<details>
<summary>External endpoints and defaults</summary>

Connection history stays on your device. Scheduled updates contact your subscription provider. The following features can also contact external services.

- **Mihomo setup** (unreleased) downloads the pinned ZIP from MetaCubeX on GitHub only when you choose the online option.
- **Geo databases & rule sets**: Downloaded on demand from MetaCubeX [`meta-rules-dat`](https://github.com/MetaCubeX/meta-rules-dat) (Geo DB mirrors: GitHub Releases, `testingcf.jsdelivr.net`, and `cdn.jsdelivr.net`; managed `.mrs` rule-set mirrors: `cdn.jsdelivr.net` and `raw.githubusercontent.com`; `@latest`/`@release`/`@meta` assets are not pinned to a static SHA-256). `GeoLite2-ASN.mmdb` is subject to the MaxMind GeoLite2 EULA.
- **Connectivity probes**: Quick/delay latency probes are strictly restricted to allowlists (`delay`: `www.gstatic.com`, `cp.cloudflare.com`; `quick`: plus `github.com/robots.txt`). Silent HTTPS keep-alive idle probes (`POST /api/probe/idle` / `probe`) accept any valid public DNS hostname (blocking IP literals, `localhost`, `.localhost`, `.local`, `.internal`, `.home.arpa`) and never follow HTTP redirects.
- **Default DNS fallbacks**: When a profile/TUN request omits DNS settings, compiled templates fall back to public DNS (`223.5.5.5`, `119.29.29.29`, plus DoH `https://223.5.5.5/dns-query` and `https://1.12.12.12/dns-query`).
- **External web console**: Optional link defaults to the community-hosted Zashboard instance (`https://board.zash.run.place/`). It can be overridden via `ui.zashboard_url` in `starline.profile.yaml` (override-only: an empty string falls back to the default).

</details>

## Documentation

| Document | Description |
| --- | --- |
| [README.zh-CN.md](README.zh-CN.md) | 中文指南 · Windows 代理客户端、应用分流与断连诊断 |
| [docs/AGENT_GUIDE.md](docs/AGENT_GUIDE.md) | Complete CLI reference (`starline` & `starlinectl`), exit codes, AI troubleshooting workflow & reusable Agent Skill template |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Architecture blueprint, privilege separation, SSRF guard & override compilation pipeline |
| [docs/PACKAGING.md](docs/PACKAGING.md) | Windows installer, portable mode, SmartScreen notes & Ed25519 manifest signing |
| [web/DESIGN.md](web/DESIGN.md) | Optical glass design system, theme presets, accents, custom CSS guardrails, i18n & artwork pipeline |
| [SECURITY.md](SECURITY.md) | Local control-plane auth, DPAPI encryption, SSRF, Named Pipe SDDL, CSS/SVG sandbox & vulnerability reporting |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Local setup, verification gates, privacy rules & contribution guidelines |

## License

[MIT License](LICENSE). The external `mihomo` core runs as a separate process under GPL-3.0 (<https://github.com/MetaCubeX/mihomo>).
