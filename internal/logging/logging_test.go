package logging

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"starline/internal/store"
)

func TestManagerRedactionRingSSEAndSQLite(t *testing.T) {
	dir := t.TempDir()
	logDir := filepath.Join(dir, "logs")
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	mgr, err := NewManager(logDir, "info")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	mgr.AttachStore(st)

	if err := mgr.SetLevel("debug"); err != nil || mgr.Level() != "debug" {
		t.Fatalf("SetLevel debug failed: lvl=%s err=%v", mgr.Level(), err)
	}

	// Subscribe and overflow buffer to verify drop-oldest + dropped_count.
	ch, unsub, dropped := mgr.Subscribe(LogFilter{Source: "mihomo"})
	defer unsub()

	mgr.Emit("mihomo", "warn", "dial 203.0.113.9 Bearer mysecret https://example.com/sub-deadbeef.yaml?k=1", WithGroup("AI-Primary"))
	for i := 0; i < SubscriberBufSize+10; i++ {
		mgr.Info("mihomo", "burst entry")
	}

	if dropped() == 0 || mgr.DroppedCount() == 0 {
		t.Fatalf("expected dropped_count > 0 after overflowing channel, got sub=%d total=%d", dropped(), mgr.DroppedCount())
	}

	// Drain channel and confirm ring buffer holds redacted entry.
	received := 0
	for len(ch) > 0 {
		<-ch
		received++
	}
	if received != SubscriberBufSize {
		t.Fatalf("expected %d buffered SSE items, got %d", SubscriberBufSize, received)
	}

	ring := mgr.Query(LogFilter{Level: "warn", Limit: 10})
	if len(ring) != 1 {
		t.Fatalf("expected 1 warn entry in ring, got %d", len(ring))
	}
	for _, forb := range []string{"203.0.113.9", "mysecret", "deadbeef"} {
		if strings.Contains(ring[0].Message, forb) {
			t.Fatalf("ring entry leaked %q: %s", forb, ring[0].Message)
		}
	}

	// Close flushes async SQLite writer and JSONL file.
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	jsonl, err := os.ReadFile(filepath.Join(logDir, "starline.jsonl"))
	if err != nil {
		t.Fatalf("read jsonl: %v", err)
	}
	if strings.Contains(string(jsonl), "mysecret") || strings.Contains(string(jsonl), "203.0.113.9") {
		t.Fatalf("starline.jsonl leaked secret/IP")
	}

	// Only warn entry (NOT the 138 info mihomo burst entries) should be persisted in SQLite.
	dbLogs, err := st.QuerySystemLogs(t.Context(), store.SystemLogFilter{Since: time.Now().Add(-time.Hour), Limit: 50})
	if err != nil {
		t.Fatalf("QuerySystemLogs: %v", err)
	}
	if len(dbLogs) != 1 || dbLogs[0].Level != "warn" {
		t.Fatalf("expected exactly 1 warn entry persisted to SQLite, got %d (%+v)", len(dbLogs), dbLogs)
	}
}

func TestRingBufferCapacity(t *testing.T) {
	mgr, err := NewManager("", "info")
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	for i := 0; i < RingBufferCapacity+150; i++ {
		mgr.Info("system", "tick")
	}
	entries := mgr.Query(LogFilter{Limit: RingBufferCapacity})
	if len(entries) != RingBufferCapacity {
		t.Fatalf("expected %d entries, got %d", RingBufferCapacity, len(entries))
	}
	if entries[0].ID != 151 {
		t.Fatalf("expected oldest surviving ID=151, got %d", entries[0].ID)
	}
}

type recordedBatch struct {
	recs        []store.SystemLogRecord
	at          time.Time
	hasDeadline bool
	remaining   time.Duration
}

func newMockBatchRecorder() (func(context.Context, []store.SystemLogRecord) error, <-chan recordedBatch) {
	ch := make(chan recordedBatch, 32)
	fn := func(ctx context.Context, recs []store.SystemLogRecord) error {
		cp := make([]store.SystemLogRecord, len(recs))
		copy(cp, recs)
		deadline, hasDeadline := ctx.Deadline()
		var rem time.Duration
		if hasDeadline {
			rem = time.Until(deadline)
		}
		ch <- recordedBatch{
			recs:        cp,
			at:          time.Now(),
			hasDeadline: hasDeadline,
			remaining:   rem,
		}
		return nil
	}
	return fn, ch
}

