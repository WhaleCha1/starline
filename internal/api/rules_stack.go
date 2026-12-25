package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"starline/internal/compiler"
	"starline/internal/kernel"
	"starline/internal/nodes"
	"starline/internal/redact"
	"starline/internal/rulesets"
	"starline/internal/store"
)

const (
	maxGlobalRulesBodyBytes = 256 << 10
	maxRuleTemplateBody     = 64 << 10
)

type ruleSig struct {
	ruleType string
	payload  string
	proxy    string
}

func normalizeRuleTypeKey(raw string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(raw), "-", ""))
}

func normalizeRulePayloadKey(raw string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
}

func parseRuleSig(line string) (ruleSig, bool) {
	parts := strings.Split(strings.TrimSpace(line), ",")
	if len(parts) < 2 {
		return ruleSig{}, false
	}
	rt := normalizeRuleTypeKey(parts[0])
	if rt == "" {
		return ruleSig{}, false
	}
	if rt == "MATCH" {
		proxy := strings.TrimSpace(parts[1])
		if proxy == "" {
			return ruleSig{}, false
		}
		return ruleSig{ruleType: rt, payload: "", proxy: proxy}, true
	}
	if len(parts) < 3 {
		return ruleSig{}, false
	}
	payload := normalizeRulePayloadKey(parts[1])
	proxy := strings.TrimSpace(parts[2])
	if payload == "" || proxy == "" {
		return ruleSig{}, false
	}
	return ruleSig{ruleType: rt, payload: payload, proxy: proxy}, true
}

func buildRuleSigSet(lines []string) map[ruleSig]struct{} {
	set := make(map[ruleSig]struct{}, len(lines))
	for _, line := range lines {
		if sig, ok := parseRuleSig(line); ok {
			set[sig] = struct{}{}
		}
	}
	return set
}

func (s *Server) loadRuleLayerSets(ctx context.Context) (globalSet map[ruleSig]struct{}, profileOverrideSet map[ruleSig]struct{}, ruleTemplate string) {
	ruleTemplate = compiler.RuleTemplatePreserve
	if s.store == nil {
		return nil, nil, ruleTemplate
	}
	if globalRules, err := s.store.GetGlobalRules(ctx); err == nil && len(globalRules) > 0 {
		globalSet = buildRuleSigSet(globalRules)
	}
	if activeID, err := s.findActiveProfileID(ctx); err == nil && activeID != "" {
		if ov, err := s.store.GetProfileOverride(ctx, activeID); err == nil && strings.TrimSpace(ov.PatchJSON) != "" {
			var patch compiler.TypedPatch
			if json.Unmarshal([]byte(ov.PatchJSON), &patch) == nil {
				ruleTemplate = compiler.NormalizeRuleTemplate(patch.RuleTemplate)
				if len(patch.PrependRules) > 0 {
					profileOverrideSet = buildRuleSigSet(patch.PrependRules)
				}
			}
		}
	}
	return globalSet, profileOverrideSet, ruleTemplate
}

func classifyRuleSourceLayer(
	ruleType string,
	payload string,
	proxy string,
	globalSet map[ruleSig]struct{},
	profileOverrideSet map[ruleSig]struct{},
	ruleTemplate string,
) string {
	rt := normalizeRuleTypeKey(ruleType)
	pl := normalizeRulePayloadKey(payload)
	pr := strings.TrimSpace(proxy)
	sig := ruleSig{ruleType: rt, payload: pl, proxy: pr}

	if _, ok := globalSet[sig]; ok {
		return "global"
	}
	if _, ok := profileOverrideSet[sig]; ok {
		return "profile_override"
	}
	if rt == "RULESET" && rulesets.IsManagedProviderID(payload) {
		return "managed_ruleset"
	}
	if ruleTemplate == compiler.RuleTemplateStarlineStandard && rt == "DOMAINSUFFIX" && rulesets.IsManagedPatchDomain(payload) {
		return "managed_patch"
	}
	return "profile_base"
}

func templateBool(p *bool) bool {
	if p == nil {
		return true
	}
	return *p
}

