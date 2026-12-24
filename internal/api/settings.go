package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"starline/internal/config"
	"starline/internal/store"
)

func (s *Server) effectiveDetection(ctx context.Context) DetectionSettingsResponse {
	if s.store != nil {
		eff, defs, base, overridden, source := s.store.ResolveEffectiveDetection(ctx, s.profile.Detection)
		if overridden == nil {
			overridden = []string{}
		}
		return DetectionSettingsResponse{
			Preset:         eff.Preset,
			Effective:      eff,
			Defaults:       defs,
			Base:           base,
			OverriddenKeys: overridden,
			Source:         source,
		}
	}
	defs := config.DefaultDetection()
	base, err := config.ResolveProfileDetection(s.profile.Detection)
	if err != nil {
		base = defs
	}
	src := "default"
	if s.profile.Detection != nil {
		src = "profile"
	}
	return DetectionSettingsResponse{
		Preset:         base.Preset,
		Effective:      base,
		Defaults:       defs,
		Base:           base,
		OverriddenKeys: []string{},
		Source:         src,
	}
}

// processBasename returns the raw executable basename without any local directory prefix.
func processBasename(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexAny(s, `/\`); idx >= 0 && idx+1 < len(s) {
		return s[idx+1:]
	}
	return s
}

// GET /api/settings/detection
func (s *Server) handleGetDetectionSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.effectiveDetection(r.Context()))
}

// PUT /api/settings/detection
func (s *Server) handlePutDetectionSettings(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var patch config.DetectionPatch
	if err := decodeJSONBody(w, r, 8192, &patch, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body: "+err.Error())
		return
	}
	if patch.IsEmpty() {
		writeError(w, http.StatusBadRequest, "request body must specify preset or at least one detection field")
		return
	}
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}

	ctx := r.Context()
	before := s.effectiveDetection(ctx)
	merged, err := config.ApplyDetectionPatch(before.Base, patch)
	if err != nil {
		s.writeAudit(ctx, r, "settings.detection.update", store.AppSettingDetectionKey, before.Effective, patch, "err", started, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	toStore := patch
	if patch.Preset != nil && !patch.HasNonPresetFields() {
		p := strings.ToLower(strings.TrimSpace(*patch.Preset))
		toStore = config.DetectionPatch{Preset: &p}
	} else {
		p := merged.Preset
		toStore.Preset = &p
	}
	encoded, err := json.Marshal(toStore)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.store.SetAppSetting(ctx, store.AppSettingDetectionKey, string(encoded)); err != nil {
		s.writeAudit(ctx, r, "settings.detection.update", store.AppSettingDetectionKey, before.Effective, merged, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	after := s.effectiveDetection(ctx)
	s.writeAudit(ctx, r, "settings.detection.update", store.AppSettingDetectionKey, before.Effective, after.Effective, "ok", started, "")
	writeJSON(w, http.StatusOK, after)
}

// DELETE /api/settings/detection
func (s *Server) handleDeleteDetectionSettings(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	ctx := r.Context()
	before := s.effectiveDetection(ctx)
	if err := s.store.DeleteAppSetting(ctx, store.AppSettingDetectionKey); err != nil {
		s.writeAudit(ctx, r, "settings.detection.reset", store.AppSettingDetectionKey, before.Effective, nil, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	after := s.effectiveDetection(ctx)
	s.writeAudit(ctx, r, "settings.detection.reset", store.AppSettingDetectionKey, before.Effective, after.Effective, "ok", started, "")
	writeJSON(w, http.StatusOK, after)
}
