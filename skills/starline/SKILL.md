---
name: starline
description: >-
  Use starlinectl.exe (--json) to operate and diagnose Starline on Windows.
  Trigger when the user mentions Starline or asks to check proxy/daemon status,
  diagnose long-connection drops/cliff disconnects, simulate routing, switch or
  delay-test proxy groups, manage quick rules or declarative overrides, export a
  redacted diagnostic bundle, or operate managed kernel, system proxy, and TUN.
  当用户提到 Starline，或要求检查代理状态、排查长连接断连、路由模拟、策略组切换/测速、
  一键规则或覆写配置、导出脱敏诊断包、以及运维内核/系统代理/TUN 时触发。
---

# Starline CLI & Diagnosis (`starlinectl.exe`)

## 1. Binary Selection & Global Contract

- **Always prefer `starlinectl.exe`** (`%LOCALAPPDATA%\starline\bin\starlinectl.exe` or on `PATH`) over GUI `starline.exe`. `starline.exe` uses `-H windowsgui` and can drop stdout/stderr handles when piped; `starlinectl.exe` is a console HTTP-only client that holds no single-instance lock and never opens SQLite directly.
- **Always pass `--json`** for deterministic stdout/stderr parsing. On failure, error JSON is `{"ok": false, "exit_code": <code>, "error": "<msg>"}`.
- Useful global flags: `--addr` (default `http://127.0.0.1:9099`, env `STARLINE_ADDR`), `--token-file` (env `STARLINE_TOKEN_FILE`, overridden by `STARLINE_AUTH_TOKEN`), `--window` (default `24h`), `--dry-run`, `--yes`, `--timeout` (default `30s`).
- Leave auth resolution to `starlinectl.exe` (reads default `%LOCALAPPDATA%\starline\run\control.token` or env automatically); **do not** inspect or pass the raw token in commands or replies.
- Use `starline.exe` only for daemon-unique flags not present in `starlinectl`: `probe --follow` (blocking wait), `validate [--live]`, `config check`, or `config publish`.

## 2. Core 4-Object Model & Read-Only 4-Step Diagnosis SOP

Starline separates control into four orthogonal objects: **`profiles`** (subscription sources & overrides), **`proxies`** (node groups, selection, latency, failover), **`rules`** (3-tier stack: global pinned rules -> profile prepend overrides -> rule template / managed rulesets + profile base), and **`connections`** (live sessions, drops, timeline).

Run these zero-mutation commands in order and stop as soon as evidence isolates the cause:

1. **Daemon & Kernel Snapshot**
   ```powershell
   starlinectl.exe status --window 24h --json
   ```
   Verify `health.mihomo_connected`, `kernel.state/mode/mixed_port`, `sysproxy.enabled/dirty`, and window counters. (Use `health --json` for a lightweight probe.)
   *Done when*: daemon reachability, kernel mode, and system proxy ownership are confirmed.

2. **Drop & Timeline Correlation**
   ```powershell
   starlinectl.exe drops --cliff-only --window 24h --limit 20 --json
   starlinectl.exe timeline --host <domain> --limit 30 --json
   starlinectl.exe logs --level warn --tail 50 --json
   ```
   Inspect `close_reason`, `idle_before_close_ms`, retries, and proxy group switches.
   *Done when*: anomalous disconnects are linked to a host/chain/event or ruled out.

3. **Deterministic Route & Active Connection Inspection**
   ```powershell
   starlinectl.exe route <domain>:443 --json
   starlinectl.exe rules stack --json
   starlinectl.exe active --host <domain> --json
   starlinectl.exe routing --group <group> --json
   ```
   `route` evaluates live `/rules` without initiating DNS; `rules stack` shows active profile shape, template mode, global rules, and managed modules. Inspect `rationale` and `isolation_status`.
   *Done when*: matched rule, target chain, and live connection state are identified.

4. **Redacted Diagnostic Bundle (only when requested or for offline escalation)**
   ```powershell
   starlinectl.exe export-diag -o <path>.zip --json
   ```
   Produces an allowlisted redacted `.zip`. Overwriting an existing file requires `--yes` after user confirmation.
   *Done when*: bundle path and byte count are verified (or skipped if not needed).

## 3. Controlled Mutations & Confirmation Gates

**Rule**: Preview every state-changing command with `--dry-run --json` first.

