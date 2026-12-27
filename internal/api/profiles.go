package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"starline/internal/apply"
	"starline/internal/assignment"
	"starline/internal/cfgcheck"
	"starline/internal/compiler"
	"starline/internal/events"
	"starline/internal/kernel"
	"starline/internal/netguard"
	"starline/internal/nodes"
	"starline/internal/profile"
	"starline/internal/redact"
	"starline/internal/store"
)

const (
	maxProfileYAMLBytes    = 10 << 20
	maxCustomYAMLBytes     = 512 << 10
	maxCompilePreviewRules = 200
)

func defaultFetcherOptions() netguard.Options {
	return netguard.Options{}
}

func newProfileID() string {
	var b [8]byte
	if _, err := randRead(b[:]); err != nil {
		// Reuse middleware fail-closed CSPRNG contract.
		panic(fmt.Sprintf("starline: crypto/rand.Read failed: %v", err))
	}
	return "prof-" + hex.EncodeToString(b[:])
}

func isWinDriveSegment(seg string) bool {
	if len(seg) != 2 || seg[1] != ':' {
		return false
	}
	c := seg[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// isMaliciousImportPath rejects null bytes, Windows device namespaces, NTFS ADS colons,
// and DOS reserved names (including trailing spaces/dots).
func isMaliciousImportPath(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsRune(s, 0) {
		return true
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, `\\.\`) || strings.HasPrefix(lower, `\\?\`) || strings.HasPrefix(lower, `//./`) || strings.HasPrefix(lower, `//?/`) {
		return true
	}
	// Check each path segment for ADS colons and Windows reserved DOS device names.
	cleaned := strings.ReplaceAll(s, `\`, "/")
	for i, seg := range strings.Split(cleaned, "/") {
		if strings.ContainsRune(seg, ':') && !(i == 0 && isWinDriveSegment(seg)) {
			return true
		}
		trimmed := strings.TrimRight(seg, " .")
		base := strings.ToUpper(trimmed)
		if dot := strings.IndexByte(base, '.'); dot >= 0 {
			base = strings.TrimRight(base[:dot], " .")
		}
		switch base {
		case "CON", "PRN", "AUX", "NUL",
			"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
			"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
			return true
		}
	}
	return false
}

func extractURLHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(u.Host)
}

// validateSubscriptionURL validates scheme, host, and blocks literal non-public IPs
// without performing DNS lookups on save (full DNS-rebinding & redirect SSRF checks
// run inside profile.Fetcher via netguard.NewSafeHTTPClient when fetching).
func validateSubscriptionURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return errors.New("malformed URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return errors.New("only http and https URLs are allowed")
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return errors.New("missing URL host")
	}
	if strings.EqualFold(host, "localhost") {
		return errors.New("loopback host is not allowed")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap().WithZone("")
		if netguard.IsBlockedIP(net.IP(addr.AsSlice()), false) {
			return errors.New("private or reserved IP address is not allowed")
		}
	}
	return nil
}

func (s *Server) encryptBytes(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, nil
	}
	return s.protectFn(plain)
}

func (s *Server) decryptBytes(enc []byte) ([]byte, error) {
	if len(enc) == 0 {
		return nil, nil
	}
	return s.unprotectFn(enc)
}

func (s *Server) toProfileDTO(rec store.ProfileRecord) ProfileDTO {
	warnings := rec.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	urlHost := ""
	if len(rec.URLEnc) > 0 {
		if plain, err := s.decryptBytes(rec.URLEnc); err == nil {
			urlHost = extractURLHost(string(plain))
		}
	}
	dto := ProfileDTO{
		ID:                rec.ID,
		Name:              rec.Name,
		Kind:              rec.Kind,
		HasURL:            len(rec.URLEnc) > 0,
		URLHost:           urlHost,
		HasContent:        len(rec.ContentYAMLEnc) > 0,
		UserAgent:         rec.UserAgent,
		UpdateIntervalMin: rec.UpdateIntervalMin,
		LastError:         redact.Text(rec.LastError),
		UploadBytes:       rec.UploadBytes,
		DownloadBytes:     rec.DownloadBytes,
		TotalBytes:        rec.TotalBytes,
		Active:            rec.Active,
		Warnings:          warnings,
		RuleTemplate:      compiler.RuleTemplatePreserve,
	}
	if len(rec.ContentYAMLEnc) > 0 {
		if plain, err := s.decryptBytes(rec.ContentYAMLEnc); err == nil {
			shape := nodes.InspectProfileYAML(plain)
			dto.Shape = cloneProfileShape(&shape)
		}
	}
	if !rec.LastUpdatedAt.IsZero() {
		dto.LastUpdatedAt = store.FormatTime(rec.LastUpdatedAt)
	}
	if !rec.ExpireAt.IsZero() {
		dto.ExpireAt = store.FormatTime(rec.ExpireAt)
	}
	if !rec.CreatedAt.IsZero() {
		dto.CreatedAt = store.FormatTime(rec.CreatedAt)
	}
	if !rec.UpdatedAt.IsZero() {
		dto.UpdatedAt = store.FormatTime(rec.UpdatedAt)
	}
	return dto
}

func (s *Server) toProfileDTOWithCtx(ctx context.Context, rec store.ProfileRecord) ProfileDTO {
	dto := s.toProfileDTO(rec)
	if s.store != nil {
		if ov, err := s.store.GetProfileOverride(ctx, rec.ID); err == nil && strings.TrimSpace(ov.PatchJSON) != "" {
			var patch compiler.TypedPatch
			if json.Unmarshal([]byte(ov.PatchJSON), &patch) == nil {
				dto.RuleTemplate = compiler.NormalizeRuleTemplate(patch.RuleTemplate)
			}
		}
	}
	return dto
}

func computeOverrideETag(ov store.ProfileOverrideRecord) string {
	preset := strings.ToLower(strings.TrimSpace(ov.Preset))
	if preset == "" {
		preset = compiler.PresetBalanced
	}
	patch := strings.TrimSpace(ov.PatchJSON)
	if patch == "" {
		patch = "{}"
	}
	updatedAt := ""
	if !ov.UpdatedAt.IsZero() {
		updatedAt = store.FormatTime(ov.UpdatedAt)
	}
	h := sha256.New()
	writePart := func(s string) {
		fmt.Fprintf(h, "%d:", len(s))
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	writePart(preset)
	writePart(patch)
	writePart(ov.CustomYAML)
	writePart(updatedAt)
	sum := h.Sum(nil)
	return fmt.Sprintf(`W/"%x"`, sum[:16])
}

func normalizeETagValue(tag string) string {
	t := strings.TrimSpace(tag)
	if strings.HasPrefix(t, "W/") {
		t = strings.TrimSpace(t[2:])
	}
	return t
}

func ifMatchMatches(header, currentETag string) bool {
	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return true
	}
	cur := normalizeETagValue(currentETag)
	for _, part := range strings.Split(trimmed, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" {
			return true
		}
		if cand != "" && normalizeETagValue(cand) == cur {
			return true
		}
	}
	return false
}

func redactCheckResult(in *cfgcheck.CheckResult) *cfgcheck.CheckResult {
	if in == nil {
		return nil
	}
	cp := *in
	cp.ErrorSummary = redact.Text(cp.ErrorSummary)
	if len(in.Invariants) > 0 {
		cp.Invariants = make([]cfgcheck.InvariantResult, len(in.Invariants))
		for i, iv := range in.Invariants {
			iv.Message = redact.Text(iv.Message)
			cp.Invariants[i] = iv
		}
	}
	if in.DiffSummary != nil {
		ds := *in.DiffSummary
		if len(ds.CacheDivergences) > 0 {
			ds.CacheDivergences = make([]string, len(in.DiffSummary.CacheDivergences))
			for i, msg := range in.DiffSummary.CacheDivergences {
				ds.CacheDivergences[i] = redact.Text(msg)
			}
		}
		cp.DiffSummary = &ds
	}
	return &cp
}

func (s *Server) toOverrideDTO(rec store.ProfileOverrideRecord) ProfileOverrideDTO {
	preset := strings.ToLower(strings.TrimSpace(rec.Preset))
	if preset == "" {
		preset = compiler.PresetBalanced
	}
	var patch compiler.TypedPatch
	if strings.TrimSpace(rec.PatchJSON) != "" {
		_ = json.Unmarshal([]byte(rec.PatchJSON), &patch)
	}
	dto := ProfileOverrideDTO{
		ProfileID:  rec.ProfileID,
		Preset:     preset,
		Patch:      patch,
		CustomYAML: rec.CustomYAML,
		ETag:       computeOverrideETag(rec),
	}
	if !rec.UpdatedAt.IsZero() {
		dto.UpdatedAt = store.FormatTime(rec.UpdatedAt)
	}
	return dto
}

func isValidPreset(p string) bool {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "", compiler.PresetBalanced, compiler.PresetLongConn:
		return true
	default:
		return false
	}
}

func (s *Server) getProfileOr404(w http.ResponseWriter, r *http.Request, id string) (store.ProfileRecord, bool) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return store.ProfileRecord{}, false
	}
	id = strings.TrimSpace(id)
	if id == "" {
		writeError(w, http.StatusBadRequest, "profile id is required")
		return store.ProfileRecord{}, false
	}
	rec, err := s.store.GetProfile(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "profile not found")
			return store.ProfileRecord{}, false
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return store.ProfileRecord{}, false
	}
	return rec, true
}

func (s *Server) resolveConfigDir() string {
	if strings.TrimSpace(s.configDir) != "" {
		return s.configDir
	}
	if strings.TrimSpace(s.dataDir) != "" {
		return filepath.Join(s.dataDir, "config")
	}
	return os.TempDir()
}

func (s *Server) compileProfile(ctx context.Context, rec store.ProfileRecord, ov store.ProfileOverrideRecord) (compiler.CompileResult, error) {
	return s.compileProfileWithPreview(ctx, rec, ov, nil)
}

func (s *Server) compileProfileWithPreview(ctx context.Context, rec store.ProfileRecord, ov store.ProfileOverrideRecord, preview *compiler.Preview) (compiler.CompileResult, error) {
	var globalRules []string
	if s.store != nil {
		var err error
		globalRules, err = s.store.GetGlobalRules(ctx)
		if err != nil {
			return compiler.CompileResult{}, fmt.Errorf("load global rules: %w", err)
		}
	}
	return s.compileProfileWithAssignments(ctx, rec, ov, compiler.Options{GlobalPrependRules: globalRules, Preview: preview})
}

func controllerAddrFromURL(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "https://")
	if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
		s = s[:idx]
	}
	if s == "" {
		return "127.0.0.1:9097"
	}
	return s
}

func redactWarnings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, len(in))
	for i, msg := range in {
		out[i] = redact.Text(msg)
	}
	return out
}

func (s *Server) compileProfileWithGlobalRules(ctx context.Context, rec store.ProfileRecord, ov store.ProfileOverrideRecord, globalRules []string) (compiler.CompileResult, error) {
	return s.compileProfileWithAssignments(ctx, rec, ov, compiler.Options{GlobalPrependRules: globalRules, InspectRules: true})
}

func (s *Server) compileProfileWithAssignments(ctx context.Context, rec store.ProfileRecord, ov store.ProfileOverrideRecord, opts compiler.Options) (compiler.CompileResult, error) {
	if s.store != nil {
		hosts, processes, err := assignment.LoadTargets(ctx, s.store, rec.ID)
		if err != nil {
			return compiler.CompileResult{}, fmt.Errorf("load routing assignments: %w", err)
		}
		opts.Websites, opts.Processes = hosts, processes
	}
	return s.compileProfileWithOptions(rec, ov, opts)
}

func (s *Server) compileProfileWithOptions(rec store.ProfileRecord, ov store.ProfileOverrideRecord, opts compiler.Options) (compiler.CompileResult, error) {
	if len(rec.ContentYAMLEnc) == 0 {
		return compiler.CompileResult{}, errors.New("profile has no YAML content yet; refresh or upload content first")
	}
	baseYAML, err := s.decryptBytes(rec.ContentYAMLEnc)
	if err != nil {
		return compiler.CompileResult{}, fmt.Errorf("decrypt profile content: %w", err)
	}
	preset := strings.ToLower(strings.TrimSpace(ov.Preset))
	if preset == "" {
		preset = compiler.PresetBalanced
	}
	var patch compiler.TypedPatch
	if strings.TrimSpace(ov.PatchJSON) != "" {
		if err := json.Unmarshal([]byte(ov.PatchJSON), &patch); err != nil {
			return compiler.CompileResult{}, fmt.Errorf("invalid override patch JSON: %w", err)
		}
	}
	ctrlAddr := controllerAddrFromURL(s.mihomoURL)
	if s.kernel != nil && s.kernel.MixedPort() > 0 && patch.MixedPort == 0 {
		// Preserve kernel's configured mixed-port if patch didn't override it.
		patch.MixedPort = s.kernel.MixedPort()
	}
	opts.Preset = preset
	opts.Patch = patch
	opts.CustomYAML = []byte(ov.CustomYAML)
	opts.ControllerAddr = ctrlAddr
	opts.Isolation = s.profile.Isolation
	return compiler.Compile(baseYAML, opts)
}

func (s *Server) compileAndApplyProfile(ctx context.Context, rec store.ProfileRecord) (ProfileActivateResponse, int, error) {
	ov, err := s.store.GetProfileOverride(ctx, rec.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ProfileActivateResponse{}, http.StatusInternalServerError, err
	}
	compiled, err := s.compileProfile(ctx, rec, ov)
	if err != nil {
		return ProfileActivateResponse{}, http.StatusUnprocessableEntity, err
	}
	resp := ProfileActivateResponse{
		OK:            true,
		ProfileID:     rec.ID,
		Warnings:      redactWarnings(compiled.Warnings),
		Invariants:    redactCheckResult(compiled.Invariants),
		FilteredCount: compiled.FilteredCount,
	}

	var commitErr error
	res, err := s.apply.ApplyYAMLLocked(ctx, apply.StagedRequest{
		ProfileID: rec.ID,
		YAML:      compiled.YAML,
		ConfigDir: s.resolveConfigDir(),
		Kernel:    s.kernel,
		Commit: func(ctx context.Context) error {
			commitErr = s.store.SetActiveProfile(ctx, rec.ID)
			return commitErr
		},
		OnApplied: func(ctx context.Context, res apply.Result) {
			if res.Reloaded {
				s.refreshCollectorsFromKernel(ctx)
			}
			s.invalidateAllProfileMeta()
			s.publishEvent(events.TypeProfileChanged, map[string]any{
				"profile_id": rec.ID,
				"name":       rec.Name,
				"action":     "activate",
				"reloaded":   res.Reloaded,
			})
		},
	})
	resp.Reloaded = res.Reloaded
	resp.ActiveConfigPath = res.ActiveConfigPath
	resp.ReloadError = res.ReloadError
	if err != nil {
		resp.OK = false
		if commitErr != nil {
			return resp, http.StatusInternalServerError, err
		}
		var portErr kernel.ErrPortInUse
		if errors.As(err, &portErr) {
			return resp, http.StatusConflict, portErr
		}
		return resp, http.StatusUnprocessableEntity, err
	}
	return resp, http.StatusOK, nil
}

type profileMetaCacheEntry struct {
	profileUpdatedAt  time.Time
	hasOverride       bool
	overrideUpdatedAt time.Time
	globalRulesRev    uint64
	hasRuleTemplate   bool
	ruleTemplate      string
	hasURLHost        bool
	urlHost           string
	hasShape          bool
	shape             nodes.ProfileShape
	hasDangling       bool
	dangling          []compiler.DanglingRule
}

func cloneProfileShape(shape *nodes.ProfileShape) *nodes.ProfileShape {
	if shape == nil {
		return nil
	}
	cp := *shape
	if shape.Regions != nil {
		cp.Regions = append([]string(nil), shape.Regions...)
	}
	return &cp
}

func cloneDanglingRules(in []compiler.DanglingRule) []compiler.DanglingRule {
	if len(in) == 0 {
		return nil
	}
	return append([]compiler.DanglingRule(nil), in...)
}

func (s *Server) bumpGlobalRulesRev() {
	s.globalRulesRev.Add(1)
}

func (s *Server) invalidateProfileMeta(profileID string) {
	if profileID == "" {
		return
	}
	s.profileMetaMu.Lock()
	delete(s.profileMetaCache, profileID)
	s.profileMetaMu.Unlock()
}

func (s *Server) invalidateAllProfileMeta() {
	s.profileMetaMu.Lock()
	clear(s.profileMetaCache)
	s.profileMetaMu.Unlock()
}

func (s *Server) getProfileMetaCache(profileID string) (profileMetaCacheEntry, bool) {
	s.profileMetaMu.Lock()
	defer s.profileMetaMu.Unlock()
	if s.profileMetaCache == nil {
		return profileMetaCacheEntry{}, false
	}
	entry, ok := s.profileMetaCache[profileID]
	return entry, ok
}

func (s *Server) updateProfileMetaCache(profileID string, fn func(entry *profileMetaCacheEntry)) {
	if profileID == "" {
		return
	}
	s.profileMetaMu.Lock()
	defer s.profileMetaMu.Unlock()
	if s.profileMetaCache == nil {
		s.profileMetaCache = make(map[string]profileMetaCacheEntry)
	}
	entry := s.profileMetaCache[profileID]
	fn(&entry)
	s.profileMetaCache[profileID] = entry
}

func (s *Server) toProfileSummaryDTO(ctx context.Context, sum store.ProfileSummary) ProfileDTO {
	warnings := sum.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	dto := ProfileDTO{
		ID:                sum.ID,
		Name:              sum.Name,
		Kind:              sum.Kind,
		HasURL:            sum.HasURL,
		URLHost:           sum.URLHost,
		HasContent:        sum.HasContent,
		UserAgent:         sum.UserAgent,
		UpdateIntervalMin: sum.UpdateIntervalMin,
		LastError:         redact.Text(sum.LastError),
		UploadBytes:       sum.UploadBytes,
		DownloadBytes:     sum.DownloadBytes,
		TotalBytes:        sum.TotalBytes,
		Active:            sum.Active,
		Warnings:          warnings,
		RuleTemplate:      compiler.RuleTemplatePreserve,
	}
	if !sum.LastUpdatedAt.IsZero() {
		dto.LastUpdatedAt = store.FormatTime(sum.LastUpdatedAt)
	}
	if !sum.ExpireAt.IsZero() {
		dto.ExpireAt = store.FormatTime(sum.ExpireAt)
	}
	if !sum.CreatedAt.IsZero() {
		dto.CreatedAt = store.FormatTime(sum.CreatedAt)
	}
	if !sum.UpdatedAt.IsZero() {
		dto.UpdatedAt = store.FormatTime(sum.UpdatedAt)
	}

	entry, cached := s.getProfileMetaCache(sum.ID)
	metaFresh := cached && entry.profileUpdatedAt.Equal(sum.UpdatedAt)

	needURLHost := sum.HasURL && dto.URLHost == ""
	if needURLHost && metaFresh && entry.hasURLHost {
		dto.URLHost = entry.urlHost
		needURLHost = false
	}

	needShape := sum.HasContent
	if needShape && metaFresh && entry.hasShape {
		dto.Shape = cloneProfileShape(&entry.shape)
		needShape = false
	}

	if needURLHost || needShape {
		if rec, err := s.store.GetProfile(ctx, sum.ID); err == nil {
			var (
				gotURLHost bool
				urlHost    string
				gotShape   bool
				shape      nodes.ProfileShape
			)
			if needURLHost && len(rec.URLEnc) > 0 {
				if plain, derr := s.decryptBytes(rec.URLEnc); derr == nil {
					urlHost = extractURLHost(string(plain))
					dto.URLHost = urlHost
					gotURLHost = true
				}
			}
			if needShape && len(rec.ContentYAMLEnc) > 0 {
				if plain, derr := s.decryptBytes(rec.ContentYAMLEnc); derr == nil {
					shape = nodes.InspectProfileYAML(plain)
					dto.Shape = cloneProfileShape(&shape)
					gotShape = true
				}
			}
			if gotURLHost || gotShape {
				s.updateProfileMetaCache(sum.ID, func(e *profileMetaCacheEntry) {
					if !e.profileUpdatedAt.Equal(rec.UpdatedAt) {
						*e = profileMetaCacheEntry{profileUpdatedAt: rec.UpdatedAt}
					}
					if gotURLHost {
						e.hasURLHost = true
						e.urlHost = urlHost
					}
					if gotShape {
						e.hasShape = true
						e.shape = *cloneProfileShape(&shape)
					}
				})
			}
		}
	}

	if s.store != nil {
		ov, ovErr := s.store.GetProfileOverride(ctx, sum.ID)
		hasOv := ovErr == nil
		if metaFresh && entry.hasRuleTemplate && entry.hasOverride == hasOv && (!hasOv || entry.overrideUpdatedAt.Equal(ov.UpdatedAt)) {
			dto.RuleTemplate = entry.ruleTemplate
		} else {
			tpl := compiler.RuleTemplatePreserve
			if hasOv && strings.TrimSpace(ov.PatchJSON) != "" {
				var patch compiler.TypedPatch
				if json.Unmarshal([]byte(ov.PatchJSON), &patch) == nil {
					tpl = compiler.NormalizeRuleTemplate(patch.RuleTemplate)
				}
			}
			dto.RuleTemplate = tpl
			if ovErr == nil || errors.Is(ovErr, sql.ErrNoRows) {
				s.updateProfileMetaCache(sum.ID, func(e *profileMetaCacheEntry) {
					if !e.profileUpdatedAt.Equal(sum.UpdatedAt) {
						*e = profileMetaCacheEntry{profileUpdatedAt: sum.UpdatedAt}
					}
					e.hasOverride = hasOv
					if hasOv {
						e.overrideUpdatedAt = ov.UpdatedAt
					} else {
						e.overrideUpdatedAt = time.Time{}
					}
					e.hasRuleTemplate = true
					e.ruleTemplate = tpl
				})
			}
		}
	}
	return dto
}

// GET /api/profiles
func (s *Server) handleListProfiles(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	ctx := r.Context()
	summaries, err := s.store.ListProfileSummaries(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]ProfileDTO, 0, len(summaries))
	for _, sum := range summaries {
		out = append(out, s.toProfileSummaryDTO(ctx, sum))
	}
	writeJSON(w, http.StatusOK, ProfilesListResponse{Profiles: out})
}

// GET /api/profiles/{id}
func (s *Server) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.getProfileOr404(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.toProfileDTOWithCtx(r.Context(), rec))
}

// POST /api/profiles
func (s *Server) handleCreateProfile(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	var req CreateProfileRequest
	if err := decodeJSONBody(w, r, maxProfileYAMLBytes+64<<10, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body: "+err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if kind != store.ProfileKindRemote && kind != store.ProfileKindLocal {
		writeError(w, http.StatusBadRequest, "kind must be remote or local")
		return
	}
	ctx := r.Context()
	updateIntervalMin := 0
	if req.UpdateIntervalMin != nil {
		if *req.UpdateIntervalMin < 0 {
			writeError(w, http.StatusBadRequest, "update_interval_min must be >= 0")
			return
		}
		updateIntervalMin = *req.UpdateIntervalMin
	} else if kind == store.ProfileKindRemote {
		if autoCfg, aerr := LoadAutomationConfig(ctx, s.store); aerr == nil && autoCfg.DefaultUpdateIntervalMin > 0 {
			updateIntervalMin = autoCfg.DefaultUpdateIntervalMin
		}
	}

	rec := store.ProfileRecord{
		ID:                newProfileID(),
		Name:              name,
		Kind:              kind,
		UserAgent:         strings.TrimSpace(req.UserAgent),
		UpdateIntervalMin: updateIntervalMin,
		Warnings:          []string{},
	}
	if kind == store.ProfileKindRemote {
		rawURL := strings.TrimSpace(req.URL)
		if rawURL == "" {
			writeError(w, http.StatusBadRequest, "url is required for remote profile")
			return
		}
		if err := validateSubscriptionURL(rawURL); err != nil {
			writeError(w, http.StatusBadRequest, "invalid subscription URL: "+redact.Text(err.Error()))
			return
		}
		encURL, err := s.encryptBytes([]byte(rawURL))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to encrypt subscription URL: "+err.Error())
			return
		}
		rec.URLEnc = encURL

		fetchNow := true
		if req.FetchNow != nil {
			fetchNow = *req.FetchNow
		}
		if fetchNow && s.fetcher != nil {
			fres, ferr := s.fetcher.Fetch(ctx, rawURL, "", rec.UserAgent)
			if ferr != nil {
				rec.LastError = redact.Text(ferr.Error())
			} else {
				encBody, encErr := s.encryptBytes(fres.Body)
				if encErr != nil {
					writeError(w, http.StatusInternalServerError, "failed to encrypt profile content: "+encErr.Error())
					return
				}
				rec.ContentYAMLEnc = encBody
				rec.ETag = fres.ETag
				rec.LastUpdatedAt = fres.FetchedAt
				rec.UploadBytes = fres.Userinfo.UploadBytes
				rec.DownloadBytes = fres.Userinfo.DownloadBytes
				rec.TotalBytes = fres.Userinfo.TotalBytes
				rec.ExpireAt = fres.Userinfo.ExpireAt
			}
		}
	} else {
		if strings.TrimSpace(req.ContentYAML) == "" {
			writeError(w, http.StatusBadRequest, "content_yaml is required for local profile")
			return
		}
		if len(req.ContentYAML) > maxProfileYAMLBytes {
			writeError(w, http.StatusBadRequest, "content_yaml exceeds 10 MiB limit")
			return
		}
		encBody, err := s.encryptBytes([]byte(req.ContentYAML))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to encrypt profile content: "+err.Error())
			return
		}
		rec.ContentYAMLEnc = encBody
		rec.LastUpdatedAt = time.Now().UTC()
	}

	if err := s.store.UpsertProfile(ctx, rec); err != nil {
		s.writeAudit(ctx, r, "profile.create", rec.ID, nil, map[string]any{"name": rec.Name, "kind": rec.Kind}, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.invalidateProfileMeta(rec.ID)
	s.publishEvent(events.TypeProfileChanged, map[string]any{"profile_id": rec.ID, "name": rec.Name, "action": "create"})
	dto := s.toProfileDTOWithCtx(ctx, rec)
	s.writeAudit(ctx, r, "profile.create", rec.ID, nil, map[string]any{"name": dto.Name, "kind": dto.Kind, "has_url": dto.HasURL, "url_host": dto.URLHost}, "ok", started, "")
	writeJSON(w, http.StatusCreated, dto)
}

// PUT /api/profiles/{id}
func (s *Server) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req UpdateProfileRequest
	if err := decodeJSONBody(w, r, maxProfileYAMLBytes+64<<10, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body: "+err.Error())
		return
	}
	s.apply.Lock()
	defer s.apply.Unlock()
	rec, ok := s.getProfileOr404(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			writeError(w, http.StatusBadRequest, "name cannot be empty")
			return
		}
		rec.Name = name
	}
	if req.UserAgent != nil {
		if ua := strings.TrimSpace(*req.UserAgent); ua != rec.UserAgent {
			rec.UserAgent = ua
			rec.ETag = ""
		}
	}
	if req.UpdateIntervalMin != nil {
		if *req.UpdateIntervalMin < 0 {
			writeError(w, http.StatusBadRequest, "update_interval_min must be >= 0")
			return
		}
		rec.UpdateIntervalMin = *req.UpdateIntervalMin
	}
	if req.URL != nil && strings.TrimSpace(*req.URL) != "" {
		rawURL := strings.TrimSpace(*req.URL)
		if err := validateSubscriptionURL(rawURL); err != nil {
			writeError(w, http.StatusBadRequest, "invalid subscription URL: "+redact.Text(err.Error()))
			return
		}
		encURL, err := s.encryptBytes([]byte(rawURL))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to encrypt subscription URL: "+err.Error())
			return
		}
		// Attaching a URL to a snapshot must also make manual refresh eligible.
		// Keep it manual unless a schedule was explicitly supplied.
		rec.Kind = store.ProfileKindRemote
		rec.URLEnc = encURL
		rec.ETag = ""
	}
	if req.ContentYAML != nil && strings.TrimSpace(*req.ContentYAML) != "" {
		if len(*req.ContentYAML) > maxProfileYAMLBytes {
			writeError(w, http.StatusBadRequest, "content_yaml exceeds 10 MiB limit")
			return
		}
		encBody, err := s.encryptBytes([]byte(*req.ContentYAML))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to encrypt profile content: "+err.Error())
			return
		}
		rec.SetRefreshedContent(encBody, time.Now().UTC())
		rec.ETag = ""
	}

	ctx := r.Context()
	if err := s.store.UpsertProfile(ctx, rec); err != nil {
		s.writeAudit(ctx, r, "profile.update", rec.ID, nil, map[string]any{"name": rec.Name}, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.invalidateProfileMeta(rec.ID)
	s.publishEvent(events.TypeProfileChanged, map[string]any{"profile_id": rec.ID, "name": rec.Name, "action": "update"})
	dto := s.toProfileDTOWithCtx(ctx, rec)
	s.writeAudit(ctx, r, "profile.update", rec.ID, nil, map[string]any{"name": dto.Name, "has_url": dto.HasURL, "url_host": dto.URLHost}, "ok", started, "")
	writeJSON(w, http.StatusOK, dto)
}

// DELETE /api/profiles/{id}
func (s *Server) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	s.apply.Lock()
	defer s.apply.Unlock()
	rec, ok := s.getProfileOr404(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	ctx := r.Context()
	if err := s.store.DeleteProfile(ctx, rec.ID); err != nil {
		s.writeAudit(ctx, r, "profile.delete", rec.ID, map[string]any{"name": rec.Name}, nil, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.invalidateProfileMeta(rec.ID)
	s.publishEvent(events.TypeProfileChanged, map[string]any{"profile_id": rec.ID, "name": rec.Name, "action": "delete"})
	s.writeAudit(ctx, r, "profile.delete", rec.ID, map[string]any{"name": rec.Name}, map[string]any{"deleted": true}, "ok", started, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": rec.ID})
}

// POST /api/profiles/{id}/activate
func (s *Server) handleActivateProfile(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	s.apply.Lock()
	defer s.apply.Unlock()

	rec, ok := s.getProfileOr404(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	ctx := r.Context()
	resp, status, err := s.compileAndApplyProfile(ctx, rec)
	if err != nil {
		var portErr kernel.ErrPortInUse
		if errors.As(err, &portErr) {
			s.writeAudit(ctx, r, "profile.activate", rec.ID, nil, map[string]any{"port_in_use": portErr.Port}, "err", started, err.Error())
			writeJSON(w, http.StatusConflict, PortInUseErrorResponse{
				Error: err.Error(),
				Code:  "port_in_use",
				Port:  portErr.Port,
			})
			return
		}
		s.writeAudit(ctx, r, "profile.activate", rec.ID, nil, nil, "err", started, err.Error())
		writeError(w, status, redact.Text(err.Error()))
		return
	}
	s.writeAudit(ctx, r, "profile.activate", rec.ID, nil, map[string]any{"reloaded": resp.Reloaded, "filtered_count": resp.FilteredCount}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/profiles/{id}/refresh
func (s *Server) handleRefreshProfile(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	rec, ok := s.getProfileOr404(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if rec.Kind != store.ProfileKindRemote || len(rec.URLEnc) == 0 {
		writeError(w, http.StatusBadRequest, "only remote profiles with a subscription URL can be refreshed")
		return
	}
	if locker, ok := s.profileScheduler.(interface {
		TryLockProfile(id string) (func(), bool)
	}); ok {
		unlock, locked := locker.TryLockProfile(rec.ID)
		if !locked {
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": "profile refresh already in progress",
				"code":  "refresh_in_progress",
			})
			return
		}
		defer unlock()
	}
	rawURLBytes, err := s.decryptBytes(rec.URLEnc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to decrypt subscription URL: "+err.Error())
		return
	}
	ctx := r.Context()
	validator := rec.ETag
	if len(rec.ContentYAMLEnc) == 0 {
		validator = ""
	}
	fres, ferr := s.fetcher.Fetch(ctx, string(rawURLBytes), validator, rec.UserAgent)
	// Download without holding the coordinator. Revalidate the source before
	// recording any result, including errors and 304 metadata.
	s.apply.Lock()
	defer s.apply.Unlock()
	latest, ok := s.getProfileOr404(w, r, rec.ID)
	if !ok {
		return
	}
	if !latest.SameSubscriptionSource(rec) {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "subscription source changed during refresh",
			"code":  "refresh_source_changed",
		})
		return
	}
	if ferr != nil || (!fres.NotModified && len(fres.Body) == 0) {
		msg := "fetched subscription body is empty; keeping previous config"
		if ferr != nil {
			msg = redact.Text(ferr.Error())
		}
		latest.LastError = msg
		_ = s.store.UpsertProfile(ctx, latest)
		s.writeAudit(ctx, r, "profile.refresh", rec.ID, nil, nil, "err", started, msg)
		writeError(w, http.StatusBadGateway, msg)
		return
	}

	applyUserinfoToProfile := func(target *store.ProfileRecord, ui profile.Userinfo) {
		if ui.TotalBytes > 0 || ui.UploadBytes > 0 || ui.DownloadBytes > 0 {
			target.UploadBytes = ui.UploadBytes
			target.DownloadBytes = ui.DownloadBytes
			target.TotalBytes = ui.TotalBytes
		}
		if !ui.ExpireAt.IsZero() {
			target.ExpireAt = ui.ExpireAt
		}
	}

	fetchedAt := fres.FetchedAt.UTC()
	if fetchedAt.IsZero() {
		fetchedAt = time.Now().UTC()
	}

	unchanged := fres.Unchanged(latest.ContentYAMLEnc, s.decryptBytes)
	resp := ProfileRefreshResponse{
		NotModified: unchanged,
		Warnings:    []string{},
	}
	if unchanged {
		if !fres.NotModified || fres.ETag != "" {
			latest.ETag = fres.ETag
		}
		latest.LastUpdatedAt = fetchedAt
		latest.LastError = ""
		applyUserinfoToProfile(&latest, fres.Userinfo)
		if err := s.store.UpsertProfile(ctx, latest); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.invalidateProfileMeta(latest.ID)
		rec = latest
		resp.Profile = s.toProfileDTOWithCtx(ctx, rec)
		s.writeAudit(ctx, r, "profile.refresh", rec.ID, nil, map[string]any{"not_modified": true, "reloaded": false}, "ok", started, "")
		writeJSON(w, http.StatusOK, resp)
		return
	}

	encBody, encErr := s.encryptBytes(fres.Body)
	if encErr != nil {
		writeError(w, http.StatusInternalServerError, "failed to encrypt fetched YAML: "+encErr.Error())
		return
	}

	next := latest
	next.SetRefreshedContent(encBody, fetchedAt)
	next.ETag = fres.ETag
	next.LastError = ""
	applyUserinfoToProfile(&next, fres.Userinfo)

	if latest.Active {
		ov, ovErr := s.store.GetProfileOverride(ctx, next.ID)
		if ovErr != nil && !errors.Is(ovErr, sql.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, ovErr.Error())
			return
		}
		compiled, cerr := s.compileProfile(ctx, next, ov)
		if cerr != nil {
			msg := redact.Text(cerr.Error())
			latest.LastError = msg
			_ = s.store.UpsertProfile(ctx, latest)
			s.writeAudit(ctx, r, "profile.refresh", next.ID, nil, map[string]any{"reloaded": false}, "err", started, msg)
			writeError(w, http.StatusUnprocessableEntity, msg)
			return
		}
		resp.Warnings = redactWarnings(compiled.Warnings)
		var commitErr error
		applyRes, applyErr := s.apply.ApplyYAMLLocked(ctx, apply.StagedRequest{
			ProfileID: next.ID,
			YAML:      compiled.YAML,
			ConfigDir: s.resolveConfigDir(),
			Kernel:    s.kernel,
			Commit: func(cctx context.Context) error {
				commitErr = s.store.UpsertProfile(cctx, next)
				return commitErr
			},
			OnApplied: func(actx context.Context, res apply.Result) {
				if res.Reloaded {
					s.refreshCollectorsFromKernel(actx)
				}
				s.invalidateAllProfileMeta()
				s.publishEvent(events.TypeProfileChanged, map[string]any{
					"profile_id": next.ID,
					"name":       next.Name,
					"action":     "refresh",
					"reloaded":   res.Reloaded,
				})
			},
		})
		if applyErr != nil {
			msg := redact.Text(applyErr.Error())
			if commitErr == nil {
				latest.LastError = msg
				_ = s.store.UpsertProfile(ctx, latest)
			}
			s.writeAudit(ctx, r, "profile.refresh", next.ID, nil, map[string]any{"reloaded": false}, "err", started, msg)
			var portErr kernel.ErrPortInUse
			if errors.As(applyErr, &portErr) {
				writeJSON(w, http.StatusConflict, PortInUseErrorResponse{
					Error: msg,
					Code:  "port_in_use",
					Port:  portErr.Port,
				})
				return
			}
			status := http.StatusUnprocessableEntity
			if commitErr != nil {
				status = http.StatusInternalServerError
			}
			writeError(w, status, msg)
			return
		}
		resp.Reloaded = applyRes.Reloaded
		resp.ReloadError = applyRes.ReloadError
		rec = next
	} else {
		if err := s.store.UpsertProfile(ctx, next); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.invalidateProfileMeta(next.ID)
		s.publishEvent(events.TypeProfileChanged, map[string]any{"profile_id": next.ID, "name": next.Name, "action": "refresh"})
		rec = next
	}

	resp.Profile = s.toProfileDTOWithCtx(ctx, rec)
	s.writeAudit(ctx, r, "profile.refresh", rec.ID, nil, map[string]any{"not_modified": resp.NotModified, "reloaded": resp.Reloaded}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

// GET /api/profiles/migration/sources and the legacy detect-clash alias.
// Only probe known application locations on an explicit discovery request.
func (s *Server) handleDetectClashPaths(w http.ResponseWriter, r *http.Request) {
	candidates := profile.DetectClashCandidates()
	writeJSON(w, http.StatusOK, map[string]any{
		"candidates": candidates,
	})
}

// POST /api/profiles/import-clash
func (s *Server) handleImportClashProfile(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	var req ImportClashRequest
	if err := decodeJSONBody(w, r, 16<<10, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body: "+err.Error())
		return
	}
	targetPath := strings.TrimSpace(req.Path)
	if isMaliciousImportPath(targetPath) {
		writeError(w, http.StatusBadRequest, "invalid or forbidden import path")
		return
	}
	bundle, err := profile.ImportClashDir(targetPath)
	if err != nil {
		s.writeAudit(r.Context(), r, "profile.import_clash", redact.Text(filepath.Base(targetPath)), nil, nil, "err", started, err.Error())
		writeError(w, http.StatusBadRequest, redact.Text(err.Error()))
		return
	}
	if len(bundle.Profiles) == 0 {
		writeError(w, http.StatusBadRequest, "no valid YAML profiles found at the specified path")
		return
	}

	first := bundle.Profiles[0]
	warnings := make([]string, 0, len(bundle.Warnings)+len(first.Warnings)+1)
	seen := make(map[string]bool)
	for _, msg := range append(append([]string(nil), bundle.Warnings...), first.Warnings...) {
		if m := redact.Text(strings.TrimSpace(msg)); m != "" && !seen[m] {
			seen[m] = true
			warnings = append(warnings, m)
		}
	}
	if len(bundle.Profiles) > 1 {
		warnings = append(warnings, redact.Text(fmt.Sprintf("imported first profile %q; skipped %d additional profile(s) from directory", first.Name, len(bundle.Profiles)-1)))
	}

	s.saveImportedProfile(w, r, started, req, first, store.ProfileKindClashImport, warnings, bundle.HasUnsupportedScripts)
}

// Both flows persist one snapshot and use the same serialized activation path.
func (s *Server) saveImportedProfile(w http.ResponseWriter, r *http.Request, started time.Time, req ImportClashRequest,
	selected profile.ImportedProfile, kind string, warnings []string, hasScripts bool,
) {
	action := "profile.import_clash"
	if kind == store.ProfileKindLocal {
		action = "profile.migrate"
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = strings.TrimSpace(selected.Name)
	}
	if name == "" {
		name = "Imported Profile"
	}

	encBody, err := s.encryptBytes(selected.ContentYAML)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encrypt imported profile: "+err.Error())
		return
	}
	rec := store.ProfileRecord{
		ID:             newProfileID(),
		Name:           name,
		Kind:           kind,
		ContentYAMLEnc: encBody,
		Warnings:       warnings,
		LastUpdatedAt:  time.Now().UTC(),
	}
	ctx := r.Context()
	s.apply.Lock()
	defer s.apply.Unlock()
	if err := s.store.UpsertProfile(ctx, rec); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.finishProfileImport(w, r, started, req, rec, action, warnings, hasScripts)
}

// Called with apply locked after saving a profile. Activation is optional.
func (s *Server) finishProfileImport(w http.ResponseWriter, r *http.Request, started time.Time, req ImportClashRequest, rec store.ProfileRecord, action string, warnings []string, hasScripts bool) {
	ctx := r.Context()
	s.invalidateProfileMeta(rec.ID)

	resp := ImportClashResponse{
		Portable:              action == portableImportAction,
		ImportedCount:         1,
		HasUnsupportedScripts: hasScripts,
		Warnings:              warnings,
	}
	if req.Activate {
		actResp, _, actErr := s.compileAndApplyProfile(ctx, rec)
		if actErr != nil {
			resp.ReloadError = redact.Text(actErr.Error())
		} else {
			resp.Activated = true
			rec.Active = true
			if len(actResp.Warnings) > 0 {
				resp.Warnings = append(resp.Warnings, actResp.Warnings...)
			}
		}
	} else {
		s.publishEvent(events.TypeProfileChanged, map[string]any{"profile_id": rec.ID, "name": rec.Name, "action": "import"})
	}
	resp.Profile = s.toProfileDTOWithCtx(ctx, rec)
	s.writeAudit(ctx, r, action, rec.ID, nil, map[string]any{
		"name":                    rec.Name,
		"imported_count":          resp.ImportedCount,
		"has_unsupported_scripts": resp.HasUnsupportedScripts,
		"activated":               resp.Activated,
	}, "ok", started, "")
	writeJSON(w, http.StatusCreated, resp)
}

// GET /api/profiles/{id}/overrides
func (s *Server) handleGetProfileOverrides(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.getProfileOr404(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	ov, err := s.store.GetProfileOverride(r.Context(), rec.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ov.ProfileID = rec.ID
	dto := s.toOverrideDTO(ov)
	w.Header().Set("ETag", dto.ETag)
	writeJSON(w, http.StatusOK, dto)
}

// POST /api/profiles/{id}/compile-preview
func (s *Server) handleCompilePreview(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.getProfileOr404(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	var req CompilePreviewRequest
	if err := decodeJSONBody(w, r, maxCustomYAMLBytes+64<<10, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body: "+err.Error())
		return
	}
	ctx := r.Context()
	ov, err := s.store.GetProfileOverride(ctx, rec.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		ov = store.ProfileOverrideRecord{
			ProfileID: rec.ID,
			Preset:    compiler.PresetBalanced,
			PatchJSON: "{}",
		}
	}
	ov.ProfileID = rec.ID
	if req.Preset != nil {
		if !isValidPreset(*req.Preset) {
			writeError(w, http.StatusBadRequest, "preset must be balanced or long_conn")
			return
		}
		p := strings.ToLower(strings.TrimSpace(*req.Preset))
		if p == "" {
			p = compiler.PresetBalanced
		}
		ov.Preset = p
	}
	if req.PatchJSON != nil {
		pj := strings.TrimSpace(*req.PatchJSON)
		if pj == "" {
			pj = "{}"
		}
		var patch compiler.TypedPatch
		if err := json.Unmarshal([]byte(pj), &patch); err != nil {
			writeError(w, http.StatusBadRequest, "invalid patch_json: "+redact.Text(err.Error()))
			return
		}
		ov.PatchJSON = pj
	}
	if req.CustomYAML != nil {
		if len(*req.CustomYAML) > maxCustomYAMLBytes {
			writeError(w, http.StatusBadRequest, "custom_yaml exceeds 512 KiB limit")
			return
		}
		ov.CustomYAML = *req.CustomYAML
	}

	var parsed compiler.Preview
	compiled, err := s.compileProfileWithPreview(ctx, rec, ov, &parsed)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, redact.Text(err.Error()))
		return
	}
	if parsed.Err != nil {
		writeError(w, http.StatusInternalServerError, "failed to inspect compiled output")
		return
	}

	warnings := redactWarnings(compiled.Warnings)
	previewLimit := len(parsed.Rules)
	if previewLimit > maxCompilePreviewRules {
		previewLimit = maxCompilePreviewRules
	}
	rulesPreview := make([]string, 0, previewLimit)
	for i := 0; i < previewLimit; i++ {
		var ruleStr string
		if s, ok := parsed.Rules[i].(string); ok {
			ruleStr = s
		} else {
			ruleStr = fmt.Sprint(parsed.Rules[i])
		}
		rulesPreview = append(rulesPreview, redact.Text(ruleStr))
	}

	writeJSON(w, http.StatusOK, CompilePreviewResponse{
		Warnings:        warnings,
		Invariants:      redactCheckResult(compiled.Invariants),
		FilteredCount:   compiled.FilteredCount,
		RuleCount:       len(parsed.Rules),
		ProxyGroupCount: parsed.ProxyGroupCount,
		DNSEnabled:      parsed.DNS.Enable,
		SnifferEnabled:  parsed.Sniffer.Enable,
		RulesPreview:    rulesPreview,
	})
}

// PUT /api/profiles/{id}/overrides
func (s *Server) handlePutProfileOverrides(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req UpdateProfileOverrideRequest
	if err := decodeJSONBody(w, r, maxCustomYAMLBytes+64<<10, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON request body: "+err.Error())
		return
	}

	s.apply.Lock()
	defer s.apply.Unlock()

	rec, ok := s.getProfileOr404(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	ctx := r.Context()
	prevOV, err := s.store.GetProfileOverride(ctx, rec.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rollbackOV := prevOV
	if errors.Is(err, sql.ErrNoRows) {
		rollbackOV = store.ProfileOverrideRecord{
			ProfileID: rec.ID,
			Preset:    compiler.PresetBalanced,
			PatchJSON: "{}",
		}
	}
	currentETag := computeOverrideETag(rollbackOV)
	if ifMatch := strings.TrimSpace(r.Header.Get("If-Match")); ifMatch != "" && !ifMatchMatches(ifMatch, currentETag) {
		w.Header().Set("ETag", currentETag)
		s.writeAudit(ctx, r, "profile.override", rec.ID, nil, map[string]any{"code": "etag_mismatch"}, "err", started, "etag_mismatch")
		writeJSON(w, http.StatusPreconditionFailed, map[string]string{
			"error": "profile overrides were modified concurrently; reload and retry",
			"code":  "etag_mismatch",
		})
		return
	}
	ov := rollbackOV
	ov.ProfileID = rec.ID
	if req.Preset != nil {
		if !isValidPreset(*req.Preset) {
			writeError(w, http.StatusBadRequest, "preset must be balanced or long_conn")
			return
		}
		p := strings.ToLower(strings.TrimSpace(*req.Preset))
		if p == "" {
			p = compiler.PresetBalanced
		}
		ov.Preset = p
	} else if ov.Preset == "" {
		ov.Preset = compiler.PresetBalanced
	}
	if req.Patch != nil {
		b, err := json.Marshal(req.Patch)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid patch payload")
			return
		}
		ov.PatchJSON = string(b)
	}
	if req.CustomYAML != nil {
		if len(*req.CustomYAML) > maxCustomYAMLBytes {
			writeError(w, http.StatusBadRequest, "custom_yaml exceeds 512 KiB limit")
			return
		}
		ov.CustomYAML = *req.CustomYAML
	}

	// Compile-validate BEFORE persisting so invalid overrides are never written to SQLite.
	compiled, err := s.compileProfile(ctx, rec, ov)
	if err != nil {
		s.writeAudit(ctx, r, "profile.override", rec.ID, nil, map[string]any{"preset": ov.Preset, "apply": req.Apply}, "err", started, err.Error())
		writeError(w, http.StatusUnprocessableEntity, redact.Text(err.Error()))
		return
	}

	ov.UpdatedAt = time.Now().UTC()
	resp := UpdateProfileOverrideResponse{
		Warnings:      redactWarnings(compiled.Warnings),
		Invariants:    redactCheckResult(compiled.Invariants),
		FilteredCount: compiled.FilteredCount,
	}
	if req.Apply && rec.Active {
		var commitErr error
		applyRes, applyErr := s.apply.ApplyYAMLLocked(ctx, apply.StagedRequest{
			ProfileID: rec.ID,
			YAML:      compiled.YAML,
			ConfigDir: s.resolveConfigDir(),
			Kernel:    s.kernel,
			Commit: func(cctx context.Context) error {
				if uerr := s.store.UpsertProfileOverride(cctx, ov); uerr != nil {
					commitErr = uerr
					return uerr
				}
				return nil
			},
			OnApplied: func(actx context.Context, res apply.Result) {
				if res.Reloaded {
					s.refreshCollectorsFromKernel(actx)
				}
				s.invalidateAllProfileMeta()
				s.publishEvent(events.TypeProfileChanged, map[string]any{
					"profile_id": rec.ID,
					"name":       rec.Name,
					"action":     "override",
					"reloaded":   res.Reloaded,
				})
			},
		})
		if applyErr != nil {
			msg := redact.Text(applyErr.Error())
			resp.ReloadError = msg
			s.writeAudit(ctx, r, "profile.override", rec.ID, nil, map[string]any{"preset": ov.Preset, "apply": true}, "err", started, msg)
			var portErr kernel.ErrPortInUse
			if errors.As(applyErr, &portErr) {
				writeJSON(w, http.StatusConflict, PortInUseErrorResponse{
					Error: msg,
					Code:  "port_in_use",
					Port:  portErr.Port,
				})
				return
			}
			status := http.StatusUnprocessableEntity
			if commitErr != nil {
				status = http.StatusInternalServerError
			}
			writeError(w, status, msg)
			return
		}
		resp.Applied = applyRes.Reloaded
	} else {
		if err := s.store.UpsertProfileOverride(ctx, ov); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.invalidateProfileMeta(rec.ID)
	}
	resp.Override = s.toOverrideDTO(ov)
	w.Header().Set("ETag", resp.Override.ETag)
	s.writeAudit(ctx, r, "profile.override", rec.ID, nil, map[string]any{"preset": ov.Preset, "applied": resp.Applied}, "ok", started, "")
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) currentProxyURL() string {
	s.proxyURLMu.RLock()
	pu := s.proxyURL
	s.proxyURLMu.RUnlock()
	if pu != "" {
		return pu
	}
	if s.kernel != nil {
		if mp := s.kernel.MixedPort(); mp > 0 {
			return fmt.Sprintf("http://127.0.0.1:%d", mp)
		}
		if kpu := s.kernel.ProxyURL(); kpu != "" {
			return kpu
		}
	}
	if s.probeRun != nil {
		return s.probeRun.ProxyURL()
	}
	return ""
}

func (s *Server) setCurrentProxyURL(pu string) {
	s.proxyURLMu.Lock()
	s.proxyURL = pu
	s.proxyURLMu.Unlock()
	if s.probeRun != nil {
		s.probeRun.SetProxyURL(pu)
	}
}

// CompileProfileForTest is unused in production; kept internal.
var _ = context.Background
