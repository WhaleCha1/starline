package nodes

import (
	"testing"
	"unicode/utf8"
)

func FuzzParseNodeLabel(f *testing.F) {
	f.Add("🇭🇰 HK Node 01 | IEPL 1x", "vless")
	f.Add("ŉŉŉŉ-HK", "ss")
	f.Add("ǰǰ-US [Hy2] 2.5x", "hysteria2")
	f.Add("剩余流量 10GB 官网 example.com", "trojan")
	f.Add("", "")
	f.Add("\xff\xfe\x00invalid", "vmess")

	f.Fuzz(func(t *testing.T, name, nodeType string) {
		if len(name) > 512 || len(nodeType) > 64 {
			return
		}
		got := ParseNodeLabel(name, nodeType)
		if utf8.ValidString(name) && !utf8.ValidString(got.CleanName) {
			t.Fatalf("valid UTF-8 input %q produced invalid UTF-8 CleanName %q", name, got.CleanName)
		}
	})
}
