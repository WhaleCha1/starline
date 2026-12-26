package collector

import (
	"fmt"
	"testing"
	"time"

	"starline/internal/mihomo"
)

// Keep the same connections alive across polls to expose churn at the ring cap.
func BenchmarkSteadyConnections(b *testing.B) {
	for _, count := range []int{64, 100, 300, 1000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			now := time.Now().UTC()
			conns := make([]mihomo.Connection, count)
			for i := range conns {
				conns[i] = mihomo.Connection{
					ID:       fmt.Sprint(i),
					Metadata: mihomo.Metadata{Host: "www.example.net", Network: "tcp"},
					Chains:   []string{"HK 01", "Auto"},
					Start:    now.Add(-time.Duration(count-i) * time.Second).Format(time.RFC3339Nano),
				}
			}
			tracker := NewConnTracker(nil, nil, time.Second)
			tracker.IngestSnapshot(conns, now)
			b.ReportAllocs()
			for b.Loop() {
				now = now.Add(time.Second)
				tracker.IngestSnapshot(conns, now)
			}
		})
	}
}
