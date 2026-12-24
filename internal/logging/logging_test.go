package logging

import (
	"os"
	"path/filepath"
	"strings"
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
