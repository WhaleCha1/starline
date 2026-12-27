<p align="center">
  <img src="assets/starline-icon-512.png" width="88" alt="Starline" />
</p>

<h1 align="center">Starline</h1>

<p align="center">
  <strong>An independent, glass-crafted, AI-friendly Mihomo/Clash desktop client & long-connection telemetry workbench for Windows</strong>
</p>

<p align="center">
  English | <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-blue.svg" />
  <img alt="Go 1.25+" src="https://img.shields.io/badge/Go-1.25%2B-00ADD8.svg" />
  <img alt="React 19" src="https://img.shields.io/badge/React-19-61DAFB.svg" />
  <img alt="Platform: Windows" src="https://img.shields.io/badge/platform-Windows-0078D6.svg" />
</p>

---

Starline is built for developers and power users who rely on stable long-lived connections—AI coding agents, streaming LLM chats, SSH/WebSocket sessions, and Colab notebooks. It pairs an independently managed `mihomo` runtime with deep disconnect telemetry, optical glass craft, and a deterministic JSON CLI designed from day one for both humans and AI agents.

## Start with an agent

Give your agent this repository URL and ask it to follow the [setup walkthrough](docs/AGENT_SETUP.md) and [bundled Skill](skills/starline/SKILL.md). It can reuse an existing Windows instance or install a verified portable package, preview a local import, accept a subscription over stdin, activate a profile and check real traffic. You supply access to a configuration. Run `starlinectl doctor --json --compact` for a read-only setup and maintenance report.

## Why Starline?

- **Long-Connection Drop Telemetry & Silent Cliff Detection**: Tracks active connections every second with hot ring buffers and minute-level history buckets. Pinpoints abnormal disconnects vs. normal idle recycles (`59s / 89s / 119s / 179s` cliff windows), correlates drops with retries and group switches, and runs silent HTTPS keep-alive probes (`probe`) through the local proxy.
- **Managed Mihomo Kernel, One-Click TUN & Smart Coexistence**: Runs `mihomo.exe` as an isolated child process (`KILL_ON_JOB_CLOSE`) with automatic health checks, atomic config reload, and `last_good.yaml` rollback. Includes an optional privileged Windows helper service (`starline-svc.exe`) for UAC-free TUN toggling after one-click install, WinINET system-proxy crash recovery, and smart `mixed-port` conflict avoidance so Starline can coexist side-by-side with other local proxy clients.
- **Optical Glass Craft & Bilingual UI**: Three-layer optical glass surface system (ambient mesh, frosted focal glass/overlays, and solid 60fps virtual data tables), 3 theme presets (`obsidian`, `arctic`, `graphite`), 4 WCAG AA-safe accent colors (`starlight`, `teal`, `violet`, `amber`), dark/light/system themes, sandboxed custom CSS & local background assets, and full type-checked `zh-CN` / `en-US` internationalization.
- **Effortless Daily Workflows**: One-click quick routing rules directly from the Connections view (`DIRECT`, proxy group, or `REJECT` written to declarative `prepend_rules`), pinned favorite nodes promoted to the top of Home & Proxies, subscription quota/expiry parsing, profile migration with a preview and script warnings, and zero-JS declarative overrides (`balanced` / `long_conn` presets).
- **AI-Native Operations**: Ships a standalone console binary (`starlinectl.exe`) with structured `--json` output, deterministic exit codes (`0–8`), `--dry-run` / `--yes` safety gates, zero-side-effect route simulation, and allowlist-redacted diagnostic `.zip` bundles—ready to wire into any AI coding agent. See [docs/AGENT_GUIDE.md](docs/AGENT_GUIDE.md).

## Architecture & GPL-3.0 Process Boundary

```mermaid
flowchart LR
    UI["starline.exe (GUI + Daemon + Tray)"] -->|"Loopback HTTP (Cookie + CSRF)"| CORE["User-space Compiler & Store"]
    CLI["starlinectl.exe (Console, --json)"] -->|"Loopback HTTP (Bearer)"| CORE
    CORE -->|"CurrentUser DPAPI BLOB"| DB["SQLite (user_version)"]
    CORE -->|"Compiled YAML Bytes"| SVC["starline-svc.exe (Optional Service)"]
    SVC -->|"SDDL Pipe + Sanitize + mihomo -t"| MIHOMO["mihomo.exe (External, GPL-3.0)"]
    UI -.->|"Pure Proxy Mode (KILL_ON_JOB_CLOSE)"| MIHOMO
```

> **License Boundary**: Starline's source code is licensed under the **[MIT License](LICENSE)**. The `mihomo` kernel is licensed under **GPL-3.0** and runs strictly as an **independent external child process**. Starline does **not** import, embed, or statically link any `mihomo` Go source code, and default release packages do **not** bundle `mihomo.exe` (place an official binary in `core\mihomo.exe` after verifying its SHA-256 checksum).

## Quick Start

### Option 1: Installer (Recommended for TUN)

1. Download `starline-v<version>-windows-amd64-setup.exe` and `SHA256SUMS.txt` from Releases.
2. Verify checksum: `Get-FileHash .\starline-v<version>-windows-amd64-setup.exe -Algorithm SHA256`.
3. Install and place an official `mihomo.exe` into `core\mihomo.exe` (or configure it in **Settings → Kernel & Ports**).
4. Launch **Starline**, paste a subscription URL or import a Mihomo-compatible YAML file, and toggle the system proxy or install the helper service for TUN mode.

