import { LogStream, type LogStreamStatus } from '../api/client.ts';
import type { LogEnvelope, LogsResponse } from '../types';

const MAX_BUFFER = 2000;
const MAX_PAUSED = 500;
const BATCH_MS = 75;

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
  let head = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let dropped = 0;
  let overflow = 0;
  let reportedDrops = 0;

  function cancelTimer() {
    if (timer !== undefined) clearTimeout(timer);
    timer = undefined;
  }

  function flush() {
    cancelTimer();
    if (dropped + overflow !== reportedDrops) {
      reportedDrops = dropped + overflow;
      onDropped(reportedDrops);
    }
    if (paused || !pending.length) return;
    const batch = head ? pending.slice(head).concat(pending.slice(0, head)) : pending;
    pending = [];
    head = 0;
    entries = batch.length === MAX_BUFFER
      ? batch
      : entries.slice(batch.length - MAX_BUFFER).concat(batch);
    onEntries(entries);
  }

  function scheduleFlush() {
    if (timer === undefined) timer = setTimeout(flush, BATCH_MS);
  }

  // Bound memory even when a backgrounded WebView delays timers. Overwriting
  // the oldest slot avoids shifting the whole queue on every overflow.
  function enqueue(entry: LogEnvelope) {
    const capacity = paused ? MAX_PAUSED : MAX_BUFFER;
    if (pending.length < capacity) {
      pending.push(entry);
    } else {
      pending[head] = entry;
      head = (head + 1) % capacity;
      if (paused) overflow++;
    }
    if (!paused || dropped + overflow !== reportedDrops) scheduleFlush();
  }

  function clear() {
    cancelTimer();
    request?.abort();
    request = undefined;
    pending = [];
    head = 0;
    entries = [];
    overflow = 0;
    reportedDrops = dropped;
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
        scheduleFlush();
      },
      onEntry: (entry) => {
        if (entry.id <= cursor) return;
        cursor = entry.id;
        enqueue(entry);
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
      for (const row of snapshot.logs ?? []) {
        if (row.id <= cursor) continue;
        cursor = row.id;
        enqueue(row);
      }
      dropped = snapshot.dropped_count ?? 0;
      flush();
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
        flush();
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
      if (next === paused) return;
      // Publish everything received before the pause. Keep later entries queued until resume.
      if (next) flush();
      paused = next;
      if (!paused) flush();
    },
    clear() {
      clear();
      connect();
    },
    dispose() {
      visible = false;
      cancelTimer();
      pending = [];
      request?.abort();
      stream?.close();
      stream = undefined;
    },
  };
}
