# Security Policy

Starline is a local-first proxy desktop client and telemetry workbench designed around **fail-closed defaults** and **minimal privilege separation**.

## Reporting a Vulnerability

Please **do not** open public GitHub issues for security vulnerabilities.

Instead, report vulnerabilities privately through **GitHub Security Advisories** ("Report a vulnerability" on the repository's **Security** tab) with:

- Affected version / commit and Windows version
- Clear reproduction steps or proof-of-concept (redact all real tokens, URLs, and credentials)
- Expected impact and any suggested remediation

We aim to acknowledge reports within **72 hours** and coordinate disclosure once a fix is verified.

## Security Architecture & Controls

### 1. Local Control-Plane Authentication (Fail-Closed)
- **Loopback only**: HTTP listeners bind strictly to loopback addresses and enforce `Host` validation (`127.0.0.1:<port>`, `localhost:<port>`, or IPv6 loopback `[::1]:<port>`).
- **Bearer & Split Session Cookie + CSRF**:
  - Daemon startup generates a 32-byte `crypto/rand` token (fails closed on CSPRNG error, never degrades to timestamps) stored in a restricted-ACL `run/control.token` file (re-enforcing ACL on owned pre-existing dirs, rejecting symlinks via `os.Lstat` on read) and removed on shutdown.
  - All protected `/api/*` routes require either `Authorization: Bearer <token>` (used by `starlinectl.exe`) or the server-issued `HttpOnly; SameSite=Strict` session cookie (`starline_sid`).
  - `starline_sid` is kept strictly cookie-only and is **never** returned in JSON; `GET /api/session` returns a derived `X-Starline-CSRF` token (`deriveCSRFToken`).
  - Mutating cookie-authenticated requests (`POST`/`PUT`/`PATCH`/`DELETE`) must also present a matching `X-Starline-CSRF` header and `Content-Type: application/json` (when carrying a body; `PUT /api/theme/custom.css` also permits `text/css` and `text/plain`, and `POST /api/theme/assets` also permits `multipart/form-data`).
  - Requests with `Sec-Fetch-Site: cross-site` or disallowed `Origin` headers are rejected. Empty `Origin` is **not** exempt from auth/CSRF.
  - Responses emitted through `withSecurity` carry `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, and `Content-Security-Policy: default-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; img-src 'self' data: blob:; font-src 'self' data:; style-src 'self' 'unsafe-inline'; connect-src 'self'` (the pre-paint theme script is served from same-origin `/theme-boot.js`).
  - Unauthenticated `GET /api/health` returns only `{"ok": true}` without exposing version, database path, or metrics.
  - Development CORS (`localhost:5173`) is **disabled by default** and enabled only with explicit `--allow-dev-cors`.
- **SSE Domain Event Stream (`GET /api/events`)**:
  - Protected by the same `withSecurity` middleware (requires `Authorization: Bearer <token>` or same-origin `starline_sid` cookie, plus strict `Host`, `Origin`, and `Sec-Fetch-Site` validation). Returns `503` if the event bus is not configured.
  - Subscribes before capturing `snapID` and replaying retained events `<= snapID` **before** emitting the `snapshot` frame (then draining live events strictly `> snapID`), maintaining monotonic order without gaps or duplicates.
  - Bounded memory (`DefaultRingCapacity = 256` retained events; `DefaultSubscriberBufSize = 64` per client). Replay gaps (`replay_gap`, including `last_id`), post-restart cursors beyond current `snapID` (`stale_cursor`, including `last_id`), and slow-client overflows (`overflow`) emit an `event: dropped` frame instead of blocking or leaking memory. Keepalives are written every 15s with a 5s write deadline. `/api/logs/stream` enforces the same `stale_cursor`/`replay_gap` (with `last_id`) and keepalive overflow checks.

### 2. Credential & Subscription Encryption
- Subscription URLs and stored YAML payloads are encrypted using **Windows `CurrentUser` DPAPI** (`CryptProtectData` / `CryptUnprotectData` via pure syscall, zero CGO, with `uint32` length bounds checks and zeroing of decrypted native buffers before `LocalFree`) and persisted as SQLite `BLOB` columns.
- The API never returns raw subscription URLs, DPAPI ciphertexts, node passwords, UUIDs, tokens, or unredacted YAML bodies.

### 3. SSRF Protection (`internal/netguard`)
- Outbound fetches (subscriptions, Geo assets, updates) allow only `http` / `https`.
- Redirects are validated hop-by-hop (maximum 5 hops) and reject **`https://` → `http://` scheme downgrades**.
- Blocked ranges include loopback, RFC 1918 private networks, CGNAT (`100.64.0.0/10`), RFC 6890 / TEST-NET / reserved ranges (`0.0.0.0/8`, `192.0.0.0/24`, `192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24`, `240.0.0.0/4`), link-local, multicast, broadcast, IPv6 ULA/link-local/multicast, IPv4-mapped IPv6 addresses, and IPv4-embedding IPv6 transition prefixes (`::/96`, `64:ff9b::/96`, `64:ff9b:1::/48`, `2001::/32`, `2002::/16`). `198.18.0.0/15` is deliberately **not** blocked because Mihomo TUN `fake-ip` resolves public domains into it.
- Resolved IPs are pinned and re-verified at dial time to mitigate DNS rebinding; ambient `HTTP_PROXY`/`HTTPS_PROXY` env vars are disabled on `netguard` transports (`base.Proxy = nil`).

### 4. Privileged Service, Named Pipe & `%ProgramData%` Hardening
- Only the optional `starline-svc.exe` Windows Service runs elevated (for TUN toggling and signed kernel upgrades). The UI daemon (`starline.exe`) never stays elevated.
- **Named Pipe IPC (`internal/svcpipc`)**:
  - Protected SDDL DACL: `D:P(A;;GA;;;SY)(A;;GA;;;BA)` plus explicit client-only mask `0x0012019b` (no `FILE_CREATE_PIPE_INSTANCE` / `0x0004`) for `allowedUserSID` when running privileged (determined via `token.GetTokenGroups()` for `BUILTIN\Administrators` enabled or `LOCAL_SYSTEM`). Non-elevated listener/test mode keeps `GRGW` compatibility.
  - Uses `FILE_FLAG_FIRST_PIPE_INSTANCE` and `PIPE_REJECT_REMOTE_CLIENTS` to prevent pipe squatting and remote access.
  - Verifies client process identity via `GetNamedPipeClientProcessId` and caller directory checks (without OS-verified Authenticode signature checks until code signing is enabled).
- **`%ProgramData%\starline` exclusive directories, installer copy & Session 0 logs**:
  - Base (`%ProgramData%\starline`), `bin`, `run`, and `logs` directories take ownership (`BUILTIN\Administrators`) and enforce protected DACL `O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)`, checking `checkParentDirsNoReparse` on ancestors as well as the leaf directory to defeat pre-created directory and junction LPE.
  - Elevated asset copy (`copyAndValidateFile`) opens sources with `FILE_FLAG_OPEN_REPARSE_POINT` and verifies `os.SameFile(srcInfo, fInfo)` against the pre-open `Lstat` info to defeat symlink/reparse TOCTOU swaps.
  - Rotating Session 0 service logs (`%ProgramData%\starline\logs\starline-svc.log`, 5 MB max × 2 backups, uncompressed) apply `ensureExclusiveDir(logDir)` plus parent/leaf reparse checks (falling back to `io.Discard` if validation fails).
- **Atomic Job Object binding**:
  - `startSuspendedKernelProcess` spawns `mihomo.exe` with `CREATE_NO_WINDOW | CREATE_SUSPENDED`, attaches it to a `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` Job Object before `ResumeThread`, and terminates it on attach/resume failure so child kernels cannot escape service supervision.
- **YAML byte-stream sanitization (`internal/svcproto`) & bomb guards (`internal/yamlguard`)**:
  - Clients push compiled YAML bytes over IPC instead of file paths (eliminating TOCTOU/symlink privilege escalation).
  - Reuses shared `internal/yamlguard` AST depth/node/alias/cycle guards (tighter limits in `svcproto`: 50,000 nodes / depth 32 / 100 aliases). `internal/yamlguard` also protects user-space `compiler`, `rules`, `profile`, `cfgcheck`, `config`, and `nodes.InspectProfileYAML`.
  - Strips `script`, `scripts`, `geox-url`, `external-ui*`, `external-controller-*`, and `secret`; clamps `allow-lan: false` and forces loopback `bind-address` and `external-controller` with a fresh 32-byte CSPRNG secret; blocks path traversal (`..`), UNC paths, drive prefixes, reserved Windows device names, NTFS alternate data streams, and reparse points across path and TLS cert/key fields; rejects blocked IP literals in provider URLs; validates `tun` strictly against an allowlist.

### 5. Custom CSS & Local Asset Sandbox
- **Custom CSS (`PUT /api/theme/custom.css`)**: Protected by auth + CSRF, capped at **256 KiB**, and validated across raw, comment-stripped, and unescaped views. Rejects null bytes, invalid UTF-8, remote `@import` / `url()` / balanced-paren `image-set()` targets (allowing only local `/api/theme/assets/...` paths), `javascript:`, `vbscript:`, `expression(`, `behavior:`, `-moz-binding`, `<script`, `</style`, and unsafe `data:` URIs (`text/html`, `image/svg+xml`). `GET /api/theme/custom.css` remains authenticated (via same-origin `starline_sid` cookie or Bearer token), enforces `os.SameFile` + size check, and is served with `Content-Type: text/css; charset=utf-8`, `Cache-Control: no-store`, and `X-Content-Type-Options: nosniff`.
- **Theme Assets (`GET/POST/DELETE /api/theme/assets/*`)**:
  - All endpoints remain authenticated (write/delete require auth + CSRF; `GET` accepts same-origin `starline_sid` cookie or Bearer token). Uploads are capped at **4 MiB** (and reads verify `os.SameFile` and size cap before reading).
  - Strict basename validation (blocks `..`, `/`, `\`, empty names, dotfiles, reserved names), symlink/reparse containment on `themes/` and `assets/`, and safe filename sanitization (`[a-zA-Z0-9._-]`).
  - Extension allowlist (`.png`, `.jpg`, `.jpeg`, `.webp`, `.svg`) paired with magic-byte validation.
  - All responses set `X-Content-Type-Options: nosniff`. `.svg` uploads pass a strict **`encoding/xml` token allowlist** (rejecting DTD/PI, `<script>`, `<foreignObject>`, `<iframe>`, `<object>`, `<embed>`, `<animate>`, `<set>`, `<use>`, `<image>`, `<feImage>`, `on*` handlers, external `href`, and CSS `@import`/`url()`/`image-set()`), and are served with `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; sandbox`.
- **Static SPA containment**: `handleStatic` verifies `EvalSymlinks(target)` remains inside `EvalSymlinks(webDistDir)`.
- **Recovery Escape Hatch**: Appending `?safe-theme=1` bypasses custom CSS and background images in the UI so a broken stylesheet can never lock out the user.

### 6. Ed25519-Verified Kernel Updates (`internal/updater`)
- Callers pass **only a target semver string**—never download URLs or filesystem paths.
- Manifests are fetched from a fixed URL over `netguard` and verified with a trusted **Ed25519** public key, strict JSON decoding, and SemVer 2.0.0 monotonic anti-downgrade comparison.
- Downloaded binaries must match both `size_bytes` and constant-time `sha256`, verify regular non-symlink targets (`os.Lstat`), `Sync()` staged files, pass optional preflight checks, and swap atomically with `*.bak` backup and surfaced rollback errors on failure.
- **Current status**: Until an official release manifest URL and Ed25519 public key are provisioned, `starline-svc` leaves `Upgrader: nil`, filters `upgrade_kernel` out of advertised IPC `Capabilities`, and exposes `can_upgrade_kernel: false` on `GET /api/service/status` so the UI disables/gates the action honestly.

### 7. Diagnostic Bundles & Redaction
- `internal/diagbundle` exports strictly allowlisted metadata JSON files plus redacted `*.jsonl` logs (skipping symlinks and subdirectories via `O_NOFOLLOW`/reparse-safe checks, recording skipped or unreadable files in `manifest.json`'s `skipped_logs`, and stripping **30** sensitive keys: `url`, `url_enc`, `subscription_url`, `sub_url`, `token`, `auth_token`, `access_token`, `refresh_token`, `csrf`, `csrf_token`, `secret`, `client_secret`, `password`, `passwd`, `api_key`, `apikey`, `private_key`, `uuid`, `cookie`, `set-cookie`, `authorization`, `content`, `content_yaml`, `content_yaml_enc`, `raw_yaml`, `yaml`, `ciphertext`, `dpapi`, `starline_sid`, `x-starline-csrf`).
- `internal/redact` scrubs URL userinfo, Basic/Bearer tokens, common subscription path/query parameters, hyphenated YAML keys (`private-key`, `api-key`, `access-key`, `pbk`, `psk`, `short-id`, non-Bearer `authorization:`), and proxy-scheme URI query strings (`vless://`, `trojan://`, `hysteria2://`) across logs and API responses. `redact.SetBlacklist` enforces bounded limits (2,048 entries, 4,096 B/entry, 64 KiB total regex body).

### 8. Quick-Rule, Provider Refresh & Cache Flush Controls
- `POST /api/profiles/active/quick-rule` validates hostnames (strips port/whitespace, rejects commas, newlines, spaces, and control characters) and policy actions before atomically updating `prepend_rules`, rolling back (with a detached 5s context) if recompilation or reload fails.
- `POST /api/providers/rules/{name}/refresh` requires auth + CSRF and validates provider names via `isValidProviderName` (non-empty, ≤128 bytes, rejects `..`, `/`, `\`, and control characters `<0x20` or `0x7f`). Errors are redacted and all calls are audit-logged.
- `POST /api/cache/flush` requires auth + CSRF, decodes strictly capped JSON bodies (1024 bytes), and restricts `target` to the allowlist `dns`, `fakeip`, or `all` (default `all`). Errors are redacted and all calls are audit-logged.

### 9. Secret-Redacted `compile-preview` Endpoint
- `POST /api/profiles/{id}/compile-preview` runs in-memory compilation without writing disk or reloading the kernel and returns only structural summaries (warnings, invariants, counts, and the first 200 redacted rule previews via `redact.Text`)—never raw base YAML, passwords, UUIDs, or subscription URLs.
- `GET/PUT /api/profiles/{id}/overrides` support weak `ETag` / `If-Match` optimistic concurrency (`412 Precondition Failed` with `code: "etag_mismatch"` on mismatch; mapped to CLI `ExitBusy` / `8`).

## Known Pre-Signing Boundary

During unsigned release phases (before OV/EV Authenticode or SignPath signing is configured), Windows SmartScreen may display an unknown-publisher prompt, and `starline-svc.exe` cannot yet enforce OS-verified Authenticode signature checks on IPC callers. Always verify `SHA256SUMS.txt` before executing downloaded binaries.

## Supported Versions

| Version | Security Fixes |
| --- | --- |
| `0.2.x` (current) | Supported |
| Older pre-releases | Not supported |