**Migrate profiles** is available during setup and under **Subscriptions → Add profile**. To move from Starline Portable, exit it and use the installed edition under the same Windows account. Choose the detected folder or enter the folder containing `portable.flag`. Select one profile to copy its subscription and update interval, overrides, website rules, and service and app routes. Global rules and system settings stay separate. Repeat for additional profiles.

For other apps, choose a detected Clash Verge or Clash Verge Rev folder. If its index identifies a remote subscription, keep the link to retain its update schedule or clear the checkbox for a local snapshot. A unique, identical snapshot can be linked in place without reloading. Standalone YAML files remain snapshots. Migration skips scripts.

Linked profiles start with the cached configuration. Manual schedules stay manual. Missing intervals use Starline’s default. Scheduled refreshes also update inactive subscriptions. Only changes to the active profile trigger a reload. Failed downloads leave the previous configuration in place.

**Rules → Custom routes** assigns ChatGPT, Claude, Gemini, individual websites or Windows executables to a group in the active profile. Review the exact hosts or process name before applying. Saved service scopes stay pinned when the catalog changes. Exact hosts take priority over process names, which match all executables of that name. Start a new request and refresh to verify live matches. Agents can use the same workflow through the [assignment CLI](docs/AGENT_GUIDE.md).

### Option 2: Portable Edition (Zero UAC)

Portable mode supports the system proxy and does not connect to the Windows helper service, even if already installed. For TUN, use the installer. The editions use separate data directories by default. Import your profile and check your custom rules before switching traffic.

1. Extract `starline-v<version>-windows-amd64-portable.zip` (includes `portable.flag`, omits `starline-svc.exe`).
2. All data, SQLite history, and logs remain strictly under `.\data\` and `.\logs\` (when launching with `--portable` directly instead of `portable.flag`, pass `--log-dir` to enable disk JSONL logs).
3. Place `mihomo.exe` into `core\mihomo.exe` and run `starline.exe`.

### CLI Snapshot (`starlinectl.exe`)

```powershell
# Check daemon, kernel, and system proxy status as JSON
.\starlinectl.exe status --json

# Inspect observed routes and 24h disconnect counts across profiles for Claude
.\starlinectl.exe diagnose service claude --json --compact

# Locate abnormal drops in the last 24 hours
.\starlinectl.exe drops --cliff-only --window 24h --json

# Simulate live rule matching for a domain (zero side effects)
.\starlinectl.exe route api.example.com:443 --json

# Export a redacted diagnostic bundle (.zip)
.\starlinectl.exe export-diag -o .\diag.zip
```

## Build from Source

**Prerequisites**: Go 1.25+ (`CGO_ENABLED=0`, pure Go SQLite via `modernc.org/sqlite`), Node.js 22+, `pnpm`, and optionally NSIS (`makensis`) for installer builds.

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

# 3. Build standalone binaries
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
pwsh -NoProfile -File .\scripts\build-release.ps1 -Version 0.2.1 -OutDir dist/release -RequireNSIS
```

## External Endpoints & Defaults

Starline is local-first with no built-in telemetry. Optional features contact public third-party endpoints only when invoked:

- **Geo databases & rule sets**: Downloaded on demand from MetaCubeX [`meta-rules-dat`](https://github.com/MetaCubeX/meta-rules-dat) (Geo DB mirrors: GitHub Releases, `testingcf.jsdelivr.net`, and `cdn.jsdelivr.net`; managed `.mrs` rule-set mirrors: `cdn.jsdelivr.net` and `raw.githubusercontent.com`; `@latest`/`@release`/`@meta` assets are not pinned to a static SHA-256). `GeoLite2-ASN.mmdb` is subject to the MaxMind GeoLite2 EULA.
- **Connectivity probes**: Quick/delay latency probes are strictly restricted to allowlists (`delay`: `www.gstatic.com`, `cp.cloudflare.com`; `quick`: plus `github.com/robots.txt`). Silent HTTPS keep-alive idle probes (`POST /api/probe/idle` / `probe`) accept any valid public DNS hostname (blocking IP literals, `localhost`, `.localhost`, `.local`, `.internal`, `.home.arpa`) and never follow HTTP redirects.
- **Default DNS fallbacks**: When a profile/TUN request omits DNS settings, compiled templates fall back to public DNS (`223.5.5.5`, `119.29.29.29`, plus DoH `https://223.5.5.5/dns-query` and `https://1.12.12.12/dns-query`).
- **External web console**: Optional link defaults to the community-hosted Zashboard instance (`https://board.zash.run.place/`). It can be overridden via `ui.zashboard_url` in `starline.profile.yaml` (override-only: an empty string falls back to the default).

## Documentation

| Document | Description |
| --- | --- |
| [README.zh-CN.md](README.zh-CN.md) | 简体中文主页 |
| [docs/AGENT_GUIDE.md](docs/AGENT_GUIDE.md) | Complete CLI reference (`starline` & `starlinectl`), exit codes, AI troubleshooting workflow & reusable Agent Skill template |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Architecture blueprint, privilege separation, SSRF guard & override compilation pipeline |
| [docs/PACKAGING.md](docs/PACKAGING.md) | Windows installer, portable mode, SmartScreen notes & Ed25519 manifest signing |
| [web/DESIGN.md](web/DESIGN.md) | Optical glass design system, theme presets, accents, custom CSS guardrails, i18n & artwork pipeline |
| [SECURITY.md](SECURITY.md) | Local control-plane auth, DPAPI encryption, SSRF, Named Pipe SDDL, CSS/SVG sandbox & vulnerability reporting |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Local setup, verification gates, privacy rules & contribution guidelines |

## License

[MIT License](LICENSE). External `mihomo` binary is governed by GPL-3.0 (<https://github.com/MetaCubeX/mihomo>).
