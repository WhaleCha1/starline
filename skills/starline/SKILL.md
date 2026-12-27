---
name: starline
description: >-
  Install, initialize, maintain and diagnose Starline on Windows with starlinectl.exe (--json).
  Trigger when the user mentions Starline or asks to check proxy/daemon status,
  diagnose long-connection drops/cliff disconnects, simulate routing, switch or
  delay-test proxy groups, configure AI services, exact websites or Windows app routes, manage quick rules or declarative overrides, export a
  redacted diagnostic bundle, or operate managed kernel, system proxy, and TUN.
  当用户要求首次安装星轨、导入配置、维护 Starline 订阅，或要求检查代理状态、排查长连接断连、路由模拟、策略组切换/测速、
  配置 AI 服务、网站或应用分流、一键规则或覆写配置、导出脱敏诊断包、以及运维内核/系统代理/TUN 时触发。
---

# Starline CLI & Diagnosis (`starlinectl.exe`)

## 1. Binary Selection & Global Contract

- **Prefer the console client `starlinectl.exe` next to the intended `starline.exe`.** Use the running application's verified folder or the user's portable folder. The default installer location is `%ProgramFiles%\Starline`. Check `Get-Command starlinectl.exe -All` for other copies and avoid silently selecting a different instance. Use the verified full path for every command below. The console client talks HTTP without opening SQLite or taking the GUI lock.
- **Always pass `--json`** (and `--compact` for single-line token-efficient output) for deterministic stdout/stderr parsing. On failure, error JSON is `{"ok": false, "exit_code": <code>, "error": "<msg>"}`.
- Useful global flags: `--addr` (default `http://127.0.0.1:9099`, env `STARLINE_ADDR`), `--token-file` (env `STARLINE_TOKEN_FILE`, overridden by `STARLINE_AUTH_TOKEN`), `--compact`, `--window` (default `24h`), `--dry-run`, `--yes`, `--timeout` (default `30s`).
- Leave auth resolution to `starlinectl.exe`. A sibling `portable.flag` selects `.\data\run\control.token` relative to that executable. Installed copies default to `%LOCALAPPDATA%\starline\run\control.token`. Environment overrides may select another instance. **Do not** inspect or pass the raw token in commands or replies. Check `--version`, `assignment --help` and `status --json` before changes.
- Use `starline.exe` only for daemon-unique verbs not present in `starlinectl`: `validate [--live]`, `config check`, or `config publish`.

## First run and daily maintenance

For a repository URL, read `docs/AGENT_SETUP.md` in that trusted checkout. Reuse the intended installation. For a new Windows x64 source install use PowerShell 7, Go, Node 24 and the pinned pnpm, then run `pwsh -NoProfile -File ./scripts/Install-StarlinePortable.ps1 -FromSource -Destination <new-local-folder>`. Omit -FromSource for a compatible stable release. Check the JSON receipt. Only launch the verified app if needed and authorized (portable arguments `--portable --silent`). Do not change system proxy, services, TUN or startup policy implicitly.

1. Use `doctor --json --compact` at entry and after each change. Inspect kernel mode, connected port, system proxy ownership, active ID, inactive candidates and issues. Respect external controllers and existing PAC settings. Reuse saved IDs after timeouts. Never infer an empty installation from an authentication failure.
   - Unreleased `main` only (absent in v0.2.2). For `install_kernel`, check `kernel setup --json` and `can_install`. With authorization run `kernel install --yes --json` or add `--archive <path>` for the exact original ZIP matching `archive_name` and `sha256`. A dry run only checks setup. Recheck doctor after completion or timeout.
   - For `check_kernel_path`, preserve the custom path. For `repair_service`, explain the possible interruption and let the user choose **Repair as administrator** in the wizard or kernel settings and approve UAC. Recheck `service status --json` and doctor. Never infer permission to repair from permission to install the core.
