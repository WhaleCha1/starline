package collector

import (
	"testing"
	"time"
)

func TestParseAgyLine(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	skipHosts := []string{"telemetry.example.com"}
	defaultHost := "api.example.com"

	cases := []struct {
		name      string
		line      string
		wantOK    bool
		wantHost  string
		wantTitle string
	}{
		{
			name:      "machine_generate retry",
			line:      `I1222 01:45:28.811431   16597 machine_generate.go:599] Run: attempt 1 failed (stream reading error: unexpected EOF), retrying in 4s`,
			wantOK:    true,
			wantHost:  "api.example.com",
			wantTitle: "machine_generate.go 流重试",
		},
		{
			name:      "quota EOF error",
			line:      `W1222 01:44:37.888818   24152 cache.go:303] Cache(retrieveUserQuotaSummary): Singleflight refresh failed: Post "https://api.example.com/v1internal:retrieveUserQuotaSummary": EOF`,
			wantOK:    true,
			wantHost:  "api.example.com",
			wantTitle: "EOF 断流",
		},
		{
			name:      "TLS handshake timeout",
			line:      `E1222 01:45:00.000000   11111 client.go:42] Post "https://stream.example.com/foo": net/http: TLS handshake timeout`,
			wantOK:    true,
			wantHost:  "stream.example.com",
			wantTitle: "TLS handshake timeout",
		},
		{
			name:   "skip configured telemetry noise",
			line:   `E1222 01:45:00.000000   11111 telemetry.go:99] Post "https://telemetry.example.com/log?key=secret123": context deadline exceeded`,
			wantOK: false,
		},
		{
			name:   "unrelated info line",
			line:   `I1222 01:18:23.485232      82 server.go:4069] Language server version: 1.6.1`,
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev, ok := ParseAgyLineWithOptions("cli-20261222_011823.log", 42, tc.line, 2026, loc, skipHosts, defaultHost)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v want %v (ev=%+v)", ok, tc.wantOK, ev)
			}
			if !ok {
				return
			}
			if ev.Host != tc.wantHost {
				t.Fatalf("host=%q want %q", ev.Host, tc.wantHost)
			}
			if ev.Title != tc.wantTitle {
				t.Fatalf("title=%q want %q", ev.Title, tc.wantTitle)
			}
			if ev.TS.Location() != time.UTC {
				t.Fatalf("expected UTC timestamp, got %v", ev.TS.Location())
			}
		})
	}
}
