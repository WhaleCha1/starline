package store

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"starline/internal/config"
)

func TestCompareServiceGroups(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	at := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)
	change := Assignment{
		Kind: "service", ChangedAt: at, PreviousGroup: "Old", Group: "New",
		PreviousHosts: []string{"app.example", "gone.example", "api.example", "quiet.example"},
		Hosts:         []string{"api.example", "app.example", "new.example", "quiet.example", "app.example"},
	}
	session := func(host, group string, open, closeAt time.Duration) ConnSession {
		return ConnSession{
			Host: host, Rule: "Domain", RulePayload: host, Chain: []string{"Exit", "Relay", group},
			OpenTS: at.Add(open), CloseTS: at.Add(closeAt),
			DurationMS: (closeAt - open).Milliseconds(), IdleBeforeCloseMS: 50000,
		}
	}
	before := session("APP.EXAMPLE.", "Old", -time.Hour, -59*time.Minute)
	before.RulePayload = "app.example"
	after := session("app.example", "New", 58*time.Minute+30*time.Second, time.Hour)
	after.RulePayload = "APP.example."
	rows := []ConnSession{
		before, after,
		session("api.example", "Old", -3*time.Minute, -2*time.Minute),
		session("api.example", "New", time.Minute, 2*time.Minute),
		session("api.example", "New", 4*time.Minute, 5*time.Minute+30*time.Second),
		session("app.example", "New", -time.Minute, time.Minute),
		session("app.example", "New", 0, time.Minute),
		session("app.example", "Old", -time.Minute, 0),
		session("app.example", "Old", -time.Hour-time.Second, -59*time.Minute),
		session("app.example", "New", 59*time.Minute, time.Hour+time.Second),
		session("app.example", "Old", time.Minute, 2*time.Minute),
		session("app.example", "New", -3*time.Minute, -2*time.Minute),
		session("gone.example", "Old", -3*time.Minute, -2*time.Minute),
		session("new.example", "New", time.Minute, 2*time.Minute),
		session("sub.app.example", "New", time.Minute, 2*time.Minute),
	}
	for _, mutate := range []func(*ConnSession){
		func(c *ConnSession) { c.Rule = "DOMAIN-SUFFIX" },
		func(c *ConnSession) { c.RulePayload = "" },
		func(c *ConnSession) { c.RulePayload = "api.example" },
		func(c *ConnSession) { c.OpenTS = time.Time{} },
		func(c *ConnSession) { c.OpenTS = c.CloseTS.Add(time.Second) },
		func(c *ConnSession) { c.Chain = []string{"New"} },
		func(c *ConnSession) { c.Chain = []string{"Exit", "New", "Other"} },
		func(c *ConnSession) { c.Chain = []string{"Exit", "", "New"} },
		func(c *ConnSession) { c.Chain = []string{"direct", "New"} },
		func(c *ConnSession) { c.Chain = []string{"REJECT", "New"} },
		func(c *ConnSession) { c.ChainHead = "different" },
		func(c *ConnSession) { c.ConnID = "corrupt" },
	} {
		c := after
		mutate(&c)
		rows = append(rows, c)
	}
	if err := st.InsertConnSessions(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, `UPDATE conn_sessions SET chain_json='invalid' WHERE conn_id='corrupt'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertAgyEvents(ctx, []AgyEvent{{Host: "app.example", TS: at.Add(time.Hour + time.Second)}}); err != nil {
		t.Fatal(err)
	}
	suspect := ServiceHistory{Total: 1, Suspected: 1}
	want := []HostComparison{
		{Host: "api.example", Before: suspect, After: ServiceHistory{Total: 2, Suspected: 1, Idle: 1}},
		{Host: "app.example", Before: suspect, After: ServiceHistory{Total: 1, Anomaly: 1}},
		{Host: "quiet.example"},
	}
	check := func(cfg config.DetectionConfig, expected []HostComparison) {
		t.Helper()
		got, err := st.CompareServiceGroups(ctx, change, time.Hour, cfg)
		if err != nil || !slices.Equal(got, expected) {
			t.Fatalf("got %+v, %v; want %+v", got, err, expected)
		}
	}
	check(config.DefaultDetection(), want)
	long, _ := config.DetectionPreset(config.DetectionPresetLongConn)
	want[0].After = ServiceHistory{Total: 2, Suspected: 2}
	check(long, want)
	change.PreviousHosts = []string{"gone.example"}
	check(long, nil)
	change.PreviousHosts = change.Hosts
	change.PreviousGroup = change.Group
	check(long, nil)
}
