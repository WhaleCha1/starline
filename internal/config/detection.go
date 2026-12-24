package config

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
)

const (
	DetectionPresetStandard = "standard"
	DetectionPresetLongConn = "long_conn"
	DetectionPresetCustom   = "custom"

	MaxDetectionWindows  = 10
	MinDetectionWindowS  = 10
	MaxDetectionWindowS  = 3600
	MaxWindowToleranceS  = 30
	MaxMinIdleMS         = 3600000
	MaxCorrelationWindow = 60
	MaxDelayThresholdMS  = 10000
	MaxLongConnMinS      = 3600
)

// DetectionConfig controls dynamic classification of closed proxy connections
// (anomaly_drop vs idle_recycle vs normal), client error correlation, and latency
// health thresholds. Resolution order: standard defaults -> profile.Detection ->
// SQLite app_settings UI override.
type DetectionConfig struct {
	Preset             string `yaml:"preset" json:"preset"`
	AnomalyWindowsS    []int  `yaml:"anomaly_windows_s" json:"anomaly_windows_s"`
	RecycleWindowsS    []int  `yaml:"recycle_windows_s" json:"recycle_windows_s"`
	WindowToleranceS   int    `yaml:"window_tolerance_s" json:"window_tolerance_s"`
	MinIdleMS          int64  `yaml:"min_idle_ms" json:"min_idle_ms"`
	MinIdleLongMS      int64  `yaml:"min_idle_long_ms" json:"min_idle_long_ms"`
	CorrelationWindowS int    `yaml:"correlation_window_s" json:"correlation_window_s"`
	DelayOkMS          int    `yaml:"delay_ok_ms" json:"delay_ok_ms"`
	DelayWarnMS        int    `yaml:"delay_warn_ms" json:"delay_warn_ms"`
	LongConnMinS       int    `yaml:"long_conn_min_s" json:"long_conn_min_s"`
}

// DetectionPatch represents an explicit partial or preset override stored in
// SQLite app_settings or submitted via PUT /api/settings/detection. Pointer fields
// distinguish omitted keys from explicit zero values (e.g. correlation_window_s: 0).
type DetectionPatch struct {
	Preset             *string `json:"preset,omitempty"`
	AnomalyWindowsS    *[]int  `json:"anomaly_windows_s,omitempty"`
	RecycleWindowsS    *[]int  `json:"recycle_windows_s,omitempty"`
	WindowToleranceS   *int    `json:"window_tolerance_s,omitempty"`
	MinIdleMS          *int64  `json:"min_idle_ms,omitempty"`
	MinIdleLongMS      *int64  `json:"min_idle_long_ms,omitempty"`
	CorrelationWindowS *int    `json:"correlation_window_s,omitempty"`
	DelayOkMS          *int    `json:"delay_ok_ms,omitempty"`
	DelayWarnMS        *int    `json:"delay_warn_ms,omitempty"`
	LongConnMinS       *int    `json:"long_conn_min_s,omitempty"`
}

// IsEmpty reports whether no fields are explicitly set on the patch.
func (p DetectionPatch) IsEmpty() bool {
	return p.Preset == nil &&
		p.AnomalyWindowsS == nil &&
		p.RecycleWindowsS == nil &&
		p.WindowToleranceS == nil &&
		p.MinIdleMS == nil &&
		p.MinIdleLongMS == nil &&
		p.CorrelationWindowS == nil &&
		p.DelayOkMS == nil &&
		p.DelayWarnMS == nil &&
		p.LongConnMinS == nil
}

// HasNonPresetFields reports whether any field other than Preset is explicitly set.
func (p DetectionPatch) HasNonPresetFields() bool {
	return p.AnomalyWindowsS != nil ||
		p.RecycleWindowsS != nil ||
		p.WindowToleranceS != nil ||
		p.MinIdleMS != nil ||
		p.MinIdleLongMS != nil ||
		p.CorrelationWindowS != nil ||
		p.DelayOkMS != nil ||
		p.DelayWarnMS != nil ||
		p.LongConnMinS != nil
}

// DefaultDetection returns the built-in "standard" detection preset.
func DefaultDetection() DetectionConfig {
	return DetectionConfig{
		Preset:             DetectionPresetStandard,
		AnomalyWindowsS:    []int{60},
		RecycleWindowsS:    []int{90, 120, 180},
		WindowToleranceS:   5,
		MinIdleMS:          40000,
		MinIdleLongMS:      45000,
		CorrelationWindowS: 5,
		DelayOkMS:          300,
		DelayWarnMS:        600,
		LongConnMinS:       60,
	}
}