func templateConfigFromPatch(patch compiler.TypedPatch) RuleTemplateConfig {
	return RuleTemplateConfig{
		EnableAI:          templateBool(patch.EnableAI),
		EnableDev:         templateBool(patch.EnableDev),
		EnableStreaming:   templateBool(patch.EnableStreaming),
		EnableIM:          templateBool(patch.EnableIM),
		EnableAdsBlock:    templateBool(patch.EnableAdsBlock),
		EnableChinaDirect: templateBool(patch.EnableChinaDirect),
		RulesetMirror:     rulesets.NormalizeMirror(patch.RulesetMirror),
	}
}

func defaultTemplateConfig() RuleTemplateConfig {
	return RuleTemplateConfig{
		EnableAI:          true,
		EnableDev:         true,
		EnableStreaming:   true,
		EnableIM:          true,
		EnableAdsBlock:    true,
		EnableChinaDirect: true,
		RulesetMirror:     rulesets.MirrorJSDelivr,
	}
}

func buildManagedModules(cfg RuleTemplateConfig) []ManagedModuleInfo {
	specs := rulesets.Modules()
	out := make([]ManagedModuleInfo, 0, len(specs))
	for _, spec := range specs {
		enabled := spec.DefaultEnabled
		switch spec.ID {
		case "ai":
			enabled = cfg.EnableAI
		case "dev":
			enabled = cfg.EnableDev
		case "streaming":
			enabled = cfg.EnableStreaming
		case "im":
			enabled = cfg.EnableIM
		case "ads_block":
			enabled = cfg.EnableAdsBlock
		case "china_direct":
			enabled = cfg.EnableChinaDirect
		}
		out = append(out, ManagedModuleInfo{
			ID:                spec.ID,
			Enabled:           enabled,
			TargetGroup:       spec.TargetGroup,
			Providers:         spec.Providers,
			BuiltinPatchCount: spec.BuiltinPatchCount,
		})
	}
	return out
}

func validateUserRuleLines(lines []string) ([]string, error) {
	cleaned := make([]string, 0, len(lines))
	seen := make(map[string]struct{}, len(lines))
	for i, raw := range lines {
		for _, r := range raw {
			if r < 0x20 || r == 0x7f {
				return nil, fmt.Errorf("rule at index %d contains control characters", i)
			}
		}
		line := strings.TrimSpace(raw)
		if line == "" {
			return nil, fmt.Errorf("rule at index %d must not be empty", i)
		}
		if !utf8.ValidString(line) {
			return nil, fmt.Errorf("rule at index %d must be valid UTF-8", i)
		}
		parts := strings.Split(line, ",")
		if len(parts) < 2 {
			return nil, fmt.Errorf("rule at index %d is malformed: expected TYPE,PAYLOAD,TARGET (or MATCH,TARGET)", i)
		}
		rType := strings.ToUpper(strings.TrimSpace(parts[0]))
		if rType == "" {
			return nil, fmt.Errorf("rule at index %d has empty rule type", i)
		}
		if rType == "MATCH" {
			if strings.TrimSpace(parts[1]) == "" {
				return nil, fmt.Errorf("rule at index %d MATCH target must not be empty", i)
			}
		} else {
			if len(parts) < 3 || strings.TrimSpace(parts[1]) == "" || strings.TrimSpace(parts[2]) == "" {
				return nil, fmt.Errorf("rule at index %d is malformed: expected TYPE,PAYLOAD,TARGET", i)
			}
		}
		key := strings.ToLower(line)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		cleaned = append(cleaned, line)
	}
	return cleaned, nil
}

