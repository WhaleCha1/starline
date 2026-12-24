#!/usr/bin/env node
/**
 * starline Design Token Lint Gate
 *
 * Usage:
 *   node scripts/check-tokens.mjs                     # scan all of src/
 *   node scripts/check-tokens.mjs src/components/ui   # scan scoped path(s)
 *
 * Enforces:
 * 1. No raw #hex, rgb(a), hsl(a), oklch(, oklab(, hwb(, or color-mix( outside src/styles/tokens.css
 * 2. No arbitrary font-size classes (e.g. text-[11px], text-[12.5px], text-[0.75rem], text-[length:...])
 * 3. No mixing flex/inline-flex with line-clamp-* or line-clamp-* with cjk-truncate on the same class string
 * 4. 1:1 semantic token key parity between [data-theme="dark"] and [data-theme="light"] in tokens.css
 */

import fs from 'node:fs';
import path from 'node:path';
import process from 'node:process';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const WEB_ROOT = path.resolve(__dirname, '..');
const SRC_ROOT = path.join(WEB_ROOT, 'src');
const TOKENS_FILE = path.join(SRC_ROOT, 'styles', 'tokens.css');

const ALLOWED_EXTS = new Set(['.ts', '.tsx', '.css']);

const PARITY_PREFIXES = [
  '--surface-',
  '--border-',
  '--text-',
  '--accent-',
  '--status-',
  '--activity-',
  '--shadow-',
  '--seg-',
  '--flow-',
  '--cliff-',
  '--scrollbar-',
  '--toast-',
];

const COLOR_RULES = [
  {
    name: 'no-hex-color',
    regex: /(?<![A-Za-z0-9_&/])#(?:[0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})(?![A-Za-z0-9_-])/g,
    message: 'Hardcoded hex color found outside tokens.css; use a semantic token.',
  },
  {
    name: 'no-color-fn',
    regex: /\b(?:rgba?|hsla?|oklch|oklab|hwb|color-mix)\s*\(/gi,
    message: 'Hardcoded color function found outside tokens.css; use a semantic token.',
  },
  {
    name: 'no-arbitrary-font-size',
    regex: /\btext-\[(?:(?:\d+(?:\.\d+)?)(?:px|rem|em|pt|ch|vw|vh)|length:[^\]]+)\]/g,
    message:
      'Arbitrary font-size class found; use text-micro, text-xs, text-sm, text-base, text-title, or text-kpi.',
  },
];

function walk(targetPath, out = []) {
  if (!fs.existsSync(targetPath)) return out;
  const stat = fs.statSync(targetPath);
  if (stat.isFile()) {
    if (ALLOWED_EXTS.has(path.extname(targetPath))) {
      out.push(targetPath);
    }
    return out;
  }
  for (const entry of fs.readdirSync(targetPath, { withFileTypes: true })) {
    if (entry.name === 'node_modules' || entry.name === 'dist') continue;
    walk(path.join(targetPath, entry.name), out);
  }
  return out;
}

function stripCommentsForCss(content) {
  return content.replace(/\/\*[\s\S]*?\*\//g, (match) => match.replace(/[^\n]/g, ' '));
}

function stripCommentsForTs(content) {
  let out = '';
  let i = 0;
  let inSingle = false;
  let inDouble = false;
  let inTemplate = false;
  while (i < content.length) {
    const ch = content[i];
    const next = content[i + 1];
    if (inSingle) {
      out += ch;
      if (ch === '\\' && i + 1 < content.length) {
        out += content[i + 1];
        i += 2;
        continue;
      }
      if (ch === "'") inSingle = false;
      i += 1;
      continue;
    }
    if (inDouble) {
      out += ch;
      if (ch === '\\' && i + 1 < content.length) {
        out += content[i + 1];
        i += 2;
        continue;
      }
      if (ch === '"') inDouble = false;
      i += 1;
      continue;
    }
    if (inTemplate) {
      out += ch;
      if (ch === '\\' && i + 1 < content.length) {
        out += content[i + 1];
        i += 2;
        continue;
      }
      if (ch === '`') inTemplate = false;
      i += 1;
      continue;
    }
    if (ch === '/' && next === '*') {
      i += 2;
      out += '  ';
      while (i < content.length && !(content[i] === '*' && content[i + 1] === '/')) {
        out += content[i] === '\n' ? '\n' : ' ';
        i += 1;
      }
      if (i < content.length) {
        out += '  ';
        i += 2;
      }
      continue;
    }
    if (ch === '/' && next === '/') {
      while (i < content.length && content[i] !== '\n') {
        out += ' ';
        i += 1;
      }
      continue;
    }
    if (ch === "'") inSingle = true;
    else if (ch === '"') inDouble = true;
    else if (ch === '`') inTemplate = true;
    out += ch;
    i += 1;
  }
  return out;
}

function lineColAt(text, index) {
  const slice = text.slice(0, index);
  const lines = slice.split('\n');
  return { line: lines.length, col: lines[lines.length - 1].length + 1 };
}

function checkClassNameConflicts(filePath, content, violations) {
  const classLiteralRegex = /className\s*=\s*(?:"([^"]*)"|'([^']*)'|\{\s*`([^`]*)`\s*\})/g;
  let m;
  while ((m = classLiteralRegex.exec(content)) !== null) {
    const cls = m[1] ?? m[2] ?? m[3] ?? '';
    const tokens = cls.split(/\s+/).filter(Boolean);
    const hasFlex = tokens.some((t) => t === 'flex' || t === 'inline-flex');
    const hasClamp = tokens.some((t) => /^line-clamp-\d+$/.test(t));
    const hasCjkTruncate = tokens.includes('cjk-truncate');
    if (hasFlex && hasClamp) {
      const { line, col } = lineColAt(content, m.index);
      violations.push({
        file: path.relative(WEB_ROOT, filePath),
        line,
        col,
        rule: 'no-flex-with-line-clamp',
        match: cls.slice(0, 80),
        message: 'Do not mix flex/inline-flex with line-clamp-* on the same element.',
      });
    }
    if (hasClamp && hasCjkTruncate) {
      const { line, col } = lineColAt(content, m.index);
      violations.push({
        file: path.relative(WEB_ROOT, filePath),
        line,
        col,
        rule: 'no-clamp-with-cjk-truncate',
        match: cls.slice(0, 80),
        message: 'Do not mix line-clamp-* with .cjk-truncate on the same element.',
      });
    }
  }
}

