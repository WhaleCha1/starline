package collector

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestParseAgyLine(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	skipHosts := []string{"telemetry.example.com"}
	defaultHost := "api.example.com"

	cases := []struct {
		name      string
		line      string
		wantOK    bool
		wantHost  string
		wantTitle string
	}{
		{
			name:      "machine_generate retry",
			line:      `I1222 01:45:28.811431   16597 machine_generate.go:599] Run: attempt 1 failed (stream reading error: unexpected EOF), retrying in 4s`,
			wantOK:    true,
			wantHost:  "api.example.com",
			wantTitle: "machine_generate.go 流重试",
		},
		{
			name:      "quota EOF error",
			line:      `W1222 01:44:37.888818   24152 cache.go:303] Cache(retrieveUserQuotaSummary): Singleflight refresh failed: Post "https://api.example.com/v1internal:retrieveUserQuotaSummary": EOF`,
			wantOK:    true,
			wantHost:  "api.example.com",
			wantTitle: "EOF 断流",
		},
		{
			name:      "TLS handshake timeout",
			line:      `E1222 01:45:00.000000   11111 client.go:42] Post "https://stream.example.com/foo": net/http: TLS handshake timeout`,
			wantOK:    true,
			wantHost:  "stream.example.com",
			wantTitle: "TLS handshake timeout",
		},
		{
			name:   "skip configured telemetry noise",
			line:   `E1222 01:45:00.000000   11111 telemetry.go:99] Post "https://telemetry.example.com/log?key=secret123": context deadline exceeded`,
			wantOK: false,
		},
		{
			name:   "unrelated info line",
			line:   `I1222 01:18:23.485232      82 server.go:4069] Language server version: 1.6.1`,
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev, ok := ParseAgyLineWithOptions("cli-20261222_011823.log", 42, tc.line, 2026, loc, skipHosts, defaultHost)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v want %v (ev=%+v)", ok, tc.wantOK, ev)
			}
			if !ok {
				return
			}
			if ev.Host != tc.wantHost {
				t.Fatalf("host=%q want %q", ev.Host, tc.wantHost)
			}
			if ev.Title != tc.wantTitle {
				t.Fatalf("title=%q want %q", ev.Title, tc.wantTitle)
			}
			if ev.TS.Location() != time.UTC {
				t.Fatalf("expected UTC timestamp, got %v", ev.TS.Location())
			}
		})
	}
}

func TestAgyTailerCursorPruningAndRaceSafety(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "cli-20261224_010000.log")
	f2 := filepath.Join(dir, "cli-20261224_020000.log")
	line := "I1224 01:00:00.000000   100 machine_generate.go:1] Run: attempt 1 failed (unexpected EOF), retrying in 4s\n"
	if err := os.WriteFile(f1, []byte(line), 0o600); err != nil {
		t.Fatalf("write f1: %v", err)
	}
	if err := os.WriteFile(f2, []byte(line), 0o600); err != nil {
		t.Fatalf("write f2: %v", err)
	}

	tailer := NewAgyTailer(dir, nil, time.Second, 10, 64)
	ctx := context.Background()
	tailer.ScanOnce(ctx)

	tailer.mu.RLock()
	if len(tailer.cursors) != 2 {
		tailer.mu.RUnlock()
		t.Fatalf("expected 2 cursors after initial scan, got %d", len(tailer.cursors))
	}
	f2Offset := tailer.cursors["cli-20261224_020000.log"].offset
	tailer.mu.RUnlock()

	// Remove f1 and re-scan -> its cursor must be pruned while f2 survives intact.
	if err := os.Remove(f1); err != nil {
		t.Fatalf("remove f1: %v", err)
	}
	tailer.ScanOnce(ctx)

	tailer.mu.RLock()
	if _, exists := tailer.cursors["cli-20261224_010000.log"]; exists {
		tailer.mu.RUnlock()
		t.Fatalf("expected deleted log cursor pruned")
	}
	cur2, exists := tailer.cursors["cli-20261224_020000.log"]
	if !exists || cur2.offset != f2Offset {
		tailer.mu.RUnlock()
		t.Fatalf("expected surviving log cursor preserved with offset %d, got exists=%v cur=%+v", f2Offset, exists, cur2)
	}
	tailer.mu.RUnlock()

	// Exercise concurrent ScanOnce calls + appends under -race.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				tailer.ScanOnce(ctx)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 10; j++ {
			f, err := os.OpenFile(f2, os.O_APPEND|os.O_WRONLY, 0o600)
			if err == nil {
				_, _ = f.WriteString(line)
				_ = f.Close()
			}
			tmp := filepath.Join(dir, "cli-20261224_030000.log")
			_ = os.WriteFile(tmp, []byte(line), 0o600)
			_ = os.Remove(tmp)
		}
	}()
	wg.Wait()
}
