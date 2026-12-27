package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"starline/internal/config"
)

func TestServiceHistory(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	since := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	session := func(host, head string, offset time.Duration, seconds int64) ConnSession {
		return ConnSession{
			Host: host, DstIP: "app.example", ChainHead: head,
			CloseTS: since.Add(offset), DurationMS: seconds * 1000, IdleBeforeCloseMS: 50000,
		}
	}
	if err := st.InsertConnSessions(ctx, []ConnSession{
		session("APP.example.", "Proxy", 0, 90),
		session("api.example", "Proxy", time.Minute, 90),
		session("app.example", "Proxy", 2*time.Minute, 60),
		session("api.example", "DIRECT", 3*time.Minute, 60),
		session("api.example", "REJECT", 3*time.Minute, 60),
		session("app.example", "Proxy", -time.Second, 60),
		session("app.example", "Proxy", 2*time.Hour, 60),
		session("sub.app.example", "Proxy", time.Minute, 60),
		session("app.example.evil", "Proxy", time.Minute, 60),
		session("app.example..", "Proxy", time.Minute, 60),
		session("", "Proxy", time.Minute, 60),
	}); err != nil {
		t.Fatal(err)
	}
	// A retry just outside the range still correlates with the first close.
	if _, err := st.InsertAgyEvents(ctx, []AgyEvent{{Host: "app.example", TS: since.Add(-time.Second)}}); err != nil {
		t.Fatal(err)
	}
	hosts := []string{"app.example", "API.EXAMPLE.", "app.example", ""}
	check := func(targets []string, cfg config.DetectionConfig, want ServiceHistory) {
		t.Helper()
		got, err := st.ServiceHistory(ctx, targets, since, cfg)
		if err != nil || got != want {
			t.Fatalf("ServiceHistory = %+v, %v, want %+v", got, err, want)
		}
	}
	check(nil, config.DefaultDetection(), ServiceHistory{})
	check(hosts, config.DefaultDetection(), ServiceHistory{Total: 5, Anomaly: 1, Suspected: 1, Idle: 1})
	long, _ := config.DetectionPreset(config.DetectionPresetLongConn)
	check(hosts, long, ServiceHistory{Total: 5, Anomaly: 1, Suspected: 2})
}