func (s *Server) applyCompiledYAML(ctx context.Context, yamlBytes []byte, tempPattern string) (reloaded bool, status int, err error) {
	kernelRunning := false
	if s.kernel != nil {
		st, _ := s.kernel.Status(ctx)
		kernelRunning = st.State == kernel.StateRunning || st.Connected
	}

	if s.kernel != nil && kernelRunning && s.kernel.Capabilities().ReloadConfig {
		cfgDir := s.resolveConfigDir()
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			return false, http.StatusInternalServerError, fmt.Errorf("create config dir: %w", err)
		}
		tmpFile, err := os.CreateTemp(cfgDir, tempPattern)
		if err != nil {
			return false, http.StatusInternalServerError, fmt.Errorf("create temp compiled yaml: %w", err)
		}
		tmpPath := tmpFile.Name()
		defer func() { _ = os.Remove(tmpPath) }()
		if _, err := tmpFile.Write(yamlBytes); err != nil {
			_ = tmpFile.Close()
			return false, http.StatusInternalServerError, fmt.Errorf("write temp compiled yaml: %w", err)
		}
		if err := tmpFile.Chmod(0o600); err != nil {
			_ = tmpFile.Close()
			return false, http.StatusInternalServerError, err
		}
		if err := tmpFile.Close(); err != nil {
			return false, http.StatusInternalServerError, err
		}
		if err := s.kernel.ReloadConfig(ctx, tmpPath); err != nil {
			var portErr kernel.ErrPortInUse
			if errors.As(err, &portErr) {
				return false, http.StatusConflict, portErr
			}
			return false, http.StatusUnprocessableEntity, err
		}
		s.refreshCollectorsFromKernel(ctx)
		return true, http.StatusOK, nil
	}

	cfgDir := s.resolveConfigDir()
	activePath := filepath.Join(cfgDir, "active.yaml")
	if err := atomicWriteFile(activePath, yamlBytes, 0o600); err != nil {
		return false, http.StatusInternalServerError, fmt.Errorf("failed to write active.yaml: %w", err)
	}
	return false, http.StatusOK, nil
}

func (s *Server) buildRuleStack(ctx context.Context) (RuleStackResponse, error) {
	rev := s.globalRulesRev.Load()
	globalRules, err := s.store.GetGlobalRules(ctx)
	if err != nil {
		return RuleStackResponse{}, err
	}
	if globalRules == nil {
		globalRules = []string{}
	}

	resp := RuleStackResponse{
		RuleTemplate:        compiler.RuleTemplatePreserve,
		TemplateConfig:      defaultTemplateConfig(),
		GlobalRules:         globalRules,
		ProfilePrependRules: []string{},
	}

	activeID, err := s.findActiveProfileID(ctx)
	if err != nil {
		return RuleStackResponse{}, err
	}
	if activeID != "" {
		summaries, serr := s.store.ListProfileSummaries(ctx)
		if serr != nil {
			return RuleStackResponse{}, serr
		}
		var activeSum store.ProfileSummary
		foundSum := false
		for _, sum := range summaries {
			if sum.ID == activeID {
				activeSum = sum
				foundSum = true
				break
			}
		}
		if foundSum {
			resp.ActiveProfileID = activeSum.ID
			resp.ActiveProfileName = activeSum.Name

			ov, ovErr := s.store.GetProfileOverride(ctx, activeSum.ID)
			hasOv := ovErr == nil
			if hasOv && strings.TrimSpace(ov.PatchJSON) != "" {
				var patch compiler.TypedPatch
				if json.Unmarshal([]byte(ov.PatchJSON), &patch) == nil {
					resp.RuleTemplate = compiler.NormalizeRuleTemplate(patch.RuleTemplate)
					resp.TemplateConfig = templateConfigFromPatch(patch)
					if patch.PrependRules != nil {
						resp.ProfilePrependRules = append([]string(nil), patch.PrependRules...)
					}
				}
			}

			entry, cached := s.getProfileMetaCache(activeSum.ID)
			profileFresh := cached && entry.profileUpdatedAt.Equal(activeSum.UpdatedAt)
			ovFresh := profileFresh && entry.hasOverride == hasOv && (!hasOv || entry.overrideUpdatedAt.Equal(ov.UpdatedAt))

			needShape := activeSum.HasContent
			if needShape && profileFresh && entry.hasShape {
				resp.ProfileShape = cloneProfileShape(&entry.shape)
				needShape = false
			}

			needDangling := len(globalRules) > 0 && activeSum.HasContent
			if needDangling && ovFresh && entry.globalRulesRev == rev && entry.hasDangling {
				resp.DanglingGlobalRules = cloneDanglingRules(entry.dangling)
				needDangling = false
			}

			if needShape || needDangling {
				if active, gerr := s.store.GetProfile(ctx, activeSum.ID); gerr == nil && len(active.ContentYAMLEnc) > 0 {
					var (
						gotShape    bool
						shape       nodes.ProfileShape
						gotDangling bool
						dangling    []compiler.DanglingRule
					)
					if needShape {
						if plain, decErr := s.decryptBytes(active.ContentYAMLEnc); decErr == nil {
							shape = nodes.InspectProfileYAML(plain)
							resp.ProfileShape = cloneProfileShape(&shape)
							gotShape = true
						}
					}
					if needDangling {
						ovForAudit := ov
						if ovErr != nil && !errors.Is(ovErr, sql.ErrNoRows) {
							ovForAudit = store.ProfileOverrideRecord{}
						}
						if _, _, d, aerr := s.auditGlobalRulesForProfile(ctx, active, ovForAudit, globalRules); aerr == nil {
							dangling = d
							if len(dangling) > 0 {
								resp.DanglingGlobalRules = cloneDanglingRules(dangling)
							}
							gotDangling = true
						}
					}
					if gotShape || gotDangling {
						s.updateProfileMetaCache(activeSum.ID, func(e *profileMetaCacheEntry) {
							if !e.profileUpdatedAt.Equal(active.UpdatedAt) {
								*e = profileMetaCacheEntry{profileUpdatedAt: active.UpdatedAt}
							}
							if gotShape {
								e.hasShape = true
								e.shape = *cloneProfileShape(&shape)
							}
							if gotDangling && s.globalRulesRev.Load() == rev && (ovErr == nil || errors.Is(ovErr, sql.ErrNoRows)) {
								e.hasOverride = hasOv
								if hasOv {
									e.overrideUpdatedAt = ov.UpdatedAt
								} else {
									e.overrideUpdatedAt = time.Time{}
								}
								e.globalRulesRev = rev
								e.hasDangling = true
								e.dangling = cloneDanglingRules(dangling)
							}
						})
					}
				}
			}
		}
	}

	resp.ManagedModules = buildManagedModules(resp.TemplateConfig)
	return resp, nil
}

