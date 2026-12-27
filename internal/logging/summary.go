package logging

import (
	"cmp"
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
	Since        time.Time   `json:"since"`
	Until        time.Time   `json:"until"`
	Earliest     *time.Time  `json:"earliest"`
	Truncated    bool        `json:"truncated"`
	Total        int         `json:"total"`
	DroppedCount uint64      `json:"dropped_count"`
	Buckets      []LogBucket `json:"buckets"`
}

// Summarize uses the same bounded ring as Query, never a partial page of it.
// A window is marked truncated unless the unfiltered ring demonstrates
// coverage back to its start. DroppedCount describes sink pressure, not gaps
// in the ring. Grouping and keyword searches happen outside the writer lock.
func (m *Manager) Summarize(f LogFilter, since, until time.Time, bucket time.Duration) Summary {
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
	for _, e := range entries {
		ts, err := store.ParseTime(e.TS)
		if err != nil || ts.After(until) {
			continue
		}
		if earliest.IsZero() || ts.Before(earliest) {
			earliest = ts.UTC()
		}
		if ts.Before(since) || !matchesFilter(e, f) {
			continue
		}
		counts[key{ts.UTC().Truncate(bucket), e.Source, e.Level}]++
		out.Total++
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