// DetectionPreset returns a copy of a named preset ("standard" or "long_conn").
func DetectionPreset(name string) (DetectionConfig, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case DetectionPresetStandard:
		return DefaultDetection(), true
	case DetectionPresetLongConn:
		return DetectionConfig{
			Preset:             DetectionPresetLongConn,
			AnomalyWindowsS:    []int{60, 90, 120},
			RecycleWindowsS:    []int{180},
			WindowToleranceS:   5,
			MinIdleMS:          40000,
			MinIdleLongMS:      45000,
			CorrelationWindowS: 10,
			DelayOkMS:          250,
			DelayWarnMS:        500,
			LongConnMinS:       60,
		}, true
	default:
		return DetectionConfig{}, false
	}
}

// CloneDetection returns a deep copy of a DetectionConfig.
func CloneDetection(c DetectionConfig) DetectionConfig {
	out := c
	if c.AnomalyWindowsS != nil {
		out.AnomalyWindowsS = make([]int, len(c.AnomalyWindowsS))
		copy(out.AnomalyWindowsS, c.AnomalyWindowsS)
	} else {
		out.AnomalyWindowsS = []int{}
	}
	if c.RecycleWindowsS != nil {
		out.RecycleWindowsS = make([]int, len(c.RecycleWindowsS))
		copy(out.RecycleWindowsS, c.RecycleWindowsS)
	} else {
		out.RecycleWindowsS = []int{}
	}
	return out
}

