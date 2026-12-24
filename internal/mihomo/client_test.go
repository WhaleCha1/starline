package mihomo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientControlAndStreaming(t *testing.T) {
	const testSecret = "unit-secret-xyz"
	var gotMethod, gotPath, gotAuth string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.RequestURI()
		gotAuth = r.Header.Get("Authorization")
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"proxies": map[string]any{
					"g1": map[string]any{
						"name":          "g1",
						"type":          "Fallback",
						"now":           "n1",
						"fixed":         "n1",
						"hidden":        false,
						"provider-name": "provider-a",
						"testUrl":       "http://www.gstatic.com/generate_204",
						"dialer-proxy":  "front",
						"extra": map[string]any{
							"k1": map[string]any{"alive": true, "history": []any{map[string]any{"time": "t1", "delay": 120}}},
						},
					},
				},
			})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/proxies/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/proxies/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/delay"):
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": 185})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/rules":
			_ = json.NewEncoder(w).Encode(RulesResponse{Rules: []Rule{{Type: "DomainSuffix", Payload: "googleapis.com", Proxy: "AI-Primary", Size: 1}}})
		case r.Method == http.MethodGet && r.URL.Path == "/providers/rules":
			_ = json.NewEncoder(w).Encode(RuleProvidersResponse{Providers: map[string]RuleProvider{"rp1": {Name: "rp1", Behavior: "domain", RuleCount: 42}}})
		case r.Method == http.MethodGet && r.URL.Path == "/configs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"mixed-port":     7897,
				"mode":           "rule",
				"log-level":      "info",
				"authentication": []string{"never-expose"},
				"tun":            map[string]any{"enable": true},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/configs":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && r.URL.Path == "/configs":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/logs":
			w.Header().Set("Content-Type", "application/json")
			fl, _ := w.(http.Flusher)
			fmt.Fprintln(w, `{"type":"info","payload":"line1"}`)
			fmt.Fprintln(w, `{"type":"warning","payload":"line2"}`)
			if fl != nil {
				fl.Flush()
			}
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, testSecret)
	ctx := context.Background()

	ps, err := c.Proxies(ctx)
	if err != nil {
		t.Fatalf("Proxies: %v", err)
	}
	g := ps["g1"]
	if g.Fixed != "n1" || g.ProviderName != "provider-a" || g.DialerProxy != "front" || g.TestURL == "" || !g.Extra["k1"].Alive {
		t.Fatalf("unexpected extended ProxyInfo: %+v", g)
	}
	if gotAuth != "Bearer "+testSecret {
		t.Fatalf("missing bearer header: %q", gotAuth)
	}

	if err := c.SwitchProxy(ctx, "AI-Primary", "tw"); err != nil {
		t.Fatalf("SwitchProxy: %v", err)
	}
	if gotMethod != http.MethodPut || gotBody["name"] != "tw" {
		t.Fatalf("unexpected SwitchProxy req: %s %s %+v", gotMethod, gotPath, gotBody)
	}

	if err := c.UnpinProxy(ctx, "AI-Primary"); err != nil {
		t.Fatalf("UnpinProxy: %v", err)
	}
	if gotMethod != http.MethodDelete {
		t.Fatalf("expected DELETE, got %s", gotMethod)
	}

	delay, err := c.GetProxyDelay(ctx, "tw", "https://www.gstatic.com/generate_204", 3000)
	if err != nil || delay != 185 {
		t.Fatalf("GetProxyDelay: delay=%d err=%v", delay, err)
	}

	if err := c.CloseConnection(ctx, "conn-1"); err != nil {
		t.Fatalf("CloseConnection: %v", err)
	}

	rules, err := c.GetRules(ctx)
	if err != nil || len(rules) != 1 || rules[0].Payload != "googleapis.com" {
		t.Fatalf("GetRules: %+v err=%v", rules, err)
	}

	rps, err := c.GetRuleProviders(ctx)
	if err != nil || rps["rp1"].RuleCount != 42 {
		t.Fatalf("GetRuleProviders: %+v err=%v", rps, err)
	}

	cfg, err := c.GetConfigs(ctx)
	if err != nil || cfg.Mode != "rule" || cfg.MixedPort != 7897 || !cfg.TUNEnabled {
		t.Fatalf("GetConfigs: %+v err=%v", cfg, err)
	}

	if err := c.PatchMode(ctx, "global"); err != nil {
		t.Fatalf("PatchMode: %v", err)
	}
	if err := c.PatchMode(ctx, "invalid"); err == nil {
		t.Fatalf("expected invalid mode error")
	}
	if err := c.PatchLogLevel(ctx, "warn"); err != nil {
		t.Fatalf("PatchLogLevel: %v", err)
	}
	if gotBody["log-level"] != "warning" {
		t.Fatalf("expected warn normalized to warning, got %+v", gotBody)
	}

	if err := c.ReloadConfig(ctx, "/tmp/active.yaml"); err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
	if gotMethod != http.MethodPut || gotPath != "/configs?force=true" || gotBody["path"] != "/tmp/active.yaml" {
		t.Fatalf("unexpected ReloadConfig req: %s %s %+v", gotMethod, gotPath, gotBody)
	}
	if err := c.ReloadConfig(ctx, "   "); err == nil {
		t.Fatalf("expected empty ReloadConfig path error")
	}

	if err := c.PatchTUN(ctx, true); err != nil {
		t.Fatalf("PatchTUN: %v", err)
	}
	tunMap, ok := gotBody["tun"].(map[string]any)
	if gotMethod != http.MethodPatch || gotPath != "/configs" || !ok || tunMap["enable"] != true {
		t.Fatalf("unexpected PatchTUN req: %s %s %+v", gotMethod, gotPath, gotBody)
	}

	if err := c.PatchMixedPort(ctx, 17897); err != nil {
		t.Fatalf("PatchMixedPort: %v", err)
	}
	if gotMethod != http.MethodPatch || gotPath != "/configs" || gotBody["mixed-port"] != float64(17897) {
		t.Fatalf("unexpected PatchMixedPort req: %s %s %+v", gotMethod, gotPath, gotBody)
	}
	if err := c.PatchMixedPort(ctx, 0); err == nil {
		t.Fatalf("expected invalid mixed-port error")
	}
	if err := c.PatchMixedPort(ctx, 70000); err == nil {
		t.Fatalf("expected out-of-range mixed-port error")
	}

	sCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var lines []LogLine
	_ = c.StreamLogs(sCtx, "info", func(ll LogLine) {
		lines = append(lines, ll)
	})
	if len(lines) != 2 || lines[1].Payload != "line2" {
		t.Fatalf("StreamLogs got %+v", lines)
	}
}
