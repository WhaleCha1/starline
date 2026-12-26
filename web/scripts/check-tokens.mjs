#!/usr/bin/env node
/**
 * starline Design Token Lint Gate
 *
 * Usage:
 *   node scripts/check-tokens.mjs                     # scan all of src/ + WCAG contrast gate
 *   node scripts/check-tokens.mjs src/components/ui   # scan scoped path(s)
 *
 * Enforces:
 * 1. No raw #hex, rgb(a), hsl(a), oklch(, oklab(, hwb(, or color-mix( outside src/styles/tokens.css
 * 2. No arbitrary font-size classes (incl. clamp/calc/var) or raw CSS font-size units
 * 3. No mixing flex/inline-flex with line-clamp-* or line-clamp-* with cjk-truncate
 *    in className literals, cn(...), or cva(...) calls
 * 4. Semantic token key parity across dark/light themes, presets, accents,
 *    and [data-surface="solid"] vs @media (prefers-reduced-transparency: reduce)
 * 5. WCAG 2.2 AA & SC 1.4.11 contrast across all 24 theme×preset×accent combinations
 */

import fs from 'node:fs';
import path from 'node:path';
import process from 'node:process';
import { fileURLToPath } from 'node:url';
import { checkContrast } from './check-contrast.mjs';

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
  '--glass-',
  '--prism-',
  '--ambient-',
  '--cta-',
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
    regex: /\btext-\[(?:(?:\d+(?:\.\d+)?)(?:px|rem|em|pt|ch|vw|vh)|(?:length|clamp|calc|var):[^\]]+|(?:clamp|calc|var)\([^\]]*\))\]/g,
    message:
      'Arbitrary font-size class found; use text-micro, text-xs, text-sm, text-base, text-title, text-heading, or text-kpi.',
  },
];