func sortUniqueInts(in []int) []int {
	if len(in) == 0 {
		return []int{}
	}
	cp := make([]int, len(in))
	copy(cp, in)
	sort.Ints(cp)
	out := cp[:0]
	for _, v := range cp {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	res := make([]int, len(out))
	copy(res, out)
	return res
}

func sameDetectionValues(a, b DetectionConfig) bool {
	return reflect.DeepEqual(sortUniqueInts(a.AnomalyWindowsS), sortUniqueInts(b.AnomalyWindowsS)) &&
		reflect.DeepEqual(sortUniqueInts(a.RecycleWindowsS), sortUniqueInts(b.RecycleWindowsS)) &&
		a.WindowToleranceS == b.WindowToleranceS &&
		a.MinIdleMS == b.MinIdleMS &&
		a.MinIdleLongMS == b.MinIdleLongMS &&
		a.CorrelationWindowS == b.CorrelationWindowS &&
		a.DelayOkMS == b.DelayOkMS &&
		a.DelayWarnMS == b.DelayWarnMS &&
		a.LongConnMinS == b.LongConnMinS
}

// DetectPresetName returns "standard", "long_conn", or "custom" based on field values.
func DetectPresetName(c DetectionConfig) string {
	std := DefaultDetection()
	if sameDetectionValues(c, std) {
		return DetectionPresetStandard
	}
	lc, _ := DetectionPreset(DetectionPresetLongConn)
	if sameDetectionValues(c, lc) {
		return DetectionPresetLongConn
	}
	return DetectionPresetCustom
}

// NormalizeDetection sorts/deduplicates window lists, guarantees non-nil slices,
// fills missing preset labels, and populates defaults for zeroed core thresholds
// only when the config itself is entirely unset.
func NormalizeDetection(c DetectionConfig) DetectionConfig {
	out := CloneDetection(c)
	out.AnomalyWindowsS = sortUniqueInts(out.AnomalyWindowsS)
	out.RecycleWindowsS = sortUniqueInts(out.RecycleWindowsS)
	if out.DelayOkMS == 0 && out.DelayWarnMS == 0 && out.LongConnMinS == 0 && len(out.AnomalyWindowsS) == 0 && len(out.RecycleWindowsS) == 0 {
		return DefaultDetection()
	}
	p := strings.ToLower(strings.TrimSpace(out.Preset))
	switch p {
	case DetectionPresetStandard, DetectionPresetLongConn:
		if preset, ok := DetectionPreset(p); ok && sameDetectionValues(out, preset) {
			out.Preset = p
		} else {
			out.Preset = DetectionPresetCustom
		}
	case DetectionPresetCustom:
		out.Preset = DetectionPresetCustom
	default:
		out.Preset = DetectPresetName(out)
	}
	return out
}

// ValidateDetection verifies safe numeric bounds for DetectionConfig.
func ValidateDetection(c DetectionConfig) error {
	p := strings.ToLower(strings.TrimSpace(c.Preset))
	if p != "" && p != DetectionPresetStandard && p != DetectionPresetLongConn && p != DetectionPresetCustom {
		return fmt.Errorf("invalid preset %q; allowed values: standard, long_conn, custom", c.Preset)
	}
	if len(c.AnomalyWindowsS) > MaxDetectionWindows {
		return fmt.Errorf("anomaly_windows_s exceeds max %d items", MaxDetectionWindows)
	}
	for _, w := range c.AnomalyWindowsS {
		if w < MinDetectionWindowS || w > MaxDetectionWindowS {
			return fmt.Errorf("anomaly_windows_s value %d out of range [%d, %d]", w, MinDetectionWindowS, MaxDetectionWindowS)
		}
	}
	if len(c.RecycleWindowsS) > MaxDetectionWindows {
		return fmt.Errorf("recycle_windows_s exceeds max %d items", MaxDetectionWindows)
	}
	for _, w := range c.RecycleWindowsS {
		if w < MinDetectionWindowS || w > MaxDetectionWindowS {
			return fmt.Errorf("recycle_windows_s value %d out of range [%d, %d]", w, MinDetectionWindowS, MaxDetectionWindowS)
		}
	}
	if c.WindowToleranceS < 0 || c.WindowToleranceS > MaxWindowToleranceS {
		return fmt.Errorf("window_tolerance_s %d out of range [0, %d]", c.WindowToleranceS, MaxWindowToleranceS)
	}
	if c.MinIdleMS < 0 || c.MinIdleMS > MaxMinIdleMS {
		return fmt.Errorf("min_idle_ms %d out of range [0, %d]", c.MinIdleMS, MaxMinIdleMS)
	}
	if c.MinIdleLongMS < 0 || c.MinIdleLongMS > MaxMinIdleMS {
		return fmt.Errorf("min_idle_long_ms %d out of range [0, %d]", c.MinIdleLongMS, MaxMinIdleMS)
	}
	if c.CorrelationWindowS < 0 || c.CorrelationWindowS > MaxCorrelationWindow {
		return fmt.Errorf("correlation_window_s %d out of range [0, %d]", c.CorrelationWindowS, MaxCorrelationWindow)
	}
	if c.DelayOkMS < 1 || c.DelayOkMS > MaxDelayThresholdMS {
		return fmt.Errorf("delay_ok_ms %d out of range [1, %d]", c.DelayOkMS, MaxDelayThresholdMS)
	}
	if c.DelayWarnMS < 1 || c.DelayWarnMS > MaxDelayThresholdMS {
		return fmt.Errorf("delay_warn_ms %d out of range [1, %d]", c.DelayWarnMS, MaxDelayThresholdMS)
	}
	if c.DelayOkMS >= c.DelayWarnMS {
		return fmt.Errorf("delay_ok_ms (%d) must be less than delay_warn_ms (%d)", c.DelayOkMS, c.DelayWarnMS)
	}
	if c.LongConnMinS < 1 || c.LongConnMinS > MaxLongConnMinS {
		return fmt.Errorf("long_conn_min_s %d out of range [1, %d]", c.LongConnMinS, MaxLongConnMinS)
	}
	return nil
}

// ResolveProfileDetection merges optional YAML profile.Detection on top of
// built-in standard defaults. Invalid values fall back to base only via validation
// error returned to the caller.
func ResolveProfileDetection(profileDet *DetectionConfig) (DetectionConfig, error) {
	base := DefaultDetection()
	if profileDet == nil {
		return base, nil
	}
	out := CloneDetection(base)
	if p := strings.ToLower(strings.TrimSpace(profileDet.Preset)); p != "" {
		if p != DetectionPresetStandard && p != DetectionPresetLongConn && p != DetectionPresetCustom {
			return base, fmt.Errorf("invalid profile detection preset %q", profileDet.Preset)
		}
		if preset, ok := DetectionPreset(p); ok {
			out = preset
		}
	}
	if profileDet.AnomalyWindowsS != nil {
		out.AnomalyWindowsS = sortUniqueInts(profileDet.AnomalyWindowsS)
	}
	if profileDet.RecycleWindowsS != nil {
		out.RecycleWindowsS = sortUniqueInts(profileDet.RecycleWindowsS)
	}
	if profileDet.WindowToleranceS > 0 {
		out.WindowToleranceS = profileDet.WindowToleranceS
	}
	if profileDet.MinIdleMS > 0 {
		out.MinIdleMS = profileDet.MinIdleMS
	}
	if profileDet.MinIdleLongMS > 0 {
		out.MinIdleLongMS = profileDet.MinIdleLongMS
	}
	if profileDet.CorrelationWindowS > 0 {
		out.CorrelationWindowS = profileDet.CorrelationWindowS
	}
	if profileDet.DelayOkMS > 0 {
		out.DelayOkMS = profileDet.DelayOkMS
	}
	if profileDet.DelayWarnMS > 0 {
		out.DelayWarnMS = profileDet.DelayWarnMS
	}
	if profileDet.LongConnMinS > 0 {
		out.LongConnMinS = profileDet.LongConnMinS
	}
	out = NormalizeDetection(out)
	if err := ValidateDetection(out); err != nil {
		return base, err
	}
	return out, nil
}

// ApplyDetectionPatch overlays a DetectionPatch on top of base and validates the result.
func ApplyDetectionPatch(base DetectionConfig, patch DetectionPatch) (DetectionConfig, error) {
	out := CloneDetection(base)
	if patch.Preset != nil {
		p := strings.ToLower(strings.TrimSpace(*patch.Preset))
		switch p {
		case DetectionPresetStandard, DetectionPresetLongConn:
			preset, _ := DetectionPreset(p)
			out = preset
		case DetectionPresetCustom:
			out.Preset = DetectionPresetCustom
		default:
			return DetectionConfig{}, fmt.Errorf("invalid preset %q; allowed values: standard, long_conn, custom", *patch.Preset)
		}
	}
	if patch.AnomalyWindowsS != nil {
		out.AnomalyWindowsS = sortUniqueInts(*patch.AnomalyWindowsS)
	}
	if patch.RecycleWindowsS != nil {
		out.RecycleWindowsS = sortUniqueInts(*patch.RecycleWindowsS)
	}
	if patch.WindowToleranceS != nil {
		out.WindowToleranceS = *patch.WindowToleranceS
	}
	if patch.MinIdleMS != nil {
		out.MinIdleMS = *patch.MinIdleMS
	}
	if patch.MinIdleLongMS != nil {
		out.MinIdleLongMS = *patch.MinIdleLongMS
	}
	if patch.CorrelationWindowS != nil {
		out.CorrelationWindowS = *patch.CorrelationWindowS
	}
	if patch.DelayOkMS != nil {
		out.DelayOkMS = *patch.DelayOkMS
	}
	if patch.DelayWarnMS != nil {
		out.DelayWarnMS = *patch.DelayWarnMS
	}
	if patch.LongConnMinS != nil {
		out.LongConnMinS = *patch.LongConnMinS
	}

	out.AnomalyWindowsS = sortUniqueInts(out.AnomalyWindowsS)
	out.RecycleWindowsS = sortUniqueInts(out.RecycleWindowsS)
	if err := ValidateDetection(out); err != nil {
		return DetectionConfig{}, err
	}
	if patch.Preset != nil && strings.EqualFold(strings.TrimSpace(*patch.Preset), DetectionPresetCustom) {
		out.Preset = DetectionPresetCustom
	} else {
		out.Preset = DetectPresetName(out)
	}
	return out, nil
}

// DetectionOverriddenKeys returns the sorted JSON field names where effective differs from base.
func DetectionOverriddenKeys(base, effective DetectionConfig) []string {
	keys := make([]string, 0, 10)
	if base.Preset != effective.Preset {
		keys = append(keys, "preset")
	}
	if !reflect.DeepEqual(sortUniqueInts(base.AnomalyWindowsS), sortUniqueInts(effective.AnomalyWindowsS)) {
		keys = append(keys, "anomaly_windows_s")
	}
	if !reflect.DeepEqual(sortUniqueInts(base.RecycleWindowsS), sortUniqueInts(effective.RecycleWindowsS)) {
		keys = append(keys, "recycle_windows_s")
	}
	if base.WindowToleranceS != effective.WindowToleranceS {
		keys = append(keys, "window_tolerance_s")
	}
	if base.MinIdleMS != effective.MinIdleMS {
		keys = append(keys, "min_idle_ms")
	}
	if base.MinIdleLongMS != effective.MinIdleLongMS {
		keys = append(keys, "min_idle_long_ms")
	}
	if base.CorrelationWindowS != effective.CorrelationWindowS {
		keys = append(keys, "correlation_window_s")
	}
	if base.DelayOkMS != effective.DelayOkMS {
		keys = append(keys, "delay_ok_ms")
	}
	if base.DelayWarnMS != effective.DelayWarnMS {
		keys = append(keys, "delay_warn_ms")
	}
	if base.LongConnMinS != effective.LongConnMinS {
		keys = append(keys, "long_conn_min_s")
	}
	sort.Strings(keys)
	return keys
}
