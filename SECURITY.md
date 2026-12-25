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
- **Loopback only**: HTTP listeners bind strictly to loopback addresses and enforce `Host` validation (`127.0.0.1:<port>` or `localhost:<port>`).
- **Bearer & Session Cookie + CSRF**:
  - Daemon startup generates a 32-byte `crypto/rand` token (fails closed on CSPRNG error, never degrades to timestamps) stored in a restricted-ACL `run/control.token` file and removed on shutdown.
  - All protected `/api/*` routes require either `Authorization: Bearer <token>` (used by `starlinectl.exe`) or the server-issued `HttpOnly; SameSite=Strict` session cookie (`starline_sid`).
  - Mutating cookie-authenticated requests (`POST`/`PUT`/`PATCH`/`DELETE`) must also present a matching `X-Starline-CSRF` header and `Content-Type: application/json` (when carrying a body; `PUT /api/theme/custom.css` also permits `text/css` and `text/plain`, and `POST /api/theme/assets` also permits `multipart/form-data`).
  - Requests with `Sec-Fetch-Site: cross-site` or disallowed `Origin` headers are rejected. Empty `Origin` is **not** exempt from auth/CSRF.
  - Unauthenticated `GET /api/health` returns only `{"ok": true}` without exposing version, database path, or metrics.
  - Development CORS (`localhost:5173`) is **disabled by default** and enabled only with explicit `--allow-dev-cors`.
- **SSE Domain Event Stream (`GET /api/events`)**:
  - Protected by the same `withSecurity` middleware (requires `Authorization: Bearer <token>` or same-origin `starline_sid` cookie, plus strict `Host`, `Origin`, and `Sec-Fetch-Site` validation). Returns `503` if the event bus is not configured.
  - Subscribes before taking the control-plane `snapshot` and replaying from `since_id` / `Last-Event-ID`, deduplicating by monotonic event ID.
  - Bounded memory (`DefaultRingCapacity = 256` retained events; `DefaultSubscriberBufSize = 64` per client). Replay gaps (`replay_gap`), post-restart cursors beyond current `snapID` (`stale_cursor`), and slow-client overflows (`overflow`) emit an `event: dropped` frame instead of blocking or leaking memory. Keepalives are written every 15s with a 5s write deadline.

### 2. Credential & Subscription Encryption
- Subscription URLs and stored YAML payloads are encrypted using **Windows `CurrentUser` DPAPI** (`CryptProtectData` / `CryptUnprotectData` via pure syscall, zero CGO) and persisted as SQLite `BLOB` columns.
- The API never returns raw subscription URLs, DPAPI ciphertexts, node passwords, UUIDs, tokens, or unredacted YAML bodies.

### 3. SSRF Protection (`internal/netguard`)
- Outbound fetches (subscriptions, Geo assets, updates) allow only `http` / `https`.
- Redirects are validated hop-by-hop (maximum 5 hops).
- Loopback, RFC 1918 private networks, CGNAT (`100.64.0.0/10`), link-local, multicast, unspecified, broadcast, IPv6 ULA/link-local, and IPv4-mapped IPv6 addresses are blocked.
- Resolved IPs are re-verified at dial time to mitigate DNS rebinding.

### 4. Privileged Service, Named Pipe & `%ProgramData%` Hardening
- Only the optional `starline-svc.exe` Windows Service runs elevated (for TUN toggling and signed kernel upgrades). The UI daemon (`starline.exe`) never stays elevated.
- **Named Pipe IPC (`internal/svcpipc`)**:
  - Protected SDDL DACL: `D:P(A;;GA;;;SY)(A;;GA;;;BA)` plus `(A;;GRGW;;;<allowedUserSID>)` for the recorded install user. (Note: `GRGW` includes `FILE_CREATE_PIPE_INSTANCE` for non-elevated listener/test compatibility; see the pre-signing boundary below.)
  - Uses `FILE_FLAG_FIRST_PIPE_INSTANCE` to prevent pipe squatting.
  - Verifies client process identity via `GetNamedPipeClientProcessId` and caller directory checks (without OS-verified Authenticode signature checks until code signing is enabled).
- **`%ProgramData%\starline` exclusive directories & Session 0 logs**:
  - Base (`%ProgramData%\starline`), `bin`, and `run` directories take ownership (`BUILTIN\Administrators`) and enforce protected DACL `O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)` to defeat pre-created directory LPE, rejecting symlinks/reparse points.
  - Rotating Session 0 service logs (`%ProgramData%\starline\logs\starline-svc.log`, 5 MB max × 2 backups, uncompressed) create the log directory with `0o700` and verify `isReparsePoint` both before and after `MkdirAll` (falling back to `io.Discard` in service mode if validation fails).
- **Atomic Job Object binding**:
  - `startSuspendedKernelProcess` spawns `mihomo.exe` with `CREATE_NO_WINDOW | CREATE_SUSPENDED`, attaches it to a `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` Job Object before `ResumeThread`, and terminates it on attach/resume failure so child kernels cannot escape service supervision.