2. For an authorized local YAML or directory, use `profile migration preview <absolute-path>`. Use `profile migration sources` only if discovery is authorized. Select the intended entry and run `profile migration import <path> --selection <selection> --dry-run`. With authorization replace `--dry-run` with `--yes`, keeping the reviewed flags. Save `profile.id`. If stale, preview again. On `duplicate_subscription`, check `profile list` and reuse the existing subscription.
   - For Starline Portable, exit the source app and select its folder containing `portable.flag` under the same Windows account. A `portable: true` preview preserves the selected subscription, overrides and profile routes automatically. Omit `--subscription`.
   - For other apps, select the directory containing the profile index. To preserve an authorized remote source, require `subscription: true` on the chosen entry and add `--subscription` to both import commands. Check `update_interval_min` (zero means manual refresh). The default copies a local snapshot and skips scripts. Node provider updates alone do not refresh the entire profile.
   - If `existing_subscription_id` is present, inspect the existing subscription before proceeding. To link an exact local snapshot with authorization, use `--subscription --link-profile <matching_profile_id>` in both commands and omit `--activate`. Linking preserves its ID, overrides and routes without reloading. The next scheduled refresh interval starts at link time.
3. Alternatively pipe an authorized secret source directly to `profile add --name Work --url-stdin --json`. Never read the URL into chat or command arguments. Save id, check has_content and has_error. A failed fetch can persist a profile. Refresh that ID if authorized, never blindly add again.
4. Record the previous active ID. Review `profile compile-preview <id>` warnings and invariants before authorized `profile activate <id>`. If doctor reports start_kernel for managed mode, start once with `kernel start` when authorized. Wait briefly for startup, then check doctor again. To restore the previous profile, preview and reactivate its ID.
5. For maintenance, check expiry, quota and refresh errors first. Unknown provider data does not prove health. Only remote subscriptions support refresh. Verify actual traffic using the service checks below. Report what changed, what remains unverified and how to undo. Do not create unattended jobs without permission.

## 2. Core 4-Object Model & Read-Only 4-Step Diagnosis SOP

Starline separates control into four objects: **`profiles`** (subscription sources & overrides), **`proxies`** (node groups, selection, latency, failover), **`rules`** (global pinned rules → profile prepend overrides → exact website and service hosts → process names → template or base rules), and **`connections`** (live sessions, drops, timeline). Custom YAML prepends can take precedence. Review the compiled preview.

For ChatGPT, Claude or Gemini, start with `starlinectl.exe diagnose service claude --json --compact` (substitute `chatgpt` or `gemini`). This reads local evidence without contacting the service. Compare `group` with observed `routes` (outer group to exit). Keep node names private. Check `live_available` before interpreting an empty list. `unassigned` means no dedicated service rule. For `pending` or `partial`, retry after new traffic to the missing exact hosts. A verified route alone cannot establish quality. The fixed 24h `history` covers all profiles. Treat null as unavailable and distinguish abnormal drops from idle recycling. Use `next_step` as guidance only, never as permission to change settings.

Only investigate when asked. No resident agent, scheduled scan or live log tail is needed. For usage reviews run `diagnose network --window 24h --json --compact` and `usage --by app --window 24h --json --compact`. Substitute `service` or `group` to drill down. Keep process and group labels private. Usage covers lifetime bytes of sessions closed in the window across profiles. Check earliest and scope. Truncated rows do not affect totals. Exact hosts identify catalog services. AI client labels identify apps only. Known internal transport is excluded from usage; older records without a marker remain included. Compare kernel counter deltas only within the same observed epoch. Shared exits count matching live exit labels, not IPs.

Use `diagnose anomalies --window 24h --json --compact` for retained warning patterns. Check logs_truncated, log_earliest, log_dropped_count and patterns_truncated. Only explicit connection IDs support process attribution. Repeated log lines can describe one incident. Separate suspected_timeout from idle_recycle and anomaly_drop. An anomaly requires a matching host and nearby client error; limited client telemetry can undercount failures. A correlation alone does not identify the cause.

For time buckets start with `logs --level warn --window 24h --bucket 1h --json --compact`. Zoom to `--window 1h --bucket 5m` for a recent incident, or use `--window 7d --bucket 1d` for a broad view. Add --source, --group or --conn to narrow the scope. Buckets contain UTC counts by source and severity. Check earliest, truncated and dropped_count. Warn/error summaries include retained older records, other levels and raw details use the current buffer only. Request a small filtered raw tail only if necessary. Never infer no incidents from missing coverage.

