package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"starline/internal/compiler"
	"starline/internal/redact"
	"starline/internal/store"
)

const (
	maxQuickRuleActionRunes = 128
	maxQuickRuleDomainLen   = 253
)

// QuickRuleRequest adds or updates a single top-priority routing rule for the active profile.
type QuickRuleRequest struct {
	Domain    string `json:"domain"`
	MatchType string `json:"match_type"` // "domain_suffix" | "domain"
	Action    string `json:"action"`     // "DIRECT" | "REJECT" | "<proxy group name>"
	Scope     string `json:"scope,omitempty"` // "" | "global" (default) | "profile"
}

// QuickRuleResponse reports the resulting rule line, override list, and kernel reload status.
type QuickRuleResponse struct {
	OK           bool     `json:"ok"`
	Scope        string   `json:"scope,omitempty"`
	Rule         string   `json:"rule"`
	PrependRules []string `json:"prepend_rules"`
	GlobalRules  []string `json:"global_rules,omitempty"`
	Reloaded     bool     `json:"reloaded"`
	ReloadError  string   `json:"reload_error,omitempty"`
	Error        string   `json:"error,omitempty"`
}

func normalizeQuickRuleScope(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "global":
		return "global", nil
	case "profile":
		return "profile", nil
	default:
		return "", fmt.Errorf("unsupported scope %q (expected global or profile)", raw)
	}
}

func validateQuickRuleDomain(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("domain is required")
	}
	if strings.Contains(raw, ",") {
		return "", errors.New("domain must not contain commas")
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return "", errors.New("domain must not contain control characters or newlines")
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("domain is required")
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c == ' ' || c == '\t' {
			return "", errors.New("domain must not contain whitespace")
		}
	}
	host := trimmed
	if strings.Contains(host, ":") {
		h, portStr, err := net.SplitHostPort(host)
		if err != nil {
			return "", errors.New("invalid domain or host:port format")
		}
		port, perr := strconv.Atoi(portStr)
		if perr != nil || port < 1 || port > 65535 {
			return "", errors.New("invalid port in domain")
		}
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return "", errors.New("domain is required")
	}
	if len(host) > maxQuickRuleDomainLen {
		return "", errors.New("domain exceeds maximum length of 253 characters")
	}
	if net.ParseIP(host) != nil {
		return "", errors.New("IP address is not valid for domain rule; provide a hostname")
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return "", errors.New("domain must be a valid hostname (e.g. example.com)")
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return "", errors.New("invalid hostname label length")
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", errors.New("hostname label must not start or end with '-'")
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-'
			if !ok {
				return "", fmt.Errorf("invalid character %q in domain", c)
			}
		}
	}
	// Require at least one letter in the TLD so malformed dotted numbers like "1.2.3" are rejected.
	tld := labels[len(labels)-1]
	hasLetter := false
	for i := 0; i < len(tld); i++ {
		if tld[i] >= 'a' && tld[i] <= 'z' {
			hasLetter = true
			break
		}
	}
	if !hasLetter {
		return "", errors.New("domain TLD must contain letters")
	}
	return host, nil
}

func normalizeQuickRuleMatchType(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "domain_suffix", "domain-suffix":
		return "DOMAIN-SUFFIX", nil
	case "domain":
		return "DOMAIN", nil
	default:
		return "", fmt.Errorf("unsupported match_type %q (expected domain_suffix or domain)", raw)
	}
}

func validateQuickRuleAction(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("action is required")
	}
	if strings.Contains(raw, ",") {
		return "", errors.New("action must not contain commas")
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return "", errors.New("action must not contain control characters or newlines")
		}
	}
	action := strings.TrimSpace(raw)
	if action == "" {
		return "", errors.New("action is required")
	}
	if !utf8.ValidString(action) {
		return "", errors.New("action must be valid UTF-8")
	}
	if utf8.RuneCountInString(action) > maxQuickRuleActionRunes {
		return "", errors.New("action exceeds maximum length")
	}
	switch strings.ToUpper(action) {
	case "DIRECT":
		return "DIRECT", nil
	case "REJECT":
		return "REJECT", nil
	default:
		return action, nil
	}
}