| Command | Confirmation Gate | Notes |
| --- | --- | --- |
| `switch <group> <target> [--close-conns]` | **`--yes` required** for `Fallback`/`URLTest` auto groups or `--close-conns` | Pins auto group (`fixed`); use `unpin <group>` to restore failover |
| `kill --scope <host\|group\|process\|all> [--value <v>]` | **`--yes` required** | Bulk close (`--value` required unless `all`); single `kill <conn_id>` only needs `--dry-run` first |
| `tun enable\|disable` | **`--yes` required** | Check `service status --json` and `tun status --json` first |
| `kernel switch-port --port <1..65535>` | **`--yes` required** | Explicitly changes `mixed-port` |
| `kernel upgrade <semver>` | **`--yes` required** | Self-signed manifest upgrade; semver only |
| `profile delete <id>` | **`--yes` required** | Deletes profile permanently |
| `export-diag -o <existing.zip>` | **`--yes` required** to overwrite | Omit `--yes` for a new output path |

**Other mutations** (still run `--dry-run --json` first; execute only within user-requested scope):
- Traffic/probe: `unpin <group>`, `delay <group|node> [--preset gstatic_204|cloudflare_204] [--timeout-ms 5000] [--group|--node]`, `probe [--wait 10..240] [--host www.gstatic.com]` (async; returns ID), `mode <rule|global|direct>`.
- Rules/overrides:
  - Read-only: `rules stack`, `rules global list`, `override get <profile_id>`.
  - `rules global add <domain> --action <DIRECT|REJECT|group> [--match domain_suffix|domain] [--scope global|profile]` (default `scope: global`, `match: domain_suffix`).
  - `rules global set [--rules <rule>...] [--rule <rule>...] [--file <path>] [--no-apply]` (repeatable flags preserve commas).
  - `rules global remove <index-or-exact-rule> [--no-apply]` (1-based index or exact case-insensitive match).
  - `rules template --mode <preserve|starline_standard> [--profile <id>] [--mirror jsdelivr|github] [--ai=true|false] [--dev=true|false] [--streaming=true|false] [--im=true|false] [--ads=true|false] [--china-direct=true|false] [--no-apply]` (only explicitly passed toggles are updated).
  - `override set <profile_id> [--preset balanced|long_conn] [--patch <json>] [--custom-yaml <file>] [--apply]`.
- Profiles/assets/ops: `profile list|get|add|activate|refresh|import-clash`, `kernel status|start|stop|restart|reload`, `sysproxy status|enable|disable|recover`, `rollback`, `assets status|sync`.

*Never pass `--yes` silently; state the exact target and impact, then wait for explicit user approval.*

## 4. Exit Code `0–8` Decision Table

| Code | Constant | Meaning | Required Action |
| --- | --- | --- | --- |
| `0` | `ExitOK` | Success | Parse stdout JSON and continue |
| `1` | `ExitRuntimeErr` | Runtime error | Report stderr error verbatim |
| `2` | `ExitBadArgs` | Invalid command/flags | Fix arguments using `<cmd> --help` |
| `3` | `ExitUnreachable` | Daemon/upstream unreachable | Ask user to confirm Starline is running and `--addr` |
| `4` | `ExitConfirmRefused` | Missing `--yes` or safety gate | Present `--dry-run` impact; request approval before `--yes` |
| `5` | `ExitValidationFail` | Config validation failed | Report syntax/invariant failure; do not force apply |
| `6` | `ExitTimeout` | Request timed out | Raise `--timeout` or inspect upstream health |
| `7` | `ExitAuthFail` | HTTP `401`/`403` | Ask user to check `--token-file` or `STARLINE_AUTH_TOKEN` |
| `8` | `ExitBusy` | HTTP `409`/`423` conflict | Retry later or inspect concurrent task |

## 5. Hard Security & Coexistence Redlines

- **Secrets**: Never read, print, echo, or commit `control.token` contents, plaintext subscription URLs/tokens, node passwords/UUIDs, or real relay/node IPs.
- **TUN & Proxy Coexistence**: Never force-enable TUN when another proxy kernel (e.g., Clash Verge / Wintun) is active. Check `service status --json` and `sysproxy status --json` before enabling TUN or taking over system proxy.
- **Explicit Imports**: Only pass user-supplied paths to `profile import-clash <path>`; never scan local client directories silently.