func (s *Server) buildRuleStackFromCompiled(active store.ProfileRecord, ov store.ProfileOverrideRecord, hasOv bool, globalRules []string, compiledYAML []byte) RuleStackResponse {
	if globalRules == nil {
		globalRules = []string{}
	}
	resp := RuleStackResponse{
		RuleTemplate:        compiler.RuleTemplatePreserve,
		TemplateConfig:      defaultTemplateConfig(),
		GlobalRules:         globalRules,
		ProfilePrependRules: []string{},
		ActiveProfileID:     active.ID,
		ActiveProfileName:   active.Name,
	}
	if hasOv && strings.TrimSpace(ov.PatchJSON) != "" {
		var patch compiler.TypedPatch
		if json.Unmarshal([]byte(ov.PatchJSON), &patch) == nil {
			resp.RuleTemplate = compiler.NormalizeRuleTemplate(patch.RuleTemplate)
			resp.TemplateConfig = templateConfigFromPatch(patch)
			if patch.PrependRules != nil {
				resp.ProfilePrependRules = append([]string(nil), patch.PrependRules...)
			}
		}
	}
	entry, cached := s.getProfileMetaCache(active.ID)
	var shape nodes.ProfileShape
	gotShape := false
	if cached && entry.profileUpdatedAt.Equal(active.UpdatedAt) && entry.hasShape {
		resp.ProfileShape = cloneProfileShape(&entry.shape)
	} else if len(active.ContentYAMLEnc) > 0 {
		if plain, err := s.decryptBytes(active.ContentYAMLEnc); err == nil {
			shape = nodes.InspectProfileYAML(plain)
			resp.ProfileShape = cloneProfileShape(&shape)
			gotShape = true
		}
	}
	var dangling []compiler.DanglingRule
	gotDangling := false
	if len(globalRules) > 0 && len(compiledYAML) > 0 {
		var doc map[string]any
		if err := yaml.Unmarshal(compiledYAML, &doc); err == nil {
			dangling = compiler.AuditDanglingRules(doc, globalRules)
			if len(dangling) > 0 {
				resp.DanglingGlobalRules = cloneDanglingRules(dangling)
			}
			gotDangling = true
		}
	} else {
		gotDangling = true
	}
	rev := s.globalRulesRev.Load()
	s.updateProfileMetaCache(active.ID, func(e *profileMetaCacheEntry) {
		if !e.profileUpdatedAt.Equal(active.UpdatedAt) {
			*e = profileMetaCacheEntry{profileUpdatedAt: active.UpdatedAt}
		}
		if gotShape {
			e.hasShape = true
			e.shape = *cloneProfileShape(&shape)
		}
		if gotDangling {
			e.hasOverride = hasOv
			if hasOv {
				e.overrideUpdatedAt = ov.UpdatedAt
			} else {
				e.overrideUpdatedAt = time.Time{}
			}
			e.globalRulesRev = rev
			e.hasDangling = true
			e.dangling = cloneDanglingRules(dangling)
		}
	})
	resp.ManagedModules = buildManagedModules(resp.TemplateConfig)
	return resp
}

