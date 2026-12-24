package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"starline/internal/kernel"
)

const testProfileYAML = `mixed-port: 7897
external-controller: 127.0.0.1:9097
mode: rule
proxies:
  - name: "Node-A"
    type: ss
    server: 198.51.100.1
    port: 443
    cipher: aes-128-gcm
    password: pw
proxy-groups:
  - name: "PROXY"
    type: select
    proxies:
      - "Node-A"
rules:
  - MATCH,PROXY
`

func TestQuickRuleWorkflowDedupUpdateAndRollback(t *testing.T) {
	srv, ts, fk, _, token := newP2ATestEnv(t)

	// No active profile -> 404.
	resp, raw := doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/active/quick-rule", map[string]string{
		"domain":     "example.com",
		"match_type": "domain_suffix",
		"action":     "DIRECT",
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("quick-rule with no active profile: want 404, got %d (%s)", resp.StatusCode, raw)
	}

	// Create and activate a local profile.
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles", map[string]any{
		"name":         "Test Local",
		"kind":         "local",
		"content_yaml": testProfileYAML,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create profile: want 201, got %d (%s)", resp.StatusCode, raw)
	}
	var created ProfileDTO
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode profile: %v", err)
	}
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/"+created.ID+"/activate", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activate profile: want 200, got %d (%s)", resp.StatusCode, raw)
	}

	// Kernel stopped: should still compile active.yaml on disk and return reloaded=false.
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/active/quick-rule", map[string]string{
		"domain":     "  Example.COM:443  ",
		"match_type": "domain_suffix",
		"action":     "direct",
		"scope":      "profile",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("quick-rule (stopped): want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var qr QuickRuleResponse
	if err := json.Unmarshal(raw, &qr); err != nil {
		t.Fatalf("decode quick-rule: %v", err)
	}
	if !qr.OK || qr.Scope != "profile" || qr.Rule != "DOMAIN-SUFFIX,example.com,DIRECT" || qr.Reloaded {
		t.Fatalf("unexpected quick-rule response: %+v", qr)
	}
	activeBytes, err := os.ReadFile(filepath.Join(srv.configDir, "active.yaml"))
	if err != nil {
		t.Fatalf("read active.yaml: %v", err)
	}
	if !strings.Contains(string(activeBytes), "DOMAIN-SUFFIX,example.com,DIRECT") {
		t.Fatalf("active.yaml missing prepended rule:\n%s", activeBytes)
	}

	// Start kernel: subsequent quick-rule should trigger hot reload.
	fk.state = kernel.StateRunning
	reloadsBefore := fk.reloadedCount

	// Idempotent duplicate rule (no duplication).
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/active/quick-rule", map[string]string{
		"domain":     "example.com",
		"match_type": "domain_suffix",
		"action":     "DIRECT",
		"scope":      "profile",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("duplicate quick-rule: want 200, got %d (%s)", resp.StatusCode, raw)
	}
	_ = json.Unmarshal(raw, &qr)
	if !qr.OK || !qr.Reloaded || len(qr.PrependRules) != 1 || qr.PrependRules[0] != "DOMAIN-SUFFIX,example.com,DIRECT" {
		t.Fatalf("expected idempotent single rule + reload, got %+v", qr)
	}
	if fk.reloadedCount != reloadsBefore+1 {
		t.Fatalf("expected reload count %d, got %d", reloadsBefore+1, fk.reloadedCount)
	}

	// Same domain & match_type with new action -> update in place.
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/active/quick-rule", map[string]string{
		"domain":     "example.com",
		"match_type": "domain_suffix",
		"action":     "REJECT",
		"scope":      "profile",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update quick-rule: want 200, got %d (%s)", resp.StatusCode, raw)
	}
	_ = json.Unmarshal(raw, &qr)
	if !qr.OK || !qr.Reloaded || len(qr.PrependRules) != 1 || qr.PrependRules[0] != "DOMAIN-SUFFIX,example.com,REJECT" {
		t.Fatalf("expected in-place update, got %+v", qr)
	}

	// Different match_type on same domain -> separate entry prepended at index 0.
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/active/quick-rule", map[string]string{
		"domain":     "api.example.com",
		"match_type": "domain",
		"action":     "PROXY",
		"scope":      "profile",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second quick-rule: want 200, got %d (%s)", resp.StatusCode, raw)
	}
	_ = json.Unmarshal(raw, &qr)
	if len(qr.PrependRules) != 2 || qr.PrependRules[0] != "DOMAIN,api.example.com,PROXY" || qr.PrependRules[1] != "DOMAIN-SUFFIX,example.com,REJECT" {
		t.Fatalf("unexpected prepend_rules order: %+v", qr.PrependRules)
	}

	// GET /api/profiles/{id}/overrides must reflect patch.prepend_rules.
	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/profiles/"+created.ID+"/overrides", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET overrides: want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var ov ProfileOverrideDTO
	_ = json.Unmarshal(raw, &ov)
	if len(ov.Patch.PrependRules) != 2 || ov.Patch.PrependRules[0] != "DOMAIN,api.example.com,PROXY" {
		t.Fatalf("GET overrides missing prepend_rules: %+v", ov.Patch.PrependRules)
	}

	// Reload failure must roll back DB overrides.
	fk.reloadErr = errors.New("simulated mihomo reload failure")
	resp, raw = doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/active/quick-rule", map[string]string{
		"domain":     "fail.example.org",
		"match_type": "domain_suffix",
		"action":     "DIRECT",
		"scope":      "profile",
	})
	fk.reloadErr = nil
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("reload failure: want 422, got %d (%s)", resp.StatusCode, raw)
	}
	_ = json.Unmarshal(raw, &qr)
	if qr.OK || qr.Reloaded || !strings.Contains(qr.ReloadError, "simulated mihomo reload failure") {
		t.Fatalf("unexpected reload failure response: %+v", qr)
	}
	if len(qr.PrependRules) != 2 {
		t.Fatalf("expected rolled-back prepend_rules length 2, got %+v", qr.PrependRules)
	}

	// Verify DB state really rolled back.
	resp, raw = doAuthJSON(t, ts, token, http.MethodGet, "/api/profiles/"+created.ID+"/overrides", nil)
	_ = json.Unmarshal(raw, &ov)
	if len(ov.Patch.PrependRules) != 2 {
		t.Fatalf("DB was not rolled back after reload error: %+v", ov.Patch.PrependRules)
	}

	// PUT /api/profiles/{id}/overrides can delete rules from prepend_rules.
	resp, raw = doAuthJSON(t, ts, token, http.MethodPut, "/api/profiles/"+created.ID+"/overrides", map[string]any{
		"patch": map[string]any{
			"prepend_rules": []string{"DOMAIN-SUFFIX,example.com,REJECT"},
		},
		"apply": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT overrides: want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var updOv UpdateProfileOverrideResponse
	_ = json.Unmarshal(raw, &updOv)
	if len(updOv.Override.Patch.PrependRules) != 1 {
		t.Fatalf("expected 1 rule after PUT overrides, got %+v", updOv.Override.Patch.PrependRules)
	}
}

func TestQuickRuleValidationAndCSRF(t *testing.T) {
	srv, ts, _, _, token := newP2ATestEnv(t)

	// Invalid domains and actions must return 400.
	cases := []map[string]string{
		{"domain": "", "match_type": "domain_suffix", "action": "DIRECT"},
		{"domain": "evil.com,DIRECT", "match_type": "domain_suffix", "action": "DIRECT"},
		{"domain": "evil.com\nDOMAIN,x.com,DIRECT", "match_type": "domain_suffix", "action": "DIRECT"},
		{"domain": "evil.com\r", "match_type": "domain_suffix", "action": "DIRECT"},
		{"domain": "bad host.com", "match_type": "domain_suffix", "action": "DIRECT"},
		{"domain": "1.2.3.4", "match_type": "domain_suffix", "action": "DIRECT"},
		{"domain": "1.2.3", "match_type": "domain_suffix", "action": "DIRECT"},
		{"domain": "-bad.example.com", "match_type": "domain_suffix", "action": "DIRECT"},
		{"domain": "localhost", "match_type": "domain_suffix", "action": "DIRECT"},
		{"domain": "example.com:abc", "match_type": "domain_suffix", "action": "DIRECT"},
		{"domain": "example.com", "match_type": "ip_cidr", "action": "DIRECT"},
		{"domain": "example.com", "match_type": "domain_suffix", "action": ""},
		{"domain": "example.com", "match_type": "domain_suffix", "action": "DIRECT,no-resolve"},
		{"domain": "example.com", "match_type": "domain_suffix", "action": "DIRECT\nMATCH,DIRECT"},
		{"domain": "example.com", "match_type": "domain_suffix", "action": "BAD\x00GROUP"},
	}
	for _, tc := range cases {
		resp, raw := doAuthJSON(t, ts, token, http.MethodPost, "/api/profiles/active/quick-rule", tc)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("invalid quick-rule %+v: want 400, got %d (%s)", tc, resp.StatusCode, raw)
		}
	}

	// Cookie auth without CSRF must return 403.
	body, _ := json.Marshal(map[string]string{"domain": "example.com", "match_type": "domain_suffix", "action": "DIRECT"})
	resp, _ := doCookieCSRFReq(t, ts, srv.csrfToken, "", http.MethodPost, "/api/profiles/active/quick-rule", "application/json", body)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("quick-rule cookie without CSRF: want 403, got %d", resp.StatusCode)
	}
}
