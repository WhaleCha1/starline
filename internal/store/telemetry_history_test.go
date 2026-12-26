package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProxyHistoryBatchSparseNodes(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	names := []string{"", "missing", "invalid", "n0"}
	records := []ProxyHealthRecord{{TS: old, NodeName: "invalid", DelayMS: -1}}
	const nodeCount = 1024
	for i := range nodeCount {
		name := fmt.Sprintf("n%d", i)
		names = append(names, name)
		records = append(records,
			ProxyHealthRecord{TS: old, NodeName: name, DelayMS: i + 1},
			ProxyHealthRecord{TS: old, NodeName: name, DelayMS: i + 2},
			ProxyHealthRecord{TS: old.Add(time.Hour), NodeName: name, DelayMS: 0},
		)
	}
	if err := st.InsertProxyHealthBatch(ctx, records); err != nil {
		t.Fatal(err)
	}
	got, err := st.QueryProxyHistoryBatch(ctx, names, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != nodeCount {
		t.Fatalf("got %d nodes, want %d", len(got), nodeCount)
	}
	for i := range nodeCount {
		points := got[fmt.Sprintf("n%d", i)]
		if len(points) != 2 || points[0].Delay != i+1 || points[1].Delay != i+2 {
			t.Fatalf("n%d: unexpected sparse history: %+v", i, points)
		}
	}

	rows, err := st.reader().QueryContext(ctx, "EXPLAIN QUERY PLAN "+proxyHistorySQL, "n0", 60)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.String(), "idx_proxy_health_node_ts_id_delay") || strings.Contains(plan.String(), "TEMP B-TREE") {
		t.Fatalf("expected ordered index lookup, got %s", plan.String())
	}
}

func TestInsertAgyEventsReportsOnlyCommittedIndexes(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	events := []AgyEvent{
		{SourceFile: "cli.log", LineNo: 1},
		{SourceFile: "cli.log", LineNo: 1},
		{SourceFile: "cli.log", LineNo: 2},
	}
	if _, err := st.db.ExecContext(ctx, `CREATE TRIGGER fail_second BEFORE INSERT ON agy_events
WHEN NEW.line_no = 2 BEGIN SELECT RAISE(ABORT, 'second row failed'); END`); err != nil {
		t.Fatal(err)
	}
	if indexes, err := st.InsertAgyEventsWithIndexes(ctx, events); err == nil || len(indexes) != 0 {
		t.Fatalf("failed batch reported inserted rows: %v, err=%v", indexes, err)
	}
	if _, err := st.db.ExecContext(ctx, "DROP TRIGGER fail_second"); err != nil {
		t.Fatal(err)
	}
	// The first insert must also have rolled back, so retry returns both lines.
	if indexes, err := st.InsertAgyEventsWithIndexes(ctx, events); err != nil || !slices.Equal(indexes, []int{0, 2}) {
		t.Fatalf("retry indexes = %v, err=%v", indexes, err)
	}
	if n, err := st.InsertAgyEvents(ctx, events); err != nil || n != 0 {
		t.Fatalf("duplicate count = %d, err=%v", n, err)
	}
}
