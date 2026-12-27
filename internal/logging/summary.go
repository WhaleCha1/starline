package logging

import (
	"cmp"
	"context"
	"slices"
	"time"

	"starline/internal/store"
)

type LogBucket struct {
	Start  time.Time `json:"start"`
	Source string    `json:"source"`
	Level  string    `json:"level"`
	Count  int       `json:"count"`
}

type Summary struct {
	RetainedCount int         `json:"retained_count"`
	Since         time.Time   `json:"since"`
	Until         time.Time   `json:"until"`
	Earliest      *time.Time  `json:"earliest"`
	Truncated     bool        `json:"truncated"`
	Total         int         `json:"total"`
	DroppedCount  uint64      `json:"dropped_count"`
	Buckets       []LogBucket `json:"buckets"`
}

// Summarize uses the same bounded ring as Query, never a partial page of it.
// A window is marked truncated unless the available records demonstrate
// coverage back to its start. DroppedCount describes sink pressure, not gaps
// in the ring. Grouping and keyword searches happen outside the writer lock.
func (m *Manager) Summarize(ctx context.Context, f LogFilter, since, until time.Time, bucket time.Duration) Summary {
	return m.summarize(ctx, f, since, until, bucket, nil)
}

// VisitWarnings walks the same disjoint live and retained slices as Summarize.
// Callbacks run outside the ring lock but may hold a database read transaction.
func (m *Manager) VisitWarnings(ctx context.Context, since, until time.Time, visit func(time.Time, Entry)) Summary {
	return m.summarize(ctx, LogFilter{Level: "warn"}, since, until, 24*time.Hour, visit)
}

func (m *Manager) summarize(ctx context.Context, f LogFilter, since, until time.Time, bucket time.Duration, visit func(time.Time, Entry)) Summary {
	out := Summary{Since: since.UTC(), Until: until.UTC(), Truncated: true, Buckets: []LogBucket{}}
	if m == nil {
		return out
	}
	entries := m.Query(LogFilter{Limit: RingBufferCapacity})
	out.DroppedCount = m.DroppedCount()
	type key struct {
		start         time.Time
		source, level string
	}
	counts := make(map[key]int)
	var earliest time.Time
	add := func(ts time.Time, e Entry) {
		if ts.Before(since) || ts.After(until) || !matchesFilter(e, f) {
			return
		}
		if visit != nil {
			visit(ts, e)
		}
		counts[key{ts.UTC().Truncate(bucket), e.Source, e.Level}]++
		out.Total++
	}
	for _, e := range entries {
		ts, err := store.ParseTime(e.TS)
		if err != nil || ts.After(until) {
			continue
		}
		if earliest.IsZero() || ts.Before(earliest) {
			earliest = ts.UTC()
		}
		add(ts, e)
	}
	// Only warn/error are retained across all sources. Never splice a
	// partially persisted info/debug stream into a full-level summary.
	m.mu.RLock()
	st := m.st
	m.mu.RUnlock()
	if st != nil && levelRank(f.Level) >= levelRank("warn") && (earliest.IsZero() || earliest.After(since)) {
		cutoff := earliest
		if cutoff.IsZero() {
			cutoff = until.Add(time.Millisecond)
		}
		liveCount := out.Total
		first, err := st.VisitWarnings(ctx, since, cutoff, visit != nil || f.Query != "", func(e store.SystemLogRecord) {
			add(e.TS, Entry{Source: e.Source, Level: e.Level, Group: e.GroupName, ConnID: e.ConnID, Message: e.Message, TraceID: e.TraceID})
		})
		out.RetainedCount = out.Total - liveCount
		if err == nil && !first.IsZero() && first.Before(cutoff) {
			earliest = first
		}
	}
	if !earliest.IsZero() {
		out.Earliest = &earliest
		out.Truncated = earliest.After(since)
	}
	out.Buckets = make([]LogBucket, 0, len(counts))
	for k, n := range counts {
		out.Buckets = append(out.Buckets, LogBucket{k.start, k.source, k.level, n})
	}
	slices.SortFunc(out.Buckets, func(a, b LogBucket) int {
		return cmp.Or(a.Start.Compare(b.Start), cmp.Compare(a.Source, b.Source), cmp.Compare(a.Level, b.Level))
	})
	return out
}
