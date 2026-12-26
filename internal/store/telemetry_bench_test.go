package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func BenchmarkRecentProxyHistory(b *testing.B) {
	ctx := context.Background()
	st, err := Open(":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	names := make([]string, 24)
	now := time.Now().UTC()
	records := make([]ProxyHealthRecord, 0, len(names)*576)
	for i := range names {
		names[i] = fmt.Sprintf("g%02d", i)
		for j := 0; j < 576; j++ {
			records = append(records, ProxyHealthRecord{
				TS:       now.Add(-time.Duration(j) * 5 * time.Minute),
				NodeName: names[i], DelayMS: 1 + j,
			})
		}
	}
	if err := st.InsertProxyHealthBatch(ctx, records); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		history, err := st.QueryProxyHistoryBatch(ctx, names, 60)
		if err != nil {
			b.Fatal(err)
		}
		for _, name := range names {
			points := history[name]
			if len(points) != 60 || points[0].Delay != 60 || points[59].Delay != 1 {
				b.Fatalf("unexpected history for %s", name)
			}
		}
	}
}