func TestStoreWriterBatchSizeThreshold(t *testing.T) {
	mgr, err := NewManager("", "info")
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	batchFn, batches := newMockBatchRecorder()
	mgr.attachStoreWriter(nil, batchFn)

	start := time.Now()
	for i := 0; i < StoreBatchSize; i++ {
		mgr.Warn("mihomo", "size threshold entry")
	}

	select {
	case b := <-batches:
		if len(b.recs) != StoreBatchSize {
			t.Fatalf("expected batch size %d, got %d", StoreBatchSize, len(b.recs))
		}
		if elapsed := b.at.Sub(start); elapsed >= StoreFlushInterval {
			t.Fatalf("expected size flush before timer interval %v, took %v", StoreFlushInterval, elapsed)
		}
		if !b.hasDeadline || b.remaining <= 0 || b.remaining > StoreFlushTimeout {
			t.Fatalf("expected bounded deadline in (0, %v], has=%v rem=%v", StoreFlushTimeout, b.hasDeadline, b.remaining)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for size-triggered batch flush")
	}
}

func TestStoreWriterTimerThreshold(t *testing.T) {
	mgr, err := NewManager("", "info")
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	batchFn, batches := newMockBatchRecorder()
	mgr.attachStoreWriter(nil, batchFn)

	const count = 5
	start := time.Now()
	for i := 0; i < count; i++ {
		mgr.Warn("mihomo", "timer threshold entry")
	}

	select {
	case b := <-batches:
		if len(b.recs) != count {
			t.Fatalf("expected batch size %d, got %d", count, len(b.recs))
		}
		elapsed := b.at.Sub(start)
		if elapsed < StoreFlushInterval-40*time.Millisecond {
			t.Fatalf("expected timer flush near %v, flushed too early in %v", StoreFlushInterval, elapsed)
		}
		if elapsed > StoreFlushInterval+500*time.Millisecond {
			t.Fatalf("expected timer flush near %v, flushed too late in %v", StoreFlushInterval, elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for timer-triggered batch flush")
	}
}

func TestStoreWriterShutdownDrainAndSQLite(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "drain.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	mgr, err := NewManager("", "info")
	if err != nil {
		t.Fatal(err)
	}

	const total = StoreBatchSize*2 + 7
	var (
		mu         sync.Mutex
		batchSizes []int
		flushed    int
	)
	mgr.attachStoreWriter(st, func(ctx context.Context, recs []store.SystemLogRecord) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Errorf("expected bounded context deadline on batch flush")
		}
		mu.Lock()
		batchSizes = append(batchSizes, len(recs))
		flushed += len(recs)
		mu.Unlock()
		return st.InsertSystemLogsBatch(ctx, recs)
	})

	for i := 0; i < total; i++ {
		mgr.Warn("mihomo", "drain entry")
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	mu.Lock()
	gotFlushed := flushed
	sizes := append([]int(nil), batchSizes...)
	mu.Unlock()

	if gotFlushed != total {
		t.Fatalf("expected %d total records flushed on shutdown, got %d (batches=%v)", total, gotFlushed, sizes)
	}
	if len(sizes) != 3 || sizes[0] != StoreBatchSize || sizes[1] != StoreBatchSize || sizes[2] != 7 {
		t.Fatalf("expected batches [%d %d 7], got %v", StoreBatchSize, StoreBatchSize, sizes)
	}

	dbLogs, err := st.QuerySystemLogs(t.Context(), store.SystemLogFilter{Since: time.Now().Add(-time.Hour), Limit: 200})
	if err != nil {
		t.Fatalf("QuerySystemLogs: %v", err)
	}
	if len(dbLogs) != total {
		t.Fatalf("expected %d persisted rows in SQLite, got %d", total, len(dbLogs))
	}
}

func TestStoreWriterBatchErrorNonBlocking(t *testing.T) {
	mgr, err := NewManager("", "info")
	if err != nil {
		t.Fatal(err)
	}

	mgr.attachStoreWriter(nil, func(context.Context, []store.SystemLogRecord) error {
		return errors.New("simulated sqlite failure Bearer secret-token")
	})

	for i := 0; i < 4; i++ {
		mgr.Error("mihomo", "error entry")
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := mgr.DroppedCount(); got != 4 {
		t.Fatalf("expected DroppedCount=4 after failed batch, got %d", got)
	}
}

func TestCloseSubscribersAndConcurrentEmitClose(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir, "debug")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ch, unsub, _ := mgr.Subscribe(LogFilter{})
	defer unsub()

	mgr.CloseSubscribers()

	select {
	case _, open := <-ch:
		if open {
			t.Fatal("expected subscriber channel to close on CloseSubscribers")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for subscriber channel close")
	}

	// Subscribing after CloseSubscribers must return an already-closed channel.
	ch2, unsub2, _ := mgr.Subscribe(LogFilter{})
	defer unsub2()
	if _, open := <-ch2; open {
		t.Fatal("expected late subscriber channel to be closed")
	}

	// Reserved slog field keys must be prefixed instead of shadowing envelope keys.
	mgr.Info("system", "reserved-field-check", WithFields(map[string]string{
		"id":     "spoof",
		"source": "fake",
		"msg":    "override",
		"custom": "ok",
	}))

	// Concurrent Emit + Close must be race-free and never panic or leave post-close writes.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				mgr.Info("system", "concurrent emit")
			}
		}()
	}
	time.Sleep(time.Millisecond)
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	wg.Wait()

	data, err := os.ReadFile(filepath.Join(dir, "starline.jsonl"))
	if err != nil {
		t.Fatalf("read starline.jsonl: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	found := false
	for _, line := range lines {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if rec["msg"] == "reserved-field-check" {
			found = true
			if rec["source"] != "system" {
				t.Fatalf("reserved source shadowed: %v", rec)
			}
			if rec["field_source"] != "fake" || rec["field_id"] != "spoof" || rec["field_msg"] != "override" || rec["custom"] != "ok" {
				t.Fatalf("expected prefixed reserved fields, got %v", rec)
			}
		}
	}
	if !found {
		t.Fatal("did not find reserved-field-check JSONL entry")
	}
}