function extractThemeBlock(css, selectorPattern) {
  const stripped = stripCommentsForCss(css);
  const m = stripped.match(selectorPattern);
  if (!m) return null;
  const start = stripped.indexOf('{', m.index);
  if (start === -1) return null;
  let depth = 0;
  let end = -1;
  for (let i = start; i < stripped.length; i += 1) {
    if (stripped[i] === '{') depth += 1;
    else if (stripped[i] === '}') {
      depth -= 1;
      if (depth === 0) {
        end = i;
        break;
      }
    }
  }
  if (end === -1) return null;
  return stripped.slice(start + 1, end);
}

function extractTokenKeys(block) {
  const keys = new Set();
  const propRegex = /^\s*(--[a-z0-9-]+)\s*:/gm;
  let m;
  while ((m = propRegex.exec(block)) !== null) {
    const key = m[1];
    if (PARITY_PREFIXES.some((prefix) => key.startsWith(prefix))) {
      keys.add(key);
    }
  }
  return keys;
}

function checkThemeParity(violations) {
  if (!fs.existsSync(TOKENS_FILE)) {
    violations.push({
      file: 'src/styles/tokens.css',
      line: 1,
      col: 1,
      rule: 'missing-tokens-file',
      match: 'tokens.css',
      message: 'src/styles/tokens.css does not exist.',
    });
    return;
  }
  const css = fs.readFileSync(TOKENS_FILE, 'utf8');
  const darkBlock = extractThemeBlock(css, /:root\s*,\s*\[data-theme="dark"\]\s*\{|\[data-theme="dark"\]\s*\{/);
  const lightBlock = extractThemeBlock(css, /\[data-theme="light"\]\s*\{/);

  if (!darkBlock || !lightBlock) {
    violations.push({
      file: 'src/styles/tokens.css',
      line: 1,
      col: 1,
      rule: 'theme-block-missing',
      match: !darkBlock ? 'dark' : 'light',
      message: 'Both [data-theme="dark"] and [data-theme="light"] blocks must exist.',
    });
    return;
  }

  const darkKeys = extractTokenKeys(darkBlock);
  const lightKeys = extractTokenKeys(lightBlock);

  for (const key of darkKeys) {
    if (!lightKeys.has(key)) {
      violations.push({
        file: 'src/styles/tokens.css',
        line: 1,
        col: 1,
        rule: 'theme-parity-missing-light',
        match: key,
        message: `Token ${key} is defined in dark theme but missing in light theme.`,
      });
    }
  }
  for (const key of lightKeys) {
    if (!darkKeys.has(key)) {
      violations.push({
        file: 'src/styles/tokens.css',
        line: 1,
        col: 1,
        rule: 'theme-parity-missing-dark',
        match: key,
        message: `Token ${key} is defined in light theme but missing in dark theme.`,
      });
    }
  }
}

function main() {
  const args = process.argv.slice(2);
  const targets =
    args.length > 0 ? args.map((p) => path.resolve(WEB_ROOT, p)) : [SRC_ROOT];

  const files = [];
  for (const target of targets) {
    walk(target, files);
  }

  const violations = [];
  checkThemeParity(violations);

  for (const filePath of files) {
    if (path.resolve(filePath) === path.resolve(TOKENS_FILE)) continue;
    const raw = fs.readFileSync(filePath, 'utf8');
    const isCss = path.extname(filePath) === '.css';
    const stripped = isCss ? stripCommentsForCss(raw) : stripCommentsForTs(raw);

    for (const rule of COLOR_RULES) {
      rule.regex.lastIndex = 0;
      let m;
      while ((m = rule.regex.exec(stripped)) !== null) {
        const { line, col } = lineColAt(stripped, m.index);
        violations.push({
          file: path.relative(WEB_ROOT, filePath),
          line,
          col,
          rule: rule.name,
          match: m[0],
          message: rule.message,
        });
      }
    }

    if (!isCss) {
      checkClassNameConflicts(filePath, stripped, violations);
    }
  }

  if (violations.length > 0) {
    console.error(`\n✖ Token lint failed with ${violations.length} violation(s):\n`);
    for (const v of violations) {
      console.error(`  ${v.file}:${v.line}:${v.col}  [${v.rule}] "${v.match}"\n    ${v.message}`);
    }
    console.error('');
    process.exit(1);
  }

  console.log(
    `✓ Token lint passed (${files.length} file(s) scanned; dark/light parity verified).`,
  );
}

main();
