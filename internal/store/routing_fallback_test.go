package store

import (
	"context"
	"testing"
	"time"

	"starline/internal/config"
)

func TestRoutingFallbackLimitsNodesAndSkipsDelayScan(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	start, end := now.Add(-time.Hour), now.Add(time.Second)
	cfg := config.DefaultDetection()
	const name = "A,'B\""
	if err := st.InsertConnSessions(ctx, []ConnSession{
		{ConnID: "target", ChainHead: name, CloseTS: now, DurationMS: 59000, IdleBeforeCloseMS: 55000},
		{ConnID: "other", ChainHead: "other", CloseTS: now, DurationMS: 65000},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertProxyHealthBatch(ctx, []ProxyHealthRecord{{TS: now, NodeName: name, DelayMS: 123}}); err != nil {
		t.Fatal(err)
	}
	all, err := st.QueryReliabilityWithDetection(ctx, start, end, "all", cfg)
	if err != nil || len(all) != 2 || all[0].Name != name || all[0].AvgDelayMS != 123 {
		t.Fatalf("full stats: %+v, %v", all, err)
	}
	want := all[0]
	want.AvgDelayMS, want.P95DelayMS = 0, 0
	// The routing fallback should remain functional without a proxy health table.
	if _, err := st.db.Exec("DROP TABLE proxy_health"); err != nil {
		t.Fatal(err)
	}
	got, err := st.QueryRoutingFallback(ctx, start, end, []string{name, name, "unused"}, cfg)
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("fallback: %+v, %v, want %+v", got, err, want)
	}
	if none, err := st.QueryRoutingFallback(ctx, start, end, nil, cfg); err != nil || len(none) != 0 {
		t.Fatalf("no candidates: %+v, %v", none, err)
	}
}
