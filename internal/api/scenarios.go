package api

import (
	"strings"
	"unicode"

	"starline/internal/mihomo"
	"starline/internal/rulesets"
)

// Reuse managed groups and exact subscription labels. An arbitrary region,
// provider or node with a matching substring is not a service recommendation.
func routeScenario(name string, info mihomo.ProxyInfo) string {
	if info.Hidden || !mihomo.IsGroupType(info.Type) {
		return ""
	}
	switch name {
	case rulesets.GroupAI:
		return "ai"
	case rulesets.GroupStreaming:
		return "video"
	}
	label := strings.TrimFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '+' })
	switch strings.ToLower(label) {
	case "ai", "ai 服务", "ai服务", "ai services", "openai", "chatgpt", "claude", "gemini":
		return "ai"
	case "streaming", "流媒体", "国际流媒体", "视频", "video", "youtube", "netflix", "disney+":
		return "video"
	case "自动选择", "自动测速", "故障转移", "auto", "auto select", "url-test", "fallback":
		if info.Fixed == "" && (info.Type == "URLTest" || info.Type == "Fallback") {
			return "daily"
		}
	}
	return ""
}

// Readiness means only that the current snapshot resolves to a live proxy.
// No active probes, inferred service access or latency-based ranking.
func usableScenarioChain(hops []ProxyChainHopDTO) bool {
	if len(hops) < 2 || hops[len(hops)-1].Kind != "leaf" {
		return false
	}
	for _, hop := range hops {
		if !hop.Alive || hop.Type == "" || hop.IsInfoNode || hop.Kind == "builtin" {
			return false
		}
	}
	return true
}
