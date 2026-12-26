package redact

import (
	"strings"
	"testing"
)

func TestTextRedaction(t *testing.T) {
	SetBlacklist([]string{"my-ultra-secret-value", "relay-node.example.net", "https://sub.example.com/secret/list.yaml?token=xyz"})
	t.Cleanup(func() { SetBlacklist(nil) })

	if BlacklistCount() != 3 {
		t.Fatalf("expected 3 blacklist entries, got %d", BlacklistCount())
	}

	cases := []struct {
		name  string
		input string
		forb  []string
		want  []string
	}{
		{
			name:  "bearer header and standalone",
			input: `Authorization: Bearer abc.def.ghi and bearer tok123`,
			forb:  []string{"abc.def.ghi", "tok123"},
			want:  []string{"Bearer [REDACTED]"},
		},
		{
			name:  "kv secrets and uuid",
			input: `{"secret":"s123","password":"p456","uuid":"11111111-2222-3333-4444-555555555555"} token=t789`,
			forb:  []string{"s123", "p456", "11111111-2222-3333-4444-555555555555", "t789"},
			want:  []string{"[REDACTED]"},
		},
		{
			name:  "generic subscription paths and url query",
			input: `fetch https://example.com/sub/abcdef0123456789?token=supersecret&foo=bar and /subscription/zyxwvu9876543210 and /sub-0123abcd.yaml failed`,
			forb:  []string{"abcdef0123456789", "zyxwvu9876543210", "0123abcd", "supersecret", "foo=bar"},
			want:  []string{"/sub/[REDACTED]?[REDACTED]", "/subscription/[REDACTED]", "/sub-[REDACTED].yaml"},
		},
		{
			name:  "url userinfo and basic auth",
			input: `proxy https://alice:s3cr3tpass@proxy.example.net:8443/path and Authorization: Basic YWxpY2U6c2VjcmV0`,
			forb:  []string{"alice", "s3cr3tpass", "YWxpY2U6c2VjcmV0"},
			want:  []string{"https://[REDACTED]@proxy.example.net:8443/path", "Authorization: Basic [REDACTED]"},
		},
		{
			name:  "relative query params and sensitive headers",
			input: `/feed?token=t123&auth=a456&key=k789 | Cookie: starline_sid=sid999; other=val | X-Starline-CSRF: csrf888`,
			forb:  []string{"t123", "a456", "k789", "sid999", "csrf888"},
			want:  []string{"?token=[REDACTED]", "&auth=[REDACTED]", "&key=[REDACTED]", "Cookie: [REDACTED]", "X-Starline-CSRF: [REDACTED]"},
		},
		{
			name:  "preserves benign json key field",
			input: `{"key":"delay_ok_ms","section":"detection"}`,
			forb:  []string{"[REDACTED]"},
			want:  []string{`"key":"delay_ok_ms"`},
		},
		{
			name:  "ipv4 and ipv6 while preserving timestamps loopback and fake-ip",
			input: `2026-12-22T03:05:22.123Z dial 203.0.113.42 lan 192.168.1.10 corp 10.0.0.5 rfc1918 172.16.0.1 fake2 198.19.0.1 tun 198.18.0.15 and [2001:db8::1]:443 err fe80::1ff:fe23:4567:890a local http://127.0.0.1:9097 http://[::1]:9097 http://localhost:9099`,
			forb:  []string{"203.0.113.42", "192.168.1.10", "10.0.0.5", "172.16.0.1", "198.19.0.1", "2001:db8::1", "fe80::1ff:fe23:4567:890a"},
			want:  []string{"2026-12-22T03:05:22.123Z", "[IP]", "198.18.0.15", "http://127.0.0.1:9097", "http://[::1]:9097", "http://localhost:9099"},
		},
		{
			name:  "in-memory blacklist",
			input: `error dialing RELAY-NODE.EXAMPLE.NET with my-ultra-secret-value and https://sub.example.com/secret/list.yaml?token=xyz`,
			forb:  []string{"RELAY-NODE.EXAMPLE.NET", "my-ultra-secret-value", "sub.example.com"},
			want:  []string{"[REDACTED]"},
		},
		{
			name:  "hyphenated yaml keys pbk psk short-id and raw authorization",
			input: `private-key: priv999 api-key: ak888 access-key: ac777 client-secret: cs666 obfs-password: ob555 short-id: sid444 pbk=pbk333 psk=psk222 Authorization: RawSecretToken123`,
			forb:  []string{"priv999", "ak888", "ac777", "cs666", "ob555", "sid444", "pbk333", "psk222", "RawSecretToken123"},
			want:  []string{"[REDACTED]"},
		},
		{
			name:  "proxy scheme uri query redaction",
			input: `dial vless://uuid-123@example.net:443?pbk=pubk99&sid=ab12&sni=fake.test and trojan://pass1@example.net:443?peer=x&allowInsecure=1 and hysteria2://pass2@example.net:443?obfs=salamander&obfs-password=obfpw`,
			forb:  []string{"uuid-123", "pubk99", "ab12", "pass1", "pass2", "obfpw"},
			want:  []string{"vless://[REDACTED]@example.net:443?[REDACTED]", "trojan://[REDACTED]@example.net:443?[REDACTED]", "hysteria2://[REDACTED]@example.net:443?[REDACTED]"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Text(tc.input)
			for _, f := range tc.forb {
				if strings.Contains(got, f) {
					t.Errorf("redacted output still contains %q: %s", f, got)
				}
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("redacted output missing %q: %s", w, got)
				}
			}
		})
	}
}