func (s *Server) auditGlobalRulesForProfile(ctx context.Context, active store.ProfileRecord, ov store.ProfileOverrideRecord, globalRules []string) (compiler.CompileResult, map[string]any, []compiler.DanglingRule, error) {
	compiled, err := s.compileProfileWithGlobalRules(ctx, active, ov, globalRules)
	if err != nil {
		return compiler.CompileResult{}, nil, nil, err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(compiled.YAML, &doc); err != nil {
		return compiler.CompileResult{}, nil, nil, fmt.Errorf("parse compiled YAML: %w", err)
	}
	dangling := compiler.AuditDanglingRules(doc, globalRules)
	return compiled, doc, dangling, nil
}

// POST /api/rules/global/repair
func (s *Server) handleRepairGlobalRules(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	var req RepairGlobalRulesRequest
	if err := decodeJSONBody(w, r, maxGlobalRulesBodyBytes, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body: "+err.Error())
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

	prevGlobal, err := s.store.GetGlobalRules(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if prevGlobal == nil {
		prevGlobal = []string{}
	}

	ov, ovErr := s.store.GetProfileOverride(ctx, active.ID)
	if ovErr != nil && !errors.Is(ovErr, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, ovErr.Error())
		return
	}

	compiled, doc, dangling, err := s.auditGlobalRulesForProfile(ctx, active, ov, prevGlobal)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, redact.Text(err.Error()))
		return
	}
	if dangling == nil {
		dangling = []compiler.DanglingRule{}
	}

	overrideTarget := strings.TrimSpace(req.TargetGroup)
	if overrideTarget != "" && !compiler.IsValidRuleTarget(doc, overrideTarget) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("target_group %q does not exist in active profile", overrideTarget))
		return
	}

	effectiveTarget := overrideTarget
	if effectiveTarget == "" && len(dangling) > 0 {
		effectiveTarget = dangling[0].SuggestedGroup
	}

	repairedRules, repairedCount := compiler.RepairDanglingRules(prevGlobal, dangling, overrideTarget)
	if repairedRules == nil {
		repairedRules = []string{}
	}

	if req.DryRun {
		resp := RepairGlobalRulesResponse{
			OK:             true,
			RepairedCount:  repairedCount,
			TargetGroup:    effectiveTarget,
			GlobalRules:    repairedRules,
			DanglingBefore: dangling,
			Reloaded:       false,
			Warnings:       compiled.Warnings,
			Invariants:     compiled.Invariants,
		}
		if repairedCount > 0 {
			if previewCompiled, cerr := s.compileProfileWithGlobalRules(ctx, active, ov, repairedRules); cerr == nil {
				resp.Warnings = previewCompiled.Warnings
				resp.Invariants = previewCompiled.Invariants
			}
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	if repairedCount == 0 {
		resp := RepairGlobalRulesResponse{
			OK:             true,
			RepairedCount:  0,
			TargetGroup:    effectiveTarget,
			GlobalRules:    prevGlobal,
			DanglingBefore: dangling,
			Reloaded:       false,
			Warnings:       compiled.Warnings,
			Invariants:     compiled.Invariants,
		}
		stack := s.buildRuleStackFromCompiled(active, ov, ovErr == nil, prevGlobal, compiled.YAML)
		resp.Stack = &stack
		writeJSON(w, http.StatusOK, resp)
		return
	}

	newCompiled, err := s.compileProfileWithGlobalRules(ctx, active, ov, repairedRules)
	if err != nil {
		s.writeAudit(ctx, r, "rules.global.repair", active.ID, nil, map[string]any{"repaired_count": repairedCount, "target_group": effectiveTarget}, "err", started, err.Error())
		writeError(w, http.StatusUnprocessableEntity, redact.Text(err.Error()))
		return
	}

	saved, err := s.store.SetGlobalRules(ctx, repairedRules)
	if err != nil {
		s.writeAudit(ctx, r, "rules.global.repair", active.ID, nil, map[string]any{"repaired_count": repairedCount, "target_group": effectiveTarget}, "err", started, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.bumpGlobalRulesRev()

	reloaded, status, applyErr := s.applyCompiledYAML(ctx, newCompiled.YAML, ".globalrepair-*.yaml")
	if applyErr != nil {
		_, _ = s.store.SetGlobalRules(ctx, prevGlobal)
		s.bumpGlobalRulesRev()
		errMsg := redact.Text(applyErr.Error())
		s.writeAudit(ctx, r, "rules.global.repair", active.ID, nil, map[string]any{"repaired_count": repairedCount, "target_group": effectiveTarget, "reloaded": false}, "err", started, errMsg)
		writeJSON(w, status, RepairGlobalRulesResponse{
			OK:             false,
			RepairedCount:  0,
			TargetGroup:    effectiveTarget,
			GlobalRules:    prevGlobal,
			DanglingBefore: dangling,
			Reloaded:       false,
			ReloadError:    errMsg,
			Warnings:       newCompiled.Warnings,
			Invariants:     newCompiled.Invariants,
		})
		return
	}

	resp := RepairGlobalRulesResponse{
		OK:             true,
		RepairedCount:  repairedCount,
		TargetGroup:    effectiveTarget,
		GlobalRules:    saved,
		DanglingBefore: dangling,
		Reloaded:       reloaded,
		Warnings:       newCompiled.Warnings,
		Invariants:     newCompiled.Invariants,
	}
	stack := s.buildRuleStackFromCompiled(active, ov, ovErr == nil, saved, newCompiled.YAML)
	resp.Stack = &stack

	s.writeAudit(ctx, r, "rules.global.repair", active.ID, nil, map[string]any{"repaired_count": repairedCount, "target_group": effectiveTarget, "reloaded": reloaded}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// GET /api/rules/stack
func (s *Server) handleGetRuleStack(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	resp, err := s.buildRuleStack(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// PUT /api/rules/global
func (s *Server) handlePutGlobalRules(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	var req UpdateGlobalRulesRequest
	if err := decodeJSONBody(w, r, maxGlobalRulesBodyBytes, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body: "+err.Error())
		return
	}
	validated, err := validateUserRuleLines(req.Rules)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	apply := true
	if req.Apply != nil {
		apply = *req.Apply
	}

	ctx := r.Context()
	s.configMu.Lock()
	defer s.configMu.Unlock()

	prevGlobal, err := s.store.GetGlobalRules(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	active, hasActive, err := s.findActiveProfile(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var (
		compiled    compiler.CompileResult
		hasCompiled bool
		activeOV    store.ProfileOverrideRecord
		hasActiveOV bool
	)
	if hasActive {
		ov, ovErr := s.store.GetProfileOverride(ctx, active.ID)
		if ovErr != nil && !errors.Is(ovErr, sql.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, ovErr.Error())
			return
		}
		activeOV = ov
		hasActiveOV = ovErr == nil
		compiled, err = s.compileProfileWithGlobalRules(ctx, active, ov, validated)
		if err != nil {
			s.writeAudit(ctx, r, "rules.global.update", active.ID, nil, map[string]any{"count": len(validated)}, "err", started, err.Error())
			writeError(w, http.StatusUnprocessableEntity, redact.Text(err.Error()))
			return
		}
		hasCompiled = true
	}

	saved, err := s.store.SetGlobalRules(ctx, validated)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.bumpGlobalRulesRev()

	resp := UpdateGlobalRulesResponse{
		OK:            true,
		Rules:         saved,
		GlobalRules:   saved,
		Warnings:      compiled.Warnings,
		Invariants:    compiled.Invariants,
		FilteredCount: compiled.FilteredCount,
	}
	if hasCompiled && apply {
		reloaded, status, applyErr := s.applyCompiledYAML(ctx, compiled.YAML, ".globalrules-*.yaml")
		if applyErr != nil {
			_, _ = s.store.SetGlobalRules(ctx, prevGlobal)
			s.bumpGlobalRulesRev()
			errMsg := redact.Text(applyErr.Error())
			s.writeAudit(ctx, r, "rules.global.update", active.ID, nil, map[string]any{"count": len(saved), "reloaded": false}, "err", started, errMsg)
			writeJSON(w, status, UpdateGlobalRulesResponse{
				OK:            false,
				Rules:         prevGlobal,
				GlobalRules:   prevGlobal,
				Reloaded:      false,
				ReloadError:   errMsg,
				Warnings:      compiled.Warnings,
				Invariants:    compiled.Invariants,
				FilteredCount: compiled.FilteredCount,
			})
			return
		}
		resp.Reloaded = reloaded
	}
	if hasCompiled {
		stack := s.buildRuleStackFromCompiled(active, activeOV, hasActiveOV, saved, compiled.YAML)
		resp.Stack = &stack
	} else if stack, serr := s.buildRuleStack(ctx); serr == nil {
		resp.Stack = &stack
	}

	target := "global"
	if hasActive {
		target = active.ID
	}
	s.writeAudit(ctx, r, "rules.global.update", target, nil, map[string]any{"count": len(saved), "reloaded": resp.Reloaded}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

func parseValidRuleTemplate(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", compiler.RuleTemplatePreserve:
		return compiler.RuleTemplatePreserve, nil
	case compiler.RuleTemplateStarlineStandard:
		return compiler.RuleTemplateStarlineStandard, nil
	default:
		return "", fmt.Errorf("invalid rule_template %q (expected preserve or starline_standard)", raw)
	}
}

func parseValidRulesetMirror(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", rulesets.MirrorJSDelivr:
		return rulesets.MirrorJSDelivr, nil
	case rulesets.MirrorGitHub:
		return rulesets.MirrorGitHub, nil
	default:
		return "", fmt.Errorf("invalid ruleset_mirror %q (expected jsdelivr or github)", raw)
	}
}

// PUT /api/rules/template
func (s *Server) handlePutRuleTemplate(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	var req UpdateRuleTemplateRequest
	if err := decodeJSONBody(w, r, maxRuleTemplateBody, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body: "+err.Error())
		return
	}
	tpl, err := parseValidRuleTemplate(req.RuleTemplate)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var mirrorVal *string
	if req.RulesetMirror != nil {
		m, merr := parseValidRulesetMirror(*req.RulesetMirror)
		if merr != nil {
			writeError(w, http.StatusBadRequest, merr.Error())
			return
		}
		mirrorVal = &m
	}

	ctx := r.Context()
	s.configMu.Lock()
	defer s.configMu.Unlock()

	var target store.ProfileRecord
	if strings.TrimSpace(req.ProfileID) != "" {
		rec, ok := s.getProfileOr404(w, r, req.ProfileID)
		if !ok {
			return
		}
		target = rec
	} else {
		active, hasActive, aerr := s.findActiveProfile(ctx)
		if aerr != nil {
			writeError(w, http.StatusInternalServerError, aerr.Error())
			return
		}
		if !hasActive {
			writeError(w, http.StatusNotFound, "no active profile found; activate a profile first")
			return
		}
		target = active
	}

	prevOV, ovErr := s.store.GetProfileOverride(ctx, target.ID)
	if ovErr != nil && !errors.Is(ovErr, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, ovErr.Error())
		return
	}
	rollbackOV := prevOV
	if errors.Is(ovErr, sql.ErrNoRows) {
		rollbackOV = store.ProfileOverrideRecord{
			ProfileID: target.ID,
			Preset:    compiler.PresetBalanced,
			PatchJSON: "{}",
		}
	}
	ov := rollbackOV

	var patch compiler.TypedPatch
	if strings.TrimSpace(ov.PatchJSON) != "" {
		if err := json.Unmarshal([]byte(ov.PatchJSON), &patch); err != nil {
			writeError(w, http.StatusInternalServerError, "invalid stored override patch JSON: "+err.Error())
			return
		}
	}
	patch.RuleTemplate = tpl
	if req.EnableAI != nil {
		v := *req.EnableAI
		patch.EnableAI = &v
	}
	if req.EnableDev != nil {
		v := *req.EnableDev
		patch.EnableDev = &v
	}
	if req.EnableStreaming != nil {
		v := *req.EnableStreaming
		patch.EnableStreaming = &v
	}
	if req.EnableIM != nil {
		v := *req.EnableIM
		patch.EnableIM = &v
	}
	if req.EnableAdsBlock != nil {
		v := *req.EnableAdsBlock
		patch.EnableAdsBlock = &v
	}
	if req.EnableChinaDirect != nil {
		v := *req.EnableChinaDirect
		patch.EnableChinaDirect = &v
	}
	if mirrorVal != nil {
		patch.RulesetMirror = *mirrorVal
	}

	patchBytes, err := json.Marshal(patch)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode override patch: "+err.Error())
		return
	}
	ov.PatchJSON = string(patchBytes)
	ov.UpdatedAt = time.Now().UTC()

	// Always compile-validate before persisting, even for inactive profiles.
	globalRules, _ := s.store.GetGlobalRules(ctx)
	compiled, err := s.compileProfileWithGlobalRules(ctx, target, ov, globalRules)
	if err != nil {
		s.writeAudit(ctx, r, "rules.template.update", target.ID, nil, map[string]any{"rule_template": tpl}, "err", started, err.Error())
		writeError(w, http.StatusUnprocessableEntity, redact.Text(err.Error()))
		return
	}

	if err := s.store.UpsertProfileOverride(ctx, ov); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.invalidateProfileMeta(target.ID)

	apply := true
	if req.Apply != nil {
		apply = *req.Apply
	}

	resp := UpdateRuleTemplateResponse{
		OK:             true,
		ProfileID:      target.ID,
		RuleTemplate:   tpl,
		TemplateConfig: templateConfigFromPatch(patch),
		Warnings:       compiled.Warnings,
		Invariants:     compiled.Invariants,
		FilteredCount:  compiled.FilteredCount,
	}

	if target.Active && apply {
		reloaded, status, applyErr := s.applyCompiledYAML(ctx, compiled.YAML, ".ruletemplate-*.yaml")
		if applyErr != nil {
			rollbackOV.UpdatedAt = time.Now().UTC()
			_ = s.store.UpsertProfileOverride(ctx, rollbackOV)
			s.invalidateProfileMeta(target.ID)
			errMsg := redact.Text(applyErr.Error())
			s.writeAudit(ctx, r, "rules.template.update", target.ID, nil, map[string]any{"rule_template": tpl, "reloaded": false}, "err", started, errMsg)
			writeJSON(w, status, UpdateRuleTemplateResponse{
				OK:             false,
				ProfileID:      target.ID,
				RuleTemplate:   compiler.NormalizeRuleTemplate(rollbackTemplateFromOV(rollbackOV)),
				TemplateConfig: templateConfigFromOV(rollbackOV),
				Reloaded:       false,
				ReloadError:    errMsg,
				Warnings:       compiled.Warnings,
				Invariants:     compiled.Invariants,
				FilteredCount:  compiled.FilteredCount,
			})
			return
		}
		resp.Reloaded = reloaded
	}
	if target.Active {
		stack := s.buildRuleStackFromCompiled(target, ov, true, globalRules, compiled.YAML)
		resp.Stack = &stack
	} else if stack, serr := s.buildRuleStack(ctx); serr == nil {
		resp.Stack = &stack
	}

	s.writeAudit(ctx, r, "rules.template.update", target.ID, nil, map[string]any{"rule_template": tpl, "reloaded": resp.Reloaded}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

func rollbackTemplateFromOV(ov store.ProfileOverrideRecord) string {
	var p compiler.TypedPatch
	_ = json.Unmarshal([]byte(ov.PatchJSON), &p)
	return p.RuleTemplate
}

func templateConfigFromOV(ov store.ProfileOverrideRecord) RuleTemplateConfig {
	var p compiler.TypedPatch
	_ = json.Unmarshal([]byte(ov.PatchJSON), &p)
	return templateConfigFromPatch(p)
}