const CSS_RAW_FONT_SIZE_RULE = {
  name: 'no-raw-css-font-size',
  regex: /\bfont-size\s*:\s*(?:\d+(?:\.\d+)?(?:px|rem|em|pt)|clamp\(|calc\()/gi,
  message: 'Raw CSS font-size found outside tokens.css; use a typography token variable.',
};

const REGEX_PREV_KEYWORDS = new Set([
  'return',
  'case',
  'throw',
  'in',
  'of',
  'typeof',
  'void',
  'delete',
  'new',
  'await',
  'yield',
  'else',
  'do',
]);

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

function canStartRegex(out) {
  const trimmed = out.replace(/\s+$/, '');
  if (trimmed.length === 0) return true;
  const last = trimmed[trimmed.length - 1];
  if ('=([,;:?!{&|^~+-*/%<>'.includes(last)) return true;
  const wordMatch = trimmed.match(/([A-Za-z_$][A-Za-z0-9_$]*)$/);
  if (wordMatch && REGEX_PREV_KEYWORDS.has(wordMatch[1])) return true;
  return false;
}

function stripCommentsForTs(content) {
  let out = '';
  let i = 0;
  let inSingle = false;
  let inDouble = false;
  let inTemplate = false;
  let inRegex = false;
  let inRegexClass = false;
  const templateBraceDepths = [];

  while (i < content.length) {
    const ch = content[i];
    const next = content[i + 1];

    if (inRegex) {
      out += ch;
      if (ch === '\\' && i + 1 < content.length) {
        out += next;
        i += 2;
        continue;
      }
      if (ch === '[') inRegexClass = true;
      else if (ch === ']') inRegexClass = false;
      else if (ch === '/' && !inRegexClass) inRegex = false;
      else if (ch === '\n') {
        inRegex = false;
        inRegexClass = false;
      }
      i += 1;
      continue;
    }

    if (inSingle) {
      out += ch;
      if (ch === '\\' && i + 1 < content.length) {
        out += next;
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
        out += next;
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
        out += next;
        i += 2;
        continue;
      }
      if (ch === '$' && next === '{') {
        out += '{';
        templateBraceDepths.push(1);
        inTemplate = false;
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

    if (templateBraceDepths.length > 0) {
      if (ch === '{') {
        templateBraceDepths[templateBraceDepths.length - 1] += 1;
      } else if (ch === '}') {
        templateBraceDepths[templateBraceDepths.length - 1] -= 1;
        if (templateBraceDepths[templateBraceDepths.length - 1] === 0) {
          templateBraceDepths.pop();
          out += '}';
          inTemplate = true;
          i += 1;
          continue;
        }
      }
    }

    if (ch === '/' && next !== '/' && next !== '*' && canStartRegex(out)) {
      inRegex = true;
      inRegexClass = false;
    } else if (ch === "'") inSingle = true;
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

function inspectClassFragment(filePath, content, index, cls, violations) {
  const tokens = cls.split(/\s+/).filter(Boolean);
  const hasFlex = tokens.some((t) => t === 'flex' || t === 'inline-flex');
  const hasClamp = tokens.some((t) => /^line-clamp-\d+$/.test(t));
  const hasCjkTruncate = tokens.includes('cjk-truncate');
  if (hasFlex && hasClamp) {
    const { line, col } = lineColAt(content, index);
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
    const { line, col } = lineColAt(content, index);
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

function checkClassNameConflicts(filePath, content, violations) {
  // Literal className="..." / className='...' / className={`...`}
  const classLiteralRegex = /className\s*=\s*(?:"([^"]*)"|'([^']*)'|\{\s*`([^`]*)`\s*\})/g;
  let m;
  while ((m = classLiteralRegex.exec(content)) !== null) {
    const cls = m[1] ?? m[2] ?? m[3] ?? '';
    inspectClassFragment(filePath, content, m.index, cls, violations);
  }

  // String literals inside cn(...), cva(...), and className={...} expressions
  const callRegex = /\b(?:cn|cva)\s*\(/g;
  while ((m = callRegex.exec(content)) !== null) {
    let depth = 1;
    let i = callRegex.lastIndex;
    while (i < content.length && depth > 0) {
      const ch = content[i];
      if (ch === '"' || ch === "'" || ch === '`') {
        const quote = ch;
        const strStart = i + 1;
        i += 1;
        while (i < content.length) {
          if (content[i] === '\\' && i + 1 < content.length) {
            i += 2;
            continue;
          }
          if (content[i] === quote) break;
          i += 1;
        }
        const rawStr = content.slice(strStart, i);
        inspectClassFragment(filePath, content, strStart, rawStr, violations);
      } else if (ch === '(') {
        depth += 1;
      } else if (ch === ')') {
        depth -= 1;
      }
      i += 1;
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

function checkPairParity(labelA, blockA, labelB, blockB, violations) {
  if (!blockA || !blockB) {
    violations.push({
      file: 'src/styles/tokens.css',
      line: 1,
      col: 1,
      rule: 'theme-block-missing',
      match: !blockA ? labelA : labelB,
      message: `Both ${labelA} and ${labelB} blocks must exist.`,
    });
    return;
  }
  const keysA = extractTokenKeys(blockA);
  const keysB = extractTokenKeys(blockB);
  for (const key of keysA) {
    if (!keysB.has(key)) {
      violations.push({
        file: 'src/styles/tokens.css',
        line: 1,
        col: 1,
        rule: 'theme-parity-missing',
        match: key,
        message: `Token ${key} is defined in ${labelA} but missing in ${labelB}.`,
      });
    }
  }
  for (const key of keysB) {
    if (!keysA.has(key)) {
      violations.push({
        file: 'src/styles/tokens.css',
        line: 1,
        col: 1,
        rule: 'theme-parity-missing',
        match: key,
        message: `Token ${key} is defined in ${labelB} but missing in ${labelA}.`,
      });
    }
  }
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

  checkPairParity(
    'dark',
    extractThemeBlock(css, /:root\s*,\s*\[data-theme="dark"\]\s*\{|\[data-theme="dark"\]\s*\{/),
    'light',
    extractThemeBlock(css, /\[data-theme="light"\]\s*\{/),
    violations,
  );

  for (const preset of ['arctic', 'graphite']) {
    checkPairParity(
      `dark/${preset}`,
      extractThemeBlock(css, new RegExp(`\\[data-theme="dark"\\]\\[data-preset="${preset}"\\]\\s*\\{`)),
      `light/${preset}`,
      extractThemeBlock(css, new RegExp(`\\[data-theme="light"\\]\\[data-preset="${preset}"\\]\\s*\\{`)),
      violations,
    );
  }

  for (const accent of ['teal', 'violet', 'amber']) {
    checkPairParity(
      `dark/${accent}`,
      extractThemeBlock(css, new RegExp(`\\[data-theme="dark"\\]\\[data-accent="${accent}"\\]\\s*\\{`)),
      `light/${accent}`,
      extractThemeBlock(css, new RegExp(`\\[data-theme="light"\\]\\[data-accent="${accent}"\\]\\s*\\{`)),
      violations,
    );
  }

  const reducedMedia = extractThemeBlock(css, /@media\s*\(\s*prefers-reduced-transparency\s*:\s*reduce\s*\)\s*\{/);
  checkPairParity(
    'data-surface=solid',
    extractThemeBlock(css, /\[data-surface="solid"\][\s\S]*?\{/),
    'prefers-reduced-transparency',
    reducedMedia ? extractThemeBlock(reducedMedia, /:root[\s\S]*?\{/) : null,
    violations,
  );
}

function main() {
  const args = process.argv.slice(2);
  const fullScan = args.length === 0;
  const targets = fullScan ? [SRC_ROOT] : args.map((p) => path.resolve(WEB_ROOT, p));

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

    const rules = isCss ? [...COLOR_RULES, CSS_RAW_FONT_SIZE_RULE] : COLOR_RULES;
    for (const rule of rules) {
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

  let contrastChecks = 0;
  if (fullScan || targets.some((t) => path.resolve(t) === path.resolve(TOKENS_FILE) || path.resolve(t) === path.resolve(path.dirname(TOKENS_FILE)))) {
    const contrastResult = checkContrast(TOKENS_FILE);
    contrastChecks = contrastResult.checks;
    for (const v of contrastResult.violations) {
      violations.push({
        file: 'src/styles/tokens.css',
        line: 1,
        col: 1,
        rule: 'wcag-contrast',
        match: `${v.combo} ${v.pair}`,
        message: `${v.ratio.toFixed(2)}:1 < ${v.min.toFixed(1)}:1${v.message ? ` (${v.message})` : ''}`,
      });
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

  const extra = contrastChecks > 0 ? `; WCAG contrast verified (${contrastChecks} checks)` : '';
  console.log(
    `✓ Token lint passed (${files.length} file(s) scanned; theme/preset/accent/solid parity verified${extra}).`,
  );
}

main();
