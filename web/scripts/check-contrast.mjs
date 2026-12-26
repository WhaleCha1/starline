#!/usr/bin/env node
/**
 * Starline WCAG 2.2 AA Contrast Gate (Zero-Dependency)
 *
 * Verifies all 24 theme x preset x accent combinations across:
 * - Solid elevation surfaces (sidebar, sunken, canvas, raised, overlay, hover, selected)
 * - Composited frosted glass surfaces over worst-case prism/glow/ribbon hotspot
 * - Active frosted nav item over sidebar & hotspot
 * - Worst-case custom wallpaper scrims (#000000 and #ffffff behind --glass-bg-scrim)
 * - --accent-primary on surfaces, --text-on-accent on accent/hover/all CTA stops (rest + hover brightness 1.06)
 * - Paired semantic status badges (--status-*-fg on solid & /45 composited)
 * - SC 1.4.11 non-text UI boundary (>= 3.0:1) for --border-control and --border-focus
 */

import fs from 'node:fs';
import path from 'node:path';
import process from 'node:process';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const DEFAULT_TOKENS_FILE = path.resolve(__dirname, '..', 'src', 'styles', 'tokens.css');

function stripComments(css) {
  return css.replace(/\/\*[\s\S]*?\*\//g, '');
}

function parseBlock(css, selectorRegex) {
  const m = css.match(selectorRegex);
  if (!m) return {};
  const start = css.indexOf('{', m.index);
  if (start === -1) return {};
  let depth = 0;
  let end = -1;
  for (let i = start; i < css.length; i += 1) {
    if (css[i] === '{') depth += 1;
    else if (css[i] === '}') {
      depth -= 1;
      if (depth === 0) {
        end = i;
        break;
      }
    }
  }
  if (end === -1) return {};
  const body = css.slice(start + 1, end);
  const out = {};
  const propRe = /^\s*(--[a-z0-9-]+)\s*:\s*([^;]+);/gm;
  let pm;
  while ((pm = propRe.exec(body)) !== null) {
    out[pm[1]] = pm[2].trim();
  }
  return out;
}

function resolveVar(val, map, depth = 0) {
  if (depth > 10 || typeof val !== 'string') return val;
  return val.replace(/var\((--[a-z0-9-]+)\)/g, (_, name) =>
    Object.prototype.hasOwnProperty.call(map, name)
      ? resolveVar(map[name], map, depth + 1)
      : `var(${name})`,
  );
}

function parseColor(raw) {
  const s = String(raw || '').trim();
  if (s === 'transparent') return [0, 0, 0, 0];
  let m = s.match(/^#([0-9a-fA-F]{6})$/);
  if (m) {
    const h = m[1];
    return [
      parseInt(h.slice(0, 2), 16),
      parseInt(h.slice(2, 4), 16),
      parseInt(h.slice(4, 6), 16),
      1,
    ];
  }
  m = s.match(/^#([0-9a-fA-F]{3})$/);
  if (m) {
    const h = m[1];
    return [
      parseInt(h[0] + h[0], 16),
      parseInt(h[1] + h[1], 16),
      parseInt(h[2] + h[2], 16),
      1,
    ];
  }
  m = s.match(/^rgba?\(([^)]+)\)$/i);
  if (m) {
    const p = m[1].split(',').map((x) => Number.parseFloat(x.trim()));
    if (p.length >= 3 && p.every((n) => Number.isFinite(n))) {
      return [p[0], p[1], p[2], p.length >= 4 && Number.isFinite(p[3]) ? p[3] : 1];
    }
  }
  return null;
}

function composite(fg, bg) {
  const [fr, fg_, fb, fa] = fg;
  const [br, bg_, bb, ba] = bg;
  const oa = fa + ba * (1 - fa);
  if (oa === 0) return [0, 0, 0, 0];
  return [
    (fr * fa + br * ba * (1 - fa)) / oa,
    (fg_ * fa + bg_ * ba * (1 - fa)) / oa,
    (fb * fa + bb * ba * (1 - fa)) / oa,
    oa,
  ];
}

function luminance(c) {
  const lin = (v) => {
    const s = v / 255;
    return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * lin(c[0]) + 0.7152 * lin(c[1]) + 0.0722 * lin(c[2]);
}

function contrastRatio(c1, c2) {
  const l1 = luminance(c1);
  const l2 = luminance(c2);
  return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
}

function brighten(c, factor) {
  return [Math.min(255, c[0] * factor), Math.min(255, c[1] * factor), Math.min(255, c[2] * factor), c[3]];
}

export function checkContrast(tokensFile = DEFAULT_TOKENS_FILE) {
  const violations = [];
  if (!fs.existsSync(tokensFile)) {
    return [{ combo: 'global', pair: 'tokens.css', ratio: 0, min: 4.5, message: 'Missing tokens.css' }];
  }
  const css = stripComments(fs.readFileSync(tokensFile, 'utf8'));
  const base = parseBlock(css, /:root\s*\{/);
  const darkBase = { ...base, ...parseBlock(css, /:root\s*,\s*\[data-theme="dark"\]\s*\{/) };
  const lightBase = { ...base, ...parseBlock(css, /\[data-theme="light"\]\s*\{/) };

  const presets = ['obsidian', 'arctic', 'graphite'];
  const accents = ['starlight', 'teal', 'violet', 'amber'];
  let checks = 0;

  const assertMin = (combo, pair, r, min) => {
    checks += 1;
    if (r < min) {
      violations.push({ combo, pair, ratio: r, min });
    }
  };

  for (const [theme, tbase] of [['dark', darkBase], ['light', lightBase]]) {
    for (const preset of presets) {
      const pOver = preset === 'obsidian'
        ? {}
        : parseBlock(css, new RegExp(`\\[data-theme="${theme}"\\]\\[data-preset="${preset}"\\]\\s*\\{`));
      for (const accent of accents) {
        const aOver = accent === 'starlight'
          ? {}
          : parseBlock(css, new RegExp(`\\[data-theme="${theme}"\\]\\[data-accent="${accent}"\\]\\s*\\{`));
        const v = { ...tbase, ...pOver, ...aOver };
        const get = (k) => {
          const c = parseColor(resolveVar(v[k], v));
          if (!c) {
            violations.push({ combo: `${theme}/${preset}/${accent}`, pair: k, ratio: 0, min: 4.5, message: `Unparseable color: ${v[k]}` });
            return [0, 0, 0, 1];
          }
          return c;
        };

        const combo = `${theme}/${preset}/${accent}`;
        const canvas = get('--surface-canvas');
        const sidebar = get('--surface-sidebar');
        const raised = get('--surface-raised');
        const sunken = get('--surface-sunken');
        const selected = get('--surface-selected');

        // Worst-case hotspot stack over canvas
        let beam = composite(get('--prism-beam-core'), canvas);
        beam = composite(get('--prism-beam-halo'), beam);
        beam = composite(get('--ambient-glow-1'), beam);
        beam = composite(get('--glass-ribbon-1'), beam);
        beam = composite(get('--glass-ribbon-pearl'), beam);

        const scrim = get('--glass-bg-scrim');
        const scrimWorst = theme === 'dark' ? composite(scrim, [255, 255, 255, 1]) : composite(scrim, [0, 0, 0, 1]);

        const surfaces = [
          ['sidebar', sidebar],
          ['sunken', sunken],
          ['canvas', canvas],
          ['raised', raised],
          ['overlay', get('--surface-overlay')],
          ['hover', get('--surface-hover')],
          ['selected', selected],
          ['glass@beam', composite(get('--surface-glass'), beam)],
          ['topbar@beam', composite(get('--surface-glass-topbar'), beam)],
          ['sidebar@beam', composite(get('--surface-glass-sidebar'), beam)],
          ['overlay@beam', composite(get('--surface-glass-overlay'), beam)],
          ['trough@beam', composite(get('--surface-glass-trough'), beam)],
          ['nav-active@sidebar', composite(get('--surface-glass-nav-active'), sidebar)],
          ['nav-active@sidebar_beam', composite(get('--surface-glass-nav-active'), composite(get('--surface-glass-sidebar'), beam))],
          ['selected/75@raised', composite([selected[0], selected[1], selected[2], 0.75], raised)],
          ['selected/75@glass_beam', composite([selected[0], selected[1], selected[2], 0.75], composite(get('--surface-glass-overlay'), beam))],
          ['scrim@worst', scrimWorst],
        ];

        for (const [sname, bg] of surfaces) {
          for (const tk of ['--text-primary', '--text-secondary', '--text-tertiary', '--text-faint', '--text-danger']) {
            assertMin(combo, `${tk} on ${sname}`, contrastRatio(get(tk), bg), 4.5);
          }
          assertMin(combo, `--accent-primary on ${sname}`, contrastRatio(get('--accent-primary'), bg), 4.5);
        }

        // Accent on accent-soft (solid & /60 button)
        const asoft = get('--accent-soft');
        assertMin(combo, '--accent-primary on --accent-soft', contrastRatio(get('--accent-primary'), asoft), 4.5);
        assertMin(combo, '--accent-primary on accent-soft/60@glass_beam', contrastRatio(get('--accent-primary'), composite([asoft[0], asoft[1], asoft[2], 0.6], composite(get('--surface-glass'), beam))), 4.5);

        // text-on-accent on accent/hover/CTA gradient stops (rest + hover brightness 1.06)
        const onAcc = get('--text-on-accent');
        assertMin(combo, '--text-on-accent on --accent-primary', contrastRatio(onAcc, get('--accent-primary')), 4.5);
        assertMin(combo, '--text-on-accent on --accent-hover', contrastRatio(onAcc, get('--accent-hover')), 4.5);
        const ctaRaw = resolveVar(v['--cta-surface'], v) || '';
        const stops = ctaRaw.match(/#[0-9a-fA-F]{6}/g) || [];
        for (const stop of stops) {
          const sc = parseColor(stop);
          assertMin(combo, `--text-on-accent on CTA ${stop}`, contrastRatio(onAcc, sc), 4.5);
          assertMin(combo, `--text-on-accent on CTA hover(1.06) ${stop}`, contrastRatio(onAcc, brighten(sc, 1.06)), 4.5);
        }

        // Paired status badges (solid & /45 over raised/hover/glass_beam)
        for (const sk of ['ok', 'warn', 'err', 'drift', 'info']) {
          const fg = get(`--status-${sk}-fg`);
          const sbg = get(`--status-${sk}-bg`);
          assertMin(combo, `status-${sk}-fg on status-${sk}-bg`, contrastRatio(fg, sbg), 4.5);
          for (const [bn, bg] of [['raised', raised], ['hover', get('--surface-hover')], ['glass@beam', composite(get('--surface-glass'), beam)]]) {
            assertMin(combo, `status-${sk}-fg on status-${sk}-bg/45@${bn}`, contrastRatio(fg, composite([sbg[0], sbg[1], sbg[2], 0.45], bg)), 4.5);
          }
        }

        // SC 1.4.11 non-text UI contrast (>= 3.0:1) for control border & focus ring
        const borderCtrl = get('--border-control');
        for (const [bn, bg] of [['canvas', canvas], ['raised', raised], ['sunken', sunken]]) {
          assertMin(combo, `--border-control vs ${bn}`, contrastRatio(composite(borderCtrl, bg), bg), 3.0);
        }
        assertMin(combo, '--border-focus vs canvas', contrastRatio(get('--border-focus'), canvas), 3.0);
        assertMin(combo, '--border-focus vs selected', contrastRatio(get('--border-focus'), selected), 3.0);
      }
    }
  }

  return { checks, violations };
}

function main() {
  const result = checkContrast();
  if (result.violations.length > 0) {
    console.error(`\n✖ WCAG contrast gate failed with ${result.violations.length} violation(s):\n`);
    for (const v of result.violations.slice(0, 40)) {
      console.error(`  ${v.combo}  [${v.pair}]  ${v.ratio.toFixed(2)}:1 < ${v.min.toFixed(1)}:1${v.message ? ` (${v.message})` : ''}`);
    }
    if (result.violations.length > 40) {
      console.error(`  ... and ${result.violations.length - 40} more`);
    }
    console.error('');
    process.exit(1);
  }
  console.log(`✓ WCAG 2.2 AA/SC 1.4.11 contrast passed (24 theme×preset×accent combos, ${result.checks} checks).`);
}

if (process.argv[1] && path.resolve(process.argv[1]) === __filename) {
  main();
}