For route suggestions run `scenarios ai`, `scenarios video` or `scenarios daily` with --json --compact. These identify existing groups by purpose, without scoring or switching. Only consider scenario_ready groups as candidates. Match the specific service before suggesting one. For AI, favor consistent exits and check actual service traffic. For video, check region and actual playback, since low latency alone says nothing about throughput or access. For everyday use, prefer an unpinned automatic group. If the list is empty, inspect the existing routes with the user’s goal in mind. Never rewrite a subscription just to populate these shortcuts.

For a requested review, check doctor’s `recent_service_changes` (catalog IDs only, null if unavailable). For each relevant ID run `diagnose service <id> --json --compact`. The optional `comparison` covers the latest saved group switch within seven days. Compare abnormal/closed counts by exact host in equal windows of up to 24 hours on either side. Only complete proxied sessions matching the corresponding domain rule and group count. Sessions span all profiles and can cluster. Never attribute changes to a node or switch automatically. Report `insufficient` or `unclear` honestly. If `higher`, check current routing and recent drops before proposing a rollback. If `lower`, report the observed rates without promising improvement. A missing comparison does not mean zero drops.

For broader issues, run these zero-mutation commands in order and stop as soon as evidence isolates the cause:

1. **Daemon, Kernel & Coexistence Snapshot**
   ```powershell
   starlinectl.exe status --window 24h --json --compact
   starlinectl.exe coexistence --json --compact
   ```
   Verify `health.mihomo_connected`, `kernel.state/mode/mixed_port`, `sysproxy.enabled/dirty`, `errors` map (if any sub-endpoint failed), and coexistence conflicts (incl. PAC `AutoConfigURL` / Wintun). (Use `health --json` for a lightweight probe.)
   *Done when*: daemon reachability, kernel mode, coexistence, and system proxy ownership are confirmed.

2. **Drop, Log & Event Correlation**
   ```powershell
   starlinectl.exe drops --cliff-only --window 24h --limit 20 --json --compact
   starlinectl.exe timeline --host <domain> --limit 30 --json --compact
   starlinectl.exe logs --level warn --tail 50 --json --compact
   ```
   Inspect `close_reason`, `idle_before_close_ms`, retries, and proxy group switches. Use `--before-id <id>` on `logs` to page older entries (mutually exclusive with `-f`), or `events --types routing_mode,kernel_state --limit 10 --json` (valid snake_case types: `snapshot`, `kernel_state`, `routing_mode`, `sysproxy_state`, `service_state`, `profile_changed`, `config_reloaded`, `proxy_switched`, `recovery`, `probe_finished`, `health`) to watch live state transitions.
   *Done when*: anomalous disconnects are linked to a host/chain/event or ruled out.

3. **Deterministic Route & Active Connection Inspection**
   ```powershell
   starlinectl.exe route <domain>:443 --json --compact
   starlinectl.exe rules stack --json --compact
   starlinectl.exe active --host <domain> --json --compact
   starlinectl.exe routing --group <group> --json --compact
   ```
   `route` evaluates live `/rules` without initiating DNS; `rules stack` shows active profile shape, template mode, global rules, and managed modules. Inspect `rationale` and `isolation_status`. Note `active --group` does case-insensitive substring matching, whereas `kill --scope group` requires an exact case-sensitive chain hop.
   *Done when*: matched rule, target chain, and live connection state are identified.

4. **Redacted Diagnostic Bundle (only when requested or for offline escalation)**
   ```powershell
   starlinectl.exe export-diag -o <path>.zip --json
   ```
   Produces an allowlisted redacted `.zip`. Overwriting an existing file requires `--yes` after user confirmation.
   *Done when*: bundle path and byte count are verified (or skipped if not needed).

## 3. Scoped routing for the active profile

Read `assignment list --json` first. Confirm the profile, existing groups, saved rules and observed processes. Treat application names and visited hosts as private. Do not paste the full list into chat. Choose the narrowest scope that fits the request.

- **Service**. Use an ID from `services` such as `chatgpt`, `claude` or `gemini`. Preview with `assignment preview service claude --group "Work" --json`. Compare `previous_hosts` with `hosts`. The confirmed exact hosts are pinned to this assignment. Check the saved rule’s `hosts` for actual coverage, since the catalog may change. A preset cannot guarantee every login, API or CDN endpoint is covered.
- **Website**. Use `assignment preview website api.example.com --group "Work" --json` for one exact DNS name. The original `website` command below remains available.
- **Process**. Use `assignment preview process editor.exe --group "Work" --json` only for application-wide requests. The name covers all matching executables, including other paths or tabs, subject to higher-priority rules. Never silently strip a path. When `shared_process` is true, explain the wider impact and prefer exact hosts for individual sites. Missing process telemetry cannot prove a match. Do not enable TUN or change process detection implicitly.