- **YAML byte-stream sanitization (`internal/svcproto`)**:
  - Clients push compiled YAML bytes over IPC instead of file paths (eliminating TOCTOU/symlink privilege escalation).
  - Strips `script`, `scripts`, `external-ui*`, `external-controller-*`, and `secret`; forces a loopback controller with a fresh 32-byte CSPRNG secret; blocks path traversal (`..`), UNC paths, drive prefixes, and reserved Windows device names; validates `tun` strictly against an allowlist.

### 5. Custom CSS & Local Asset Sandbox
- **Custom CSS (`PUT /api/theme/custom.css`)**: Protected by auth + CSRF, capped at **256 KiB**, and rejects remote `@import` (`http://`, `https://`, `//`), `javascript:`, `expression(`, `behavior:`, `-moz-binding`, and `<script`. `GET /api/theme/custom.css` remains authenticated (via same-origin `starline_sid` cookie or Bearer token) and is served with `Content-Type: text/css; charset=utf-8`, `Cache-Control: no-store`, and `X-Content-Type-Options: nosniff`.
- **Theme Assets (`GET/POST/DELETE /api/theme/assets/*`)**:
  - All endpoints remain authenticated (write/delete require auth + CSRF; `GET` accepts same-origin `starline_sid` cookie or Bearer token). Uploads are capped at **4 MiB**.
  - Strict basename validation (blocks `..`, `/`, `\`, empty names, dotfiles) and safe filename sanitization (`[a-zA-Z0-9._-]`).
  - Extension allowlist (`.png`, `.jpg`, `.jpeg`, `.webp`, `.svg`) paired with magic-byte validation.
  - All responses set `X-Content-Type-Options: nosniff`; `.svg` uploads reject `<script`, `onload`, `onerror`, and `javascript:`, and are served with `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; sandbox`.
- **Recovery Escape Hatch**: Appending `?safe-theme=1` bypasses custom CSS and background images in the UI so a broken stylesheet can never lock out the user.

### 6. Ed25519-Verified Kernel Updates (`internal/updater`)
- Callers pass **only a target semver string**—never download URLs or filesystem paths.
- Manifests are fetched from a fixed URL over `netguard` and verified with a trusted **Ed25519** public key.
- Downloaded binaries must match both `size_bytes` and constant-time `sha256`, pass optional preflight checks, and swap atomically with `*.bak` backup and automatic rollback on failure.

### 7. Diagnostic Bundles & Redaction
- `internal/diagbundle` exports strictly allowlisted metadata JSON files plus redacted `*.jsonl` logs (skipping symlinks and subdirectories, stripping sensitive keys such as `url`, `token`, `secret`, `password`, `uuid`, `cookie`, `dpapi`, `content_yaml`).
- `internal/redact` scrubs URL userinfo, Basic/Bearer tokens, common subscription path/query parameters, and sensitive headers across logs and API responses.

### 8. Quick-Rule, Provider Refresh & Cache Flush Controls
- `POST /api/profiles/active/quick-rule` validates hostnames (strips port/whitespace, rejects commas, newlines, spaces, and control characters) and policy actions before atomically updating `prepend_rules`, rolling back if recompilation or reload fails.
- `POST /api/providers/rules/{name}/refresh` requires auth + CSRF and validates provider names via `isValidProviderName` (non-empty, ≤128 bytes, rejects `..`, `/`, `\`, and control characters `<0x20` or `0x7f`). Errors are redacted and all calls are audit-logged.
- `POST /api/cache/flush` requires auth + CSRF, decodes strictly capped JSON bodies (1024 bytes), and restricts `target` to the allowlist `dns`, `fakeip`, or `all` (default `all`). Errors are redacted and all calls are audit-logged.

### 9. Secret-Redacted `compile-preview` Endpoint
- `POST /api/profiles/{id}/compile-preview` runs in-memory compilation without writing disk or reloading the kernel and returns only structural summaries (warnings, invariants, counts, and the first 200 redacted rule previews via `redact.Text`)—never raw base YAML, passwords, UUIDs, or subscription URLs.
- `GET/PUT /api/profiles/{id}/overrides` support weak `ETag` / `If-Match` optimistic concurrency (`412 Precondition Failed` with `code: "etag_mismatch"` on mismatch).

## Known Pre-Signing Boundary

During unsigned release phases (before OV/EV Authenticode or SignPath signing is configured), Windows SmartScreen may display an unknown-publisher prompt, and `starline-svc.exe` cannot yet enforce OS-verified Authenticode signature checks on IPC callers. Always verify `SHA256SUMS.txt` before executing downloaded binaries.

## Supported Versions

| Version | Security Fixes |
| --- | --- |
| `0.2.x` (current) | Supported |
| Older pre-releases | Not supported |
