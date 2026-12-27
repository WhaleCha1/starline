package api

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"starline/internal/profile"
	"starline/internal/redact"
	"starline/internal/store"
)

type migrationCandidate struct {
	UpdateIntervalMin      *int   `json:"update_interval_min,omitempty"`
	MatchingProfileID      string `json:"matching_profile_id,omitempty"`
	ExistingSubscriptionID string `json:"existing_subscription_id,omitempty"`
	Subscription           bool   `json:"subscription,omitempty"`
	HasOverride            bool   `json:"has_override,omitempty"`
	RouteCount             int    `json:"route_count,omitempty"`
	Selection              string `json:"selection"`
	Name                   string `json:"name"`
	Current                bool   `json:"current"`
	HasScripts             bool   `json:"has_scripts"`
}

type migrationPreview struct {
	Portable              bool                 `json:"portable,omitempty"`
	Profiles              []migrationCandidate `json:"profiles"`
	HasUnsupportedScripts bool                 `json:"has_unsupported_scripts"`
}

// A directory is mutable between requests. Bind the selection to the source,
// identity and exact bytes, not a list position or a path supplied by the client.
// This is a freshness check, not authorization. Both requests use normal auth.
func migrationSelection(source string, p profile.ImportedProfile) string {
	h := sha256.New()
	fmt.Fprintf(h, "%q %q %q\n", source, p.SourceFile, p.Name)
	if p.SubscriptionURL != "" && p.UpdateIntervalMin != nil {
		fmt.Fprintf(h, "%q %d\n", p.SubscriptionURL, *p.UpdateIntervalMin)
	}
	h.Write(p.ContentYAML)
	return hex.EncodeToString(h.Sum(nil))
}

func migrationName(p profile.ImportedProfile, index int) string {
	name := strings.TrimSpace(p.Name)
	// Profile indexes may embed a private URL or a full local path in a label.
	if name == "" || len(name) > 256 || strings.ContainsAny(name, "/\\\r\n") || redact.Text(name) != name {
		return fmt.Sprintf("Profile %d", index+1)
	}
	return name
}

func readMigrationSource(w http.ResponseWriter, path string) (profile.ImportedBundle, bool) {
	path = strings.TrimSpace(path)
	if !validMigrationPath(path) {
		writeError(w, http.StatusBadRequest, "expected an absolute local migration path")
		return profile.ImportedBundle{}, false
	}
	bundle, err := profile.InspectMigrationSource(path)
	if err != nil {
		// Filesystem and parser errors can contain local paths or YAML content.
		writeError(w, http.StatusBadRequest, "cannot read migration source; select a compatible local YAML file or a smaller configuration directory")
		return profile.ImportedBundle{}, false
	}
	return bundle, true
}

func (s *Server) handleMigrationPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSONBody(w, r, 16<<10, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, "invalid migration preview request")
		return
	}
	if s.tryPortableMigration(w, r, ImportClashRequest{Path: req.Path}, "", time.Time{}) {
		return
	}
	bundle, ok := readMigrationSource(w, req.Path)
	if !ok {
		return
	}
	resp := migrationPreview{
		Profiles:              make([]migrationCandidate, 0, len(bundle.Profiles)),
		HasUnsupportedScripts: bundle.HasUnsupportedScripts,
	}
	s.prepareSubscriptions(r.Context(), bundle.Profiles)
	for i, p := range bundle.Profiles {
		resp.Profiles = append(resp.Profiles, migrationCandidate{
			Selection:         migrationSelection(bundle.SourcePath, p),
			Name:              migrationName(p, i),
			Current:           p.Current,
			HasScripts:        p.HasScripts,
			Subscription:      p.SubscriptionURL != "",
			UpdateIntervalMin: p.UpdateIntervalMin,
		})
	}
	if err := s.matchSubscriptions(r.Context(), bundle.Profiles, resp.Profiles); err != nil {
		writeError(w, http.StatusInternalServerError, "cannot check existing subscriptions")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleMigrationImport(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store not configured")
		return
	}
	var req struct {
		ImportClashRequest
		Selection     string `json:"selection"`
		Subscription  bool   `json:"subscription"`
		LinkProfileID string `json:"link_profile_id"`
	}
	if err := decodeJSONBody(w, r, 16<<10, &req, true); err != nil || strings.TrimSpace(req.Selection) == "" {
		writeError(w, http.StatusBadRequest, "a migration selection is required")
		return
	}
	if req.LinkProfileID != "" && (!req.Subscription || req.Activate || req.Name != "") {
		writeError(w, http.StatusBadRequest, "linking an existing profile requires subscription without activation or rename")
		return
	}
	if req.Subscription && validMigrationPath(strings.TrimSpace(req.Path)) && portableFile(filepath.Join(strings.TrimSpace(req.Path), "portable.flag")) {
		writeError(w, http.StatusBadRequest, "portable profiles already preserve their source")
		return
	}
	if s.tryPortableMigration(w, r, req.ImportClashRequest, req.Selection, started) {
		return
	}
	bundle, ok := readMigrationSource(w, req.Path)
	if !ok {
		return
	}
	s.prepareSubscriptions(r.Context(), bundle.Profiles)
	for i, p := range bundle.Profiles {
		if migrationSelection(bundle.SourcePath, p) != req.Selection {
			continue
		}
		p.Name = migrationName(p, i)
		// Don't persist filenames, parser errors or warnings about unrelated profiles.
		warnings := []string{}
		hasScripts := p.HasScripts || len(bundle.ScriptFiles) > 0
		if hasScripts {
			warnings = append(warnings, "Unsupported scripts in the migration source were not executed.")
		}
		if req.Subscription {
			s.importSubscription(w, r, started, req.ImportClashRequest, p, req.LinkProfileID, warnings, hasScripts)
			return
		}
		s.saveImportedProfile(w, r, started, req.ImportClashRequest, p, store.ProfileKindLocal, warnings, hasScripts)
		return
	}
	writeError(w, http.StatusConflict, "migration selection has changed; preview the source again")
}
