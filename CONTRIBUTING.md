# Contributing to Starline

Thank you for helping improve Starline! Please review the guidelines and guardrails below before opening a pull request.

## Prerequisites

- **Go 1.25+** (`CGO_ENABLED=0`; uses pure Go SQLite via `modernc.org/sqlite`)
- **Node.js 22+** and **pnpm** (default Node.js package manager)
- Installer builds use **NSIS (`makensis`)**. Regenerating native icons requires **Python 3.10+** and **MinGW-w64 windres**.

## Repository Layout

```text
cmd/starline/          Desktop daemon, tray integration, embedded SPA, CLI
cmd/starlinectl/       Standalone console JSON CLI (HTTP thin client)
cmd/starline-svc/      Optional Windows privileged helper service (TUN & updates)
internal/              Core engine (api, compiler, yamlguard, store, secret, netguard, updater, svcpipc, winapp, ...)
web/                   React 19 + TypeScript + Tailwind v4 frontend
assets/                Generated README icon and multi-size starline.ico
scripts/               build-release.ps1, build-icons.py, sign-manifest.go
docs/                  ARCHITECTURE.md, PACKAGING.md, AGENT_GUIDE.md
```

## Local Development & Verification

Run the checks relevant to your changes before submitting a PR:

```powershell
# Backend static checks & tests (CI also verifies -tags embed_web and windows/arm64 builds)
$env:CGO_ENABLED = "0"
go vet ./...
go test -shuffle=on -count=1 ./...

# Linux / macOS race check (optional on Windows)
go test -race -shuffle=on -count=1 ./...

# Optional fuzz smoke checks on untrusted parsers
go test -fuzz=FuzzParseNodeLabel -fuzztime=5s ./internal/nodes
go test -fuzz=FuzzCompileSafe -fuzztime=5s ./internal/compiler

# Frontend token/contrast gates, unit tests (node --test), type check & production build
cd web
pnpm install --frozen-lockfile
pnpm run check
cd ..
```

The shared logo lives in [web/public/starline.svg](web/public/starline.svg). After changing it or the tray colors, regenerate the icons and the [Windows resource](docs/PACKAGING.md) from the repository root using a Python virtual environment.

```powershell
python -m pip install Pillow==12.0.0 resvg-py==0.6.0
python .\scripts\build-icons.py --preview dist\icons.png
windres -i packaging/windows/starline.rc -O coff -o cmd/starline/resource_windows_amd64.syso
```

## Non-Negotiable Guardrails

1. **Zero Secrets or Personal Data**: Never commit subscription URLs, tokens, node names, passwords, UUIDs, private relay IPs, Ed25519 private keys, runtime logs, SQLite databases, or machine-specific paths. CI runs `gitleaks` on every push and PR.
2. **MIT / GPL-3.0 Process Boundary**: Starline is **MIT**. Do **not** import, embed, copy, or statically link `mihomo` Go source code. Interactions must stay across the external subprocess + HTTP/YAML boundary.
3. **No JS Override Runtime**: Do **not** add `goja` or any JavaScript execution engine for subscription overrides. Keep overrides declarative (`balanced`/`long_conn` presets, filters, typed patches, and `prepend_rules`).
4. **Frontend Design & i18n Gates**:
   - Raw colors (`#hex`, `rgb()`, `rgba()`, `hsl()`, `oklch()`, `color-mix()`) are permitted **only** in `web/src/styles/tokens.css`, with 1:1 dark/light semantic key parity (`pnpm run lint:tokens`, which also checks `--glass-*`, `--prism-*`, `--ambient-*`, and `--cta-*` parity and runs `web/scripts/check-contrast.mjs` across all 24 `theme × preset × accent` combos).
   - Use `@radix-ui/react-select` via `components/ui/Select.tsx`—zero native `<select>` elements.
   - Keep a single `<Tooltip.Provider>` mounted at `web/src/App.tsx`.
   - Every user-visible string belongs in `web/src/i18n/zh-CN.ts` and `web/src/i18n/en-US.ts` (`en-US.ts` enforces compile-time parity via `satisfies`).
   - Do not apply `backdrop-filter` to high-frequency virtualized lists or large data tables (`LogStream`, `RulesPage`, `DataTable`).
5. **No Silent Security Bypasses**: All mutating `/api/*` endpoints must stay behind `withSecurity` (Bearer/Cookie + CSRF + JSON Content-Type). Do not relax `netguard`, `yamlguard`, `svcproto`, CSS/SVG sanitization, or `diagbundle` allowlists without a documented security review.

## Pull Request Workflow

1. Fork and create a focused branch from `main`.
2. Keep diffs small and targeted; avoid mixing unrelated refactors with bug fixes or features.
3. Use Conventional Commit prefixes (e.g., `feat:`, `fix:`, `docs:`, `security:`, `chore:`).
4. Include unit tests for behavior changes and verify `pnpm run check` / `go test -count=1 ./...` pass.
5. Update `docs/AGENT_GUIDE.md` when changing CLI flags or exit codes, `web/DESIGN.md` when changing design tokens/materials, and `SECURITY.md` when modifying security boundaries.
