package collector

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"starline/internal/mihomo"
	"starline/internal/store"
)

func TestSnapshotMembershipIsIndependentOfTime(t *testing.T) {
	tr := NewConnTracker(nil, nil, time.Second)
	now := time.Unix(1800000000, 0)
	a := mihomo.Connection{ID: "a", Upload: 4}
	b := mihomo.Connection{ID: "b", Upload: 8}
	tr.IngestSnapshot([]mihomo.Connection{a, b}, now)
	b.Upload = 1 // Counter reset replaces the tracked object, retaining membership.
	closed := tr.IngestSnapshot([]mihomo.Connection{b, b, {}}, now)
	if len(closed) != 1 || closed[0].ConnID != "a" || len(tr.active) != 1 || tr.ring.conns["b"].closed {
		t.Fatalf("invalid survivor state: closed=%+v active=%v", closed, tr.active)
	}
	closed = tr.IngestSnapshot(nil, now)
	if len(closed) != 1 || closed[0].ConnID != "b" || closed[0].UpBytes != 1 || len(tr.active) != 0 {
		t.Fatalf("stale membership after empty snapshot: %+v", closed)
	}
}

func TestStableRingAdmissionAndGroupTotals(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	const n = MaxTrackedConnRings + 8
	rows := make([]mihomo.Connection, n)
	for i := range rows {
		rows[i] = mihomo.Connection{
			ID: fmt.Sprintf("%03d", i), Start: now.Format(time.RFC3339Nano),
			Chains: []string{"Exit", "Web"}, Metadata: mihomo.Metadata{Host: "example.net"},
			Upload: 1, Download: 2,
		}
	}
	tr := NewConnTracker(nil, nil, time.Second)
	tr.IngestSnapshot(rows, now)
	// Equal-age ties always evict the lexically smallest ID first.
	selected := make(map[string]*connRing)
	for i, row := range rows {
		r := tr.ring.conns[row.ID]
		if (r != nil) != (i >= n-MaxTrackedConnRings) {
			t.Fatalf("unexpected admission of %q: %v", row.ID, r != nil)
		}
		if r != nil {
			selected[row.ID] = r
		}
	}
	slices.Reverse(rows)
	for i := range rows {
		rows[i].Upload += 3
		rows[i].Download += 4
	}
	tr.IngestSnapshot(rows, now.Add(time.Second))
	for id, r := range selected {
		if tr.ring.conns[id] != r || r.count != 2 {
			t.Fatalf("shuffling the snapshot lost history of %q", id)
		}
	}
	// One retained and one untracked connection close together. Only the
	// former can be replaced, and both must still count as group drops.
	rows = rows[1 : len(rows)-1]
	tr.IngestSnapshot(rows, now.Add(2*time.Second))
	if tr.ring.conns["007"] == nil || tr.ring.conns["000"] != nil || tr.ring.conns["071"] != nil {
		t.Fatal("a drop displaced a live connection or replacement was delayed")
	}
	for _, name := range []string{AllGroupsKey, "Web"} {
		series := tr.GroupActivity(name, time.Minute, now.Add(2*time.Second))
		if len(series.Segments) != 3 || series.Segments[1].UpDelta != 3*n ||
			series.Segments[1].DownDelta != 4*n || series.Segments[2].DropCount != 2 {
			t.Fatalf("%s accounting changed: %+v", name, series.Segments)
		}
		b := tr.ring.pending[now.Unix()][name]
		if b.upDelta != 4*n || b.downDelta != 6*n || b.dropCount != 2 {
			t.Fatalf("%s minute bucket: %+v", name, b)
		}
	}
}

