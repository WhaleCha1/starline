import type { ActiveConnection } from '../../types';

const CSV_FORMULA_PREFIX_RE = /^[\s]*[=+\-@\t\r]/;

/**
 * Formula-injection safe RFC 4180 CSV cell escaping (CWE-1236).
 * Numeric values are emitted verbatim; string values starting with
 * spreadsheet formula triggers (=, +, -, @, tab, CR) are prefixed with `'`.
 */
export function escapeCsvCell(value: string | number | boolean | null | undefined): string {
  if (value === null || value === undefined) return '';
  if (typeof value === 'number') {
    return Number.isFinite(value) ? String(value) : '';
  }
  if (typeof value === 'boolean') {
    return value ? 'true' : 'false';
  }
  const str = String(value);
  const safe = CSV_FORMULA_PREFIX_RE.test(str) ? `'${str}` : str;
  if (/[",\r\n]/.test(safe) || safe !== str) {
    return `"${safe.replace(/"/g, '""')}"`;
  }
  return safe;
}

export interface ExportableConnectionRow {
  id: string;
  host: string;
  dst_ip: string;
  dst_port: string | number;
  network: string;
  process: string;
  rule: string;
  rule_payload: string;
  chain: string[];
  open_ts: string;
  duration_ms: number;
  idle_ms: number;
  up_bytes: number;
  down_bytes: number;
  total_bytes: number;
}

export function buildExportRows(
  connections: ActiveConnection[],
  elapsedMs: number,
): ExportableConnectionRow[] {
  return connections.map((c) => {
    const durationMs = Math.max(0, Math.round((c.duration_ms ?? 0) + elapsedMs));
    const idleMs = Math.max(0, Math.round((c.idle_ms ?? 0) + elapsedMs));
    const upBytes = Math.max(0, Math.round(c.up_bytes ?? 0));
    const downBytes = Math.max(0, Math.round(c.down_bytes ?? 0));
    return {
      id: c.id ?? '',
      host: c.host ?? '',
      dst_ip: c.dst_ip ?? '',
      dst_port: c.dst_port ?? '',
      network: c.network ?? '',
      process: c.process ?? '',
      rule: c.rule ?? '',
      rule_payload: c.rule_payload ?? '',
      chain: c.chain ?? [],
      open_ts: c.open_ts ?? '',
      duration_ms: durationMs,
      idle_ms: idleMs,
      up_bytes: upBytes,
      down_bytes: downBytes,
      total_bytes: upBytes + downBytes,
    };
  });
}

const CSV_HEADERS: Array<keyof ExportableConnectionRow> = [
  'id',
  'host',
  'dst_ip',
  'dst_port',
  'network',
  'process',
  'rule',
  'rule_payload',
  'chain',
  'open_ts',
  'duration_ms',
  'idle_ms',
  'up_bytes',
  'down_bytes',
  'total_bytes',
];

export function serializeConnectionsCsv(rows: ExportableConnectionRow[]): string {
  const lines: string[] = [CSV_HEADERS.join(',')];
  for (const row of rows) {
    lines.push(
      CSV_HEADERS.map((key) => {
        if (key === 'chain') {
          return escapeCsvCell(row.chain.join(' > '));
        }
        return escapeCsvCell(row[key]);
      }).join(','),
    );
  }
  // Prepend UTF-8 BOM so Excel on Windows decodes CJK process/chain names cleanly.
  return `\uFEFF${lines.join('\r\n')}\r\n`;
}

export function serializeConnectionsJson(rows: ExportableConnectionRow[]): string {
  return JSON.stringify(
    {
      exported_at: new Date().toISOString(),
      count: rows.length,
      connections: rows,
    },
    null,
    2,
  );
}

function formatExportTimestamp(date = new Date()): string {
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${date.getFullYear()}${pad(date.getMonth() + 1)}${pad(date.getDate())}-${pad(date.getHours())}${pad(date.getMinutes())}${pad(date.getSeconds())}`;
}

export function triggerBlobDownload(content: string, mimeType: string, filename: string): void {
  const blob = new Blob([content], { type: mimeType });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = filename;
  anchor.style.display = 'none';
  document.body.appendChild(anchor);
  anchor.click();
  document.body.removeChild(anchor);
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function exportConnections(
  connections: ActiveConnection[],
  elapsedMs: number,
  format: 'csv' | 'json',
): number {
  const rows = buildExportRows(connections, elapsedMs);
  const ts = formatExportTimestamp();
  if (format === 'csv') {
    const csv = serializeConnectionsCsv(rows);
    triggerBlobDownload(csv, 'text/csv;charset=utf-8;', `starline-connections-${ts}.csv`);
  } else {
    const json = serializeConnectionsJson(rows);
    triggerBlobDownload(json, 'application/json;charset=utf-8;', `starline-connections-${ts}.json`);
  }
  return rows.length;
}

export async function copyTextToClipboard(text: string): Promise<boolean> {
  if (!text) return false;
  try {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fall through to legacy execCommand fallback below.
  }

  try {
    const textarea = document.createElement('textarea');
    textarea.value = text;
    textarea.setAttribute('readonly', '');
    textarea.style.position = 'fixed';
    textarea.style.left = '-9999px';
    textarea.style.top = '0';
    document.body.appendChild(textarea);
    textarea.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(textarea);
    return ok;
  } catch {
    return false;
  }
}
