package collector

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"starline/internal/logging"
	"starline/internal/store"
)

func TestAgyBackfillForwardsOnlyNewRows(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	const name = "cli-20261226_010000.log"
	const line = "E1226 01:00:00.000000   100 client.go:1] unexpected EOF\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.Repeat(line, 4)), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.InsertAgyEvents(ctx, []store.AgyEvent{
		{SourceFile: name, LineNo: 1}, {SourceFile: name, LineNo: 3},
	}); err != nil {
		t.Fatal(err)
	}
	logs, err := logging.NewManager("", "debug")
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()

	// A restart loses the in-memory cursor. Even a completely duplicate
	// batch must advance the new cursor without emitting anything again.
	for i := 0; i < 2; i++ {
		tailer := NewAgyTailer(dir, st, time.Second, 10, 64)
		tailer.SetLogger(logs)
		tailer.ScanOnce(ctx)
		got := logs.Query(logging.LogFilter{Source: "agy"})
		if len(got) != 2 || got[0].Fields["line_no"] != "2" || got[1].Fields["line_no"] != "4" {
			t.Fatalf("scan %d: expected only lines 2 and 4 in logs, got %+v", i, got)
		}
		if cur := tailer.cursors[name]; cur == nil || cur.lineNo != 4 {
			t.Fatalf("scan %d: cursor not advanced: %+v", i, cur)
		}
	}
}