func TestSanitizeLogLineTruncates(t *testing.T) {
	long := strings.Repeat("a", 500)
	got := SanitizeLogLine(long)
	if len(got) != 403 || !strings.HasSuffix(got, "...") {
		t.Fatalf("expected truncated 403-byte string, got len=%d", len(got))
	}
}

func TestShouldRedactDstIP(t *testing.T) {
	SetRelayGroups([]string{"Relay-Chain-A"})
	SetRelayKeywords([]string{"relay-kw"})
	t.Cleanup(func() {
		SetRelayGroups(nil)
		SetRelayKeywords(nil)
	})

	if !ShouldRedactDstIP("", []string{"DIRECT"}) {
		t.Fatalf("empty host must redact dst IP")
	}
	if !ShouldRedactDstIP("example.com", []string{"Relay-Chain-A", "AI-Primary"}) {
		t.Fatalf("configured relay group must redact dst IP")
	}
	if !ShouldRedactDstIP("example.com", []string{"Node-Relay-KW-1", "AI-Primary"}) {
		t.Fatalf("configured relay keyword must redact dst IP")
	}
	if ShouldRedactDstIP("example.com", []string{"Exit-Node-1", "AI-Primary"}) {
		t.Fatalf("non-relay chain with host should not force redaction")
	}
}

func TestSetBlacklistBounds(t *testing.T) {
	t.Cleanup(func() { SetBlacklist(nil) })

	// 1. Entry count cap.
	many := make([]string, 0, maxBlacklistEntries+500)
	for i := 0; i < maxBlacklistEntries+500; i++ {
		many = append(many, "secret-entry-"+strings.Repeat("x", 4)+string(rune('a'+(i%26)))+string(rune('a'+((i/26)%26)))+string(rune('a'+((i/676)%26)))+string(rune('a'+((i/17576)%26))))
	}
	SetBlacklist(many)
	if got := BlacklistCount(); got != maxBlacklistEntries {
		t.Fatalf("expected count capped at %d, got %d", maxBlacklistEntries, got)
	}

	// 2. Per-entry size cap and total pattern bytes cap.
	oversized := strings.Repeat("Z", maxBlacklistEntryBytes+10)
	chunks := []string{oversized}
	for i := 0; i < 40; i++ {
		chunks = append(chunks, "k"+string(rune('a'+(i%26)))+string(rune('a'+(i/26)))+"-"+strings.Repeat("q", 2500))
	}
	SetBlacklist(chunks)
	if got := BlacklistCount(); got == 0 || got >= len(chunks) {
		t.Fatalf("expected bounded partial acceptance (0 < count < %d), got %d", len(chunks), got)
	}
	if strings.Contains(Text(oversized), "[REDACTED]") {
		t.Fatalf("expected oversized single entry (>%d bytes) to be skipped", maxBlacklistEntryBytes)
	}
}
