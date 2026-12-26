import { LogStream, type LogStreamStatus } from '../api/client.ts';
import type { LogEnvelope, LogsResponse } from '../types';

const MAX_BUFFER = 2000;
const MAX_PAUSED = 500;

interface LogFeedOptions {
  load: (signal: AbortSignal) => Promise<LogsResponse>;
  onEntries: (entries: LogEnvelope[]) => void;
  onDropped: (count: number) => void;
  onStatus: (status: LogStreamStatus) => void;
}

// Ring snapshots and SSE replay are both ordered by increasing ID within a daemon.
export function createLogFeed({ load, onEntries, onDropped, onStatus }: LogFeedOptions) {
  let stream: LogStream | undefined;
  let request: AbortController | undefined;
  let cursor = 0;
  let visible = false;
  let paused = false;
  let entries: LogEnvelope[] = [];
  let pending: LogEnvelope[] = [];
  let dropped = 0;
  let overflow = 0;

  function append(rows: LogEnvelope[]) {
    if (!rows.length) return;
    if (paused) {
      pending.push(...rows);
      if (pending.length > MAX_PAUSED) {
        overflow += pending.length - MAX_PAUSED;
        pending = pending.slice(-MAX_PAUSED);
        onDropped(dropped + overflow);
      }
    } else {
      entries = entries.concat(rows);
      if (entries.length > MAX_BUFFER) entries = entries.slice(-MAX_BUFFER);
      onEntries(entries);
    }
  }

  function clear() {
    request?.abort();
    request = undefined;
    pending = [];
    entries = [];
    overflow = 0;
    onEntries(entries);
    onDropped(dropped);
  }

  function connect() {
    if (!visible || stream || request) return;
    stream = new LogStream({
      since_id: cursor || undefined,
      onStatus,
      onDropped: (count) => {
        dropped = count;
        onDropped(dropped + overflow);
      },
      onEntry: (entry) => {
        if (entry.id <= cursor) return;
        cursor = entry.id;
        append([entry]);
      },
      onCursorReset: (lastId) => {
        dropped = 0;
        clear();
        cursor = lastId;
        // An empty ring has nothing to backfill. Keep the existing live subscription.
        if (lastId === 0) return;
        stream?.close();
        stream = undefined;
        void backfill();
      },
    });
    stream.start();
  }

  async function backfill() {
    const ctrl = new AbortController();
    request = ctrl;
    onStatus('connecting');
    try {
      const snapshot = await load(ctrl.signal);
      if (ctrl.signal.aborted) return;
      cursor = 0;
      const rows: LogEnvelope[] = [];
      for (const row of snapshot.logs ?? []) {
        if (row.id <= cursor) continue;
        cursor = row.id;
        rows.push(row);
      }
      dropped = snapshot.dropped_count ?? 0;
      onDropped(dropped + overflow);
      append(rows);
    } catch {
      // If the snapshot fails, resume from the daemon's reset cursor.
    } finally {
      if (request === ctrl) {
        request = undefined;
        connect();
      }
    }
  }

  return {
    start(initiallyVisible: boolean) {
      visible = initiallyVisible;
      if (visible) return backfill();
    },
    setVisible(next: boolean) {
      if (next === visible) return;
      visible = next;
      if (!visible) {
        stream?.close();
        stream = undefined;
      } else if (!cursor && !request) {
        // The server only replays positive cursors. Logs may have arrived while hidden.
        return backfill();
      } else {
        connect();
      }
    },
    setPaused(next: boolean) {
      paused = next;
      if (!paused) {
        append(pending);
        pending = [];
      }
    },
    clear() {
      clear();
      connect();
    },
    dispose() {
      visible = false;
      request?.abort();
      stream?.close();
      stream = undefined;
    },
  };
}