Each exact host belongs to at most one website or service assignment. If a preview reports an overlap, explain the conflict and preserve the existing assignment unless the user authorized its replacement.

Review warnings and scope before using `assignment apply service claude --group "Work" --revision <revision> --json` with the exact reviewed arguments and authorization. Record `change_id`. For undo, run `assignment undo service claude --change-id <id> --json` and inspect the restored scope. For removal, run `assignment remove service claude --json`. Both only preview until repeated with their own `--revision`. A conflict requires a fresh review, never an automatic retry.

Recheck `assignment list --json` after new traffic. Compare `matched_hosts` to the saved `hosts`. Report `partial` as evidence for only some hosts, `pending` as insufficient evidence and `mismatch` as conflicting evidence. Even `verified` describes observed routing only. Assess connection quality separately.

### Exact website command

Use this path when the user wants one host to use an existing group. Keep full URLs, credentials, paths, queries and fragments out of shell history, JSON and logs. Pass only the bare ASCII DNS name, such as `api.example.com`. Do not infer a suffix, all browser traffic or all services from one host.

1. Read `website list --json`. Confirm the intended active profile and choose an existing entry in `groups`. Record any prior rule. If unsupported, report the version mismatch instead of silently creating a global rule.
2. Compile without saving via `website preview api.example.com --group "Work" --json`. Check the profile, host, previous and proposed groups, warnings and revision. Stay read-only for diagnosis requests.
3. Within authorized scope, use `website apply api.example.com --group "Work" --revision <revision> --json` with that exact preview. Save the returned `change_id`. On conflict, read current state and review a new preview. Never auto-retry a stale write.
4. After fresh traffic, repeat `website list --json`. Distinguish persistence, kernel reload (`reloaded`) and observation (`pending`, `verified`, `mismatch`). Check the full host and start time when using `active --host`, which filters by substring. A verified route alone does not prove fewer drops.
5. To undo the latest change, preview `website undo api.example.com --change-id <change_id> --json`. Verify that this is the intended change. Repeat with `--revision <undo_revision>` only when authorized. To delete the website rule entirely, use `website remove api.example.com --json`, then repeat with its own revision. Deletion discards undo history.

## 4. Controlled Mutations & Confirmation Gates

Preview state changes first. For `assignment` and `website` changes, `--dry-run --json` always requests a fresh server-side compile preview, even with a revision. For other commands, `--dry-run` may only describe parameters.

`override set --patch` replaces the **entire** stored patch and defaults to `--apply=true`. Omit `--patch` for preset-only changes. For patch edits, read `override get`, merge with existing settings, run `profile compile-preview` on the candidate, inspect warnings, then use `--if-match` with the original ETag. The ETag covers the override only. `rollback` restores the kernel's last good YAML and leaves saved overrides and assignments in place.

| Command | Confirmation Gate | Notes |
| --- | --- | --- |
| `switch <group> <target> [--close-conns]` | **`--yes` required** for `Fallback`/`URLTest` auto groups or `--close-conns` (fails closed if group lookup fails) | Pins auto group (`fixed`); use `unpin <group>` to restore failover |
| `kill --scope <host\|group\|process\|all> [--value <v>]` | **`--yes` required** | Bulk close (`--value` required unless `all`; exact case-sensitive hop for `group`); single `kill <conn_id>` only needs `--dry-run` first |
| `rules global set [--rules ...\|--file ...]` | **`--yes` required** when shrinking or clearing existing global rules | Replaces all global pinned rules |
| `network recover` | **`--yes` required** | For authorized recovery, release only Starline TUN and its system proxy. Traffic may go direct. Check both `tun` and `system_proxy` results even on partial failure. Startup settings stay unchanged. |
| `tun enable\|disable` | **`--yes` required** | Check `service status --json` and `tun status --json` first |
| `kernel switch-port --port <1..65535>` | **`--yes` required** | Explicitly changes `mixed-port` |
| `kernel upgrade <semver>` | **`--yes` required** | Self-signed manifest upgrade; semver only (check `can_upgrade_kernel` in `service status`) |
| `profile delete <id>` | **`--yes` required** | Deletes profile permanently |
| `export-diag -o <existing.zip>` | **`--yes` required** to overwrite | Omit `--yes` for a new output path |