func parseSimpleRuleLine(line string) (ruleType, target, action string, ok bool) {
	parts := strings.SplitN(strings.TrimSpace(line), ",", 4)
	if len(parts) < 3 {
		return "", "", "", false
	}
	ruleType = strings.ToUpper(strings.TrimSpace(parts[0]))
	target = strings.ToLower(strings.TrimSpace(parts[1]))
	action = strings.TrimSpace(parts[2])
	if ruleType == "" || target == "" || action == "" {
		return "", "", "", false
	}
	return ruleType, target, action, true
}

func upsertPrependRule(existing []string, ruleType, domain, action string) (updated []string, ruleLine string) {
	ruleLine = fmt.Sprintf("%s,%s,%s", ruleType, domain, action)
	targetLower := strings.ToLower(domain)

	out := make([]string, 0, len(existing)+1)
	found := false
	for _, raw := range existing {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		rt, rtTarget, _, ok := parseSimpleRuleLine(s)
		if ok && rt == ruleType && rtTarget == targetLower {
			if !found {
				out = append(out, ruleLine)
				found = true
			}
			// Drop any duplicate entries for the same (type, domain).
			continue
		}
		out = append(out, s)
	}
	if !found {
		out = append([]string{ruleLine}, out...)
	}
	return out, ruleLine
}

