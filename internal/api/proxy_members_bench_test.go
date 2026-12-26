package api

import (
	"encoding/json"
	"fmt"
	"testing"

	"starline/internal/mihomo"
)

// Isolate member metadata and encoding from SQL and HTTP transport.
func BenchmarkProxyMemberPayload(b *testing.B) {
	proxies := make(map[string]mihomo.ProxyInfo)
	names := make([]string, 300)
	for i := range names {
		names[i] = fmt.Sprintf("Hong Kong HK %03d | 1.5x | Premium", i)
		proxies[names[i]] = mihomo.ProxyInfo{Type: "Vmess", Alive: true}
	}
	for _, mode := range []string{"full", "compact"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			size := 0
			for b.Loop() {
				index := make(map[string]*ProxyMemberMetaDTO)
				groups := make([]ProxyGroupDTO, 10)
				for i := range groups {
					groups[i] = ProxyGroupDTO{Name: fmt.Sprint(i), All: names}
					if mode == "full" {
						groups[i].MemberMeta = buildProxyMemberMeta(proxies, nil, names, index)
					}
				}
				buf, err := json.Marshal(ProxiesResponse{Groups: groups})
				if err != nil {
					b.Fatal(err)
				}
				size = len(buf)
			}
			b.ReportMetric(float64(size), "json-B")
		})
	}
}