func TestRingAdmissionPrefersActiveThenAI(t *testing.T) {
	a := newActivityStore()
	now := time.Unix(1800000000, 0)
	tick := func(id string, ai bool, opened time.Time, drop bool) {
		a.recordConnTick(id, ai, false, opened, now, 1, 0, 0, drop, "", nil)
	}
	for i := 0; i < MaxTrackedConnRings; i++ {
		tick(fmt.Sprint(i), false, now.Add(-time.Duration(i)*time.Second), false)
	}
	// Prime the eviction candidate, then promote it. Its new priority must
	// take effect before a new AI stream seeks admission.
	tick("loser", false, now.Add(time.Second), false)
	tick("0", true, now, false)
	tick("new AI", true, now, false)
	if a.conns["0"] == nil || a.conns["new AI"] == nil || a.conns["1"] != nil {
		t.Fatal("live AI streams must win over ordinary streams")
	}
	now = now.Add(time.Second)
	tick("new AI", true, now.Add(-time.Second), true)
	if got, ok := a.readConn("new AI", time.Minute, now); !ok || len(got.Segments) != 2 || got.Segments[1].DropCount != 1 {
		t.Fatalf("missing closing sample: %+v", got)
	}
	tick("replacement", false, now, false)
	if a.conns["replacement"] == nil || a.conns["new AI"] != nil || a.conns["0"] == nil {
		t.Fatal("live streams should replace closed history first")
	}
	got, _ := a.readConn("replacement", time.Minute, now)
	if len(got.Segments) != 1 || got.Segments[0].DropCount != 0 {
		t.Fatalf("replacement exposed the previous ring: %+v", got)
	}
}

func TestRingReusedIDAndActiveSummary(t *testing.T) {
	store.SetLongConnWatch([]string{"ai.example"}, nil, nil)
	t.Cleanup(func() { store.SetLongConnWatch(nil, nil, nil) })
	tr := NewConnTracker(nil, nil, time.Second)
	now := time.Unix(1800000000, 0)
	row := mihomo.Connection{ID: "same", Upload: 42, Download: 123, Chains: []string{"Exit", "AI"}, Metadata: mihomo.Metadata{Host: "ai.example"}}
	other := mihomo.Connection{ID: "other", Upload: 9, Download: 10, Start: now.Add(-time.Hour).Format(time.RFC3339Nano)}
	check := func(at time.Time) {
		t.Helper()
		var want ActiveSummary
		for _, c := range tr.Active(at) {
			want.Count++
			want.UpBytes += c.UpBytes
			want.DownBytes += c.DownBytes
			if c.IsAIHost {
				want.LongestAIDurationMS = max(want.LongestAIDurationMS, c.DurationMS)
			}
		}
		if got := tr.ActiveSummary(at); got != want {
			t.Fatalf("got %+v want %+v", got, want)
		}
	}
	check(now)
	tr.IngestSnapshot([]mihomo.Connection{row, other}, now)
	check(now.Add(-time.Second))
	check(now.Add(2 * time.Second))
	if tr.ActiveSummary(now.Add(2*time.Second)).LongestAIDurationMS != 2000 {
		t.Fatal("wrong longest AI duration")
	}
	if n := testing.AllocsPerRun(100, func() { tr.ActiveSummary(now) }); n != 0 {
		t.Fatalf("summary allocated: %f", n)
	}
	row.Chains[0] = "mutated"
	if got := tr.active[row.ID].chain[0]; got != "Exit" {
		t.Fatalf("borrowed input chain: %s", got)
	}
	row.Upload = 2
	row.Metadata.Host = "ordinary.example"
	row.Chains = []string{"DIRECT"}
	tr.IngestSnapshot([]mihomo.Connection{row}, now.Add(time.Second))
	check(now.Add(2 * time.Second))
	if tr.active[row.ID].isAIHost || tr.ring.conns[row.ID].isAIHost || tr.ring.conns[row.ID].count != 1 {
		t.Fatal("counter regression retained previous connection state")
	}
	tr.IngestSnapshot(nil, now.Add(2*time.Second))
	row.Upload = 5
	tr.IngestSnapshot([]mihomo.Connection{row}, now.Add(3*time.Second))
	got, ok := tr.ConnActivity(row.ID, time.Minute, now.Add(3*time.Second))
	if !ok || len(got.Segments) != 1 || got.Segments[0].UpDelta != 5 {
		t.Fatalf("reopened ID: %+v", got)
	}
}