**Other mutations** (still run `--dry-run --json` first; execute only within user-requested scope):
- Traffic/probe/cache: `unpin <group>`, `delay <group|node> [--preset gstatic_204|cloudflare_204] [--timeout-ms 5000] [--group|--node]`, `probe [--wait 10..240] [--host www.gstatic.com] [--follow]` (blocks when `--follow` is passed), `mode <rule|global|direct>`, `cache flush [dns|fakeip|all]`.
- Rules/overrides:
  - Read-only: `rules stack`, `rules global list`, `override get <profile_id>` (returns `etag`), `profile compile-preview <id> [--preset balanced|long_conn] [--patch <json>] [--custom-yaml <file>]`.
  - `rules global add <domain> --action <DIRECT|REJECT|group> [--match domain_suffix|domain] [--scope global|profile]` (default `scope: global`, `match: domain_suffix`).
  - `rules global set [--rules <rule>...] [--rule <rule>...] [--file <path>] [--no-apply]` (repeatable flags preserve commas).
  - `rules global remove <index-or-exact-rule> [--no-apply]` (1-based index or exact case-insensitive match).
  - `rules global repair [--target-group <group>]` (repairs dangling global rules targeting missing groups).
  - `rules template --mode <preserve|starline_standard> [--profile <id>] [--mirror jsdelivr|github] [--ai=true|false] [--dev=true|false] [--streaming=true|false] [--im=true|false] [--ads=true|false] [--china-direct=true|false] [--no-apply]` (only explicitly passed toggles are updated).
  - `override set <profile_id> [--preset balanced|long_conn] [--patch <json>] [--custom-yaml <file>] [--if-match <etag>] [--apply]`.
- Profiles/assets/ops: `profile list|get|add|activate|refresh|import-clash` (omitting `--interval-min` inherits default update interval; explicit `0` is manual-only), `kernel status|start|stop|restart|reload`, `sysproxy status|enable|disable|recover`, `rollback`, `assets status|sync`.

*Never pass `--yes` silently; state the exact target and impact, then wait for explicit user approval.*

## 5. Exit Code `0–8` Decision Table

| Code | Constant | Meaning | Required Action |
| --- | --- | --- | --- |
| `0` | `ExitOK` | Success | Parse stdout JSON and continue |
| `1` | `ExitRuntimeErr` | Runtime error | Report a redacted error summary |
| `2` | `ExitBadArgs` | Invalid command/flags | Fix arguments using `<cmd> --help` |
| `3` | `ExitUnreachable` | Daemon/upstream unreachable | Ask user to confirm Starline is running and `--addr` |
| `4` | `ExitConfirmRefused` | Missing `--yes` or safety gate | Present `--dry-run` impact; request approval before `--yes` |
| `5` | `ExitValidationFail` | Config validation failed | Report syntax/invariant failure; do not force apply |
| `6` | `ExitTimeout` | Request timed out | Raise `--timeout` or inspect upstream health |
| `7` | `ExitAuthFail` | HTTP `401`/`403` | Ask user to check `--token-file` or `STARLINE_AUTH_TOKEN` |
| `8` | `ExitBusy` | HTTP `409`/`412`/`429` conflict/ETag/cooldown | Re-read ETag, wait for cooldown, or retry later |

## 6. Hard Security & Coexistence Redlines

- **Secrets**: Never read, print, echo, or commit `control.token` contents, plaintext subscription URLs/tokens, node passwords/UUIDs, or real relay/node IPs.
- **TUN & Proxy Coexistence**: Never force-enable TUN when another proxy kernel (e.g., Clash Verge / Wintun) is active. Check `coexistence --json`, `service status --json`, and `sysproxy status --json` before enabling TUN or taking over system proxy.
- **Explicit Imports**: Only pass user-supplied paths to `profile import-clash <path>`; never scan local client directories silently.