// POST /api/profiles/active/quick-rule
func (s *Server) handleQuickRule(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	var req QuickRuleRequest
	if err := decodeJSONBody(w, r, 4096, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body: "+err.Error())
		return
	}

	domain, err := validateQuickRuleDomain(req.Domain)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	mihomoType, err := normalizeQuickRuleMatchType(req.MatchType)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	action, err := validateQuickRuleAction(req.Action)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	scope, err := normalizeQuickRuleScope(req.Scope)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx := r.Context()
	s.configMu.Lock()
	defer s.configMu.Unlock()

	active, hasActive, err := s.findActiveProfile(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !hasActive {
		writeError(w, http.StatusNotFound, "no active profile found; activate a profile first")
		return
	}

	prevOV, ovErr := s.store.GetProfileOverride(ctx, active.ID)
	if ovErr != nil && !errors.Is(ovErr, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, ovErr.Error())
		return
	}
	rollbackOV := prevOV
	if errors.Is(ovErr, sql.ErrNoRows) {
		rollbackOV = store.ProfileOverrideRecord{
			ProfileID: active.ID,
			Preset:    compiler.PresetBalanced,
			PatchJSON: "{}",
		}
	}
	ov := rollbackOV

	var prevPatch compiler.TypedPatch
	if strings.TrimSpace(ov.PatchJSON) != "" {
		if err := json.Unmarshal([]byte(ov.PatchJSON), &prevPatch); err != nil {
			writeError(w, http.StatusInternalServerError, "invalid stored override patch JSON: "+err.Error())
			return
		}
	}
	prevRules := append([]string(nil), prevPatch.PrependRules...)
	if prevRules == nil {
		prevRules = []string{}
	}

	if scope == "global" {
		prevGlobal, gerr := s.store.GetGlobalRules(ctx)
		if gerr != nil {
			writeError(w, http.StatusInternalServerError, gerr.Error())
			return
		}
		nextGlobal, ruleLine := upsertPrependRule(prevGlobal, mihomoType, domain, action)

		// Compile before persisting so invalid profile/override states never mutate the DB.
		compiled, cerr := s.compileProfileWithGlobalRules(ctx, active, ov, nextGlobal)
		if cerr != nil {
			s.writeAudit(ctx, r, "profile.quick_rule", active.ID, nil, map[string]any{"scope": scope, "rule": ruleLine}, "err", started, cerr.Error())
			writeError(w, http.StatusUnprocessableEntity, redact.Text(cerr.Error()))
			return
		}

		savedGlobal, serr := s.store.SetGlobalRules(ctx, nextGlobal)
		if serr != nil {
			writeError(w, http.StatusInternalServerError, serr.Error())
			return
		}
		s.bumpGlobalRulesRev()

		reloaded, status, applyErr := s.applyCompiledYAML(ctx, compiled.YAML, ".quickrule-*.yaml")
		if applyErr != nil {
			_, _ = s.store.SetGlobalRules(ctx, prevGlobal)
			s.bumpGlobalRulesRev()
			errMsg := redact.Text(applyErr.Error())
			s.writeAudit(ctx, r, "profile.quick_rule", active.ID, nil, map[string]any{"scope": scope, "rule": ruleLine, "reloaded": false}, "err", started, errMsg)
			writeJSON(w, status, QuickRuleResponse{
				OK:           false,
				Scope:        scope,
				Rule:         ruleLine,
				PrependRules: prevRules,
				GlobalRules:  prevGlobal,
				Reloaded:     false,
				ReloadError:  errMsg,
				Error:        errMsg,
			})
			return
		}

		resp := QuickRuleResponse{
			OK:           true,
			Scope:        scope,
			Rule:         ruleLine,
			PrependRules: prevRules,
			GlobalRules:  savedGlobal,
			Reloaded:     reloaded,
		}
		s.writeAudit(ctx, r, "profile.quick_rule", active.ID, nil, map[string]any{"scope": scope, "rule": ruleLine, "reloaded": reloaded}, "ok", started, "")
		writeJSON(w, http.StatusOK, resp)
		return
	}

	nextPatch := prevPatch
	nextRules, ruleLine := upsertPrependRule(prevPatch.PrependRules, mihomoType, domain, action)
	nextPatch.PrependRules = nextRules

	patchBytes, err := json.Marshal(nextPatch)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode override patch: "+err.Error())
		return
	}
	ov.PatchJSON = string(patchBytes)
	ov.UpdatedAt = time.Now().UTC()

	// Compile before persisting so invalid profile/override states never mutate the DB.
	compiled, err := s.compileProfile(ctx, active, ov)
	if err != nil {
		s.writeAudit(ctx, r, "profile.quick_rule", active.ID, nil, map[string]any{"scope": scope, "rule": ruleLine}, "err", started, err.Error())
		writeError(w, http.StatusUnprocessableEntity, redact.Text(err.Error()))
		return
	}

	if err := s.store.UpsertProfileOverride(ctx, ov); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.invalidateProfileMeta(active.ID)

	reloaded, status, applyErr := s.applyCompiledYAML(ctx, compiled.YAML, ".quickrule-*.yaml")
	if applyErr != nil {
		rollbackOV.UpdatedAt = time.Now().UTC()
		_ = s.store.UpsertProfileOverride(ctx, rollbackOV)
		s.invalidateProfileMeta(active.ID)
		errMsg := redact.Text(applyErr.Error())
		s.writeAudit(ctx, r, "profile.quick_rule", active.ID, nil, map[string]any{"scope": scope, "rule": ruleLine, "reloaded": false}, "err", started, errMsg)
		writeJSON(w, status, QuickRuleResponse{
			OK:           false,
			Scope:        scope,
			Rule:         ruleLine,
			PrependRules: prevRules,
			Reloaded:     false,
			ReloadError:  errMsg,
			Error:        errMsg,
		})
		return
	}

	resp := QuickRuleResponse{
		OK:           true,
		Scope:        scope,
		Rule:         ruleLine,
		PrependRules: nextRules,
		Reloaded:     reloaded,
	}
	s.writeAudit(ctx, r, "profile.quick_rule", active.ID, nil, map[string]any{"scope": scope, "rule": ruleLine, "reloaded": reloaded}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}
