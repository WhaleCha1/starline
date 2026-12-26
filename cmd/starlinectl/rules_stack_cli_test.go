package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"starline/internal/apiclient"
)

func TestStarlinectlRulesStackAndGlobalCommands(t *testing.T) {
	var (
		lastMethod string
		lastPath   string
		lastBody   map[string]any
		globalList = []string{
			"DOMAIN-SUFFIX,alpha.example,DIRECT",
			"DOMAIN,beta.example,REJECT",
			"DOMAIN-SUFFIX,gamma.example,Proxy",
		}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastMethod = r.Method
		lastPath = r.URL.Path
		lastBody = nil
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/rules/stack":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"active_profile_id":   "prof-1",
				"active_profile_name": "Main Sub",
				"rule_template":       "starline_standard",
				"template_config": map[string]any{
					"enable_ai":           true,
					"enable_dev":          true,
					"enable_streaming":    false,
					"enable_im":           true,
					"enable_ads_block":    true,
					"enable_china_direct": true,
					"ruleset_mirror":      "jsdelivr",
				},
				"profile_shape": map[string]any{
					"kind":                  "raw_nodes",
					"proxy_count":           12,
					"usable_proxy_count":    10,
					"group_count":           2,
					"rule_count":            5,
					"rule_provider_count":   0,
					"regions":               []string{"US", "JP"},
					"suggest_managed_rules": true,
				},
				"global_rules":          globalList,
				"profile_prepend_rules": []string{"DOMAIN,local.only,DIRECT"},
				"managed_modules": []map[string]any{
					{"id": "ai", "enabled": true, "target_group": "AI", "providers": []string{"openai", "claude"}, "builtin_patch_count": 4},
					{"id": "streaming", "enabled": false, "target_group": "Streaming", "providers": []string{"youtube"}, "builtin_patch_count": 1},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/profiles/active/quick-rule":
			rule := "DOMAIN-SUFFIX," + lastBody["domain"].(string) + "," + lastBody["action"].(string)
			if lastBody["match_type"] == "domain" {
				rule = "DOMAIN," + lastBody["domain"].(string) + "," + lastBody["action"].(string)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":            true,
				"scope":         lastBody["scope"],
				"rule":          rule,
				"prepend_rules": []string{},
				"global_rules":  append([]string{rule}, globalList...),
				"reloaded":      true,
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/rules/global":
			rawRules, _ := lastBody["rules"].([]any)
			next := make([]string, 0, len(rawRules))
			for _, item := range rawRules {
				if s, ok := item.(string); ok {
					next = append(next, s)
				}
			}
			globalList = next
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":       true,
				"rules":    globalList,
				"reloaded": lastBody["apply"] != false,
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/rules/template":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":            true,
				"profile_id":    "prof-1",
				"rule_template": lastBody["rule_template"],
				"template_config": map[string]any{
					"enable_ai":           false,
					"enable_dev":          true,
					"enable_streaming":    false,
					"enable_im":           true,
					"enable_ads_block":    true,
					"enable_china_direct": true,
					"ruleset_mirror":      "github",
				},
				"reloaded": lastBody["apply"] != false,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/rules/global/repair":
			reloadErr := ""
			reloaded := lastBody["dry_run"] != true
			if lastBody["target_group"] == "FailReload" {
				reloaded = false
				reloadErr = "reload failed"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":             reloadErr == "",
				"repaired_count": 2,
				"target_group":   lastBody["target_group"],
				"reloaded":       reloaded,
				"reload_error":   reloadErr,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "unexpected route"})
		}
	}))
	defer srv.Close()

	tokPath := filepath.Join(t.TempDir(), "control.token")
	if err := os.WriteFile(tokPath, []byte("rules-tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STARLINE_AUTH_TOKEN", "")

	// Help lists rules group.
	out, _, code := execCtl(t, "--help")
	if code != apiclient.ExitOK || !strings.Contains(out, "rules") {
		t.Fatalf("--help missing rules command: code=%d out=%q", code, out)
	}

	// rules stack (human)
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "stack")
	if code != apiclient.ExitOK {
		t.Fatalf("rules stack exited %d", code)
	}
	for _, want := range []string{"Main Sub (prof-1)", "starline_standard", "raw_nodes", "proxies=10/12", "global_rules:   3", "ai", "on", "streaming", "off"} {
		if !strings.Contains(out, want) {
			t.Errorf("rules stack output missing %q:\n%s", want, out)
		}
	}

	// rules stack --json
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--json", "rules", "stack")
	if code != apiclient.ExitOK || !strings.Contains(out, `"active_profile_id": "prof-1"`) || !strings.Contains(out, `"rule_template": "starline_standard"`) {
		t.Fatalf("rules stack --json failed: code=%d out=%q", code, out)
	}

	// rules global list (human & json)
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "list")
	if code != apiclient.ExitOK || !strings.Contains(out, "1  DOMAIN-SUFFIX,alpha.example,DIRECT") || !strings.Contains(out, "3  DOMAIN-SUFFIX,gamma.example,Proxy") {
		t.Fatalf("rules global list failed: code=%d out=%q", code, out)
	}
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--json", "rules", "global", "list")
	if code != apiclient.ExitOK || !strings.Contains(out, `"global_rules"`) || !strings.Contains(out, `"count": 3`) {
		t.Fatalf("rules global list --json failed: code=%d out=%q", code, out)
	}

	// rules global add (default scope=global, default match=domain_suffix)
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "add", "openai.com", "--action", "AI")
	if code != apiclient.ExitOK || lastMethod != http.MethodPost || lastPath != "/api/profiles/active/quick-rule" {
		t.Fatalf("rules global add failed: code=%d %s %s out=%q", code, lastMethod, lastPath, out)
	}
	if lastBody["domain"] != "openai.com" || lastBody["match_type"] != "domain_suffix" || lastBody["action"] != "AI" || lastBody["scope"] != "global" {
		t.Fatalf("rules global add body mismatch: %v", lastBody)
	}

	// rules global add (explicit profile scope + domain match)
	_, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "add", "api.example.com", "--action", "DIRECT", "--match", "domain", "--scope", "profile")
	if code != apiclient.ExitOK || lastBody["match_type"] != "domain" || lastBody["scope"] != "profile" {
		t.Fatalf("rules global add profile failed: code=%d body=%v", code, lastBody)
	}

	// rules global add dry-run does not hit server.
	lastPath = ""
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--dry-run", "--json", "rules", "global", "add", "test.com", "--action", "REJECT")
	if code != apiclient.ExitOK || lastPath != "" || !strings.Contains(out, `"dry_run": true`) {
		t.Fatalf("rules global add dry-run failed: code=%d path=%q out=%q", code, lastPath, out)
	}

	// rules global add validation errors.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "add", "a.com"); code != apiclient.ExitBadArgs {
		t.Fatalf("missing --action = %d, want 2", code)
	}
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "add", "a.com", "--action", "DIRECT", "--scope", "bad"); code != apiclient.ExitBadArgs {
		t.Fatalf("invalid --scope = %d, want 2", code)
	}
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "add", "a.com", "--action", "DIRECT", "--match", "regex"); code != apiclient.ExitBadArgs {
		t.Fatalf("invalid --match = %d, want 2", code)
	}

	// rules global set preserves commas via repeated --rules and honors --no-apply.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath,
		"rules", "global", "set",
		"--rules", "DOMAIN-SUFFIX,one.example,DIRECT",
		"--rules", "DOMAIN,two.example,REJECT",
		"--rule", "DOMAIN-SUFFIX,three.example,Proxy",
		"--no-apply",
	)
	if code != apiclient.ExitOK || lastMethod != http.MethodPut || lastPath != "/api/rules/global" {
		t.Fatalf("rules global set failed: code=%d %s %s out=%q", code, lastMethod, lastPath, out)
	}
	if lastBody["apply"] != false || len(globalList) != 3 || globalList[0] != "DOMAIN-SUFFIX,one.example,DIRECT" || globalList[2] != "DOMAIN-SUFFIX,three.example,Proxy" {
		t.Fatalf("rules global set body mismatch: body=%v saved=%v", lastBody, globalList)
	}

	// rules global set from --file ignores blanks and comments.
	ruleFile := filepath.Join(t.TempDir(), "rules.txt")
	if err := os.WriteFile(ruleFile, []byte("# comment\n\nDOMAIN-SUFFIX,first.test,DIRECT\n  DOMAIN,second.test,REJECT  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// rules global set shrinking existing list requires --yes.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "set", "--file", ruleFile); code != apiclient.ExitConfirmRefused {
		t.Fatalf("rules global set shrink without --yes = %d, want 4", code)
	}
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "set", "--file", ruleFile, "--yes"); code != apiclient.ExitOK || lastBody["apply"] != true || len(globalList) != 2 || globalList[1] != "DOMAIN,second.test,REJECT" {
		t.Fatalf("rules global set --file --yes mismatch: code=%d body=%v saved=%v", code, lastBody, globalList)
	}

	// Clearing all global rules via empty rule file requires --yes.
	emptyFile := filepath.Join(t.TempDir(), "empty.txt")
	if err := os.WriteFile(emptyFile, []byte("# empty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "set", "--file", emptyFile); code != apiclient.ExitConfirmRefused {
		t.Fatalf("rules global set clear without --yes = %d, want 4", code)
	}

	// rules global set without input flags fails with ExitBadArgs.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "set"); code != apiclient.ExitBadArgs {
		t.Fatalf("rules global set with no flags = %d, want 2", code)
	}

	// Restore 3 rules for remove tests.
	globalList = []string{
		"DOMAIN-SUFFIX,alpha.example,DIRECT",
		"DOMAIN,beta.example,REJECT",
		"DOMAIN-SUFFIX,gamma.example,Proxy",
	}

	// rules global remove dry-run previews without PUT.
	lastMethod = ""
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--dry-run", "rules", "global", "remove", "2")
	if code != apiclient.ExitOK || lastMethod != http.MethodGet || !strings.Contains(out, "DOMAIN,beta.example,REJECT") || len(globalList) != 3 {
		t.Fatalf("rules global remove dry-run failed: code=%d method=%s out=%q len=%d", code, lastMethod, out, len(globalList))
	}

	// rules global remove by 1-based index.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "remove", "2", "--no-apply")
	if code != apiclient.ExitOK || lastMethod != http.MethodPut || lastBody["apply"] != false || len(globalList) != 2 {
		t.Fatalf("rules global remove by index failed: code=%d body=%v list=%v out=%q", code, lastBody, globalList, out)
	}
	if globalList[0] != "DOMAIN-SUFFIX,alpha.example,DIRECT" || globalList[1] != "DOMAIN-SUFFIX,gamma.example,Proxy" {
		t.Fatalf("unexpected remaining rules after index remove: %v", globalList)
	}

	// rules global remove by exact case-insensitive rule string.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "remove", "domain-suffix,gamma.example,proxy")
	if code != apiclient.ExitOK || lastMethod != http.MethodPut || len(globalList) != 1 || globalList[0] != "DOMAIN-SUFFIX,alpha.example,DIRECT" {
		t.Fatalf("rules global remove by rule failed: code=%d list=%v out=%q", code, globalList, out)
	}

	// rules global remove out-of-range / not found -> ExitBadArgs.
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "remove", "99"); code != apiclient.ExitBadArgs {
		t.Fatalf("remove out-of-range = %d, want 2", code)
	}
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "remove", "DOMAIN,missing.example,DIRECT"); code != apiclient.ExitBadArgs {
		t.Fatalf("remove missing rule = %d, want 2", code)
	}

	// rules global repair (dry-run, normal, reload_error -> exit 5).
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--dry-run", "rules", "global", "repair", "--target-group", "Proxy")
	if code != apiclient.ExitOK || lastBody["dry_run"] != true || lastBody["target_group"] != "Proxy" || !strings.Contains(out, "[dry-run] repaired=2") {
		t.Fatalf("rules global repair dry-run failed: code=%d body=%v out=%q", code, lastBody, out)
	}
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "repair", "--target-group", "Proxy")
	if code != apiclient.ExitOK || lastPath != "/api/rules/global/repair" || !strings.Contains(out, "repaired=2 target_group=Proxy reloaded=true") {
		t.Fatalf("rules global repair failed: code=%d path=%q out=%q", code, lastPath, out)
	}
	out, errOut, code := execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "global", "repair", "--target-group", "FailReload")
	if code != apiclient.ExitValidationFail || !strings.Contains(out, "reload_error: reload failed") || !strings.Contains(errOut, "reload failed") {
		t.Fatalf("rules global repair reload_error = code:%d out:%q err:%q", code, out, errOut)
	}

	// rules template sends ONLY explicitly changed module toggles.
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath,
		"rules", "template",
		"--mode", "starline_standard",
		"--profile", "prof-1",
		"--mirror", "github",
		"--ai=false",
		"--no-apply",
	)
	if code != apiclient.ExitOK || lastMethod != http.MethodPut || lastPath != "/api/rules/template" {
		t.Fatalf("rules template failed: code=%d %s %s out=%q", code, lastMethod, lastPath, out)
	}
	if lastBody["rule_template"] != "starline_standard" || lastBody["profile_id"] != "prof-1" || lastBody["ruleset_mirror"] != "github" || lastBody["enable_ai"] != false || lastBody["apply"] != false {
		t.Fatalf("rules template unexpected body: %v", lastBody)
	}
	for _, omitted := range []string{"enable_dev", "enable_streaming", "enable_im", "enable_ads_block", "enable_china_direct"} {
		if _, exists := lastBody[omitted]; exists {
			t.Errorf("rules template should omit unchanged flag %q, got body=%v", omitted, lastBody)
		}
	}

	// rules template dry-run & validation errors.
	lastPath = ""
	out, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "--dry-run", "--json", "rules", "template", "--mode", "preserve", "--streaming=true")
	if code != apiclient.ExitOK || lastPath != "" || !strings.Contains(out, `"enable_streaming": true`) {
		t.Fatalf("rules template dry-run failed: code=%d path=%q out=%q", code, lastPath, out)
	}
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "template"); code != apiclient.ExitBadArgs {
		t.Fatalf("rules template missing --mode = %d, want 2", code)
	}
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "template", "--mode", "invalid"); code != apiclient.ExitBadArgs {
		t.Fatalf("rules template bad --mode = %d, want 2", code)
	}
	if _, _, code = execCtl(t, "--addr", srv.URL, "--token-file", tokPath, "rules", "template", "--mode", "preserve", "--mirror", "bad"); code != apiclient.ExitBadArgs {
		t.Fatalf("rules template bad --mirror = %d, want 2", code)
	}
}
